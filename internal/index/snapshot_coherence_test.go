package index

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

func snapTestClaudeLine(sid, role, text string, at time.Time) string {
	ts := at.Format(time.RFC3339)
	if role == "assistant" {
		return fmt.Sprintf(`{"type":"assistant","cwd":"/work/app","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":%q}}`+"\n", sid, ts, text)
	}
	return fmt.Sprintf(`{"type":"user","cwd":"/work/app","sessionId":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n", sid, ts, text)
}

func TestBucketsSignatureIgnoresTmpAndSurvivesOverlayUnlink(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(home, ".claude", "projects"))
	claudeDir := filepath.Join(home, ".claude", "projects", "-work-app")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	sPath := filepath.Join(claudeDir, "snap-coherence-1.jsonl")
	lines := snapTestClaudeLine("snap-coherence-1", "user", "Check quorumx and zephyrk deployment", baseTime) +
		snapTestClaudeLine("snap-coherence-1", "assistant", "Verified quorumx and zephyrk deployment", baseTime.Add(10*time.Second))
	if err := os.WriteFile(sPath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "idx")
	if err := Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	// Add two overlays on distinct buckets that contain real postings, simulating
	// folded overlays right before dropStale removes them.
	bucketsDir := filepath.Join(dir, "buckets")
	ov1 := overlayPath(filepath.Join(bucketsDir, "qu.bin"), 1)
	ov2 := overlayPath(filepath.Join(bucketsDir, "ze.bin"), 1)
	if err := writeBucket(ov1, map[string][]posting{"tquorumx": {{Off: 0, Sid: 1}}}); err != nil {
		t.Fatalf("writeBucket ov1: %v", err)
	}
	if err := writeBucket(ov2, map[string][]posting{"tzephyrk": {{Off: 0, Sid: 1}}}); err != nil {
		t.Fatalf("writeBucket ov2: %v", err)
	}

	// Ensure tmp files dropped during writeBucket/atomic writes do not alter
	// bucketsSignature or fail with ENOENT.
	beforeSig, err := bucketsSignature(dir)
	if err != nil {
		t.Fatalf("bucketsSignature before tmp: %v", err)
	}
	tmpPath := filepath.Join(bucketsDir, "qu.bin.tmp-99999")
	if wErr := os.WriteFile(tmpPath, []byte("partial-tmp"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	withTmpSig, err := bucketsSignature(dir)
	if err != nil {
		t.Fatalf("bucketsSignature with tmp: %v", err)
	}
	if withTmpSig != beforeSig {
		t.Fatalf("bucketsSignature changed due to transient .tmp file: got %q want %q", withTmpSig, beforeSig)
	}
	_ = os.Remove(tmpPath)

	// Simulate multi-overlay dropStale unlinking across two consecutive attempts:
	// attempt 0 removes ov1 after ReadDir; attempt 1 removes ov2 after ReadDir.
	// tokenCatalogDirs and tokenIndexCached must ride out multi-overlay retirements.
	var calls atomic.Int32
	prevHook := catalogListed
	catalogListed = func() {
		switch calls.Add(1) {
		case 1:
			_ = os.Remove(ov1)
		case 2:
			_ = os.Remove(ov2)
		}
	}
	t.Cleanup(func() { catalogListed = prevHook })

	cat, err := tokenCatalogDirs(dir)
	if err != nil {
		t.Fatalf("tokenCatalogDirs across multi-overlay dropStale: %v (calls=%d)", err, calls.Load())
	}
	if len(cat.dirs) == 0 || !cat.has("quorumx") || !cat.has("zephyrk") {
		t.Fatalf("catalog incomplete after multi-overlay dropStale: len(dirs)=%d quorumx=%v zephyrk=%v",
			len(cat.dirs), cat.has("quorumx"), cat.has("zephyrk"))
	}

	// Now verify tokenIndexCached never poisons the snapshot cache with a stale
	// signature when overlays are retired between bucketsSignature and tokenCatalogDirs.
	ov3 := overlayPath(filepath.Join(bucketsDir, "qu.bin"), 2)
	if wErr := writeBucket(ov3, map[string][]posting{"ttransienttok": {{Off: 0, Sid: 1}}}); wErr != nil {
		t.Fatalf("writeBucket ov3: %v", wErr)
	}
	invalidateManifestCache(dir)
	var cachedHookCalls atomic.Int32
	catalogListed = func() {
		if cachedHookCalls.Add(1) == 1 {
			_ = os.Remove(ov3)
		}
	}
	idx, err := tokenIndexCached(dir)
	if err != nil {
		t.Fatalf("tokenIndexCached across overlay retire: %v", err)
	}
	if idx.has("transienttok") {
		t.Fatalf("tokenIndexCached returned retired overlay token")
	}
	postSig, err := bucketsSignature(dir)
	if err != nil {
		t.Fatalf("bucketsSignature after retire: %v", err)
	}
	snapshots.mu.Lock()
	snap := snapshots.byDir[normSnapshotDir(dir)]
	storedOK := snap != nil && snap.catalogOK
	storedSig := ""
	if snap != nil {
		storedSig = snap.catalogSig
	}
	snapshots.mu.Unlock()
	if storedOK && storedSig != postSig {
		t.Fatalf("snapshot catalog cached under mismatched pre-drop signature %q (live sig=%q)", storedSig, postSig)
	}
}

func TestConcurrentMCPReadersDuringAppendCompactDeleteAndRebuild(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(home, ".claude", "projects"))
	claudeDir := filepath.Join(home, ".claude", "projects", "-work-app")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	idxDir := filepath.Join(t.TempDir(), "idx")
	baseTime := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	writeSess := func(name string, lines []string) {
		var b []byte
		for _, l := range lines {
			b = append(b, l...)
		}
		if err := os.WriteFile(filepath.Join(claudeDir, name+".jsonl"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var s1Lines []string
	s1Lines = append(s1Lines,
		snapTestClaudeLine("conc-s1", "user", "Audit alphaomega router and синхронизация кеша", baseTime),
		snapTestClaudeLine("conc-s1", "assistant", "Decided alphaomega cache invariant holds", baseTime.Add(10*time.Second)),
	)
	writeSess("conc-s1", s1Lines)
	writeSess("conc-s2", []string{
		snapTestClaudeLine("conc-s2", "user", "Inspect betaquadrant retry backoff", baseTime.Add(20*time.Second)),
		snapTestClaudeLine("conc-s2", "assistant", "Configured betaquadrant backoff limits", baseTime.Add(30*time.Second)),
	})

	if err := Ensure(idxDir, "", false, io.Discard); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	initMetas, err := AllMeta(idxDir)
	if err != nil || len(initMetas) != 2 {
		t.Fatalf("initial AllMeta: len=%d err=%v (want 2 sessions indexed)", len(initMetas), err)
	}

	stop := make(chan struct{})
	errCh := make(chan error, 16)
	var reads atomic.Int64
	var wg sync.WaitGroup

	recordErr := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	validateSessions := func(where string, ss []model.Session) bool {
		for _, s := range ss {
			if !utf8.ValidString(s.Title) || !utf8.ValidString(s.Project) {
				recordErr(fmt.Errorf("%s: invalid UTF-8 metadata in %s", where, s.Key()))
				return false
			}
			for _, m := range s.Messages {
				if !utf8.ValidString(m.Text) {
					recordErr(fmt.Errorf("%s: invalid UTF-8 message in %s", where, s.Key()))
					return false
				}
			}
		}
		return true
	}

	// Reader 1: Exact searches & AllMeta (MCP recall + list path).
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			res, err := SearchDetailed(idxDir, query.Options{Query: "alphaomega", Limit: 10})
			if err != nil {
				recordErr(fmt.Errorf("reader1 exact: %w", err))
				return
			}
			if !validateSessions("reader1", res.Sessions) {
				return
			}
			metas, err := AllMeta(idxDir)
			if err != nil {
				recordErr(fmt.Errorf("reader1 AllMeta: %w", err))
				return
			}
			_ = len(metas)
			reads.Add(1)
		}
	})

	// Reader 2: Fuzzy / typo searches exercising tokenIndexCached + bucketsSignature + tokenCatalogDirs.
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			res, err := SearchDetailed(idxDir, query.Options{Query: "alphaomegb", Limit: 10})
			if err != nil {
				recordErr(fmt.Errorf("reader2 fuzzy: %w", err))
				return
			}
			if !validateSessions("reader2", res.Sessions) {
				return
			}
			reads.Add(1)
		}
	})

	// Reader 3: Substring / Cyrillic queries exercising substringPostingsFrom.
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			res, err := SearchDetailed(idxDir, query.Options{Query: "синхрон alpha", Limit: 10})
			if err != nil {
				recordErr(fmt.Errorf("reader3 substr: %w", err))
				return
			}
			if !validateSessions("reader3", res.Sessions) {
				return
			}
			reads.Add(1)
		}
	})

	// Reader 4: ProjectRelevant + OtherWordForms (MCP context/orient path).
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			ss, _, _, _, err := ProjectRelevant(idxDir, []string{"/work/app"}, []string{"alphaomega", "backoff"}, 10)
			if err != nil {
				recordErr(fmt.Errorf("reader4 ProjectRelevant: %w", err))
				return
			}
			if !validateSessions("reader4", ss) {
				return
			}
			_ = OtherWordForms(idxDir, []string{"retry", "cache"})
			reads.Add(1)
		}
	})

	// Writer loop: appends (building overlays), compaction, rewrite (DeadRecords),
	// deletion, and forced cold rebuild.
	for step := range 14 {
		ts := baseTime.Add(time.Duration(step+1) * time.Minute)
		switch {
		case step < 10:
			// Appends across multiple passes trigger overlays and overlay compactions.
			s1Lines = append(s1Lines,
				snapTestClaudeLine("conc-s1", "user", fmt.Sprintf("Step %d check alphaomega turn", step), ts),
				snapTestClaudeLine("conc-s1", "assistant", fmt.Sprintf("Completed step %d alphaomega check", step), ts.Add(5*time.Second)),
			)
			writeSess("conc-s1", s1Lines)
		case step == 10:
			// Full rewrite invalidating old records -> populates DeadRecords.
			s1Lines[0] = snapTestClaudeLine("conc-s1", "user", "Rewritten objective: alphaomega and newtoken99", ts)
			writeSess("conc-s1", s1Lines)
		case step == 11:
			// Delete conc-s2 -> exercises file removal & dead records.
			_ = os.Remove(filepath.Join(claudeDir, "conc-s2.jsonl"))
		}
		cold := step == 13
		if err := Ensure(idxDir, "", cold, io.Discard); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("writer Ensure(step=%d, cold=%v): %v", step, cold, err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(stop)
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatalf("concurrent reader failed: %v", err)
	default:
	}
	if reads.Load() == 0 {
		t.Fatal("expected concurrent reads to execute")
	}
}

func TestBucketReaderBindsManifestDeadRecordsWithoutReReadingStore(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(home, ".claude", "projects"))
	claudeDir := filepath.Join(home, ".claude", "projects", "-work-app")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	baseTime := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)
	for _, id := range []string{"bind-s1", "bind-s2"} {
		body := snapTestClaudeLine(id, "user", "Check quorumx invariant in module", baseTime) +
			snapTestClaudeLine(id, "assistant", "Verified quorumx invariant", baseTime.Add(5*time.Second))
		if err := os.WriteFile(filepath.Join(claudeDir, id+".jsonl"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	dir := filepath.Join(t.TempDir(), "idx")
	if err := Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	m1, err := readManifestCached(dir)
	if err != nil {
		t.Fatalf("readManifestCached: %v", err)
	}
	if len(m1.DeadRecords) != 0 {
		t.Fatalf("expected empty DeadRecords on fresh store, got %v", m1.DeadRecords)
	}
	basePosts, err := postingsForDead(dir, "tquorumx", m1.DeadRecords)
	if err != nil || len(basePosts) < 2 {
		t.Fatalf("postingsForDead baseline: posts=%d err=%v", len(basePosts), err)
	}
	victimOff := basePosts[0].Off

	// Commit a newer manifest on disk marking victimOff dead, simulating an
	// in-place append/delete finishing mid-query after caller read m1.
	m2 := m1
	m2.DeadRecords = []int64{victimOff}
	if wErr := writeManifest(dir, m2); wErr != nil {
		t.Fatalf("writeManifest m2: %v", wErr)
	}

	// Reader bound to m1.DeadRecords must NOT observe m2's DeadRecords via deadRecordsOf.
	br1 := newBucketReaderFor(dir, m1.DeadRecords)
	defer br1.close()
	posts1, err := br1.postings("tquorumx")
	if err != nil {
		t.Fatalf("br1.postings: %v", err)
	}
	if len(posts1) != len(basePosts) {
		t.Fatalf("newBucketReaderFor(m1.DeadRecords) leaked m2 dead record: got %d want %d", len(posts1), len(basePosts))
	}
	sub1, _, err := intersectSubstringPostingsDead(dir, []string{"quorumx"}, m1.DeadRecords)
	if err != nil {
		t.Fatalf("intersectSubstringPostingsDead(m1): %v", err)
	}
	if len(sub1) != len(basePosts) {
		t.Fatalf("intersectSubstringPostingsDead(m1) leaked m2 dead record: got %d want %d", len(sub1), len(basePosts))
	}

	// Reader bound to m2.DeadRecords filters victimOff out.
	br2 := newBucketReaderFor(dir, m2.DeadRecords)
	defer br2.close()
	posts2, err := br2.postings("tquorumx")
	if err != nil {
		t.Fatalf("br2.postings: %v", err)
	}
	if len(posts2) != len(basePosts)-1 {
		t.Fatalf("newBucketReaderFor(m2.DeadRecords): got %d want %d", len(posts2), len(basePosts)-1)
	}
}
