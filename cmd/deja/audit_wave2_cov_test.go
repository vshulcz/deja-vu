package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestShellCommandStrippingAndReadOnlyBranches(t *testing.T) {
	if got := stripCommandInlineBodies(""); got != "" {
		t.Errorf("stripCommandInlineBodies(\"\") = %q, want empty", got)
	}
	if got := stripCommandInlineBodies(" ; "); got != " ; " {
		t.Errorf("stripCommandInlineBodies(\" ; \") = %q, want unchanged", got)
	}
	if got := stripCommandInlineBodies("FOO=1 env"); got != "FOO=1 env" {
		t.Errorf("wrapper-only stripCommandInlineBodies = %q, want FOO=1 env", got)
	}

	wrapped := `FOO=1 sudo timeout 5s python3 -c "print('secret.go')" --command="open('other.go')"`
	stripped := stripCommandInlineBodies(wrapped)
	if strings.Contains(stripped, "secret.go") || strings.Contains(stripped, "other.go") {
		t.Errorf("wrapped inline body leaked file refs: %q", stripped)
	}
	if !strings.Contains(stripped, "--command=") {
		t.Errorf("expected --command= placeholder in %q", stripped)
	}

	toks := splitShellTokens(`echo \a "hi\"there" 'single'`)
	if len(toks) != 4 || toks[1] != `\a` || toks[2] != `"hi\"there"` {
		t.Errorf("splitShellTokens unexpected result: %#v", toks)
	}

	if isReadOnlyShellCommand("") || isReadOnlyShellCommand(" ; ") {
		t.Error("expected empty commands not to count as read-only")
	}
	if isReadOnlyShellCommand("git status > out.txt") {
		t.Error("expected single > file redirect to be rejected as read-only")
	}
	if isReadOnlyShellCommand("git status >> out.txt") {
		t.Error("expected append >> file redirect to be rejected as read-only")
	}
	if !isReadOnlyShellCommand(`git status >/dev/null 2>&1`) {
		t.Error("expected >/dev/null 2>&1 to stay read-only")
	}
	if !isReadOnlyShellCommand(`git log -S "a\"b>c" \>x`) {
		t.Error("expected quoted and escaped > not to count as redirect")
	}

	if isEditOnlyRepoMemoryRule("   ") {
		t.Error("expected whitespace repo rule to be false")
	}
	if !isEditOnlyRepoMemoryRule("Never edit generated docs by hand.") {
		t.Error("expected edit-only repo rule phrase to match")
	}

	segs := splitCommandSegments(`echo "a\"b" || echo c |& cat`)
	if len(segs) != 3 {
		t.Errorf("splitCommandSegments len = %d (%#v), want 3", len(segs), segs)
	}

	hd := "echo \"q\\\"x\" \\a < in <<< \"here\" <<-\\EOF ; echo ok\n\tignored line\n\tEOF\necho after"
	strippedHD := stripCommandHeredocs(hd)
	if strings.Contains(strippedHD, "ignored line") || !strings.Contains(strippedHD, "echo after") {
		t.Errorf("stripCommandHeredocs unexpected output: %q", strippedHD)
	}
	hdSemi := "cat <<'END' ; echo same-line\nbody\nEND\n"
	if got := stripCommandHeredocs(hdSemi); strings.Contains(got, "body") {
		t.Errorf("stripCommandHeredocs delimiter before semicolon failed: %q", got)
	}
}

