package index

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExperienceCacheConcurrentWritesDoNotRace(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC)
	s1 := model.Session{
		Harness: "claude",
		ID:      "conc-a-1",
		Project: "proj-a",
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `redislock` in favor of postgres advisory locks.", Time: t0},
		},
	}
	s2 := model.Session{
		Harness: "codex",
		ID:      "conc-b-2",
		Project: "proj-b",
		Started: t0,
		Updated: t0.Add(6 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Avoid `momentjs` because bundle size bloated builds.", Time: t0},
		},
	}
	writeTestStore(t, dir, s1, s2)
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Go(func() {
			var projs []string
			switch i % 3 {
			case 0:
				projs = []string{"proj-a"}
			case 1:
				projs = []string{"proj-b"}
			default:
				projs = nil
			}
			if _, pErr := ProjectExperience(dir, projs); pErr != nil {
				errs <- pErr
				return
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent ProjectExperience error: %v", err)
		}
	}
	itemsA, errA := ProjectExperience(dir, []string{"proj-a"})
	if errA != nil || len(itemsA) == 0 {
		t.Fatalf("post-race ProjectExperience(proj-a) items=%+v err=%v", itemsA, errA)
	}
	itemsB, errB := ProjectExperience(dir, []string{"proj-b"})
	if errB != nil || len(itemsB) == 0 {
		t.Fatalf("post-race ProjectExperience(proj-b) items=%+v err=%v", itemsB, errB)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), experienceSidecarFile+".tmp") {
			t.Fatalf("leftover temp file in index dir: %s", e.Name())
		}
	}

	// Verify ProjectExperience degrades cleanly without deadlocking when lockDir is held.
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))
	unlock, err := lockDir(dir)
	if err != nil {
		t.Fatalf("lockDir: %v", err)
	}
	done := make(chan []ExperienceItem, 1)
	go func() {
		items, pErr := ProjectExperience(dir, []string{"proj-a"})
		if pErr != nil {
			t.Errorf("ProjectExperience under held lockDir: %v", pErr)
		}
		done <- items
	}()
	select {
	case items := <-done:
		if len(items) == 0 {
			t.Fatalf("expected items under held lockDir, got none")
		}
	case <-time.After(5 * time.Second):
		unlock()
		t.Fatalf("ProjectExperience deadlocked while lockDir was held")
	}
	unlock()
	if _, statErr := os.Stat(filepath.Join(dir, experienceSidecarFile)); statErr == nil {
		t.Fatalf("expected %s not to be written while external lockDir was held", experienceSidecarFile)
	}
}

