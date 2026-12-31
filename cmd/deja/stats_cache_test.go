package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/stats"
)

func loadStatsSummaries(dir string) ([]stats.SessionSummary, error) {
	ss, _, err := loadStatsCached(dir)
	return ss, err
}

func writeStatsClaudeSession(t *testing.T, dir, id, cwd string, when time.Time, userText, assistantText string, sshNote string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t0 := when.UTC().Format(time.RFC3339)
	t1 := when.Add(time.Minute).UTC().Format(time.RFC3339)
	t2 := when.Add(2 * time.Minute).UTC().Format(time.RFC3339)
	lines := fmt.Sprintf(
		`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n"+
			`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":%q}}`+"\n",
		id, cwd, t0, userText,
		id, cwd, t1, assistantText,
	)
	if sshNote != "" {
		lines += fmt.Sprintf(
			`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":%q}}]}}`+"\n"+
				`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":[{"type":"text","text":"connected"}]}]}}`+"\n",
			id, cwd, t2, sshNote,
			id, cwd, t2,
		)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStatsCacheParityPolicyAndAppend(t *testing.T) {
	hermeticEnv(t)
	root := filepath.Join(t.TempDir(), "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", policyPath)

	repoA := filepath.Join(root, "-Users-alex-repo-a")
	repoB := filepath.Join(root, "-Users-alex-repo-b")
	now := time.Now().UTC()
	d1 := now.Add(-48 * time.Hour)
	d2 := now.Add(-24 * time.Hour)
	d3 := now.Add(-2 * time.Hour)

	writeStatsClaudeSession(t, repoA, "s-a1", "/Users/alex/repo-a", d1,
		"why did retry loop stall on backoff?",
		"déjà vu: reuse exponential cap formula (deja:abc11111)",
		"ssh 203.0.113.10 make check")
	writeStatsClaudeSession(t, repoA, "s-a2", "/Users/alex/repo-a", d2,
		"check database pool timeout settings",
		"pool timeout bumped to 5s",
		"")
	writeStatsClaudeSession(t, repoB, "s-b1", "/Users/alex/repo-b", d3,
		"why did retry loop stall on backoff?",
		"deja:abc11111 helped resolve retry cap",
		"")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	oracleSessions, err := index.SearchWithRecovery(dir, search.Options{All: true, StubToolOutput: true}, io.Discard)
	if err != nil {
		t.Fatalf("oracle SearchWithRecovery: %v", err)
	}
	argsAll := statsArgs{}
	oracleReport, oracleKept, _ := buildStatsReport(oracleSessions, argsAll, true)

	coldSummaries, err := loadStatsSummaries(dir)
	if err != nil {
		t.Fatalf("cold loadStatsSummaries: %v", err)
	}
	cachePath := filepath.Join(dir, "stats-cache.gob")
	fiCold, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("stats-cache.gob missing after cold load: %v", err)
	}
	coldReport, coldKept, _ := buildStatsReportFromSummaries(coldSummaries, argsAll)
	if !reflect.DeepEqual(oracleReport, coldReport) {
		t.Fatalf("cold cached report != oracle:\noracle=%+v\ncached=%+v", oracleReport, coldReport)
	}

	// Verify SSH tip detection parity without writing the sentinel across different paths.
	oracleTip := sshSyncTip(filepath.Join(t.TempDir(), "tip"), oracleKept)
	coldTip := sshSyncTipSummaries(filepath.Join(t.TempDir(), "tip"), coldKept)
	if oracleTip != coldTip {
		t.Fatalf("sshSyncTip mismatch: oracle=%q cached=%q", oracleTip, coldTip)
	}

	// Warm load returns identical summaries without rewriting stats-cache.gob.
	warmSummaries, err := loadStatsSummaries(dir)
	if err != nil {
		t.Fatalf("warm loadStatsSummaries: %v", err)
	}
	if !reflect.DeepEqual(coldSummaries, warmSummaries) {
		t.Fatalf("warm summaries != cold summaries")
	}
	fiWarm, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("stat warm stats-cache.gob: %v", err)
	}
	if fiWarm.ModTime() != fiCold.ModTime() || fiWarm.Size() != fiCold.Size() {
		t.Fatalf("warm load rewrote stats-cache.gob: cold=%v/%d warm=%v/%d",
			fiCold.ModTime(), fiCold.Size(), fiWarm.ModTime(), fiWarm.Size())
	}

	// Filtered parity (--project repo-a).
	argsProj := statsArgs{options: search.Options{Project: "repo-a"}}
	oracleProj, _, _ := buildStatsReport(oracleSessions, argsProj, true)
	cachedProj, _, _ := buildStatsReportFromSummaries(warmSummaries, argsProj)
	if !reflect.DeepEqual(oracleProj, cachedProj) {
		t.Fatalf("filtered report mismatch:\noracle=%+v\ncached=%+v", oracleProj, cachedProj)
	}

	// Live ignore rule takes effect immediately on warm cache.
	if writeErr := os.WriteFile(policyPath, []byte(`{"ignore":["*repo-b*"]}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	ignoredSummaries, err := loadStatsSummaries(dir)
	if err != nil {
		t.Fatalf("loadStatsSummaries with ignore: %v", err)
	}
	if len(ignoredSummaries) != 2 {
		t.Fatalf("expected 2 summaries after ignoring repo-b, got %d", len(ignoredSummaries))
	}

	// Live activation deny rule sets EmptiedByPolicy + PolicyWithheld without rebuild.
	if writeErr := os.WriteFile(policyPath, []byte(`{"activations":{"search":{"*":false}}}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	deniedSummaries, err := loadStatsSummaries(dir)
	if err != nil {
		t.Fatalf("loadStatsSummaries with policy deny: %v", err)
	}
	deniedReport, _, _ := buildStatsReportFromSummaries(deniedSummaries, argsAll)
	if !deniedReport.EmptiedByPolicy || deniedReport.PolicyWithheld != 3 || deniedReport.TotalSessions != 0 {
		t.Fatalf("denied report mismatch: %+v", deniedReport)
	}

	// Restore policy and incrementally append another session.
	if writeErr := os.WriteFile(policyPath, []byte(`{}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	_ = policy.Load()
	writeStatsClaudeSession(t, repoB, "s-b2", "/Users/alex/repo-b", now.Add(-30*time.Minute),
		"check nginx upstream timeout",
		"increased proxy_read_timeout",
		"")
	if ensureErr := index.Ensure(dir, "", false, nil); ensureErr != nil {
		t.Fatalf("incremental index.Ensure: %v", ensureErr)
	}
	afterAppendOracleSessions, err := index.SearchWithRecovery(dir, search.Options{All: true, StubToolOutput: true}, io.Discard)
	if err != nil {
		t.Fatalf("oracle after append: %v", err)
	}
	afterOracle, _, _ := buildStatsReport(afterAppendOracleSessions, argsAll, true)
	afterSummaries, err := loadStatsSummaries(dir)
	if err != nil {
		t.Fatalf("loadStatsSummaries after append: %v", err)
	}
	afterCached, _, _ := buildStatsReportFromSummaries(afterSummaries, argsAll)
	if afterCached.TotalSessions != 4 || !reflect.DeepEqual(afterOracle, afterCached) {
		t.Fatalf("after append mismatch:\noracle=%+v\ncached=%+v", afterOracle, afterCached)
	}
}

func writeStatsClaudeEditSession(t *testing.T, dir, id, cwd string, when time.Time, userText string, editedFiles []string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n",
		id, cwd, when.UTC().Format(time.RFC3339), userText)
	for idx, fpath := range editedFiles {
		ts := when.Add(time.Duration(idx+1) * time.Minute).UTC().Format(time.RFC3339)
		fmt.Fprintf(&b, `{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"e%d","name":"Edit","input":{"file_path":%q,"old_string":"oldVal := 1","new_string":"newVal := 2"}}]}}`+"\n",
			id, cwd, ts, idx+1, fpath)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStatsCacheSpanInventoryParityFilterAndAppend(t *testing.T) {
	hermeticEnv(t)
	root := filepath.Join(t.TempDir(), "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", policyPath)

	repoA := filepath.Join(root, "-Users-alex-repo-a")
	repoB := filepath.Join(root, "-Users-alex-repo-b")
	now := time.Now().UTC()

	// Share /Users/alex/shared/config.go across repo-a and repo-b to verify cross-session file dedup.
	writeStatsClaudeEditSession(t, repoA, "edit-a1", "/Users/alex/repo-a", now.Add(-4*time.Hour),
		"adjust router timeout in shared config",
		[]string{"/Users/alex/shared/config.go", "/Users/alex/repo-a/router.go"})
	writeStatsClaudeEditSession(t, repoB, "edit-b1", "/Users/alex/repo-b", now.Add(-3*time.Hour),
		"update billing timeout in shared config",
		[]string{"/Users/alex/shared/config.go", "/Users/alex/repo-b/billing.go"})
	writeStatsClaudeSession(t, repoA, "plain-a2", "/Users/alex/repo-a", now.Add(-2*time.Hour),
		"check metrics output without editing files",
		"Decision: metrics output looks healthy.", "")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	// 1. Unfiltered parity + cold stats-cache.gob write.
	oracleAllSpans, oracleAllFiles, err := index.SpanInventoryWhere(dir, nil)
	if err != nil || oracleAllSpans != 4 || oracleAllFiles != 3 {
		t.Fatalf("oracle unfiltered spans=(%d,%d,%v), want (4,3,nil)", oracleAllSpans, oracleAllFiles, err)
	}
	summaries, visibleSpans, err := loadStatsCached(dir)
	if err != nil {
		t.Fatalf("cold loadStatsCached: %v", err)
	}
	gotSpans, gotFiles := aggregateCachedSpans(visibleSpans, nil)
	if gotSpans != oracleAllSpans || gotFiles != oracleAllFiles {
		t.Fatalf("cached unfiltered spans=(%d,%d), want (%d,%d)", gotSpans, gotFiles, oracleAllSpans, oracleAllFiles)
	}
	cachePath := filepath.Join(dir, statsCacheFile)
	fiCold, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("stat stats-cache.gob: %v", err)
	}

	// 2. Warm second call must not rewrite stats-cache.gob.
	summariesWarm, visibleWarm, err := loadStatsCached(dir)
	if err != nil {
		t.Fatalf("warm loadStatsCached: %v", err)
	}
	if !reflect.DeepEqual(summaries, summariesWarm) || !reflect.DeepEqual(visibleSpans, visibleWarm) {
		t.Fatalf("warm cache differed from cold cache")
	}
	fiWarm, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("stat warm stats-cache.gob: %v", err)
	}
	if fiWarm.ModTime() != fiCold.ModTime() || fiWarm.Size() != fiCold.Size() {
		t.Fatalf("warm loadStatsCached rewrote stats-cache.gob: cold=%v/%d warm=%v/%d",
			fiCold.ModTime(), fiCold.Size(), fiWarm.ModTime(), fiWarm.Size())
	}

	// 3. Filtered parity (--project repo-a).
	argsProj := statsArgs{options: search.Options{Project: "repo-a"}}
	_, _, matched := buildStatsReportFromSummaries(summariesWarm, argsProj)
	keptKeys := map[string]bool{}
	for _, s := range matched {
		keptKeys[s.Key] = true
	}
	oracleProjSpans, oracleProjFiles, err := index.SpanInventoryWhere(dir, func(m index.SessionMeta) bool { return keptKeys[m.Key()] })
	if err != nil {
		t.Fatalf("oracle filtered SpanInventoryWhere: %v", err)
	}
	gotProjSpans, gotProjFiles := aggregateCachedSpans(visibleWarm, keptKeys)
	if gotProjSpans != oracleProjSpans || gotProjFiles != oracleProjFiles {
		t.Fatalf("filtered cached spans=(%d,%d), want (%d,%d)", gotProjSpans, gotProjFiles, oracleProjSpans, oracleProjFiles)
	}

	// 4. Live ignore rule applied after cache build affects results without rebuild.
	if writeErr := os.WriteFile(policyPath, []byte(`{"ignore":["*repo-b*"]}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	_, ignoredVisible, err := loadStatsCached(dir)
	if err != nil {
		t.Fatalf("loadStatsCached with ignore: %v", err)
	}
	oracleIgnSpans, oracleIgnFiles, err := index.SpanInventoryWhere(dir, nil)
	if err != nil {
		t.Fatalf("oracle ignored SpanInventoryWhere: %v", err)
	}
	gotIgnSpans, gotIgnFiles := aggregateCachedSpans(ignoredVisible, nil)
	if gotIgnSpans != oracleIgnSpans || gotIgnFiles != oracleIgnFiles {
		t.Fatalf("ignored cached spans=(%d,%d), want (%d,%d)", gotIgnSpans, gotIgnFiles, oracleIgnSpans, oracleIgnFiles)
	}

	// 5. Incremental append updates cached spans in lockstep with oracle.
	if writeErr := os.WriteFile(policyPath, []byte(`{}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	_ = policy.Load()
	writeStatsClaudeEditSession(t, repoB, "edit-b2", "/Users/alex/repo-b", now.Add(-1*time.Hour),
		"patch worker pool size",
		[]string{"/Users/alex/repo-b/worker.go"})
	if ensureErr := index.Ensure(dir, "", false, nil); ensureErr != nil {
		t.Fatalf("incremental index.Ensure: %v", ensureErr)
	}
	_, appendVisible, err := loadStatsCached(dir)
	if err != nil {
		t.Fatalf("loadStatsCached after append: %v", err)
	}
	oracleAppendSpans, oracleAppendFiles, err := index.SpanInventoryWhere(dir, nil)
	if err != nil {
		t.Fatalf("oracle after append SpanInventoryWhere: %v", err)
	}
	gotAppendSpans, gotAppendFiles := aggregateCachedSpans(appendVisible, nil)
	if gotAppendSpans != oracleAppendSpans || gotAppendFiles != oracleAppendFiles || gotAppendSpans != 5 || gotAppendFiles != 4 {
		t.Fatalf("after append spans=(%d,%d), oracle=(%d,%d), want (5,4)",
			gotAppendSpans, gotAppendFiles, oracleAppendSpans, oracleAppendFiles)
	}
}

func TestStatsCacheAppendToExistingSession(t *testing.T) {
	hermeticEnv(t)
	root := t.TempDir()
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	repo := filepath.Join(root, "-work-alpha")
	dir := index.DefaultDir()
	now := time.Now().UTC().Add(-time.Hour)
	write := func(paths ...string) {
		t.Helper()
		writeStatsClaudeEditSession(t, repo, "edit", "/work/alpha", now, "check files", paths)
	}
	write("first.go")
	writeStatsClaudeSession(t, repo, "other", "/work/alpha", now, "hello", "done", "")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadStatsCached(dir); err != nil {
		t.Fatal(err)
	}
	var disk statsCacheFileData
	if err := index.ReadSidecarGob(dir, statsCacheFile, &disk); err != nil {
		t.Fatal(err)
	}
	write("first.go", "second.go")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	sm, err := index.ReadStatsManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	const key = "claude:edit"
	if keys, ok := sm.AppendedKeys(disk.StatsLog); !ok || !slices.Equal(keys, []string{key}) {
		t.Fatalf("append: keys=%v, ok=%v", keys, ok)
	}
	// Even when the metadata matches, the log tail must invalidate the spans.
	old := disk.Entries[key]
	old.Stamp = sm.Stamps[key]
	disk.Entries[key] = old
	if writeErr := index.WriteSidecarGob(dir, statsCacheFile, disk); writeErr != nil {
		t.Fatal(writeErr)
	}
	_, spans, err := loadStatsCached(dir)
	if err != nil || spans[key].Spans != 2 || len(spans[key].Files) != 2 {
		t.Fatalf("after append: spans=%v err=%v", spans, err)
	}
}

func TestStatsRunCacheBranchesPruningAndSyncTip(t *testing.T) {
	hermeticEnv(t)
	root := filepath.Join(t.TempDir(), "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", policyPath)

	repoA := filepath.Join(root, "-Users-alex-repo-a")
	repoB := filepath.Join(root, "-Users-alex-repo-b")
	now := time.Now().UTC()

	for i := 1; i <= 5; i++ {
		writeStatsClaudeSession(t, repoA, fmt.Sprintf("ssh-%d", i), "/Users/alex/repo-a",
			now.Add(-time.Duration(10-i)*time.Hour),
			fmt.Sprintf("check ssh 203.0.113.10 worker %d", i),
			fmt.Sprintf("worker %d healthy", i),
			"go test ./worker")
	}

	// Edit-only session: filtered out by ServableRoles when StubToolOutput=true & Role=="",
	// exercising the empty-message summary entry + span preservation branch.
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatal(err)
	}
	editOnlyLine := fmt.Sprintf(
		`{"type":"assistant","sessionId":"edit-only-1","cwd":"/Users/alex/repo-a","timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"eo1","name":"Edit","input":{"file_path":"/Users/alex/repo-a/only.go","old_string":"a","new_string":"b"}}]}}`+"\n",
		now.Add(-4*time.Hour).Format(time.RFC3339),
	)
	if err := os.WriteFile(filepath.Join(repoA, "edit-only-1.jsonl"), []byte(editOnlyLine), 0o644); err != nil {
		t.Fatal(err)
	}

	writeStatsClaudeSession(t, repoB, "b-gone", "/Users/alex/repo-b", now.Add(-3*time.Hour),
		"inspect ephemeral job", "job completed cleanly", "")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	// Delete b-gone.jsonl on disk before cache stats to hit PreservedSessions++ without re-indexing.
	if err := os.Remove(filepath.Join(repoB, "b-gone.jsonl")); err != nil {
		t.Fatal(err)
	}

	outAll := captureStdout(t, func() {
		if err := runStats(dir, []string{"--json"}); err != nil {
			t.Fatalf("runStats --json: %v", err)
		}
	})
	if !strings.Contains(outAll, `"preserved_sessions": 1`) {
		t.Fatalf("expected preserved_sessions: 1 in --json output, got:\n%s", outAll)
	}
	if _, err := os.Stat(dir + ".synctip"); err != nil {
		t.Fatalf("expected .synctip sentinel after >=5 SSH sessions: %v", err)
	}

	outProj := captureStdout(t, func() {
		if err := runStats(dir, []string{"--project", "repo-a", "--json"}); err != nil {
			t.Fatalf("runStats --project repo-a --json: %v", err)
		}
	})
	if !strings.Contains(outProj, `"total_sessions": 5`) {
		t.Fatalf("expected 5 matching sessions in repo-a --json, got:\n%s", outProj)
	}

	outRole := captureStdout(t, func() {
		if err := runStats(dir, []string{"--role", "command", "--json"}); err != nil {
			t.Fatalf("runStats --role command --json: %v", err)
		}
	})
	if !strings.Contains(outRole, `"total_sessions": 5`) {
		t.Fatalf("expected 5 matching command sessions in --role command --json, got:\n%s", outRole)
	}

	if got := sshSyncTipSummaries(t.TempDir(), []stats.SessionSummary{{HasSSH: true}, {HasSSH: true}}); got != "" {
		t.Fatalf("sshSyncTipSummaries(<5) = %q, want empty", got)
	}

	// Re-index without b-gone, inject a stale deleted key with matching manifest metadata,
	// and confirm loadStatsCached prunes it cleanly.
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure rebuild: %v", err)
	}
	if _, _, err := loadStatsCached(dir); err != nil {
		t.Fatalf("loadStatsCached post-rebuild: %v", err)
	}
	var disk statsCacheFileData
	if err := index.ReadSidecarGob(dir, statsCacheFile, &disk); err != nil {
		t.Fatalf("ReadSidecarGob: %v", err)
	}
	sm, err := index.ReadStatsManifest(dir)
	if err != nil {
		t.Fatalf("ReadStatsManifest: %v", err)
	}
	disk.StatsLog = sm.StatsLog
	disk.Entries["claude:stale-deleted"] = statsCacheEntry{Empty: true}
	if err := index.WriteSidecarGob(dir, statsCacheFile, disk); err != nil {
		t.Fatalf("WriteSidecarGob: %v", err)
	}
	if _, _, err := loadStatsCached(dir); err != nil {
		t.Fatalf("loadStatsCached pruning stale key: %v", err)
	}
	var afterPrune statsCacheFileData
	if err := index.ReadSidecarGob(dir, statsCacheFile, &afterPrune); err != nil {
		t.Fatalf("ReadSidecarGob after prune: %v", err)
	}
	if _, exists := afterPrune.Entries["claude:stale-deleted"]; exists {
		t.Fatal("expected claude:stale-deleted to be pruned from stats-cache.gob")
	}

	// Version mismatch triggers dirty rebuild.
	afterPrune.Version = 999
	if err := index.WriteSidecarGob(dir, statsCacheFile, afterPrune); err != nil {
		t.Fatalf("WriteSidecarGob mismatch: %v", err)
	}
	if _, _, err := loadStatsCached(dir); err != nil {
		t.Fatalf("loadStatsCached version mismatch rebuild: %v", err)
	}

	// Corrupt records.bin surfaces IsCorrupt error.
	if err := os.Truncate(filepath.Join(dir, "records.bin"), 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadStatsCached(dir); !index.IsCorrupt(err) {
		t.Fatalf("loadStatsCached corrupt err = %v, want IsCorrupt", err)
	}
}

func TestStatsCacheAndRawSelection(t *testing.T) {
	hermeticEnv(t)
	root := t.TempDir()
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	dir := index.DefaultDir()
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	t.Setenv("DEJA_NOW", now.Format(time.RFC3339))
	for _, project := range []string{"alpha", "beta"} {
		writeStatsClaudeEditSession(t, filepath.Join(root, "-work-"+project), project,
			"/work/"+project, now, "check the "+project+" change", []string{project + ".go"})
	}
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	read := func(args ...string) stats.Report {
		t.Helper()
		out, err := captureStatsCall(t, dir, append(args, "--json")...)
		if err != nil {
			t.Fatal(err)
		}
		var report stats.Report
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	if got := read(); got.TotalSessions != 2 || got.Spans != 2 || got.Longest.ID != "alpha" {
		t.Fatalf("warmup: sessions=%d spans=%d longest=%q", got.TotalSessions, got.Spans, got.Longest.ID)
	}
	ss, err := index.SearchWithRecovery(dir, search.Options{All: true}, io.Discard)
	if err != nil || len(ss) != 2 {
		t.Fatalf("sessions=%d err=%v", len(ss), err)
	}
	if ss[0].ID == "alpha" {
		ss[0], ss[1] = ss[1], ss[0]
	}
	if got, _, _ := buildStatsReport(ss, statsArgs{}, true); got.Longest.ID != "alpha" {
		t.Fatalf("reversed record order: longest=%q", got.Longest.ID)
	}

	t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/beta")
	for _, args := range [][]string{nil, {"--role", "user"}, {"--no-index"}} {
		got := read(args...)
		if len(got.Monthly) != 12 || got.Monthly[11].Month != "2026-09" {
			t.Errorf("%v: monthly counts used a different clock: %v", args, got.Monthly)
		}
		if got.TotalSessions != 1 || got.Longest.ID != "alpha" || (got.Spans != 1 && !slices.Contains(args, "--no-index")) {
			t.Errorf("%v: sessions=%d longest=%q spans=%d", args, got.TotalSessions, got.Longest.ID, got.Spans)
		}
	}

	policyFile := filepath.Join(t.TempDir(), "policy.json")
	if writeErr := os.WriteFile(policyFile, []byte(`{"activations":{"search":{"*":false}}}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Setenv("DEJA_POLICY_FILE", policyFile)
	if got := read(); got.PolicyWithheld != 1 || got.TotalSessions != 0 || got.Spans != 0 || got.SpanFiles != 0 {
		t.Errorf("withheld=%d sessions=%d spans=%d files=%d", got.PolicyWithheld, got.TotalSessions, got.Spans, got.SpanFiles)
	}
}

func TestStatsCacheMiddleEdit(t *testing.T) {
	hermeticEnv(t)
	root := t.TempDir()
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	repo := filepath.Join(root, "-work-alpha")
	dir := index.DefaultDir()
	now := time.Now().UTC()
	check := func(reply string, want int) {
		t.Helper()
		writeStatsClaudeSession(t, repo, "s-2", "/work/alpha", now,
			"check the build log", reply, "echo done")
		if err := index.Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
		ss, err := loadStatsSummaries(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 1 || ss[0].UsedNotCredited != want {
			t.Fatalf("after %q, got %+v, want %d uncredited references", reply, ss, want)
		}
	}
	check("see deja:abc12345", 1)
	check("see note:abc12345", 0)
}

func TestStatsCacheSurvivesFullRebuildSwapAndOrdShift(t *testing.T) {
	hermeticEnv(t)
	root := filepath.Join(t.TempDir(), "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))

	repoA := filepath.Join(root, "-Users-alex-repo-a")
	now := time.Now().UTC()
	writeStatsClaudeSession(t, repoA, "s-1", "/Users/alex/repo-a", now.Add(-6*time.Hour),
		"check worker queue retry logic", "capped retries at 3", "")
	writeStatsClaudeSession(t, repoA, "s-2", "/Users/alex/repo-a", now.Add(-4*time.Hour),
		"check pool timeout settings", "bumped timeout to 5s", "")
	writeStatsClaudeSession(t, repoA, "s-3", "/Users/alex/repo-a", now.Add(-2*time.Hour),
		"check graceful shutdown path", "drained in-flight jobs", "")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("initial index.Ensure: %v", err)
	}
	if _, _, err := loadStatsCached(dir); err != nil {
		t.Fatalf("initial loadStatsCached: %v", err)
	}

	writeStatsClaudeSession(t, repoA, "s-0", "/Users/alex/repo-a", now.Add(-10*time.Hour),
		"seed initial repo scaffold", "created module layout", "")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("rebuild index.Ensure: %v", err)
	}

	var disk statsCacheFileData
	if err := index.ReadSidecarGob(dir, statsCacheFile, &disk); err != nil {
		t.Fatalf("stats-cache.gob missing after full rebuild swap: %v", err)
	}
	sm, err := index.ReadStatsManifest(dir)
	if err != nil {
		t.Fatalf("ReadStatsManifest: %v", err)
	}
	if disk.Entries["claude:s-1"].Stamp != sm.Stamps["claude:s-1"] {
		t.Fatalf("stamp changed across Ord shift:\ngot  %+v\nwant %+v", disk.Entries["claude:s-1"].Stamp, sm.Stamps["claude:s-1"])
	}

	summaries, _, err := loadStatsCached(dir)
	if err != nil {
		t.Fatalf("post-swap loadStatsCached: %v", err)
	}
	if len(summaries) != 4 {
		t.Fatalf("len(summaries) = %d, want 4", len(summaries))
	}
	var afterLoad statsCacheFileData
	if err := index.ReadSidecarGob(dir, statsCacheFile, &afterLoad); err != nil {
		t.Fatalf("ReadSidecarGob after load: %v", err)
	}
	if afterLoad.Generation != sm.Generation || afterLoad.IndexVersion != sm.IndexVersion {
		t.Fatalf("afterLoad (gen=%q ver=%d), want (gen=%q ver=%d)", afterLoad.Generation, afterLoad.IndexVersion, sm.Generation, sm.IndexVersion)
	}
}
