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

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestCurrentFeatureBranchPureGo(t *testing.T) {
	base := t.TempDir()

	// 1. Standard .git directory with feature branch.
	stdRepo := filepath.Join(base, "std-feature")
	if err := os.MkdirAll(filepath.Join(stdRepo, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(stdRepo, "internal", "payments")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	headPath := filepath.Join(stdRepo, ".git", "HEAD")
	if err := os.WriteFile(headPath, []byte("ref: refs/heads/feat/secretary-handoff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := currentFeatureBranch(stdRepo); got != "feat/secretary-handoff" {
		t.Fatalf("currentFeatureBranch(%q) = %q, want %q", stdRepo, got, "feat/secretary-handoff")
	}
	if got := currentFeatureBranch(nested); got != "feat/secretary-handoff" {
		t.Fatalf("currentFeatureBranch nested = %q, want %q", got, "feat/secretary-handoff")
	}

	// 2. Trunk branches and detached HEAD must return empty.
	for _, head := range []string{
		"ref: refs/heads/main\n",
		"ref: refs/heads/master\n",
		"ref: refs/heads/develop\n",
		"0123456789abcdef0123456789abcdef01234567\n",
	} {
		if err := os.WriteFile(headPath, []byte(head), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := currentFeatureBranch(stdRepo); got != "" {
			t.Errorf("currentFeatureBranch with HEAD=%q = %q, want empty", strings.TrimSpace(head), got)
		}
	}

	// 3. Linked worktree (.git file pointing via gitdir:).
	wtGitDir := filepath.Join(base, "bare-meta", "worktrees", "wt-retry")
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "HEAD"), []byte("ref: refs/heads/fix/retry-backoff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wtRepo := filepath.Join(base, "wt-retry")
	wtSub := filepath.Join(wtRepo, "pkg", "retry")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRepo, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := currentFeatureBranch(wtRepo); got != "fix/retry-backoff" {
		t.Fatalf("linked worktree branch = %q, want %q", got, "fix/retry-backoff")
	}
	if got := currentFeatureBranch(wtSub); got != "fix/retry-backoff" {
		t.Fatalf("linked worktree nested branch = %q, want %q", got, "fix/retry-backoff")
	}
}

func seedBranchHandoverFixture(t *testing.T, branch string, age time.Duration, oldAge time.Duration) (idxDir, repoRoot, srcID string) {
	t.Helper()
	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_DIR", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_CURSOR_DIR", filepath.Join(tmp, "cursor"))
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot = filepath.Join(tmp, "payments-app")
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "internal", "idempotency"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cwdJSON := testJSONQuote(t, repoRoot)
	keyGo := filepath.Join(repoRoot, "internal", "idempotency", "ledger.go")
	keyGoJSON := testJSONQuote(t, keyGo)
	srcID = "brsrc1111-2222-3333-4444-555566667777"
	now := time.Now().UTC()
	ts1 := now.Add(-age - 3*time.Minute).Format(time.RFC3339)
	ts2 := now.Add(-age - 2*time.Minute).Format(time.RFC3339)
	ts3 := now.Add(-age - time.Minute).Format(time.RFC3339)
	ts4 := now.Add(-age).Format(time.RFC3339)

	folder := benchClaudeFolder(claudeRoot, repoRoot)
	writeClaudeFixture(t, filepath.Join(folder, srcID+".jsonl"), srcID, []string{
		`{"type":"user","sessionId":` + testJSONQuote(t, srcID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ts1) + `,"message":{"role":"user","content":"Implement idempotency key store for payment retries"}}`,
		`{"type":"assistant","sessionId":` + testJSONQuote(t, srcID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ts2) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"ed1","name":"Edit","input":{"file_path":` + keyGoJSON + `,"old_string":"old","new_string":"new"}}]}}`,
		`{"type":"user","sessionId":` + testJSONQuote(t, srcID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ts3) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ed1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":` + testJSONQuote(t, srcID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ts4) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Decided on unique (tenant_id, idem_key) constraint in internal/idempotency/ledger.go so replay storms return the first receipt."},{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./internal/idempotency"}}]}}`,
		`{"type":"user","sessionId":` + testJSONQuote(t, srcID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ts4) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b1","content":"ok  \tinternal/idempotency\t0.12s"}]}}`,
	})

	if oldAge > 0 {
		oldID := "brold0000-1111-2222-3333-444455556666"
		ots := now.Add(-oldAge).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(folder, oldID+".jsonl"), oldID, []string{
			`{"type":"user","sessionId":` + testJSONQuote(t, oldID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ots) + `,"message":{"role":"user","content":"Initial bootstrap for payments-app router"}}`,
			`{"type":"assistant","sessionId":` + testJSONQuote(t, oldID) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, ots) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Initialized router skeleton in cmd/server/main.go."},{"type":"tool_use","id":"ob1","name":"Bash","input":{"command":"go build ./..."}}]}}`,
		})
	}

	idxDir = filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	return idxDir, repoRoot, srcID
}

