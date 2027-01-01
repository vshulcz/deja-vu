package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestMCPProtocol2026StdioAndContextSearch(t *testing.T) {
	hermeticEnv(t)

	meta2026 := `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"claude-code","version":"1"}}`
	resp := driveMCPAs(t, false,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping","params":{"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"deja","arguments":{"mode":"orient"},"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":5,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"initialize","params":{"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":8,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":9,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
	)

	discover := resp[0]
	if jsonAtPath(discover, "result", "resultType") != "complete" {
		t.Fatalf("server/discover resultType = %v, want complete (%v)", jsonAtPath(discover, "result", "resultType"), discover)
	}
	rawVers, _ := jsonAtPath(discover, "result", "supportedVersions").([]any)
	var vers []string
	for _, v := range rawVers {
		if s, ok := v.(string); ok {
			vers = append(vers, s)
		}
	}
	for _, want := range []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"} {
		if !slices.Contains(vers, want) {
			t.Errorf("supportedVersions %v missing %q", vers, want)
		}
	}
	if jsonAtPath(discover, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != "deja" {
		t.Errorf("serverInfo name = %v, want deja", jsonAtPath(discover, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name"))
	}
	if instr, _ := jsonAtPath(discover, "result", "instructions").(string); !strings.Contains(instr, "recall") {
		t.Errorf("server/discover instructions missing recall: %q", instr)
	}
	for _, capKey := range []string{"tools", "resources", "prompts"} {
		if jsonAtPath(discover, "result", "capabilities", capKey) == nil {
			t.Errorf("server/discover missing capability %q", capKey)
		}
	}

	for _, idx := range []int{1, 2, 3} {
		if jsonAtPath(resp[idx], "result", "resultType") != "complete" {
			t.Errorf("reply %d missing resultType=complete: %v", idx+1, resp[idx])
		}
		if jsonAtPath(resp[idx], "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != "deja" {
			t.Errorf("reply %d missing serverInfo in _meta: %v", idx+1, resp[idx])
		}
	}

	if code := jsonAtPath(resp[4], "error", "code"); code != float64(-32022) {
		t.Fatalf("unsupported version error code = %v, want -32022 (%v)", code, resp[4])
	}
	if jsonAtPath(resp[4], "error", "data", "requested") != "2099-01-01" {
		t.Errorf("unsupported version requested = %v", jsonAtPath(resp[4], "error", "data", "requested"))
	}
	if sup, _ := jsonAtPath(resp[4], "error", "data", "supported").([]any); len(sup) == 0 {
		t.Errorf("unsupported version missing data.supported: %v", resp[4])
	}

	if code := jsonAtPath(resp[5], "error", "code"); code != float64(-32601) {
		t.Errorf("initialize under 2026-07-28 code = %v, want -32601 (%v)", code, resp[5])
	}
	if got := jsonAtPath(resp[6], "result", "protocolVersion"); got != "2025-11-25" {
		t.Errorf("default legacy initialize protocolVersion = %v, want 2025-11-25", got)
	}
	if got := jsonAtPath(resp[7], "result", "protocolVersion"); got != "2024-11-05" {
		t.Errorf("2024-11-05 legacy initialize echoed %v", got)
	}
	if got := jsonAtPath(resp[8], "result", "protocolVersion"); got != "2025-06-18" {
		t.Errorf("2025-06-18 legacy initialize echoed %v", got)
	}

	// Context-search profile surface.
	ctxResp := driveMCPAs(t, true,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":`+meta2026+`}}`,
		`{"jsonrpc":"2.0","id":3,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01"}}}`,
	)
	if jsonAtPath(ctxResp[0], "result", "resultType") != "complete" ||
		jsonAtPath(ctxResp[0], "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != contextSearchServerName {
		t.Fatalf("context-search discover = %v", ctxResp[0])
	}
	if caps, _ := jsonAtPath(ctxResp[0], "result", "capabilities").(map[string]any); len(caps) != 1 || caps["tools"] == nil {
		t.Errorf("context-search capabilities = %v, want tools only", caps)
	}
	if jsonAtPath(ctxResp[1], "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != contextSearchServerName {
		t.Errorf("context-search tools/list missing serverInfo: %v", ctxResp[1])
	}
	if code := jsonAtPath(ctxResp[2], "error", "code"); code != float64(-32022) {
		t.Errorf("context-search unsupported version code = %v, want -32022", code)
	}
}

func TestMCPProtocol2026PerRequestMetaIsolation(t *testing.T) {
	root := hermeticEnv(t)
	dirA := filepath.Join(root, "repo-a")
	dirB := filepath.Join(root, "repo-b")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	base := newMCPClientSession("")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			name := "codex"
			cwd := dirA
			tok := "tok-a"
			if n%2 == 1 {
				name = "claude-code"
				cwd = dirB
				tok = "tok-b"
			}
			params, _ := json.Marshal(map[string]any{
				"_meta": map[string]any{
					"io.modelcontextprotocol/protocolVersion": "2026-07-28",
					"io.modelcontextprotocol/clientInfo":      map[string]any{"name": name, "version": "1"},
					"dejaCwd":                                 cwd,
					"clientToken":                             tok,
				},
			})
			meta, _ := parseMCPRequestMeta(params)
			derived := deriveRequestMCPSession(base, meta)
			if derived.clientName() != name {
				t.Errorf("derived clientName = %q, want %q", derived.clientName(), name)
			}
			if mcpWorkingDirFor(derived) != filepath.Clean(cwd) {
				t.Errorf("derived cwd = %q, want %q", mcpWorkingDirFor(derived), filepath.Clean(cwd))
			}
			if derived.tokenValue() != tok {
				t.Errorf("derived token = %q, want %q", derived.tokenValue(), tok)
			}
			// Sharing disclaimer state delegates to the base session.
			_ = derived.claimCompactDisclaimer(t.TempDir(), false)
		}(i)
	}
	wg.Wait()
	if base.clientName() != "" || base.tokenValue() != "" || mcpWorkingDirFor(base) != "" {
		t.Fatalf("stateless per-request meta mutated base session: name=%q tok=%q cwd=%q",
			base.clientName(), base.tokenValue(), mcpWorkingDirFor(base))
	}

	// An X-Deja-Client / header-token bound session keeps its bound identity.
	bound := newMCPClientSession("")
	bound.setClientName("locked-client")
	bound.setHeaderClientToken("locked-token")
	params, _ := json.Marshal(map[string]any{
		"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion": "2026-07-28",
			"io.modelcontextprotocol/clientInfo":      map[string]any{"name": "spoofed"},
			"clientToken":                             "spoofed-tok",
		},
	})
	meta, _ := parseMCPRequestMeta(params)
	derived := deriveRequestMCPSession(bound, meta)
	if derived.clientName() != "locked-client" || derived.tokenValue() != "locked-token" {
		t.Fatalf("meta overrode bound identity: name=%q tok=%q", derived.clientName(), derived.tokenValue())
	}
}

