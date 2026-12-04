package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func seedPathOrienterLatencyFixture(t *testing.T) (idxDir, proj string) {
	t.Helper()
	tmp := hermeticEnv(t)
	idxDir = filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)

	proj = filepath.Join(tmp, "work", "svc")
	for _, sub := range []string{".git", "pkg"} {
		if err := os.MkdirAll(filepath.Join(proj, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/svc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alphaPath := filepath.Join(proj, "pkg", "alpha.go")
	alphaTestPath := filepath.Join(proj, "pkg", "alpha_test.go")
	betaPath := filepath.Join(proj, "pkg", "beta.go")
	files := map[string]string{
		alphaPath:     "package pkg\n\nimport \"errors\"\n\nfunc VerifyAlphaChecksum(raw []byte) error {\n\tif len(raw) < 4 {\n\t\treturn errors.New(\"alpha trailer checksum mismatch\")\n\t}\n\treturn nil\n}\n",
		alphaTestPath: "package pkg\n\nimport \"testing\"\n\nfunc TestVerifyAlphaChecksum(t *testing.T) { _ = VerifyAlphaChecksum([]byte(\"abcd\")) }\n",
		betaPath:      "package pkg\n\nfunc BetaDispatch() error { return VerifyAlphaChecksum([]byte(\"abcd\")) }\n",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)

	// Seed 40 sessions touching distinct foreign worktree paths alongside beta.go,
	// plus verified FixPair failures so projectFileSessionDF, orientCoChangePairs,
	// coChangeCompanionIn, and fixPairTargetBoost all traverse foreign paths.
	foreignRoot := filepath.Join(filepath.VolumeName(proj)+string(filepath.Separator), "Users", "alex", "worktrees")
	for i := range 40 {
		sid := fmt.Sprintf("s%02d", i)
		group := i / 2
		foreignAlpha := filepath.Join(foreignRoot, fmt.Sprintf("wt-%02d", group), "pkg", "alpha.go")
		tsBase := fmt.Sprintf("2026-03-01T%02d:%02d", (10+i/30)%24, i%30)
		errMsg := fmt.Sprintf("delta%02d socket frame timeout", group)
		if group < 2 {
			errMsg = "alpha trailer checksum mismatch"
		}
		lines := []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"%s:00Z","message":{"role":"user","content":"fix %s"}}`, sid, proj, tsBase, errMsg),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"%s:10Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./..."}}]}}`, sid, proj, tsBase),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"%s:15Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b1","is_error":true,"content":"--- FAIL: TestVerifyAlphaChecksum (0.01s)\n    alpha_test.go:6: %s\nFAIL\texample.com/svc/pkg\t0.02s"}]}}`, sid, proj, tsBase, errMsg),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"%s:20Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":%q,"old_string":"len(raw) == 0","new_string":"len(raw) < 4"}}]}}`, sid, proj, tsBase, foreignAlpha),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"%s:25Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"b2","name":"Bash","input":{"command":"go test ./..."}}]}}`, sid, proj, tsBase),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"%s:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b2","content":"ok  \texample.com/svc/pkg\t0.01s"}]}}`, sid, proj, tsBase),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"%s:35Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e2","name":"Edit","input":{"file_path":%q,"old_string":"return nil","new_string":"return nil"}}]}}`, sid, proj, tsBase, "pkg/beta.go"),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"%s:40Z","message":{"role":"assistant","content":"Fixed %s in pkg/alpha.go."}}`, sid, proj, tsBase, errMsg),
		}
		writeClaudeFixture(t, filepath.Join(claudeRoot, "svc", sid+".jsonl"), sid, lines)
	}

	if _, err := captureRun(t, "index"); err != nil {
		t.Fatal(err)
	}

	prevDir := getActiveDejaDir()
	setActiveDejaDir(idxDir)
	t.Cleanup(func() {
		setActiveDejaDir(prevDir)
		orientTreeCache.Delete(proj)
		orientMainRepoRootCache.Delete(proj)
		projectNamesCache.Delete(proj)
		fileSessionDFCache.Delete(idxDir + "\x00" + proj)
		repoSymbolMapCache.Delete(proj)
	})

	// Persist an expired (>60s) .repotree disk cache entry so hook-mode callers
	// must reuse the mtime-valid expired snapshot without re-walking the repo.
	orientTreeCache.Delete(proj)
	tree := orientRepoTree(proj)
	tree.at = time.Now().Add(-2 * time.Minute)
	rawTree, ok := encodeRepoFileTree(tree)
	if !ok {
		t.Fatal("expected encodeRepoFileTree to succeed")
	}
	if err := atomicfile.Write(repoTreeDiskPath(idxDir, proj), rawTree, 0o600); err != nil {
		t.Fatal(err)
	}
	return idxDir, proj
}