func TestExplicitPromptHandoffFiresOnLowSpecificityAskWithReceipt(t *testing.T) {
	idxDir, repoRoot, srcID := seedBranchHandoverFixture(t, "main", 45*time.Minute, 0)

	invokePrompt := func(sid, asked string) (sessionStartHookResponse, string, error) {
		payload, mErr := json.Marshal(map[string]string{
			"prompt":     asked,
			"session_id": sid,
			"cwd":        repoRoot,
		})
		if mErr != nil {
			t.Fatalf("json.Marshal: %v", mErr)
		}
		var buf bytes.Buffer
		err := runHookPromptMode(idxDir, bytes.NewReader(payload), &buf, false)
		raw := strings.TrimSpace(buf.String())
		var resp sessionStartHookResponse
		if raw != "" {
			if uErr := json.Unmarshal([]byte(raw), &resp); uErr != nil {
				t.Fatalf("invalid hook JSON %q: %v", raw, uErr)
			}
		}
		return resp, raw, err
	}

	resp1, raw1, err := invokePrompt("codex-turn0-ask", "продолжай после claude")
	if err != nil {
		t.Fatalf("runHookPromptMode: %v", err)
	}
	ctx := resp1.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "<deja-recall>") || !strings.Contains(ctx, digest.Short(srcID)) {
		t.Fatalf("expected <deja-recall> handoff packet for %s, got:\n%s", digest.Short(srcID), raw1)
	}
	if !strings.Contains(ctx, "tenant_id") {
		t.Fatalf("expected source session state in handoff packet, got:\n%s", ctx)
	}
	if !strings.Contains(resp1.SystemMessage, "handed off") || !strings.Contains(resp1.SystemMessage, "claude") || !strings.Contains(resp1.SystemMessage, digest.Short(srcID)) {
		t.Fatalf("expected SystemMessage receipt naming handed off claude %s, got %q", digest.Short(srcID), resp1.SystemMessage)
	}

	// Second call with the same session ID must not re-inject the same handoff.
	resp2, raw2, err := invokePrompt("codex-turn0-ask", "продолжай после claude")
	if err != nil {
		t.Fatalf("second runHookPromptMode: %v", err)
	}
	if strings.Contains(resp2.HookSpecificOutput.AdditionalContext, "its state, packaged so this session can continue it") {
		t.Fatalf("duplicate explicit handoff injected for same session:\n%s", raw2)
	}
}