func TestShellLayerAndSyncCLIEdgeBranches(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := index.DefaultDir()

	var stdout, stderr bytes.Buffer
	if err := runShell(dir, []string{"-l"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "requires -c") {
		t.Errorf("runShell -l err = %v, want requires -c error", err)
	}
	if !isCmdExe("cmd.exe") || !isCmdExe("/bin/cmd.exe") || !isCmdExe("cmd") || isCmdExe("/bin/sh") {
		t.Error("isCmdExe classification mismatch")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !isSelfShell("deja") || !isSelfShell(exe) || isSelfShell("sh") {
		t.Errorf("isSelfShell unexpected results for exe=%q", exe)
	}
	sym := filepath.Join(tmp, "my-shell")
	if lerr := os.Symlink(exe, sym); lerr == nil && !isSelfShell(sym) {
		t.Errorf("isSelfShell(symlink to self) = false, want true")
	}

	if serr := runSync(dir, []string{"ack", "a", "b"}); serr == nil || !strings.Contains(serr.Error(), "unexpected argument") {
		t.Errorf("sync ack extra arg err = %v", serr)
	}
	if serr := runSync(dir, []string{"ack", "   "}); serr == nil || !strings.Contains(serr.Error(), "needs a directory") {
		t.Errorf("sync ack blank dir err = %v", serr)
	}
	// A directory never starts with a flag character; before #6399, "--full" was
	// passed to CommitExportReceipt as a path and the command exited 0 silently
	if serr := runSync(dir, []string{"ack", "--full"}); serr == nil || !strings.Contains(serr.Error(), `unknown flag "--full"`) {
		t.Errorf("sync ack flag arg err = %v", serr)
	}
	// Same for a host: before #6399 it surfaced as "deja does not know a machine called --full"
	if serr := runSync(dir, []string{"forget", "--full"}); serr == nil || !strings.Contains(serr.Error(), `unknown flag "--full"`) {
		t.Errorf("sync forget flag arg err = %v", serr)
	}
	// A flag combined with a target hits the length check first without the
	// scan-before-count order: both orders must report the unknown flag (#6399 review)
	if serr := runSync(dir, []string{"ack", "--full", dir}); serr == nil || !strings.Contains(serr.Error(), `unknown flag "--full"`) {
		t.Errorf("sync ack flag-before-dir err = %v", serr)
	}
	if serr := runSync(dir, []string{"ack", dir, "--full"}); serr == nil || !strings.Contains(serr.Error(), `unknown flag "--full"`) {
		t.Errorf("sync ack flag-after-dir err = %v", serr)
	}
	if serr := runSync(dir, []string{"forget", "--full", "host"}); serr == nil || !strings.Contains(serr.Error(), `unknown flag "--full"`) {
		t.Errorf("sync forget flag-before-host err = %v", serr)
	}
	if serr := runSync(dir, []string{"forget", "host", "--full"}); serr == nil || !strings.Contains(serr.Error(), `unknown flag "--full"`) {
		t.Errorf("sync forget flag-after-host err = %v", serr)
	}
	if serr := runSync(dir, []string{"ack", t.TempDir()}); serr != nil {
		t.Errorf("sync ack clean dir err = %v", serr)
	}
	if serr := runSync(dir, []string{"export", "--defer-watermark", "--full", filepath.Join(tmp, "sync-out")}); serr != nil {
		t.Errorf("sync export --defer-watermark --full err = %v", serr)
	}
}

func TestMCPHTTPSessionAndHeaderEdgeBranches(t *testing.T) {
	hermeticEnv(t)

	store := newMCPHTTPSessionStore()
	if sess, ok := store.get(""); ok || sess != nil {
		t.Errorf("store.get(\"\") = (%v, %v), want (nil, false)", sess, ok)
	}
	store.set(nil)
	if store.delete("") || store.delete("missing") {
		t.Error("store.delete expected false on empty and missing IDs")
	}

	h := newMCPHTTPHandler(index.DefaultDir(), false, "", false, nil)
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`

	rec, _ := serveHTTPHandlerPOST(t, h, initBody, map[string]string{"X-Deja-Client": "bad\x01client"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid X-Deja-Client status = %d, want 400", rec.Code)
	}
	rec, _ = serveHTTPHandlerPOST(t, h, initBody, map[string]string{"X-Deja-Client-Token": "bad\x01tok"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid X-Deja-Client-Token status = %d, want 400", rec.Code)
	}

	initRec, _ := serveHTTPHandlerPOST(t, h, initBody, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, want 200", initRec.Code)
	}
	sessID := initRec.Header().Get("Mcp-Session-Id")
	if sessID == "" {
		t.Fatal("missing Mcp-Session-Id header")
	}

	adoptRec, _ := serveHTTPHandlerPOST(t, h, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{
		"Mcp-Session-Id":      sessID,
		"X-Deja-Client-Token": "tok-alpha",
	})
	if adoptRec.Code != http.StatusOK {
		t.Errorf("existing session token adopt status = %d, want 200", adoptRec.Code)
	}

	mismatchRec, _ := serveHTTPHandlerPOST(t, h, `{"jsonrpc":"2.0","id":3,"method":"ping"}`, map[string]string{
		"Mcp-Session-Id":      sessID,
		"X-Deja-Client-Token": "tok-wrong",
	})
	if mismatchRec.Code != http.StatusForbidden {
		t.Errorf("mismatched X-Deja-Client-Token status = %d, want 403", mismatchRec.Code)
	}
}

func TestMCPReadModesAndCLIEdgeBranches(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := index.DefaultDir()

	// 1. Validation & ensure errors across wip, review, and origin.
	for _, fn := range []struct {
		name string
		call func(string, string, json.RawMessage) (string, int, error)
	}{
		{"wip", mcpWip},
		{"review", mcpReview},
		{"origin", mcpOrigin},
	} {
		if _, _, err := fn.call(dir, "deja", json.RawMessage("{")); err == nil {
			t.Errorf("%s accepted invalid JSON args", fn.name)
		}
		if _, _, err := fn.call(dir, "deja", json.RawMessage(`{"harness":"bogus-harness"}`)); err == nil {
			t.Errorf("%s accepted invalid harness", fn.name)
		}
	}
	for _, raw := range []string{`{"limit":-1}`, `{"limit":99999}`} {
		if _, _, err := mcpReview(dir, "deja", json.RawMessage(raw)); err == nil {
			t.Errorf("mcpReview accepted out-of-range limit %s", raw)
		}
		if _, _, err := mcpOrigin(dir, "deja", json.RawMessage(raw)); err == nil {
			t.Errorf("mcpOrigin accepted out-of-range limit %s", raw)
		}
	}

	badIndexFile := filepath.Join(tmp, "bad-index")
	if err := os.WriteFile(badIndexFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mcpWip(badIndexFile, "deja", json.RawMessage(`{}`)); err == nil {
		t.Error("mcpWip accepted regular file as index dir")
	}
	if _, err := wipSessionFor(badIndexFile, "", "", policy.ActivationMCP); err == nil {
		t.Error("wipSessionFor accepted regular file as index dir")
	}

	// 2. Non-git directory branches + empty index hint.
	nonGit := t.TempDir()
	t.Chdir(nonGit)
	if out, _, err := mcpWip(dir, "deja", json.RawMessage(`{}`)); err != nil || !strings.Contains(out, "no indexed") && !strings.Contains(out, "empty") && !strings.Contains(out, "deja") {
		t.Logf("empty index mcpWip: out=%q err=%v", out, err)
	}
	if _, _, err := mcpReview(dir, "deja", json.RawMessage(`{}`)); err == nil {
		t.Error("mcpReview in non-git dir unexpectedly succeeded")
	}
	if _, _, err := mcpOrigin(dir, "deja", json.RawMessage(`{}`)); err == nil {
		t.Error("mcpOrigin in non-git dir unexpectedly succeeded")
	}
	if _, _, _, err := collectOrigin(dir, originOptions{Harness: "bogus"}, policy.ActivationSearch, nil); err == nil {
		t.Error("collectOrigin accepted invalid harness")
	}
	if _, err := collectReview(dir, reviewOptions{Harness: "bogus"}, policy.ActivationSearch, nil); err == nil {
		t.Error("collectReview accepted invalid harness")
	}

	// 3. Real git repo with a session in an unrelated project (non-empty index, zero local hits).
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		c := exec.CommandContext(t.Context(), "git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")
	t.Chdir(repo)

	otherProj := filepath.Join(tmp, "other-proj")
	otherSess := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-tmp-other-proj", "sess-other.jsonl")
	writeClaudeFixture(t, otherSess, "sess-other", []string{
		fixtureRow("sess-other", "user", "2026-04-01T10:00:00Z", otherProj, "work on other project"),
		fixtureRow("sess-other", "assistant", "2026-04-01T10:01:00Z", otherProj, "done with other project"),
	})
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	if out, n, err := mcpWip(dir, "deja", json.RawMessage(`{}`)); err != nil || n != 0 || !strings.Contains(out, "no session in this project") {
		t.Errorf("mcpWip different project = (%q, %d, %v)", out, n, err)
	}
	if res, err := wipSessionFor(dir, filepath.Base(otherProj), "codex", policy.ActivationMCP); err != nil || res.Found {
		t.Errorf("wipSessionFor harness mismatch = (%+v, %v), want not found", res.Found, err)
	}

	if out, n, err := mcpReview(dir, "deja", json.RawMessage(`{}`)); err != nil || n != 0 || out == "" {
		t.Errorf("mcpReview clean repo = (%q, %d, %v)", out, n, err)
	}
	if out, n, err := mcpOrigin(dir, "deja", json.RawMessage(`{}`)); err != nil || n != 0 || out == "" {
		t.Errorf("mcpOrigin unmatched commit = (%q, %d, %v)", out, n, err)
	}
	var revBuf bytes.Buffer
	if err := runReview(dir, []string{"--json", "HEAD..HEAD"}, &revBuf); err != nil {
		t.Errorf("runReview --json empty range err = %v", err)
	}
	if !strings.Contains(revBuf.String(), `"changed_files": []`) {
		t.Errorf("runReview --json output missing empty changed_files: %s", revBuf.String())
	}

	boom := errors.New("ensure boom")
	if _, _, _, err := collectOrigin(dir, originOptions{Limit: 0}, policy.ActivationSearch, func(string, string) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("collectOrigin ensureFn err = %v, want boom", err)
	}
	if _, err := collectReview(dir, reviewOptions{Limit: 0}, policy.ActivationSearch, func(string, string) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("collectReview ensureFn err = %v, want boom", err)
	}

	// 4. Ignored session note path in mcpWip when policy ignores everything.
	repoSess := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), nonAlnum.ReplaceAllString(repo, "-"), "sess-repo.jsonl")
	writeClaudeFixture(t, repoSess, "sess-repo", []string{
		fixtureRow("sess-repo", "user", "2026-04-02T10:00:00Z", repo, "fix repo queue"),
		fixtureRow("sess-repo", "assistant", "2026-04-02T10:01:00Z", repo, "settled queue fix"),
	})
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(tmp, "cfg", "deja")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	if err := os.WriteFile(filepath.Join(cfgDir, "policy.json"), []byte(`{"ignore":["*"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ignoredOut, n, err := mcpWip(dir, "deja", json.RawMessage(`{}`))
	if err != nil || n != 0 || !strings.Contains(ignoredOut, "deja") {
		t.Errorf("mcpWip ignored session = (%q, %d, %v)", ignoredOut, n, err)
	}
}