func TestMCPProtocol2026StreamableHTTP(t *testing.T) {
	hermeticEnv(t)
	dir := t.TempDir()
	h := newMCPHTTPHandler(dir, false, "secret", false, nil)

	post := func(body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8788/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("invalid json response (%d): %s (%v)", rec.Code, rec.Body.String(), err)
		}
		return out
	}

	meta2026 := `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"probe","version":"1"}}`
	hdr2026 := map[string]string{"MCP-Protocol-Version": "2026-07-28"}

	// 1. server/discover succeeds with 200 OK and no Mcp-Session-Id.
	discRec := post(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+meta2026+`}}`, hdr2026)
	if discRec.Code != http.StatusOK {
		t.Fatalf("server/discover status = %d, body = %s", discRec.Code, discRec.Body.String())
	}
	if sid := discRec.Header().Get("Mcp-Session-Id"); sid != "" {
		t.Fatalf("stateless server/discover returned Mcp-Session-Id=%q", sid)
	}
	disc := decode(discRec)
	if jsonAtPath(disc, "result", "resultType") != "complete" ||
		jsonAtPath(disc, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != "deja" {
		t.Fatalf("unexpected DiscoverResult: %v", disc)
	}

	// 2. Sessionless tools/list and tools/call succeed with result._meta serverInfo.
	listRec := post(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":`+meta2026+`}}`, hdr2026)
	if listRec.Code != http.StatusOK || listRec.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("stateless tools/list status=%d sid=%q body=%s", listRec.Code, listRec.Header().Get("Mcp-Session-Id"), listRec.Body.String())
	}
	list := decode(listRec)
	if jsonAtPath(list, "result", "resultType") != "complete" ||
		jsonAtPath(list, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != "deja" {
		t.Fatalf("unexpected stateless tools/list: %v", list)
	}

	callRec := post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"deja","arguments":{"mode":"orient"},"_meta":`+meta2026+`}}`, hdr2026)
	if callRec.Code != http.StatusOK || callRec.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("stateless tools/call status=%d sid=%q body=%s", callRec.Code, callRec.Header().Get("Mcp-Session-Id"), callRec.Body.String())
	}
	call := decode(callRec)
	if jsonAtPath(call, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != "deja" {
		t.Fatalf("unexpected stateless tools/call: %v", call)
	}

	// 3. HeaderMismatch -> HTTP 400 + -32020.
	mismatchCases := []struct {
		name    string
		body    string
		headers map[string]string
	}{
		{
			name:    "header differs from body",
			body:    `{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":` + meta2026 + `}}`,
			headers: map[string]string{"MCP-Protocol-Version": "2025-11-25"},
		},
		{
			name:    "missing header with _meta version",
			body:    `{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"_meta":` + meta2026 + `}}`,
			headers: nil,
		},
		{
			name:    "2026-07-28 header without _meta version",
			body:    `{"jsonrpc":"2.0","id":6,"method":"tools/list","params":{}}`,
			headers: hdr2026,
		},
		{
			name:    "Mcp-Method mismatch",
			body:    `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"deja","arguments":{"mode":"orient"},"_meta":` + meta2026 + `}}`,
			headers: map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"},
		},
		{
			name:    "non-string _meta protocolVersion",
			body:    `{"jsonrpc":"2.0","id":8,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":123}}}`,
			headers: hdr2026,
		},
	}
	for _, tc := range mismatchCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(tc.body, tc.headers)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
			got := decode(rec)
			if jsonAtPath(got, "error", "code") != float64(-32020) {
				t.Fatalf("error code = %v, want -32020 (%v)", jsonAtPath(got, "error", "code"), got)
			}
		})
	}

	// 4. Unsupported protocol version -> HTTP 400 + -32022 + data.supported.
	for _, tc := range []struct {
		name    string
		body    string
		headers map[string]string
	}{
		{
			name:    "matching unknown version",
			body:    `{"jsonrpc":"2.0","id":9,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01"}}}`,
			headers: map[string]string{"MCP-Protocol-Version": "2099-01-01"},
		},
		{
			name:    "unknown header only",
			body:    `{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`,
			headers: map[string]string{"MCP-Protocol-Version": "2099-01-01"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(tc.body, tc.headers)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
			got := decode(rec)
			if jsonAtPath(got, "error", "code") != float64(-32022) {
				t.Fatalf("error code = %v, want -32022 (%v)", jsonAtPath(got, "error", "code"), got)
			}
			sup, _ := jsonAtPath(got, "error", "data", "supported").([]any)
			if len(sup) == 0 {
				t.Fatalf("missing data.supported: %v", got)
			}
		})
	}

	// 5. Unknown method (and initialize under 2026-07-28) -> HTTP 404 + -32601.
	for _, tc := range []struct {
		name    string
		body    string
		headers map[string]string
	}{
		{
			name:    "unknown method modern",
			body:    `{"jsonrpc":"2.0","id":11,"method":"unknown/method","params":{"_meta":` + meta2026 + `}}`,
			headers: hdr2026,
		},
		{
			name:    "unknown method legacy",
			body:    `{"jsonrpc":"2.0","id":12,"method":"unknown/method"}`,
			headers: nil,
		},
		{
			name:    "initialize under 2026-07-28",
			body:    `{"jsonrpc":"2.0","id":13,"method":"initialize","params":{"_meta":` + meta2026 + `}}`,
			headers: hdr2026,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(tc.body, tc.headers)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
			}
			if sid := rec.Header().Get("Mcp-Session-Id"); sid != "" {
				t.Fatalf("unexpected Mcp-Session-Id=%q", sid)
			}
			got := decode(rec)
			if jsonAtPath(got, "error", "code") != float64(-32601) {
				t.Fatalf("error code = %v, want -32601 (%v)", jsonAtPath(got, "error", "code"), got)
			}
		})
	}

	// 6. Legacy initialize mints session and accepts MCP-Protocol-Version: 2025-11-25 follow-up.
	initRec := post(`{"jsonrpc":"2.0","id":14,"method":"initialize","params":{"clientInfo":{"name":"legacy"}}}`, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("legacy initialize status = %d body = %s", initRec.Code, initRec.Body.String())
	}
	sessID := initRec.Header().Get("Mcp-Session-Id")
	if sessID == "" {
		t.Fatal("legacy initialize did not mint Mcp-Session-Id")
	}
	initJSON := decode(initRec)
	if got := jsonAtPath(initJSON, "result", "protocolVersion"); got != "2025-11-25" {
		t.Fatalf("legacy initialize protocolVersion = %v, want 2025-11-25", got)
	}
	followRec := post(`{"jsonrpc":"2.0","id":15,"method":"tools/list"}`, map[string]string{
		"Mcp-Session-Id":       sessID,
		"MCP-Protocol-Version": "2025-11-25",
	})
	if followRec.Code != http.StatusOK {
		t.Fatalf("legacy follow-up status = %d body = %s", followRec.Code, followRec.Body.String())
	}

	// 7. Context-search HTTP handler serves server/discover with tools-only capability.
	ctxH := newMCPHTTPHandler(dir, true, "", false, nil)
	ctxReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8788/mcp",
		bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+meta2026+`}}`))
	ctxReq.Header.Set("Content-Type", "application/json")
	ctxReq.Header.Set("MCP-Protocol-Version", "2026-07-28")
	ctxRec := httptest.NewRecorder()
	ctxH.ServeHTTP(ctxRec, ctxReq)
	if ctxRec.Code != http.StatusOK {
		t.Fatalf("context-search HTTP discover status = %d body = %s", ctxRec.Code, ctxRec.Body.String())
	}
	ctxDisc := decode(ctxRec)
	if jsonAtPath(ctxDisc, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name") != contextSearchServerName {
		t.Fatalf("context-search HTTP discover serverInfo = %v", ctxDisc)
	}
}

func TestMCPProtocol2026WrapResultPreservesExistingMeta(t *testing.T) {
	orig := map[string]any{
		"content": []map[string]string{{"type": "text", "text": "ok"}},
		"_meta":   map[string]any{"custom": "keep"},
	}
	wrapped, ok := wrapModernMCPResult(orig, "deja", "tools/call").(map[string]any)
	if !ok {
		t.Fatalf("wrapped type = %T", wrapped)
	}
	if _, mutated := orig["resultType"]; mutated {
		t.Fatal("wrapModernMCPResult mutated original map")
	}
	if wrapped["resultType"] != "complete" {
		t.Fatalf("resultType = %v, want complete", wrapped["resultType"])
	}
	meta, _ := wrapped["_meta"].(map[string]any)
	if meta["custom"] != "keep" {
		t.Fatalf("lost existing _meta key: %v", meta)
	}
	if info, _ := meta["io.modelcontextprotocol/serverInfo"].(map[string]any); info["name"] != "deja" {
		t.Fatalf("missing serverInfo: %v", meta)
	}
}