func TestSessionStartInjectsCompactBranchContinuityBriefAndExcludesSelf(t *testing.T) {
	idxDir, repoRoot, srcID := seedBranchHandoverFixture(t, "feat/payment-idempotency", time.Hour, 10*24*time.Hour)
	cwdJSON := testJSONQuote(t, repoRoot)

	runStart := func(sessionID string) string {
		withHookStdin(t, `{"session_id":`+testJSONQuote(t, sessionID)+`,"cwd":`+cwdJSON+`}`)
		return captureStdout(t, func() {
			if err := runHookContext(idxDir, true); err != nil {
				t.Errorf("runHookContext(%s): %v", sessionID, err)
			}
		})
	}

	// 1. Fresh viewer session receives compact branch continuity brief (and populates cache).
	viewerOut := runStart("fresh-viewer-branch-1")
	wantHdr := "branch continuity [feat/payment-idempotency]"
	_, after, hasHdr := strings.Cut(viewerOut, wantHdr)
	if !hasHdr {
		t.Fatalf("expected %q in SessionStart output:\n%s", wantHdr, viewerOut)
	}
	if !strings.Contains(viewerOut, "(deja:"+digest.Short(srcID)+")") {
		t.Fatalf("expected (deja:%s) in branch continuity brief:\n%s", digest.Short(srcID), viewerOut)
	}
	if !strings.Contains(viewerOut, "idempotency") {
		t.Fatalf("expected handover state in branch continuity brief:\n%s", viewerOut)
	}
	block := wantHdr + after
	if end := strings.Index(block, "\n\n"); end >= 0 {
		block = block[:end]
	}
	if len(block) > 420 {
		t.Fatalf("branch continuity block %d bytes > 420 budget:\n%s", len(block), block)
	}

	// 2. Resuming srcID itself must NOT see its own branch continuity citation, even via cache.
	selfOut := runStart(srcID)
	if strings.Contains(selfOut, "(deja:"+digest.Short(srcID)+")") {
		t.Fatalf("SessionStart echoed caller %s via branch continuity:\n%s", digest.Short(srcID), selfOut)
	}

	// 3. Switching HEAD back to main invalidates the branch gate immediately.
	if err := os.WriteFile(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mainOut := runStart("fresh-viewer-main-2")
	if strings.Contains(mainOut, "branch continuity [") {
		t.Fatalf("SessionStart injected branch continuity on trunk branch main:\n%s", mainOut)
	}
}

func TestTurn0FeatureBranchContinuationHandoffAndSessionStartDedup(t *testing.T) {
	idxDir, repoRoot, srcID := seedBranchHandoverFixture(t, "feat/payment-idempotency", 30*time.Minute, 0)
	cwdJSON := testJSONQuote(t, repoRoot)

	invokePrompt := func(sid, asked string) (sessionStartHookResponse, string) {
		payload, mErr := json.Marshal(map[string]string{
			"prompt":     asked,
			"session_id": sid,
			"cwd":        repoRoot,
		})
		if mErr != nil {
			t.Fatalf("json.Marshal: %v", mErr)
		}
		var buf bytes.Buffer
		if err := runHookPromptMode(idxDir, bytes.NewReader(payload), &buf, false); err != nil {
			t.Fatalf("runHookPromptMode(%s, %q): %v", sid, asked, err)
		}
		raw := strings.TrimSpace(buf.String())
		var resp sessionStartHookResponse
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &resp); err != nil {
				t.Fatalf("invalid hook JSON %q: %v", raw, err)
			}
		}
		return resp, raw
	}

	// Case A: fresh session WITHOUT prior SessionStart gets Turn-0 branch handoff + receipt.
	respA, rawA := invokePrompt("codex-no-start-1", "продолжай")
	if !strings.Contains(respA.HookSpecificOutput.AdditionalContext, "continuing branch feat/payment-idempotency") ||
		!strings.Contains(respA.HookSpecificOutput.AdditionalContext, digest.Short(srcID)) {
		t.Fatalf("expected Turn-0 branch continuation handoff for %s, got:\n%s", digest.Short(srcID), rawA)
	}
	if !strings.Contains(respA.SystemMessage, "feat/payment-idempotency") || !strings.Contains(respA.SystemMessage, digest.Short(srcID)) {
		t.Fatalf("expected SystemMessage naming branch and %s, got %q", digest.Short(srcID), respA.SystemMessage)
	}

	// Case B: session that ALREADY ran SessionStart must NOT double-inject Turn-0 branch handoff.
	withHookStdin(t, `{"session_id":"claude-with-start-2","cwd":`+cwdJSON+`}`)
	startOut := captureStdout(t, func() {
		if err := runHookContext(idxDir, true); err != nil {
			t.Fatalf("runHookContext: %v", err)
		}
	})
	if !strings.Contains(startOut, "branch continuity [feat/payment-idempotency]") {
		t.Fatalf("expected SessionStart branch continuity before prompt test:\n%s", startOut)
	}
	respB, rawB := invokePrompt("claude-with-start-2", "продолжай")
	if strings.Contains(respB.HookSpecificOutput.AdditionalContext, "continuing branch ") {
		t.Fatalf("Turn-0 branch handoff double-injected after SessionStart:\n%s", rawB)
	}

	// Case D: non-bare prompt must NOT trigger bare-continuation handoff on feature branch.
	respD, rawD := invokePrompt("codex-nonbare-3", "продолжай и проверь тесты")
	if strings.Contains(respD.HookSpecificOutput.AdditionalContext, "continuing branch ") {
		t.Fatalf("non-bare prompt unexpectedly triggered bare branch continuation:\n%s", rawD)
	}

	// Case C: on trunk branch main, bare continuation without SessionStart stays silent.
	if err := os.WriteFile(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	respC, rawC := invokePrompt("codex-main-4", "продолжай")
	if strings.Contains(respC.HookSpecificOutput.AdditionalContext, "continuing branch ") || strings.TrimSpace(respC.HookSpecificOutput.AdditionalContext) != "" {
		t.Fatalf("bare prompt on main unexpectedly emitted handoff/context:\n%s", rawC)
	}
}