func TestExperienceCacheWarmedByRebuildAndCarriedByReplacePass(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	env := newTwoWayEnv(t)
	env.put("projwarm", "sess-a", hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:00:00Z",
		"message":   map[string]any{"role": "user", "content": "we need a job queue"},
	})+hjson(map[string]any{
		"type":      "assistant",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:01:00Z",
		"message":   map[string]any{"role": "assistant", "content": "Dropped `bullmq` and switched to `pg-boss` for queue durability."},
	}))

	dir := filepath.Join(env.tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("Ensure rebuild: %v", err)
	}

	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("expected %s to be warmed by rebuild: %v", experienceSidecarFile, err)
	}
	var disk experienceSidecar
	if err := readGob(sidecarPath, &disk); err != nil {
		t.Fatalf("read warmed %s: %v", experienceSidecarFile, err)
	}
	if len(disk.Sessions) == 0 {
		t.Fatalf("warmed %s has empty Sessions map", experienceSidecarFile)
	}

	scansBeforeWarm := experienceRecordScans.Load()
	warmedItems, err := ProjectExperience(dir, []string{"projwarm"})
	if err != nil {
		t.Fatalf("ProjectExperience after rebuild: %v", err)
	}
	if delta := experienceRecordScans.Load() - scansBeforeWarm; delta != 0 {
		t.Fatalf("expected 0 records.bin scans from pre-warmed sidecar after rebuild, got %d", delta)
	}
	var gotBullmq bool
	for _, it := range warmedItems {
		if it.Subject == "bullmq" {
			gotBullmq = true
		}
	}
	if !gotBullmq {
		t.Fatalf("expected pre-warmed bullmq abandonment after rebuild, got %+v", warmedItems)
	}

	// Modify an earlier line so the next incremental pass takes replacePass (+ scrubSwapped).
	env.put("projwarm", "sess-a", hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:00:00Z",
		"message":   map[string]any{"role": "user", "content": "we need a durable job queue"},
	})+hjson(map[string]any{
		"type":      "assistant",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:01:00Z",
		"message":   map[string]any{"role": "assistant", "content": "Dropped `kue` and switched to `pg-boss` for queue durability."},
	}))
	if err = Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("Ensure replacePass: %v", err)
	}
	if _, statErr := os.Stat(sidecarPath); statErr != nil {
		t.Fatalf("expected %s to survive replacePass: %v", experienceSidecarFile, statErr)
	}

	var diskAfter experienceSidecar
	if err = readGob(sidecarPath, &diskAfter); err != nil {
		t.Fatalf("read post-replacePass %s: %v", experienceSidecarFile, err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	if diskAfter.RecordsSize != m.RecordsSize || (m.RecordsSize > 0 && !experienceLogPrefixIs(filepath.Join(dir, "records.bin"), diskAfter.RecordsSize, diskAfter.LogFP)) {
		t.Fatalf("sidecar stamp stale after replacePass+scrub: sidecarSize=%d manifestSize=%d", diskAfter.RecordsSize, m.RecordsSize)
	}

	scansBeforeReplace := experienceRecordScans.Load()
	items, err := ProjectExperience(dir, []string{"projwarm"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	if delta := experienceRecordScans.Load() - scansBeforeReplace; delta != 0 {
		t.Fatalf("expected 0 records.bin scans after replacePass sidecar refresh, got %d", delta)
	}
	var gotKue bool
	for _, it := range items {
		if it.Subject == "bullmq" {
			t.Fatalf("stale bullmq survived replacePass: %+v", it)
		}
		if it.Subject == "kue" {
			gotKue = true
		}
	}
	if !gotKue {
		t.Fatalf("expected updated kue abandonment after replacePass, got %+v", items)
	}

	// Grow existing transcript (appendPrepared path) and add new experience item.
	env.add("projwarm", "sess-a", hjson(map[string]any{
		"type":      "assistant",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:02:00Z",
		"message":   map[string]any{"role": "assistant", "content": "Also avoid `momentjs` in worker bundle."},
	}))
	if err = Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("Ensure append pass: %v", err)
	}
	scansBeforeAppend := experienceRecordScans.Load()
	itemsAppended, err := ProjectExperience(dir, []string{"projwarm"})
	if err != nil {
		t.Fatalf("ProjectExperience after append pass: %v", err)
	}
	if delta := experienceRecordScans.Load() - scansBeforeAppend; delta != 0 {
		t.Fatalf("expected 0 records.bin scans after appendPrepared sidecar refresh, got %d", delta)
	}
	var gotMoment bool
	for _, it := range itemsAppended {
		if it.Subject == "momentjs" {
			gotMoment = true
		}
	}
	if !gotMoment {
		t.Fatalf("expected appended momentjs abandonment to refresh %s, got %+v", experienceSidecarFile, itemsAppended)
	}
}

func TestExperienceCacheProjectScopedMiningAndMemo(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 11, 0, 0, 0, time.UTC)
	sa := model.Session{
		Harness: "claude",
		ID:      "scope-a-1",
		Project: "proj-a",
		Path:    "/Users/alex/proj-a/sess.jsonl",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `fasthttp` because HTTP/2 streaming was missing.", Time: t0},
		},
	}
	sb := model.Session{
		Harness: "codex",
		ID:      "scope-b-2",
		Project: "proj-b",
		Path:    "/Users/alex/proj-b/sess.jsonl",
		Started: t0,
		Updated: t0.Add(12 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Avoid `enzyme` in React 19 upgrade.", Time: t0},
		},
	}
	writeTestStore(t, dir, sa, sb)
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	_ = os.Remove(sidecarPath)
	invalidateExperienceMemo(dir)

	scansBefore := experienceRecordScans.Load()
	itemsA, err := ProjectExperience(dir, []string{"proj-a"})
	if err != nil {
		t.Fatalf("ProjectExperience proj-a: %v", err)
	}
	if len(itemsA) != 1 || itemsA[0].Subject != "fasthttp" {
		t.Fatalf("unexpected proj-a items: %+v", itemsA)
	}
	if got := experienceRecordScans.Load() - scansBefore; got != 1 {
		t.Fatalf("expected 1 record scan on cold proj-a, got %d", got)
	}

	var diskA experienceSidecar
	if err = readGob(sidecarPath, &diskA); err != nil {
		t.Fatalf("read %s after proj-a: %v", experienceSidecarFile, err)
	}
	if diskA.Complete {
		t.Fatalf("expected Complete=false after project-scoped proj-a pass")
	}
	if _, hasB := diskA.Sessions[sb.Key()]; hasB {
		t.Fatalf("scoped query proj-a eagerly mined unrelated proj-b (%s) into %s", sb.Key(), experienceSidecarFile)
	}

	// Warm repeat call for proj-a (and read-only repeat) must not scan records.bin again.
	scansWarmA := experienceRecordScans.Load()
	if againA, aErr := ProjectExperience(dir, []string{"proj-a"}); aErr != nil || len(againA) != 1 {
		t.Fatalf("warm ProjectExperience proj-a: items=%+v err=%v", againA, aErr)
	}
	if roA, rErr := ProjectExperienceMode(dir, []string{"proj-a"}, false); rErr != nil || len(roA) != 1 {
		t.Fatalf("warm ProjectExperienceMode proj-a: items=%+v err=%v", roA, rErr)
	}
	if got := experienceRecordScans.Load() - scansWarmA; got != 0 {
		t.Fatalf("expected 0 record scans on warm proj-a repeats, got %d", got)
	}

	scansBeforeB := experienceRecordScans.Load()
	itemsB, err := ProjectExperience(dir, []string{"proj-b"})
	if err != nil {
		t.Fatalf("ProjectExperience proj-b: %v", err)
	}
	if len(itemsB) != 1 || itemsB[0].Subject != "enzyme" {
		t.Fatalf("unexpected proj-b items: %+v", itemsB)
	}
	if got := experienceRecordScans.Load() - scansBeforeB; got != 1 {
		t.Fatalf("expected 1 record scan when adding proj-b, got %d", got)
	}

	var diskAB experienceSidecar
	if err := readGob(sidecarPath, &diskAB); err != nil {
		t.Fatalf("read %s after proj-b: %v", experienceSidecarFile, err)
	}
	if !diskAB.Complete {
		t.Fatalf("expected Complete=true once all allowed projects were cached")
	}
	if _, hasA := diskAB.Sessions[sa.Key()]; !hasA {
		t.Fatalf("mining proj-b dropped previously cached proj-a (%s)", sa.Key())
	}
	if _, hasB := diskAB.Sessions[sb.Key()]; !hasB {
		t.Fatalf("mining proj-b did not persist proj-b (%s)", sb.Key())
	}

	scansWarmAll := experienceRecordScans.Load()
	if allItems, err := ProjectExperience(dir, nil); err != nil || len(allItems) != 2 {
		t.Fatalf("warm ProjectExperience nil: items=%+v err=%v", allItems, err)
	}
	if got := experienceRecordScans.Load() - scansWarmAll; got != 0 {
		t.Fatalf("expected 0 record scans on warm nil query when Complete=true, got %d", got)
	}
}

