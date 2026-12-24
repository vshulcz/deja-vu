package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestRelevanceAccCountDFDenseAndSparse(t *testing.T) {
	t.Run("dense", func(t *testing.T) {
		all := []SessionMeta{
			{ID: "s0", Ord: 0},
			{ID: "s2", Ord: 2},
			{ID: "s5", Ord: 5},
		}
		a := newRelevanceAcc(Manifest{Sessions: map[string]SessionMeta{"s0": all[0], "s2": all[1], "s5": all[2]}}, all, nil, nil, nil)
		if a.dfSlot == nil || a.dfSlotMap != nil {
			t.Fatalf("expected dense dfSlot table, got dfSlot=%v dfSlotMap=%v", a.dfSlot != nil, a.dfSlotMap != nil)
		}
		if len(a.dfCount) != len(all) {
			t.Fatalf("len(dfCount) = %d, want %d", len(a.dfCount), len(all))
		}
		posts := make([]posting, 0, 2+(dfMessageCap+2)+2)
		posts = append(posts, posting{Sid: 0, Off: 1}, posting{Sid: 0, Off: 2})
		for i := range dfMessageCap + 2 {
			posts = append(posts, posting{Sid: 2, Off: int64(10 + i)})
		}
		// Dead/unknown ordinal and MaxUint32 must be ignored without growing dfCount.
		posts = append(posts, posting{Sid: 1, Off: 99}, posting{Sid: math.MaxUint32, Off: 100})
		df, sess := a.countDF(posts)
		if df != 2+dfMessageCap || sess != 2 {
			t.Fatalf("countDF = (%d, %d), want (%d, 2)", df, sess, 2+dfMessageCap)
		}
		if len(a.dfCount) != len(all) {
			t.Fatalf("dfCount grew to %d, want %d", len(a.dfCount), len(all))
		}
		// Verify scratch array is zeroed between calls.
		if df2, sess2 := a.countDF([]posting{{Sid: 5, Off: 200}}); df2 != 1 || sess2 != 1 {
			t.Fatalf("second countDF = (%d, %d), want (1, 1)", df2, sess2)
		}
	})

	t.Run("sparse", func(t *testing.T) {
		all := []SessionMeta{
			{ID: "a", Ord: 100},
			{ID: "b", Ord: 1_000_000},
		}
		a := newRelevanceAcc(Manifest{Sessions: map[string]SessionMeta{"a": all[0], "b": all[1]}}, all, nil, nil, nil)
		if a.dfSlot != nil || a.dfSlotMap == nil {
			t.Fatalf("expected sparse dfSlotMap, got dfSlot=%v dfSlotMap=%v", a.dfSlot != nil, a.dfSlotMap != nil)
		}
		if len(a.dfCount) != len(all) {
			t.Fatalf("len(dfCount) = %d, want %d", len(a.dfCount), len(all))
		}
		posts := []posting{
			{Sid: 100, Off: 1},
			{Sid: 999_999, Off: 2},
			{Sid: 1_000_000, Off: 3},
			{Sid: math.MaxUint32, Off: 4},
		}
		df, sess := a.countDF(posts)
		if df != 2 || sess != 2 {
			t.Fatalf("sparse countDF = (%d, %d), want (2, 2)", df, sess)
		}
	})
}

type failingReaderAt struct{}

func (failingReaderAt) ReadAt([]byte, int64) (int, error) {
	return 0, errors.New("read failed")
}

func TestFilePrefixSampleBoundsAndErrors(t *testing.T) {
	if got := filePrefixSampleFrom(nil, 4096); got != 0 {
		t.Fatalf("nil reader hash = %x, want 0", got)
	}
	buf := make([]byte, 2<<20)
	if got := filePrefixSampleFrom(bytes.NewReader(buf), 0); got != 0 {
		t.Fatalf("zero length hash = %x, want 0", got)
	}
	if got := filePrefixSampleFrom(failingReaderAt{}, 4096); got != 0 {
		t.Fatalf("failingReaderAt hash = %x, want 0", got)
	}

	base := filePrefixSampleFrom(bytes.NewReader(buf), int64(len(buf)))
	if base == 0 {
		t.Fatal("base sample hash = 0, want non-zero")
	}

	mid := append([]byte(nil), buf...)
	mid[1<<20] = 0x5a
	if got := filePrefixSampleFrom(bytes.NewReader(mid), int64(len(mid))); got != base {
		t.Fatalf("interior flip changed bounded head+tail sample: got=%x want=%x", got, base)
	}

	head := append([]byte(nil), buf...)
	head[0] = 0xa5
	if got := filePrefixSampleFrom(bytes.NewReader(head), int64(len(head))); got == 0 || got == base {
		t.Fatalf("head flip not detected: got=%x base=%x", got, base)
	}

	tail := append([]byte(nil), buf...)
	tail[len(tail)-1] = 0x3c
	if got := filePrefixSampleFrom(bytes.NewReader(tail), int64(len(tail))); got == 0 || got == base {
		t.Fatalf("tail flip not detected: got=%x base=%x", got, base)
	}
}