func TestBranchContinuityAndHookExperienceStayBounded(t *testing.T) {
	if got := hookExperienceMaxDirty(false); got != hookExperienceMaxDirtySessions {
		t.Fatalf("hookExperienceMaxDirty(false) = %d, want %d", got, hookExperienceMaxDirtySessions)
	}
	t.Setenv("DEJA_HOOK_REFRESH", "")
	if got := hookExperienceMaxDirty(true); got != hookExperienceMaxDirtySessions {
		t.Fatalf("hookExperienceMaxDirty(true) = %d, want %d", got, hookExperienceMaxDirtySessions)
	}
	t.Setenv("DEJA_HOOK_REFRESH", "1")
	if got := hookExperienceMaxDirty(true); got != 0 {
		t.Fatalf("hookExperienceMaxDirty(true) under DEJA_HOOK_REFRESH=1 = %d, want 0", got)
	}
	t.Setenv("DEJA_HOOK_REFRESH", "")

	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_DIR", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_CURSOR_DIR", filepath.Join(tmp, "cursor"))
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot := filepath.Join(tmp, "payments-app")
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "internal", "idempotency"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/feat/fast-tail\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cwdJSON := testJSONQuote(t, repoRoot)
	keyGo := filepath.Join(repoRoot, "internal", "idempotency", "ledger.go")
	keyGoJSON := testJSONQuote(t, keyGo)
	folder := benchClaudeFolder(claudeRoot, repoRoot)
	now := time.Now().UTC()

	// Seed a marathon newest session (250+ early filler turns before tail work) and a backup session.
	src1 := "tailfast11-2222-3333-4444-555566667777"
	src1Lines := make([]string, 0, 260)
	for i := range 250 {
		ts := now.Add(-6*time.Hour + time.Duration(i)*time.Second).Format(time.RFC3339)
		src1Lines = append(src1Lines, fmt.Sprintf(
			`{"type":"assistant","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"assistant","content":[{"type":"text","text":"Early exploration step %d in payments router."}]}}`,
			testJSONQuote(t, src1), cwdJSON, testJSONQuote(t, ts), i,
		))
	}
	tTail := now.Add(-20 * time.Minute)
	src1Lines = append(src1Lines,
		`{"type":"user","sessionId":`+testJSONQuote(t, src1)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Add(-2*time.Minute).Format(time.RFC3339))+`,"message":{"role":"user","content":"Implement idempotency ledger retry guard"}}`,
		`{"type":"assistant","sessionId":`+testJSONQuote(t, src1)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Add(-time.Minute).Format(time.RFC3339))+`,"message":{"role":"assistant","content":[{"type":"tool_use","id":"ed1","name":"Edit","input":{"file_path":`+keyGoJSON+`,"old_string":"old","new_string":"new"}}]}}`,
		`{"type":"user","sessionId":`+testJSONQuote(t, src1)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Add(-30*time.Second).Format(time.RFC3339))+`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ed1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":`+testJSONQuote(t, src1)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Format(time.RFC3339))+`,"message":{"role":"assistant","content":[{"type":"text","text":"Decided on unique (tenant_id, idem_key) key in internal/idempotency/ledger.go for retry safety."},{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./internal/idempotency"}}]}}`,
		`{"type":"user","sessionId":`+testJSONQuote(t, src1)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Format(time.RFC3339))+`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b1","content":"ok  \tinternal/idempotency\t0.12s"}]}}`,
	)
	writeClaudeFixture(t, filepath.Join(folder, src1+".jsonl"), src1, src1Lines)

	src2 := "tailfast22-2222-3333-4444-555566667777"
	tBackup := now.Add(-2 * time.Hour)
	writeClaudeFixture(t, filepath.Join(folder, src2+".jsonl"), src2, []string{
		`{"type":"user","sessionId":` + testJSONQuote(t, src2) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, tBackup.Add(-time.Minute).Format(time.RFC3339)) + `,"message":{"role":"user","content":"Check circuit breaker fallback timeouts"}}`,
		`{"type":"assistant","sessionId":` + testJSONQuote(t, src2) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, tBackup.Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Decided on 500ms per-attempt timeout in internal/idempotency/ledger.go."},{"type":"tool_use","id":"b2","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"type":"user","sessionId":` + testJSONQuote(t, src2) + `,"cwd":` + cwdJSON + `,"timestamp":` + testJSONQuote(t, tBackup.Format(time.RFC3339)) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b2","content":"ok"}]}}`,
	})

	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	e := hookDigestEntryFor(idxDir, repoRoot)
	if !strings.Contains(e.Digest, "branch continuity [feat/fast-tail]") {
		t.Fatalf("expected branch continuity in digest:\n%s", e.Digest)
	}
	if !strings.Contains(e.Digest, "(deja:"+digest.Short(src1)+")") || !strings.Contains(e.Digest, "tenant_id") {
		t.Fatalf("expected newest marathon session tail %s in digest:\n%s", digest.Short(src1), e.Digest)
	}
	v1, ok := e.Without[src1]
	if !ok {
		t.Fatalf("expected Without variant for %s in %+v", src1, e.Without)
	}
	if strings.Contains(v1.Digest, digest.Short(src1)) {
		t.Fatalf("Without[%s] still cited excluded session:\n%s", src1, v1.Digest)
	}
	if !strings.Contains(v1.Digest, "branch continuity [feat/fast-tail]") || !strings.Contains(v1.Digest, "(deja:"+digest.Short(src2)+")") {
		t.Fatalf("expected Without[%s] to fall back to %s in branch continuity:\n%s", src1, digest.Short(src2), v1.Digest)
	}

	// Seed 30 extra sessions (> hookExperienceMaxDirtySessions=24) to verify per-invocation
	// experience side-cache bounds capped dirty mining and invalidates once experience.gob lands.
	for i := range 30 {
		sid := fmt.Sprintf("tailfill%02d-2222-3333-4444-555566667777", i)
		ts := now.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339)
		sym := fmt.Sprintf("pool_guard_%02d", i)
		writeClaudeFixture(t, filepath.Join(folder, sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"user","content":"Tune worker pool guard %d"}}`, testJSONQuote(t, sid), cwdJSON, testJSONQuote(t, ts), i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"assistant","content":[{"type":"tool_use","id":"e%d","name":"Edit","input":{"file_path":%s,"old_string":"a","new_string":"b"}},{"type":"text","text":"Decided on %s because retry bursts exhausted descriptors."}]}}`, testJSONQuote(t, sid), cwdJSON, testJSONQuote(t, ts), i, keyGoJSON, "`"+sym+"`"),
			fmt.Sprintf(`{"type":"user","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"e%d","content":"ok  \tpayments-app\t0.02s"}]}}`, testJSONQuote(t, sid), cwdJSON, testJSONQuote(t, ts), i),
		})
	}
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure(30 extra): %v", err)
	}
	_ = os.Remove(filepath.Join(idxDir, "experience.gob"))
	if oldSide, globErr := filepath.Glob(idxDir + ".hookcache-exp-*"); globErr == nil {
		for _, p := range oldSide {
			_ = os.Remove(p)
		}
	}

	stampBefore := index.ExperienceHookStamp(idxDir)
	pol := policy.Load()
	cappedItems := experienceItemsForCWD(idxDir, repoRoot, pol, true)
	if len(cappedItems) == 0 {
		t.Fatalf("expected non-empty experience items under bounded dirty mining")
	}
	if _, statErr := os.Stat(filepath.Join(idxDir, "experience.gob")); !os.IsNotExist(statErr) {
		t.Fatalf("expected experience.gob not to be written during capped dirty mining (stat=%v)", statErr)
	}
	sideCaches, globErr := filepath.Glob(idxDir + ".hookcache-exp-*")
	if globErr != nil || len(sideCaches) != 1 {
		t.Fatalf("expected 1 hookcache-exp side-cache file, got %v (err=%v)", sideCaches, globErr)
	}
	roItems := experienceItemsForCWD(idxDir, repoRoot, pol, false)
	if len(roItems) != len(cappedItems) {
		t.Fatalf("read-only side-cache hit returned %d items, want %d", len(roItems), len(cappedItems))
	}

	fullItems, err := index.ProjectExperience(idxDir, digest.ProjectNameCandidates(repoRoot))
	if err != nil {
		t.Fatalf("index.ProjectExperience: %v", err)
	}
	if len(fullItems) <= len(cappedItems) {
		t.Fatalf("expected full ProjectExperience (%d items) > capped (%d items)", len(fullItems), len(cappedItems))
	}
	stampAfter := index.ExperienceHookStamp(idxDir)
	if stampAfter == "" || stampAfter == stampBefore {
		t.Fatalf("expected ExperienceHookStamp change after ProjectExperience: before=%q after=%q", stampBefore, stampAfter)
	}
	refreshedItems := experienceItemsForCWD(idxDir, repoRoot, pol, true)
	if len(refreshedItems) != len(fullItems) {
		t.Fatalf("expected invalidated side-cache to return full %d items, got %d", len(fullItems), len(refreshedItems))
	}
}

