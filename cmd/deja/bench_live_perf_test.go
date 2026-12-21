//go:build dejabench

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestMeasureLiveRepoIsStrictlyReadOnlyAndInvalidatesStamps(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	polPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "payments")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/payments\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	relayFile := filepath.Join(proj, "settlement_relay.go")
	if err := os.WriteFile(relayFile, []byte("package payments\n\nfunc DispatchSettlementBatch() error { return nil }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	relayTest := filepath.Join(proj, "settlement_relay_test.go")
	if err := os.WriteFile(relayTest, []byte("package payments\n\nimport \"testing\"\n\nfunc TestDispatchSettlementBatch(t *testing.T) {\n\t_ = DispatchSettlementBatch()\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeClaudeFixture(t, filepath.Join(claudeRoot, "payments", "s1.jsonl"), "s1", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"s1","cwd":%q,"timestamp":"2026-03-01T10:00:00Z","message":{"role":"user","content":"investigate backoff scheduling jitter"}}`, proj),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s1","cwd":%q,"timestamp":"2026-03-01T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":%q,"old_string":"nil","new_string":"nil"}}]}}`, proj, relayFile),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s1","cwd":%q,"timestamp":"2026-03-01T10:02:00Z","message":{"role":"assistant","content":"Settled on epoch fencing tokens in settlement_relay.go so workers abort stale dispatches."}}`, proj),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "payments", "s2.jsonl"), "s2", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T10:00:00Z","message":{"role":"user","content":"check coordinator standby lease"}}`, proj),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e2","name":"Edit","input":{"file_path":%q,"old_string":"nil","new_string":"nil"}}]}}`, proj, relayFile),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T10:02:00Z","message":{"role":"assistant","content":"Confirmed epoch fencing validates settlement_relay dispatches."}}`, proj),
	})

	if _, err := captureRun(t, "index"); err != nil {
		t.Fatal(err)
	}

	for _, pat := range []string{
		idxDir + ".lock",
		idxDir + ".hookcache*",
		idxDir + ".hookcache-exp*",
		idxDir + ".refreshing",
		idxDir + ".symmap*",
		idxDir + ".repotree*",
		filepath.Join(idxDir, "experience.gob"),
		filepath.Join(idxDir, "experience.gob.lock"),
		filepath.Join(filepath.Dir(idxDir), "warmup.sentinel"),
	} {
		if matches, _ := filepath.Glob(pat); len(matches) > 0 {
			for _, m := range matches {
				_ = os.RemoveAll(m)
			}
		}
	}

	snapshotTree := func(roots ...string) map[string]string {
		t.Helper()
		snap := map[string]string{}
		for _, root := range roots {
			if _, statErr := os.Stat(root); os.IsNotExist(statErr) {
				continue
			}
			if walkErr := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if d == nil || d.IsDir() {
					return nil
				}
				info, infoErr := d.Info()
				if infoErr != nil {
					return infoErr
				}
				snap[p] = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
				return nil
			}); walkErr != nil {
				t.Fatalf("snapshotTree %s: %v", root, walkErr)
			}
		}
		return snap
	}

	cacheRoot := filepath.Join(tmp, "home", ".cache")
	before := snapshotTree(filepath.Dir(idxDir), cacheRoot, filepath.Join(proj, ".deja"))

	var refreshCalls, warmupCalls atomic.Int32
	origRefresher := startRefresher
	origWarmup := spawnWarmup
	startRefresher = func(_ *exec.Cmd) (int, error) {
		refreshCalls.Add(1)
		return 0, nil
	}
	spawnWarmup = func(_, _ string) error {
		warmupCalls.Add(1)
		return nil
	}
	t.Cleanup(func() {
		startRefresher = origRefresher
		spawnWarmup = origWarmup
	})

	t.Setenv("DEJA_REPO_DIR", proj)
	t.Chdir(proj)

	rep, err := measureLiveRepo(idxDir, proj)
	if err != nil {
		t.Fatalf("measureLiveRepo: %v", err)
	}
	if rep.SourceFiles == 0 || rep.ActionableFiles == 0 {
		t.Fatalf("expected non-empty live report, got %+v", rep)
	}
	_ = measureLiveDelivery(idxDir, proj)
	turn0 := evalPromptTurn0ReadOnly(idxDir, proj, "settlement relay epoch fencing", []string{"payments"}, nil)
	if turn0 == "" {
		t.Fatalf("expected non-empty evalPromptTurn0ReadOnly output")
	}
	// Also exercise writeHookCacheEntry / requestHookRefresh / requestWarmup directly while inReadOnlyEval is simulated via measureLiveRepo/evalPromptTurn0ReadOnly above, plus verify no files appeared.
	if refreshCalls.Load() != 0 {
		t.Fatalf("startRefresher invoked %d times during read-only evaluation", refreshCalls.Load())
	}
	if warmupCalls.Load() != 0 {
		t.Fatalf("spawnWarmup invoked %d times during read-only evaluation", warmupCalls.Load())
	}
	after := snapshotTree(filepath.Dir(idxDir), cacheRoot, filepath.Join(proj, ".deja"))
	for path, afterMeta := range after {
		if beforeMeta, ok := before[path]; !ok || beforeMeta != afterMeta {
			t.Fatalf("read-only evaluation wrote or modified %s (before=%q after=%q)", path, beforeMeta, afterMeta)
		}
	}

	// Same-second + same-size rewrite of personal notes.jsonl must invalidate immediately.
	notesPath := sources.NotesFile()
	if err = os.MkdirAll(filepath.Dir(notesPath), 0o755); err != nil {
		t.Fatal(err)
	}
	fixed := time.Now().Truncate(time.Second)
	noteLineA := `{"project":"payments","text":"Keep fence epoch alpha guard inside settlement_relay.go before batch dispatch","ts":"2026-07-01T10:00:00Z"}` + "\n"
	noteLineB := `{"project":"payments","text":"Keep fence epoch bravo guard inside settlement_relay.go before batch dispatch","ts":"2026-07-01T10:00:00Z"}` + "\n"
	if len(noteLineA) != len(noteLineB) {
		t.Fatalf("test bug: expected equal note lengths, got %d vs %d", len(noteLineA), len(noteLineB))
	}
	writeNote := func(body string) {
		t.Helper()
		if wErr := os.WriteFile(notesPath, []byte(body), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		if wErr := os.Chtimes(notesPath, fixed, fixed); wErr != nil {
			t.Fatal(wErr)
		}
	}

	writeNote(noteLineA)
	outA := fileHookLineOutsideWithMode(idxDir, proj, relayFile, "", true, nil)
	if !strings.Contains(outA, "fence epoch alpha guard") {
		t.Fatalf("expected note A in hook output, got %q", outA)
	}

	writeNote(noteLineB)
	outB := fileHookLineOutsideWithMode(idxDir, proj, relayFile, "", true, nil)
	if !strings.Contains(outB, "fence epoch bravo guard") {
		t.Fatalf("same-second same-size notes.jsonl overwrite stayed stale: got %q", outB)
	}

	if err = os.Remove(notesPath); err != nil {
		t.Fatal(err)
	}
	// DEJA_POLICY_FILE mutation must invalidate policy + hook output immediately.
	if err = os.WriteFile(polPath, []byte(`{"ignore":["payments"],"activations":{"auto":{"local":false,"imported":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repBlocked, err := measureLiveRepo(idxDir, proj)
	if err != nil {
		t.Fatalf("measureLiveRepo after policy block: %v", err)
	}
	if repBlocked.ActionableFiles != 0 || repBlocked.WorkedFiles != 0 {
		t.Fatalf("expected 0 actionable/worked recall after policy block, got %+v", repBlocked)
	}
	outBlocked := fileHookLineOutsideWithMode(idxDir, proj, relayFile, "", true, nil)
	if outBlocked != "" {
		t.Fatalf("expected policy block to silence hook output, got %q", outBlocked)
	}
}

func TestHasDuplicateDigestLinesIgnoresRecurringFramingLines(t *testing.T) {
	framingBlock := func(quoteLine string) string {
		lines := []string{
			"✓ recalled from claude session · Aug 10",
			"  [holds every word of the query]",
			"- [superseded by newer session in this repo]",
			"- [rejected in later verification run]",
			"  [a later decision replaced this approach]",
			"  [this was tried and rejected on staging]",
			"  [marked stale — may no longer hold in v2]",
			"  [earlier attempt — a newer session in this project covers the same ground, updated Aug 12]",
			"  [another machine's copy of this session exists]",
			"  [this machine's copy; kept for attribution]",
			"  [this session abandoned one approach partway — check the excerpts for which, the rest may still hold]",
			"  [stamped later than this machine's clock — its date cannot place it against the others]",
			"  ran once in make test-fast before merging",
			"  ran 3 times in 2 sessions, last 2026-12-01",
			"  verified here: go test -race ./internal/worker passes",
			"  worker config — verified here: 60s timeout prevented starvation",
			"- ran once in pytest -q tests/worker_queue_test.py",
			"- verified here: cargo test --locked worker_queue",
			"- also worked on: internal/index/store_io.go",
			"  " + quoteLine,
		}
		return strings.Join(lines, "\n")
	}

	cleanDigest := framingBlock("first hit: cap worker lease ttl at 45s during graceful drain") +
		"\n" +
		framingBlock("second hit: flush outbox batches before releasing partition lock")
	if hasDuplicateDigestLines(cleanDigest) {
		t.Fatalf("expected recurring structural framing lines not to count as duplicates in digest:\n%s", cleanDigest)
	}

	dupDigest := framingBlock("set worker pool lease ttl to 45s instead of 5s before retrying") +
		"\n" +
		framingBlock("set worker pool lease ttl to 45s instead of 5s before retrying")
	if !hasDuplicateDigestLines(dupDigest) {
		t.Fatalf("expected identical substantive quote line >=24 chars to still register as duplicate")
	}
}

func TestReadOnlyEvalEpochResetsAndSeesCrossRunEdits(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)

	proj := filepath.Join(tmp, "work", "payments")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/payments\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	relayPath := filepath.Join(proj, "settlement_relay.go")
	if err := os.WriteFile(relayPath, []byte("package payments\n\nfunc OldSettlementHandler() error { return nil }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := currentReadOnlyEvalEpoch(); got != 0 {
		t.Fatalf("currentReadOnlyEvalEpoch() = %d before enter, want 0", got)
	}

	leave1 := enterReadOnlyEval()
	ep1 := currentReadOnlyEvalEpoch()
	if ep1 == 0 {
		leave1()
		t.Fatal("currentReadOnlyEvalEpoch() = 0 inside first eval")
	}
	leaveNested := enterReadOnlyEval()
	if got := currentReadOnlyEvalEpoch(); got != ep1 {
		leaveNested()
		leave1()
		t.Fatalf("nested eval epoch = %d, want %d", got, ep1)
	}
	leaveNested()
	leaveNested()
	if got := currentReadOnlyEvalEpoch(); got != ep1 {
		leave1()
		t.Fatalf("eval epoch after idempotent nested exit = %d, want %d", got, ep1)
	}

	tree1 := orientRepoTreeTo(idxDir, proj)
	sym1 := loadRepoSymbolMapTo(idxDir, proj)
	if tree1.evalEpoch != ep1 {
		leave1()
		t.Fatalf("tree1.evalEpoch = %d, want %d", tree1.evalEpoch, ep1)
	}
	if sym1.evalEpoch != ep1 {
		leave1()
		t.Fatalf("sym1.evalEpoch = %d, want %d", sym1.evalEpoch, ep1)
	}
	if _, ok := sym1.firstDecl["oldsettlementhandler"]; !ok {
		leave1()
		t.Fatalf("expected OldSettlementHandler in run 1 symbol map: %+v", sym1.firstDecl)
	}
	if _, fileSyms := fileHookSymbols(proj, "settlement_relay.go", ""); !strings.Contains(strings.Join(fileSyms, ","), "OldSettlementHandler") {
		leave1()
		t.Fatalf("run 1 fileHookSymbols = %v, want OldSettlementHandler", fileSyms)
	}

	leave1()
	leave1()
	if got := currentReadOnlyEvalEpoch(); got != 0 {
		t.Fatalf("currentReadOnlyEvalEpoch() = %d after exit, want 0", got)
	}

	updated := "package payments\n\nfunc UpdatedSettlementRelay() error { return nil }\n"
	if err := os.WriteFile(relayPath, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(relayPath, future, future); err != nil {
		t.Fatal(err)
	}

	leave2 := enterReadOnlyEval()
	defer leave2()
	ep2 := currentReadOnlyEvalEpoch()
	if ep2 <= ep1 {
		t.Fatalf("run 2 eval epoch = %d, want > %d", ep2, ep1)
	}

	sym2 := loadRepoSymbolMapTo(idxDir, proj)
	if sym2.evalEpoch != ep2 {
		t.Fatalf("sym2.evalEpoch = %d, want %d", sym2.evalEpoch, ep2)
	}
	if _, ok := sym2.firstDecl["updatedsettlementrelay"]; !ok {
		t.Fatalf("expected UpdatedSettlementRelay in run 2 symbol map: %+v", sym2.firstDecl)
	}
	if _, ok := sym2.firstDecl["oldsettlementhandler"]; ok {
		t.Fatalf("unexpected stale OldSettlementHandler in run 2 symbol map: %+v", sym2.firstDecl)
	}
	if _, fileSyms := fileHookSymbols(proj, "settlement_relay.go", ""); !strings.Contains(strings.Join(fileSyms, ","), "UpdatedSettlementRelay") {
		t.Fatalf("run 2 fileHookSymbols = %v, want UpdatedSettlementRelay", fileSyms)
	}
}

func TestLookupStemSuffixVariantsMatchesLinearScan(t *testing.T) {
	idx := repoSymbolMap{
		files: []repoFileEntry{
			{rel: "a_settlement.go", stem: "a_settlement"},
			{rel: "b_settlements.go", stem: "b_settlements"},
			{rel: "c_dispatcher.go", stem: "c_dispatcher"},
			{rel: "d_dispatcher.go", stem: "d_dispatcher"},
			{rel: "e_dispatcher.go", stem: "e_dispatcher"},
			{rel: "f_notifications.go", stem: "f_notifications"},
			{rel: "g_double__notification.go", stem: "g_double__notification"},
			{rel: "short_abcdefghis.go", stem: "short_abcdefghis"},
		},
	}
	populateStemSuffixIndex(&idx)

	queries := []string{
		"short",
		"settlement",
		"settlements",
		"dispatcher",
		"notification",
		"notifications",
		"_notification",
		"abcdefghis",
		"abcdefghi",
		"nonexistent_suffix",
	}
	for _, q := range queries {
		got := lookupStemSuffixVariants(&idx, q)
		want := lookupStemSuffixVariantsLinear(&idx, q)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("lookupStemSuffixVariants(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestLiveBenchProjectNames(t *testing.T) {
	if names := liveBenchProjectNames("/Users/alex/work/app"); len(names) == 0 {
		t.Fatal("expected liveBenchProjectNames to return non-empty slice")
	}
}

func TestEvalPromptTurn0ReadOnlyOmitsLeadAndStaysConcise(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "payments")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/payments\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	relayFile := filepath.Join(proj, "settlement_relay.go")
	if err := os.WriteFile(relayFile, []byte("package payments\n\nfunc DispatchSettlementBatch() error { return nil }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeClaudeFixture(t, filepath.Join(claudeRoot, "payments", "s1.jsonl"), "s1", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"s1","cwd":%q,"timestamp":"2026-03-01T10:00:00Z","message":{"role":"user","content":"investigate backoff scheduling jitter"}}`, proj),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s1","cwd":%q,"timestamp":"2026-03-01T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":%q,"old_string":"nil","new_string":"nil"}}]}}`, proj, relayFile),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s1","cwd":%q,"timestamp":"2026-03-01T10:02:00Z","message":{"role":"assistant","content":"Settled on epoch fencing tokens in settlement_relay.go so workers abort stale dispatches."}}`, proj),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "payments", "s2.jsonl"), "s2", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T10:00:00Z","message":{"role":"user","content":"check coordinator standby lease"}}`, proj),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e2","name":"Edit","input":{"file_path":%q,"old_string":"nil","new_string":"nil"}}]}}`, proj, relayFile),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T10:02:00Z","message":{"role":"assistant","content":"Confirmed epoch fencing validates settlement_relay dispatches."}}`, proj),
	})

	if _, err := captureRun(t, "index"); err != nil {
		t.Fatal(err)
	}
	out := evalPromptTurn0ReadOnly(idxDir, proj, "settlement relay epoch fencing", []string{"payments"}, nil)
	if out == "" {
		t.Fatalf("expected non-empty Turn-0 read-only recall output")
	}
	if strings.Contains(out, promptHookLead) {
		t.Fatalf("expected evalPromptTurn0ReadOnly to omit promptHookLead preamble, got %q", out)
	}
	if len(out) > 900 {
		t.Fatalf("expected steady-state Turn-0 output <= 900 bytes, got %d: %q", len(out), out)
	}
}