func TestExperienceCacheSkipsPolicyIgnoredBeforeMining(t *testing.T) {
	dir := t.TempDir()
	polFile := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(polFile, []byte(`{"ignore":["ignored-proj"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", polFile)

	t0 := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	okSess := model.Session{
		Harness: "claude",
		ID:      "pol-ok-1",
		Project: "ok-proj",
		Path:    "/Users/alex/ok-proj/sess.jsonl",
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Dropped `request` package because it is deprecated.", Time: t0},
		},
	}
	ignSess := model.Session{
		Harness: "claude",
		ID:      "pol-ign-2",
		Project: "ignored-proj",
		Path:    "/Users/alex/ignored-proj/sess.jsonl",
		Started: t0,
		Updated: t0.Add(6 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `secretpkg` due to internal audit.", Time: t0},
		},
	}
	writeTestStore(t, dir, okSess, ignSess)
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	_ = os.Remove(sidecarPath)
	invalidateExperienceMemo(dir)

	scansCold := experienceRecordScans.Load()
	items, err := ProjectExperience(dir, []string{"ignored-proj"})
	if err != nil {
		t.Fatalf("ProjectExperience ignored-proj: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 items for ignored-proj, got %+v", items)
	}
	if got := experienceRecordScans.Load() - scansCold; got != 0 {
		t.Fatalf("expected 0 record scans when querying only ignored-proj, got %d", got)
	}

	items, err = ProjectExperience(dir, nil)
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	for _, it := range items {
		if it.Subject == "secretpkg" {
			t.Fatalf("ignored session surfaced: %+v", it)
		}
	}

	raw, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatalf("read raw %s: %v", experienceSidecarFile, err)
	}
	if bytes.Contains(raw, []byte("secretpkg")) || bytes.Contains(raw, []byte("ignored-proj")) {
		t.Fatalf("ignored session content/metadata leaked into %s on disk", experienceSidecarFile)
	}

	// Un-ignoring in policy.json must invalidate the skipped marker and mine it cleanly.
	if err = os.WriteFile(polFile, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	unignored, err := ProjectExperience(dir, []string{"ignored-proj"})
	if err != nil {
		t.Fatalf("ProjectExperience after policy un-ignore: %v", err)
	}
	var gotSecretPkg bool
	for _, it := range unignored {
		if it.Subject == "secretpkg" {
			gotSecretPkg = true
		}
	}
	if !gotSecretPkg {
		t.Fatalf("expected un-ignored secretpkg after clearing ignore rule, got %+v", unignored)
	}
}

func TestExperienceCacheStreamsDirtySessionsAndSkipsDeadAndEmpty(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 13, 0, 0, 0, time.UTC)

	sLive := model.Session{
		Harness: "claude",
		ID:      "stream-live-1",
		Project: "proj-stream",
		Path:    "/Users/alex/proj-stream/live.jsonl",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `dead_stream_pkg` in an old revision.", Time: t0},
			{Role: "assistant", Text: "Dropped `live_stream_pkg` in favor of stdlib.", Time: t0.Add(time.Minute)},
		},
	}
	sOther := model.Session{
		Harness: "codex",
		ID:      "stream-live-2",
		Project: "proj-stream",
		Path:    "/Users/alex/proj-stream/other.jsonl",
		Started: t0.Add(2 * time.Minute),
		Updated: t0.Add(12 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Avoid `second_stream_pkg` due to high overhead.", Time: t0.Add(3 * time.Minute)},
		},
	}
	sDeadOnly := model.Session{
		Harness: "claude",
		ID:      "stream-deadonly-3",
		Project: "proj-stream",
		Path:    "/Users/alex/proj-stream/deadonly.jsonl",
		Started: t0.Add(4 * time.Minute),
		Updated: t0.Add(14 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `deadonly_stream_pkg` before all records died.", Time: t0.Add(5 * time.Minute)},
		},
	}

	writeTestStore(t, dir, sLive, sOther, sDeadOnly)

	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	var deadOff int64 = -1
	var deadOnlyOff int64 = -1
	for _, r := range recs {
		if strings.Contains(r.Record.Text, "dead_stream_pkg") {
			deadOff = r.Offset
		}
		if strings.Contains(r.Record.Text, "deadonly_stream_pkg") {
			deadOnlyOff = r.Offset
		}
	}
	if deadOff < 0 || deadOnlyOff < 0 {
		t.Fatalf("missing expected records in store: deadOff=%d deadOnlyOff=%d", deadOff, deadOnlyOff)
	}

	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	// Write recoffsets.bin while both offsets are still live, then mark them dead
	// in m.DeadRecords so extractDirtyExperienceSessions must filter dead offsets
	// and fall back cleanly for sessions with zero remaining live records.
	if err := writeRecordOffsets(dir, tablesFromManifest(m), m.RecordsSize); err != nil {
		t.Fatalf("writeRecordOffsets: %v", err)
	}
	deadList := []int64{deadOff, deadOnlyOff}
	if deadOnlyOff < deadOff {
		deadList = []int64{deadOnlyOff, deadOff}
	}
	m.DeadRecords = deadList
	if err := writeManifest(dir, m); err != nil {
		t.Fatalf("writeManifest: %v", err)
	}

	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	_ = os.Remove(sidecarPath)
	invalidateExperienceMemo(dir)

	items, err := ProjectExperience(dir, []string{"proj-stream"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	subjects := map[string]bool{}
	for _, it := range items {
		subjects[it.Subject] = true
	}
	if subjects["dead_stream_pkg"] || subjects["deadonly_stream_pkg"] {
		t.Fatalf("dead offset record leaked into experience items: %+v", items)
	}
	if !subjects["live_stream_pkg"] || !subjects["second_stream_pkg"] {
		t.Fatalf("expected live_stream_pkg and second_stream_pkg, got %+v", items)
	}

	var disk experienceSidecar
	if err := readGob(sidecarPath, &disk); err != nil {
		t.Fatalf("read %s: %v", experienceSidecarFile, err)
	}
	if _, ok := disk.Sessions[sDeadOnly.Key()]; !ok {
		t.Fatalf("expected zero-live-record session %q in cached sessions", sDeadOnly.Key())
	}
}