func TestFormatBranchContinuityRelativizesRepoFilesAndDropsExternalStatePaths(t *testing.T) {
	repoRoot := filepath.Join(t.TempDir(), "payments-app")
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/feat/clean-files\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	sess := model.Session{
		Harness: "claude",
		ID:      "cleanfiles11-2222-3333-4444-555566667777",
		Project: "payments-app",
		Started: now.Add(-15 * time.Minute),
		Updated: now.Add(-5 * time.Minute),
		Touched: []string{
			"/Users/alex/.local/state/agent-jobs/jobs/abc123/meta.json",
			"/private/tmp/deja-scratch/out.json",
			"/Users/alex/.gemini/antigravity-cli/brain/conv/plan.md",
			`C:\Users\alex\AppData\Local\Temp\scratch-state.json`,
		},
		Messages: []model.Message{
			{Role: "user", Text: "Keep branch continuity files strictly repo-relative", Time: now.Add(-14 * time.Minute)},
			{Role: "edit", Text: "/Users/alex/.local/state/agent-jobs/jobs/abc123/meta.json\n{\"status\":\"running\"}", Time: now.Add(-12 * time.Minute)},
			{Role: "edit", Text: "/private/tmp/deja-scratch/out.json\n{}", Time: now.Add(-11 * time.Minute)},
			{Role: "edit", Text: "/Users/alex/.gemini/antigravity-cli/brain/conv/plan.md\n# plan", Time: now.Add(-10 * time.Minute)},
			{Role: "edit", Text: `C:\Users\alex\AppData\Local\Temp\scratch-state.json` + "\n{}", Time: now.Add(-10 * time.Minute)},
			{Role: "edit", Text: "payments-app/internal/index/experience.go\npackage index", Time: now.Add(-9 * time.Minute)},
			{Role: "edit", Text: filepath.Join(repoRoot, "cmd", "deja", "hook_experience.go") + "\npackage main", Time: now.Add(-8 * time.Minute)},
			{Role: "assistant", Text: "Decided on per-invocation hook side-cache to bound dirty mining.", Time: now.Add(-7 * time.Minute)},
			{Role: "command", Text: "go test ./cmd/deja", Time: now.Add(-6 * time.Minute)},
			{Role: "tool-output", Text: "ok  \tpayments-app/cmd/deja\t0.42s", Time: now.Add(-5 * time.Minute)},
		},
	}

	got := formatBranchContinuityBlock(repoRoot, "feat/clean-files", []model.Session{sess})
	if !strings.Contains(got, "- files: cmd/deja/hook_experience.go, internal/index/experience.go") {
		t.Fatalf("expected repo-relative files line, got:\n%s", got)
	}
	for _, forbidden := range []string{".local", "agent-jobs", "/tmp", ".gemini", "Temp", "scratch-state", repoRoot} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("branch continuity leaked external/temp/abs path %q:\n%s", forbidden, got)
		}
	}
}

