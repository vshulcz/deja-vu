package index

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// killTailCommit fails the next in-place pass after its records and postings
// are on disk and before it commits them, which leaves what a kill there does.
func killTailCommit(t *testing.T, pass func() error) {
	t.Helper()
	beforeTailCommit = func() error { return errors.New("killed") }
	defer func() { beforeTailCommit = nil }()
	if err := pass(); err == nil {
		t.Fatal("the pass did not fail")
	}
}

// addSessions writes n transcripts the index has not read, and one more turn
// at the end of one it has.
func addSessions(t *testing.T, proj string, n int) {
	t.Helper()
	for i := range n {
		id := fmt.Sprintf("n%03d", i)
		parityWrite(t, filepath.Join(proj, id+".jsonl"), replaceBody(id, ""), false)
	}
	parityWrite(t, filepath.Join(proj, "s003.jsonl"), parityClaudeLine("s003", "30:00Z", "user", `"and what of the walrus lease"`), true)
}

// A pass killed while it adds sessions costs the next one the files it was
// reading, not every source (#6928). Two of them are gone by then, so what is
// left lands where other records stood: a posting the killed pass filed would
// point into the wrong one.
func TestAKilledPlainAppendIsTakenBack(t *testing.T) {
	proj, inc := replaceStore(t, 20)
	was := indexFiles(t, inc)["records.bin"]
	addSessions(t, proj, 40)
	killTailCommit(t, func() error { return Ensure(inc, "", false, io.Discard) })
	if got := indexFiles(t, inc)["records.bin"].Size(); got <= was.Size() {
		t.Fatalf("control: the killed pass left records.bin at %d bytes, was %d", got, was.Size())
	}
	half := filepath.Join(inc, "buckets", "wa.1.ov.tmp")
	if err := os.WriteFile(half, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"n000", "n001"} {
		if err := os.Remove(filepath.Join(proj, id+".jsonl")); err != nil {
			t.Fatal(err)
		}
	}
	parityPass(t, inc, false)
	if got := lastIngestFiles.Load(); got != 39 {
		t.Errorf("the pass after a killed one read %d files, want the 39 new or grown", got)
	}
	now := indexFiles(t, inc)
	if !os.SameFile(was, now["records.bin"]) {
		t.Error("the pass after a killed one wrote the log anew")
	}
	for _, rel := range []string{tailPendingFile, filepath.Join("buckets", "wa.1.ov.tmp")} {
		if _, ok := now[rel]; ok {
			t.Errorf("%s outlived the recovery", rel)
		}
	}
	sameAsRebuild(t, inc)
}

// A commit writes sessions.bin and then manifest.gob. A pass killed between
// them has left rows for the sessions it added, so its tail is not taken back:
// the row of one whose transcript is gone by the next pass would outlive it.
func TestAPassKilledInsideItsCommitIsRebuilt(t *testing.T) {
	proj, inc := replaceStore(t, 6)
	was := indexFiles(t, inc)
	addSessions(t, proj, 3)
	block := filepath.Join(inc, "manifest.gob.tmp")
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(inc, "", false, io.Discard); err == nil {
		t.Fatal("the pass did not fail")
	}
	left := indexFiles(t, inc)
	if os.SameFile(was["sessions.bin"], left["sessions.bin"]) || !os.SameFile(was["manifest.gob"], left["manifest.gob"]) {
		t.Fatal("control: the pass did not fail between sessions.bin and manifest.gob")
	}
	for _, p := range []string{block, filepath.Join(proj, "n000.jsonl")} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	parityPass(t, inc, false)
	sameAsRebuild(t, inc)
}

// The mark is believed only for the log it was written over, and a tail that
// could not be cut is left to the rebuild.
func TestATailMarkThatCannotBeFollowedLeavesTheRebuild(t *testing.T) {
	for _, c := range []struct {
		name string
		mark func(size int64) string
		cut  error
		kept bool
	}{
		{name: "malformed", mark: func(int64) string { return "" }, kept: true},
		{name: "another size", mark: func(size int64) string { return strconv.FormatInt(size-1, 10) }},
		{name: "refused cut", mark: func(size int64) string { return strconv.FormatInt(size, 10) }, cut: errors.New("sharing violation"), kept: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj, inc := replaceStore(t, 6)
			was := indexFiles(t, inc)["records.bin"].Size()
			addSessions(t, proj, 3)
			killTailCommit(t, func() error { return Ensure(inc, "", false, io.Discard) })
			if err := os.WriteFile(filepath.Join(inc, tailPendingFile), []byte(c.mark(was)), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.cut != nil {
				orig := truncateRecordsFile
				truncateRecordsFile = func(string, int64) error { return c.cut }
				defer func() { truncateRecordsFile = orig }()
			}
			unlock, err := lockDir(inc)
			if err != nil {
				t.Fatal(err)
			}
			unlock()
			left := indexFiles(t, inc)
			if _, ok := left[tailPendingFile]; ok != c.kept {
				t.Errorf("the mark is there after recovery: %v, want %v", ok, c.kept)
			}
			if left["records.bin"].Size() <= was || !Damaged(inc) {
				t.Errorf("records.bin is %d bytes, was %d, and the index reads as whole", left["records.bin"].Size(), was)
			}
			parityPass(t, inc, false)
			if _, err := os.Stat(filepath.Join(inc, tailPendingFile)); !os.IsNotExist(err) {
				t.Errorf("the mark outlived the rebuild: %v", err)
			}
			sameAsRebuild(t, inc)
		})
	}
}

// An import adds to the live index the same way. Killed, it can be run again,
// and leaves what one run would have.
func TestAKilledImportCanBeRunAgain(t *testing.T) {
	_, inc := replaceStore(t, 6)
	once := inc + "-once"
	parityPass(t, once, false)
	batch := filepath.Join(t.TempDir(), "transfer")
	write := func(from int) {
		var body strings.Builder
		for i := from; i < 30; i++ {
			body.Write(mustJSON(SyncRecord{Harness: "claude", SessionID: fixedID(i), Project: "work/api", Role: "user",
				Text: fmt.Sprintf("the pool cap of walrus%d is too low", i)}))
			body.WriteByte('\n')
		}
		parityWrite(t, filepath.Join(batch, "deja-sync.jsonl"), body.String(), false)
	}
	write(0)
	killTailCommit(t, func() error { _, err := Import(inc, batch); return err })
	write(2)
	for _, dir := range []string{inc, once} {
		if n, err := Import(dir, batch); err != nil || n != 28 {
			t.Fatalf("import into %s: %d records, %v, want 28", filepath.Base(dir), n, err)
		}
	}
	a, b := paritySnapshot(t, inc), paritySnapshot(t, once)
	for k := range b {
		if a[k] != b[k] {
			t.Errorf("%s after a killed import\n  got:  %s\n  want: %s", k, a[k], b[k])
		}
	}
	if len(a) != len(b) {
		t.Errorf("%d rows after a killed import, want %d", len(a), len(b))
	}
	samePostings(t, inc, once)
}
