package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestMCPInstructionsAndOrientEnforceClientProjectScope(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	alphaWork := filepath.Join(tmp, "work", "alpha")
	betaWork := filepath.Join(tmp, "work", "beta")
	gammaWork := filepath.Join(tmp, "work", "gamma")
	for _, w := range []string{alphaWork, betaWork, gammaWork} {
		if err := os.MkdirAll(filepath.Join(w, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Commit a .deja/memory.jsonl entry in alphaWork to verify orientRepoMemory respects client project scope.
	repoMemPath := sources.RepoMemoryPath(alphaWork)
	if err := os.MkdirAll(filepath.Dir(repoMemPath), 0o755); err != nil {
		t.Fatal(err)
	}
	repoEntry := `{"id":"rm-alpha-1","kind":"rule","text":"alpha_repo_memory_rule_3311","date":"2026-11-17"}` + "\n"
	if err := os.WriteFile(repoMemPath, []byte(repoEntry), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create files inside forbidden alphaWork whose basenames match beta's co-change pair;
	// orientCoChangePairs must never walk alphaWork on disk and leak alpha_secret_dir/ into beta's orient output.
	if err := os.MkdirAll(filepath.Join(alphaWork, "alpha_secret_dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"pair_a.go", "pair_b.go"} {
		if err := os.WriteFile(filepath.Join(alphaWork, "alpha_secret_dir", f), []byte("package alpha\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Seed two alpha sessions (with both an alpha-only command and a shared `go test` command),
	// three beta sessions (with beta's own `go test` command and a 3-session co-change file pair),
	// and one dialogue-only gamma session.
	alphaStore := filepath.Join(claudeRoot, "-work-alpha")
	betaStore := filepath.Join(claudeRoot, "-work-beta")
	gammaStore := filepath.Join(claudeRoot, "-work-gamma")
	for _, st := range []string{alphaStore, betaStore, gammaStore} {
		if err := os.MkdirAll(st, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gammaBody := `{"type":"user","sessionId":"sess-gamma-1","timestamp":"2026-11-17T04:00:00Z","message":{"role":"user","content":"gamma dialogue only"}}` + "\n"
	if err := os.WriteFile(filepath.Join(gammaStore, "sess-gamma-1.jsonl"), []byte(gammaBody), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		sid := fmt.Sprintf("sess-alpha-%d", i)
		body := strings.Join([]string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:00:00Z","message":{"role":"user","content":"verify alpha deploy canary_alpha_9911"}}`, sid, i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-11-17T0%d:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-%d","name":"Bash","input":{"command":"./scripts/alpha_recurring_cmd_7711 --strict"}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-%d","is_error":false,"content":"ok"}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-11-17T0%d:03:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-gt-%d","name":"Bash","input":{"command":"go test ./alpha_secret_pkg/..."}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:04:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-gt-%d","is_error":false,"content":"ok"}]}}`, sid, i, i),
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(alphaStore, sid+".jsonl"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 3; i++ {
		sid := fmt.Sprintf("sess-beta-%d", i)
		body := strings.Join([]string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:10:00Z","message":{"role":"user","content":"beta task canary_beta_8822"}}`, sid, i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-11-17T0%d:11:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"btu-a-%d","name":"Edit","input":{"file_path":"pkg/pair_a.go","old_string":"a","new_string":"b"}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:12:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"btu-a-%d","is_error":false,"content":"updated"}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-11-17T0%d:13:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"btu-b-%d","name":"Edit","input":{"file_path":"pkg/pair_b.go","old_string":"a","new_string":"b"}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:14:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"btu-b-%d","is_error":false,"content":"updated"}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-11-17T0%d:15:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"btu-gt-%d","name":"Bash","input":{"command":"go test -v ./beta_allowed_pkg/..."}}]}}`, sid, i, i),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-11-17T0%d:16:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"btu-gt-%d","is_error":false,"content":"ok"}]}}`, sid, i, i),
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(betaStore, sid+".jsonl"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	const (
		alphaProj = "work/alpha"
		betaProj  = "work/beta"
	)

	// Server runs inside alphaWork.
	t.Chdir(alphaWork)
	setMCPClient("")
	t.Cleanup(func() { setMCPClient("") })

	polPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)
	polJSON := `{
	  "require_clients": true,
	  "clients": {
	    "cli": {"read": true, "write": true, "projects": ["*"]},
	    "client-alpha": {"read": true, "write": false, "projects": ["work/alpha"]},
	    "client-beta": {"read": true, "write": false, "projects": ["work/beta"]},
	    "client-denied": {"read": false, "write": false}
	  },
	  "client_tokens": {
	    "client-alpha": "` + sha256HexToken("token-alpha") + `",
	    "client-beta": "` + sha256HexToken("token-beta") + `",
	    "client-denied": "` + sha256HexToken("token-denied") + `"
	  }
	}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	// Unrestricted client ("cli" with projects: ["*"]) allows unindexed live session IDs in orientClientAllowsSession.
	if !orientClientAllowsSession(dir, policy.Load(), "unindexed-live-session") {
		t.Fatal("expected unrestricted cli client to allow unindexed live session ID")
	}

	// 1. Direct mcpInstructions(dir, client) must honor the passed client rather than falling back to "cli".
	t.Setenv(envDejaClientToken, "token-beta")
	if got := mcpInstructions(dir, "client-beta"); strings.Contains(got, "Active project:") || strings.Contains(got, "alpha") {
		t.Errorf("direct mcpInstructions(client-beta) leaked server cwd project: %q", got)
	}
	t.Setenv(envDejaClientToken, "token-alpha")
	if got := mcpInstructions(dir, "client-alpha"); !strings.Contains(got, "Active project:") || !strings.Contains(got, "alpha") {
		t.Errorf("direct mcpInstructions(client-alpha) omitted authorized project trailer: %q", got)
	}
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "claude")
	if got := mcpInstructions(dir, "client-alpha"); strings.Contains(got, "Active project:") {
		t.Errorf("excluded harness leaked into active project trailer: %q", got)
	}
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	t.Setenv(envDejaClientToken, "")

	// 2. HTTP MCP initialize + orient/how under server cwd = alphaWork.
	handler := newMCPHTTPHandler(dir, false, "http-bearer", false, nil)
	extractInstructions := func(reply map[string]any) string {
		res, _ := reply["result"].(map[string]any)
		inst, _ := res["instructions"].(string)
		return inst
	}

	deniedInitCases := []struct {
		name string
		hdrs map[string]string
		body string
	}{
		{
			name: "project-restricted client-beta",
			hdrs: map[string]string{"Authorization": "Bearer http-bearer", "X-Deja-Client": "client-beta", "X-Deja-Client-Token": "token-beta"},
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"client-beta"}}}`,
		},
		{
			name: "read-denied client",
			hdrs: map[string]string{"Authorization": "Bearer http-bearer", "X-Deja-Client": "client-denied", "X-Deja-Client-Token": "token-denied"},
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"client-denied"}}}`,
		},
		{
			name: "missing token for enrolled client-alpha",
			hdrs: map[string]string{"Authorization": "Bearer http-bearer", "X-Deja-Client": "client-alpha"},
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"client-alpha"}}}`,
		},
		{
			name: "wrong token for enrolled client-alpha",
			hdrs: map[string]string{"Authorization": "Bearer http-bearer", "X-Deja-Client": "client-alpha", "X-Deja-Client-Token": "wrong-token"},
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"client-alpha"}}}`,
		},
		{
			name: "unenrolled client",
			hdrs: map[string]string{"Authorization": "Bearer http-bearer"},
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"rogue-client"}}}`,
		},
		{
			name: "anonymous client must not inherit cli scope",
			hdrs: map[string]string{"Authorization": "Bearer http-bearer"},
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		},
	}
	for _, tc := range deniedInitCases {
		rec, reply := serveHTTPHandlerPOST(t, handler, tc.body, tc.hdrs)
		if rec.Code != http.StatusOK || mcpToolIsError(reply) {
			t.Fatalf("%s: initialize failed (%d, %v)", tc.name, rec.Code, reply)
		}
		if inst := extractInstructions(reply); strings.Contains(inst, "Active project:") || strings.Contains(inst, "alpha") {
			t.Errorf("%s: initialize instructions leaked server cwd project: %q", tc.name, inst)
		}
	}

	// Authorized client-alpha receives the active project trailer on initialize and sees its own orient commands + repo memory.
	alphaRec, alphaInit := serveHTTPHandlerPOST(t, handler,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"client-alpha"}}}`,
		map[string]string{"Authorization": "Bearer http-bearer", "X-Deja-Client": "client-alpha", "X-Deja-Client-Token": "token-alpha"},
	)
	if alphaRec.Code != http.StatusOK || !strings.Contains(extractInstructions(alphaInit), "Active project:") {
		t.Fatalf("authorized client-alpha initialize missing active project trailer: %v", alphaInit)
	}
	alphaSID := alphaRec.Header().Get("Mcp-Session-Id")
	_, alphaOrientReply := serveHTTPHandlerPOST(t, handler,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"orient","arguments":{}}}`,
		map[string]string{"Authorization": "Bearer http-bearer", "Mcp-Session-Id": alphaSID, "X-Deja-Client": "client-alpha", "X-Deja-Client-Token": "token-alpha"},
	)
	alphaOrientTxt := vaultReplyText(alphaOrientReply)
	if !strings.Contains(alphaOrientTxt, "alpha_recurring_cmd_7711") || !strings.Contains(alphaOrientTxt, "alpha_repo_memory_rule_3311") {
		t.Fatalf("authorized client-alpha orient omitted in-scope alpha data:\n%s", alphaOrientTxt)
	}

	// 3. Project-restricted client-beta calling orient / how without explicit project (falling back to server howCwd() = alphaWork),
	// passing out-of-scope cwd, or passing/inheriting out-of-scope session_id must not leak project names, commands, repo memory, or deferred packets.
	deferText(dir, deferredKey("sess-alpha-1", ""), "hook-context", "alpha_deferred_secret_5544")
	deferText(dir, deferredKey("sess-beta-1", ""), "hook-context", "beta_deferred_allowed_6622")
	t.Setenv("DEJA_SESSION_ID", "sess-alpha-1")

	betaInitRec, betaInitReply := serveHTTPHandlerPOST(t, handler,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"client-beta"}}}`,
		map[string]string{"Authorization": "Bearer http-bearer", "X-Deja-Client": "client-beta", "X-Deja-Client-Token": "token-beta"},
	)
	if betaInitRec.Code != http.StatusOK || mcpToolIsError(betaInitReply) {
		t.Fatalf("beta init failed: %v", betaInitReply)
	}
	betaSID := betaInitRec.Header().Get("Mcp-Session-Id")
	betaCallHdrs := map[string]string{
		"Authorization":       "Bearer http-bearer",
		"Mcp-Session-Id":      betaSID,
		"X-Deja-Client":       "client-beta",
		"X-Deja-Client-Token": "token-beta",
	}
	for _, callBody := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"orient","arguments":{}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"orient","arguments":{"cwd":%q}}}`, alphaWork),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"orient","arguments":{"cwd":%q}}}`, gammaWork),
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"orient","arguments":{"session_id":"sess-alpha-1"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"orient","arguments":{"session_id":"sess-alpha"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"orient","arguments":{"session_id":"unknown-session-999"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"how","arguments":{"what":"alpha_recurring_cmd_7711"}}}`,
	} {
		_, callReply := serveHTTPHandlerPOST(t, handler, callBody, betaCallHdrs)
		txt := vaultReplyText(callReply)
		if strings.Contains(txt, "alpha") || strings.Contains(txt, "gamma") {
			t.Errorf("client-beta leaked forbidden project data on %s:\n%s", callBody, txt)
		}
	}

	// Shared command (`go test`) recorded in both forbidden server cwd (`work/alpha`) and allowed `work/beta`
	// must widen cleanly to `work/beta` instead of getting blocked by `alpha`'s hidden count in `mcpHow`.
	_, betaSharedHow := serveHTTPHandlerPOST(t, handler,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"how","arguments":{"what":"go test"}}}`,
		betaCallHdrs,
	)
	betaSharedHowTxt := vaultReplyText(betaSharedHow)
	if !strings.Contains(betaSharedHowTxt, "beta_allowed_pkg") || strings.Contains(betaSharedHowTxt, "alpha") {
		t.Errorf("mcpHow failed to widen past forbidden server cwd to client-beta's allowed project:\n%s", betaSharedHowTxt)
	}

	// Allowed session_id under client-beta delivers beta's deferred packet (and orientCoChangePairs does not walk alphaWork's alpha_secret_dir),
	// while alpha's deferred packet remains unconsumed for client-alpha.
	orientTreeCache.Delete(alphaWork)
	orientRepoTreeWalks.Store(0)
	_, betaAllowedOrient := serveHTTPHandlerPOST(t, handler,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"orient","arguments":{"session_id":"sess-beta-1"}}}`,
		betaCallHdrs,
	)
	betaAllowedOrientTxt := vaultReplyText(betaAllowedOrient)
	if !strings.Contains(betaAllowedOrientTxt, "beta_deferred_allowed_6622") {
		t.Errorf("client-beta omitted allowed session deferred packet:\n%s", betaAllowedOrientTxt)
	}
	if walks := orientRepoTreeWalks.Load(); walks != 0 {
		t.Errorf("orientCoChangePairs walked forbidden server cwd %d time(s)", walks)
	}
	if strings.Contains(betaAllowedOrientTxt, "alpha_secret_dir") || !strings.Contains(betaAllowedOrientTxt, "pair_a.go ↔ pair_b.go") {
		t.Errorf("orientCoChangePairs walked forbidden server cwd or missed beta pair:\n%s", betaAllowedOrientTxt)
	}
	_, alphaDeferredOrient := serveHTTPHandlerPOST(t, handler,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"orient","arguments":{"session_id":"sess-alpha-1"}}}`,
		map[string]string{"Authorization": "Bearer http-bearer", "Mcp-Session-Id": alphaSID, "X-Deja-Client": "client-alpha", "X-Deja-Client-Token": "token-alpha"},
	)
	if !strings.Contains(vaultReplyText(alphaDeferredOrient), "alpha_deferred_secret_5544") {
		t.Errorf("client-alpha deferred packet was lost or withheld:\n%s", vaultReplyText(alphaDeferredOrient))
	}
	t.Setenv("DEJA_SESSION_ID", "")

	// And orientDigestBlock / orientRecurringCommands must also withhold alpha commands under client-beta's session.
	sessBeta := newMCPClientSession("s-beta")
	sessBeta.setClientName("client-beta")
	sessBeta.setClientToken("token-beta")
	withMCPClientSession(sessBeta, func() {
		block := orientDigestBlock(dir, alphaWork, []string{alphaProj}, policy.ActivationAuto)
		if strings.Contains(block, "alpha_recurring_cmd_7711") {
			t.Errorf("orientDigestBlock leaked alpha recurring command to client-beta: %q", block)
		}
		if entries := orientRepoMemory(alphaWork, policy.ActivationMCP); len(entries) != 0 {
			t.Errorf("orientRepoMemory leaked alpha repo memory to client-beta: %+v", entries)
		}
	})
	// Anonymous MCP session (empty client name) must not inherit "cli" project scope in orientDigestBlock either.
	polCLIOnly := `{
	  "require_clients": true,
	  "clients": {
	    "cli": {"read": true, "write": true, "projects": ["work/alpha"]},
	    "": {"read": true, "write": false, "projects": ["work/beta"]}
	  }
	}`
	if err := os.WriteFile(polPath, []byte(polCLIOnly), 0o600); err != nil {
		t.Fatal(err)
	}
	sessAnon := newMCPClientSession("s-anon")
	withMCPClientSession(sessAnon, func() {
		block := orientDigestBlock(dir, alphaWork, []string{alphaProj}, policy.ActivationAuto)
		if strings.Contains(block, "alpha_recurring_cmd_7711") {
			t.Errorf("anonymous MCP session inherited cli scope in orientDigestBlock: %q", block)
		}
	})
}