func TestBenchClaudeFolderMatchesClaudePathEncoding(t *testing.T) {
	claudeRoot := filepath.Join(t.TempDir(), "claude")
	cases := []struct {
		name     string
		repoRoot string
		wantBase string
		wantLong bool
	}{
		{
			name:     "unix path",
			repoRoot: "/Users/alex/work/payments-app",
			wantBase: "-Users-alex-work-payments-app",
		},
		{
			name:     "windows drive path",
			repoRoot: `C:\Users\alex\AppData\Local\Temp\001\payments-app`,
			wantBase: "C--Users-alex-AppData-Local-Temp-001-payments-app",
		},
		{
			name:     "long path clipped at 200 chars",
			repoRoot: "/Users/alex/" + strings.Repeat("segment/", 30) + "payments-app",
			wantLong: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := filepath.Base(benchClaudeFolder(claudeRoot, tc.repoRoot))
			if tc.wantLong {
				if len(got) != 206 || !strings.HasSuffix(got, "-bench") {
					t.Fatalf("long folder base = %q (len=%d), want len 206 with -bench suffix", got, len(got))
				}
				return
			}
			if got != tc.wantBase {
				t.Fatalf("benchClaudeFolder base(%q) = %q, want %q", tc.repoRoot, got, tc.wantBase)
			}
		})
	}
}