func TestOffsetSpanRejectsNegativeAndUnsortedOffsets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "records.bin")
	var raw bytes.Buffer
	var lenBuf [4]byte
	payload := []byte("hello")
	binary.LittleEndian.PutUint32(lenBuf[:], 5)
	raw.Write(lenBuf[:])
	raw.Write(payload)
	pad := make([]byte, 16-raw.Len())
	raw.Write(pad)
	raw.Write(lenBuf[:])
	raw.Write(payload)
	if err := os.WriteFile(p, raw.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	tbl := newRecordTables()
	if err := eachOffsetRecordAtInRoles(f, []int64{-1}, tbl, nil, func(int64, Record) {}); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("eachOffsetRecordAtInRoles([-1]) err = %v, want errCorruptIndex", err)
	}
	for _, tc := range []struct {
		name string
		offs []int64
	}{
		{"negative", []int64{-5, 10}},
		{"unsorted", []int64{16, 0}},
		{"oversized", []int64{0, spanSizeMax + 10}},
	} {
		if _, err := decodeOffsetSpan(f, tc.offs, tbl, nil, nil, func(int64, Record) {}); !errors.Is(err, errCorruptIndex) {
			t.Fatalf("decodeOffsetSpan(%s) err = %v, want errCorruptIndex", tc.name, err)
		}
	}

	if err := walkLiveOffsetsSpans(f, []int64{-1}, func(int, []byte) error { return nil }); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("walkLiveOffsetsSpans([-1]) err = %v, want errCorruptIndex", err)
	}
	var seen [][]byte
	if err := walkLiveOffsetsSpans(f, []int64{16, 0}, func(_ int, b []byte) error {
		seen = append(seen, append([]byte(nil), b...))
		return nil
	}); err != nil {
		t.Fatalf("walkLiveOffsetsSpans(unsorted) err = %v", err)
	}
	if len(seen) != 2 || string(seen[0]) != "hello" || string(seen[1]) != "hello" {
		t.Fatalf("walkLiveOffsetsSpans(unsorted) = %q, want [hello hello]", seen)
	}
}

func TestSessionMetaMatchesUsesSessionFilter(t *testing.T) {
	meta := SessionMeta{Harness: "claude", ID: "abc123456789", OrigID: "orig-99"}
	for _, tc := range []struct {
		session string
		want    bool
	}{
		{"claude:abc123", true},
		{"orig-99", true},
		{"codex:abc123", false},
		{"other", false},
	} {
		if got := sessionMetaMatches(meta, query.Options{Session: tc.session}); got != tc.want {
			t.Fatalf("sessionMetaMatches(%q) = %v, want %v", tc.session, got, tc.want)
		}
	}
}

func TestCutPostingsBySessionRoleFilterAndCapOrder(t *testing.T) {
	m := Manifest{
		Sessions: map[string]SessionMeta{
			"k1": {Harness: "claude", ID: "s1", Ord: 1},
		},
	}
	posts := make([]posting, 0, 2*(perSessionCandidates+10))
	for i := range perSessionCandidates + 10 {
		posts = append(posts,
			posting{Sid: 1, Off: int64(i * 2), Tool: false},
			posting{Sid: 1, Off: int64(i*2 + 1), Tool: true},
		)
	}
	checkAll := func(label string, got []posting, wantTool bool) {
		t.Helper()
		if len(got) != perSessionCandidates {
			t.Fatalf("%s: got %d postings, want %d", label, len(got), perSessionCandidates)
		}
		for i, p := range got {
			if p.Tool != wantTool {
				t.Fatalf("%s: got[%d].Tool = %v, want %v", label, i, p.Tool, wantTool)
			}
		}
	}
	checkAll("empty-role", cutPostingsBySession(posts, m, query.Options{}), false)
	checkAll("command-role", cutPostingsBySession(posts, m, query.Options{Role: "command"}), true)
	checkAll("tool-role", cutPostingsBySession(posts, m, query.Options{Role: "tool"}), true)
	checkAll("user-role", cutPostingsBySession(posts, m, query.Options{Role: "user"}), false)

	mixed := make([]posting, 0, 30)
	for i := range 15 {
		mixed = append(mixed,
			posting{Sid: 1, Off: int64(i), Tool: true},
			posting{Sid: 1, Off: int64(100 + i), Tool: false},
		)
	}
	gotMixed := capPostingsPerSessionOrder(mixed, 20, true)
	if len(gotMixed) != 20 {
		t.Fatalf("capPostingsPerSessionOrder(toolFirst) len = %d, want 20", len(gotMixed))
	}
	tools, speech := 0, 0
	for _, p := range gotMixed {
		if p.Tool {
			tools++
		} else {
			speech++
		}
	}
	if tools != 15 || speech != 5 {
		t.Fatalf("capPostingsPerSessionOrder(toolFirst) tools=%d speech=%d, want 15/5", tools, speech)
	}
}

func TestSnapshotAndApplyDatabaseStoreCursors(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	home := t.TempDir()
	t.Setenv("DEJA_HERMES_HOME", home)
	db := filepath.Join(home, "state.db")
	script := `create table messages (id integer primary key autoincrement, session_id text, role text, content text, timestamp real);
insert into messages (session_id,role,content,timestamp) values ('s1','user','first',1785000000.0);`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, script).CombinedOutput(); err != nil {
		t.Fatalf("sqlite setup: %v %s", err, out)
	}

	files := map[string]FileState{db: {Size: 1}}
	pre := snapshotDatabaseStoreCursors(files)
	if pre[db] == "" {
		t.Fatalf("snapshotDatabaseStoreCursors returned empty cursor for %s", db)
	}
	// Mutating the DB after snapshot must not advance the cursor applied for the read.
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db,
		`insert into messages (session_id,role,content,timestamp) values ('s2','user','second',1785000001.0);`).CombinedOutput(); err != nil {
		t.Fatalf("sqlite insert: %v %s", err, out)
	}
	sources.DiagBeginPass()
	applyDatabaseStoreCursors(files, pre)
	if files[db].DBCursor != pre[db] {
		t.Fatalf("applied cursor = %q, want pre-read snapshot %q", files[db].DBCursor, pre[db])
	}
}