func TestPathOrienterAvoidsRepeatedRepoTreeValidation(t *testing.T) {
	idxDir, proj := seedPathOrienterLatencyFixture(t)

	resetCaches := func() {
		orientTreeCache.Delete(proj)
		fileSessionDFCache.Delete(idxDir + "\x00" + proj)
		repoTreeMtimeChecks.Store(0)
		orientRepoTreeWalks.Store(0)
	}

	// 1. projectFileSessionDF must validate repoTree at most once across 40 foreign paths.
	resetCaches()
	df := projectFileSessionDFWithOrienter(idxDir, proj, nil, nil)
	if df["pkg/alpha.go"] != 40 {
		t.Fatalf("projectFileSessionDF[pkg/alpha.go] = %d, want 40", df["pkg/alpha.go"])
	}
	if got := repoTreeMtimeChecks.Load(); got > 1 {
		t.Fatalf("projectFileSessionDF repoTreeMtimeChecks = %d, want <= 1", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("projectFileSessionDF orientRepoTreeWalks = %d, want 0", got)
	}

	// 2. orientCoChangePairs(ActivationAuto) reuses one repoTree and avoids walking expired disk snapshots.
	resetCaches()
	projects := cachedProjectNameCandidates(proj)
	coupled := orientCoChangePairs(idxDir, projects, proj, nil, policy.ActivationAuto)
	if len(coupled) == 0 {
		t.Fatalf("expected non-empty coupled pairs, got %v", coupled)
	}
	if got := repoTreeMtimeChecks.Load(); got > 1 {
		t.Fatalf("orientCoChangePairs repoTreeMtimeChecks = %d, want <= 1", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("orientCoChangePairs orientRepoTreeWalks = %d, want 0", got)
	}

	// 2b. orientFilesWithTree(useHookTree=true) avoids walking expired disk snapshots.
	resetCaches()
	files := orientFilesWithTree(idxDir, projects, proj, true)
	if len(files) < 2 {
		t.Fatalf("orientFilesWithTree returned %d files, want >= 2", len(files))
	}
	if got := repoTreeMtimeChecks.Load(); got > 1 {
		t.Fatalf("orientFilesWithTree repoTreeMtimeChecks = %d, want <= 1", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("orientFilesWithTree orientRepoTreeWalks = %d, want 0", got)
	}

	// 3. coChangeCompanionIn validates repoTree at most once across all 40 sessions.
	resetCaches()
	metas, err := index.AllMeta(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	comp, both, focused := coChangeCompanionIn(proj, filepath.Join(proj, "pkg", "beta.go"), metas)
	if comp != "alpha.go" || both < 3 || focused < 3 {
		t.Fatalf("coChangeCompanionIn = (%q, %d, %d), want alpha.go with >=3", comp, both, focused)
	}
	if got := repoTreeMtimeChecks.Load(); got > 1 {
		t.Fatalf("coChangeCompanionIn repoTreeMtimeChecks = %d, want <= 1", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("coChangeCompanionIn orientRepoTreeWalks = %d, want 0", got)
	}

	// 4. fixPairTargetBoost reuses one repoTree across FixPairs and projectFileSessionDF.
	resetCaches()
	fixes := index.ReadFixes(idxDir)
	if len(fixes) == 0 {
		t.Fatal("expected mined FixPairs for fixPairTargetBoost check")
	}
	boost, hits := fixPairTargetBoost(idxDir, proj, "alpha trailer checksum mismatch", nil)
	if boost["pkg/alpha.go"] <= 0 || hits["pkg/alpha.go"] == 0 {
		t.Fatalf("fixPairTargetBoost = (%v, %v), want pkg/alpha.go boost", boost, hits)
	}
	if got := repoTreeMtimeChecks.Load(); got > 1 {
		t.Fatalf("fixPairTargetBoost repoTreeMtimeChecks = %d, want <= 1", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("fixPairTargetBoost orientRepoTreeWalks = %d, want 0", got)
	}
}

func TestSafeScanRootRejectsStaticAndUserRootsAndAcceptsSubdirs(t *testing.T) {
	base := t.TempDir()
	tmpDir := filepath.Join(base, "tmp")
	home := filepath.Join(base, "home")
	libCaches := filepath.Join(home, "Library", "Caches")
	nonRepo := filepath.Join(home, "work", "scratch-notes")
	repo := filepath.Join(home, "work", "api")
	repoSub := filepath.Join(repo, "internal", "auth")
	for _, d := range []string{tmpDir, libCaches, nonRepo, filepath.Join(repo, ".git"), repoSub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, tmpDir)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	for _, blocked := range []string{"", "/", "/tmp", "/var", os.TempDir(), sources.Home(), libCaches} {
		if got := safeScanRoot(blocked); got != "" {
			t.Fatalf("safeScanRoot(%q) = %q, want empty", blocked, got)
		}
	}
	if got := safeScanRoot(nonRepo); got != filepath.Clean(nonRepo) {
		t.Fatalf("safeScanRoot(%q) = %q, want %q", nonRepo, got, filepath.Clean(nonRepo))
	}
	if got := safeScanRoot(repoSub); got != filepath.Clean(repo) {
		t.Fatalf("safeScanRoot(%q) = %q, want %q", repoSub, got, filepath.Clean(repo))
	}
}

func TestHookPromptRepeatSkipsHeavyLocalization(t *testing.T) {
	idxDir, proj := seedPathOrienterLatencyFixture(t)
	payload, err := json.Marshal(struct {
		SessionID string `json:"session_id"`
		CWD       string `json:"cwd"`
		Prompt    string `json:"prompt"`
	}{
		SessionID: "live-repeat-1",
		CWD:       proj,
		Prompt:    "fix alpha trailer checksum mismatch",
	})
	if err != nil {
		t.Fatal(err)
	}

	var firstOut bytes.Buffer
	if err = runHookPromptMode(idxDir, bytes.NewReader(payload), &firstOut, true); err != nil {
		t.Fatalf("first runHookPromptMode failed: %v", err)
	}
	if firstOut.Len() == 0 {
		t.Fatal("expected first runHookPromptMode to emit recall/localization output")
	}

	orientTreeCache.Clear()
	fileSessionDFCache.Clear()
	repoSymbolMapCache.Clear()
	repoTreeMtimeChecks.Store(0)
	orientRepoTreeWalks.Store(0)

	var secondOut bytes.Buffer
	if err = runHookPromptMode(idxDir, bytes.NewReader(payload), &secondOut, true); err != nil {
		t.Fatalf("second runHookPromptMode failed: %v", err)
	}
	if secondOut.String() != "" {
		t.Fatalf("repeat runHookPromptMode stdout = %q, want empty", secondOut.String())
	}
	if got := repoTreeMtimeChecks.Load(); got != 0 {
		t.Fatalf("repeat runHookPromptMode ran %d repo tree mtime checks, want 0", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("repeat runHookPromptMode ran %d repo tree walks, want 0", got)
	}
}

func TestFileReadGuardFastPathSkipsIndexForUnguardedExistingFile(t *testing.T) {
	idxDir, proj := seedPathOrienterLatencyFixture(t)
	betaPath := filepath.Join(proj, "pkg", "beta.go")

	orientTreeCache.Delete(proj)
	repoTreeMtimeChecks.Store(0)
	orientRepoTreeWalks.Store(0)

	inPlain := toolHookInput{HookEventName: "PreToolUse", ToolName: "Read", CWD: proj}
	inPlain.ToolInput.FilePath = betaPath
	if got := fileReadGuardLine(idxDir, proj, inPlain); got != "" {
		t.Fatalf("fileReadGuardLine on unguarded existing file = %q, want empty", got)
	}
	if got := repoTreeMtimeChecks.Load(); got != 0 {
		t.Fatalf("fileReadGuardLine on unguarded existing file ran %d repo tree mtime checks, want 0", got)
	}
	if got := orientRepoTreeWalks.Load(); got != 0 {
		t.Fatalf("fileReadGuardLine on unguarded existing file ran %d repo tree walks, want 0", got)
	}

	inMissing := toolHookInput{HookEventName: "PreToolUse", ToolName: "Read", CWD: proj}
	inMissing.ToolInput.FilePath = filepath.Join(proj, "missing", "alpha.go")
	gotMissing := fileReadGuardLine(idxDir, proj, inMissing)
	if !strings.Contains(gotMissing, missingFileLocatedLabel) && !strings.Contains(gotMissing, missingFileSiblingLabel) {
		t.Fatalf("fileReadGuardLine on missing moved file = %q, want missing-file hint", gotMissing)
	}

	if _, err := sources.AddRepoEntries(proj, []sources.RepoEntry{{
		ID:    "beta111122",
		Kind:  "decision",
		Text:  "Keep BetaDispatch idempotent across retries in pkg/beta.go.",
		Files: []string{"pkg/beta.go"},
		From:  "deja 2026-03-01",
	}}); err != nil {
		t.Fatal(err)
	}
	gotGuarded := fileReadGuardLine(idxDir, proj, inPlain)
	if !strings.Contains(gotGuarded, repoDecisionLabel) || !strings.Contains(gotGuarded, "Keep BetaDispatch idempotent") {
		t.Fatalf("fileReadGuardLine on guarded existing file = %q, want %q guardrail", gotGuarded, repoDecisionLabel)
	}
}