func TestMarathonPromptHandoffBoundsLoadedRecordsAndKeepsGoalAndTail(t *testing.T) {
	if forkCutTailLimit != 600 {
		t.Fatalf("forkCutTailLimit = %d, want 600", forkCutTailLimit)
	}

	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_DIR", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_CURSOR_DIR", filepath.Join(tmp, "cursor"))
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot := filepath.Join(tmp, "payments-app")
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "internal", "lease"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/feat/marathon-handoff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fenceGo := filepath.Join(repoRoot, "internal", "lease", "fence.go")
	if err := os.WriteFile(fenceGo, []byte("package lease\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cwdJSON := testJSONQuote(t, repoRoot)
	fenceGoJSON := testJSONQuote(t, fenceGo)
	folder := benchClaudeFolder(claudeRoot, repoRoot)
	now := time.Now().UTC()

	maraID := "mara1111-2222-3333-4444-555566667777"
	lines := make([]string, 0, 1205)
	for i := range 1196 {
		ts := now.Add(-4*time.Hour + time.Duration(i)*time.Second).Format(time.RFC3339)
		if i%2 == 0 {
			text := fmt.Sprintf("Marathon user check %d on lease queue", i)
			if i == 0 {
				text = "Implement distributed lease fencing for payment workers"
			}
			lines = append(lines, fmt.Sprintf(
				`{"type":"user","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"user","content":%s}}`,
				testJSONQuote(t, maraID), cwdJSON, testJSONQuote(t, ts), testJSONQuote(t, text),
			))
			continue
		}
		text := fmt.Sprintf("Marathon assistant step %d checking queue state.", i)
		if i == 351 {
			// Ensure skipped middle token sits cleanly outside head (64) and tail (512).
			text = "MIDDLE_MARATHON_FILLER_TOKEN_350"
		}
		lines = append(lines, fmt.Sprintf(
			`{"type":"assistant","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`,
			testJSONQuote(t, maraID), cwdJSON, testJSONQuote(t, ts), testJSONQuote(t, text),
		))
	}
	// Also put exact middle marker at 350 if even index needed.
	lines[350] = fmt.Sprintf(
		`{"type":"assistant","sessionId":%s,"cwd":%s,"timestamp":%s,"message":{"role":"assistant","content":[{"type":"text","text":"MIDDLE_MARATHON_FILLER_TOKEN_350"}]}}`,
		testJSONQuote(t, maraID), cwdJSON, testJSONQuote(t, now.Add(-4*time.Hour+350*time.Second).Format(time.RFC3339)),
	)

	tTail := now.Add(-15 * time.Minute)
	lines = append(lines,
		`{"type":"user","sessionId":`+testJSONQuote(t, maraID)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Add(-2*time.Minute).Format(time.RFC3339))+`,"message":{"role":"user","content":"Finalize lease fencing before merge"}}`,
		`{"type":"assistant","sessionId":`+testJSONQuote(t, maraID)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Add(-time.Minute).Format(time.RFC3339))+`,"message":{"role":"assistant","content":[{"type":"tool_use","id":"ed1","name":"Edit","input":{"file_path":`+fenceGoJSON+`,"old_string":"a","new_string":"b"}}]}}`,
		`{"type":"user","sessionId":`+testJSONQuote(t, maraID)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Add(-30*time.Second).Format(time.RFC3339))+`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ed1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":`+testJSONQuote(t, maraID)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Format(time.RFC3339))+`,"message":{"role":"assistant","content":[{"type":"text","text":"Decided on monotonic epoch counter in internal/lease/fence.go so stale workers abort writes."},{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./internal/lease"}}]}}`,
		`{"type":"user","sessionId":`+testJSONQuote(t, maraID)+`,"cwd":`+cwdJSON+`,"timestamp":`+testJSONQuote(t, tTail.Format(time.RFC3339))+`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b1","content":"ok  \tinternal/lease\t0.10s"}]}}`,
	)
	writeClaudeFixture(t, filepath.Join(folder, maraID+".jsonl"), maraID, lines)

	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	bounded, ok, err := sessionForPromptHandoff(idxDir, model.Session{Harness: "claude", ID: maraID})
	if err != nil || !ok {
		t.Fatalf("sessionForPromptHandoff = (%v, %v), want ok", ok, err)
	}
	wantCap := promptHandoffHeadRecords + promptHandoffTailRecords
	if len(bounded.Messages) != wantCap {
		t.Fatalf("len(bounded.Messages) = %d, want %d", len(bounded.Messages), wantCap)
	}
	var sawGoal, sawDecision bool
	for i, msg := range bounded.Messages {
		if strings.Contains(msg.Text, "MIDDLE_MARATHON_FILLER_TOKEN_350") {
			t.Fatalf("bounded handoff leaked middle filler at %d: %q", i, msg.Text)
		}
		if strings.Contains(msg.Text, "Implement distributed lease fencing for payment workers") {
			sawGoal = true
		}
		if strings.Contains(msg.Text, "monotonic epoch counter") {
			sawDecision = true
		}
	}
	if !sawGoal || !sawDecision {
		t.Fatalf("expected both opening goal (%v) and closing decision (%v) in bounded handoff", sawGoal, sawDecision)
	}

	if firstPromptOf(idxDir, maraID) {
		t.Fatalf("firstPromptOf(%q) = true, want false for marathon session", maraID)
	}
	if !firstPromptOf(idxDir, "brand-new-turn0-session") {
		t.Fatalf("firstPromptOf(brand-new-turn0-session) = false, want true")
	}

	payload, mErr := json.Marshal(map[string]string{
		"prompt":     "продолжай",
		"session_id": "codex-mara-turn0",
		"cwd":        repoRoot,
	})
	if mErr != nil {
		t.Fatalf("json.Marshal: %v", mErr)
	}
	var buf bytes.Buffer
	if err := runHookPromptMode(idxDir, bytes.NewReader(payload), &buf, false); err != nil {
		t.Fatalf("runHookPromptMode: %v", err)
	}
	var resp sessionStartHookResponse
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &resp); err != nil {
		t.Fatalf("invalid prompt hook JSON %q: %v", buf.String(), err)
	}
	ctx := resp.HookSpecificOutput.AdditionalContext
	for _, want := range []string{"continuing branch feat/marathon-handoff", "distributed lease fencing", "monotonic epoch counter"} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("prompt handoff missing %q:\n%s", want, ctx)
		}
	}
	if strings.Contains(ctx, "MIDDLE_MARATHON_FILLER_TOKEN_350") {
		t.Fatalf("prompt handoff leaked middle marathon filler:\n%s", ctx)
	}

	e := hookDigestBuild(idxDir, repoRoot, nil, false, map[string]time.Time{"other-id": now.Add(-10 * time.Hour)})
	if !strings.Contains(e.Digest, digest.Short(maraID)) || !strings.Contains(e.Digest, "monotonic epoch counter") {
		t.Fatalf("fork-cut digest missing marathon session tail %s:\n%s", digest.Short(maraID), e.Digest)
	}
	if strings.Contains(e.Digest, "MIDDLE_MARATHON_FILLER_TOKEN_350") {
		t.Fatalf("fork-cut digest unexpectedly included middle filler:\n%s", e.Digest)
	}
}
