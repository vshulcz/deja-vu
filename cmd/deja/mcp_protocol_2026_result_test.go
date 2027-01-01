package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// mcp2026StrictMeta is the per-request _meta a 2026-07-28 client sends. The
// MCP Python SDK validates every complete result of a cacheable method as
// CacheableResult, where ttlMs and cacheScope are required, and parks a server
// whose tools/list lacks them.
const mcp2026StrictMeta = `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"strict-client","version":"1"}}`

// mcp2026Call is a tools/call from that client.
func mcp2026Call(id int, args string) string {
	return `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"deja","arguments":` + args + `,"_meta":` + mcp2026StrictMeta + `}}`
}

// checkMCP2026Result holds a reply to the shape a strict 2026-07-28 client
// accepts from server: no error, resultType, the server's info in _meta, and
// the caching hints when the method is cacheable and only then.
func checkMCP2026Result(t *testing.T, server, label string, reply map[string]any, cacheable bool) {
	t.Helper()
	if jsonAtPath(reply, "error") != nil {
		t.Fatalf("%s failed: %v", label, reply)
	}
	if got := jsonAtPath(reply, "result", "resultType"); got != "complete" {
		t.Errorf("%s resultType = %v, want complete: %v", label, got, reply)
	}
	if got := jsonAtPath(reply, "result", "_meta", mcpMetaServerInfo, "name"); got != server {
		t.Errorf("%s serverInfo name = %v, want %s: %v", label, got, server, reply)
	}
	if got := jsonAtPath(reply, "result", "ttlMs"); (got == float64(0)) != cacheable {
		t.Errorf("%s ttlMs = %v, cacheable=%t: %v", label, got, cacheable, reply)
	}
	if got := jsonAtPath(reply, "result", "cacheScope"); (got == mcpCacheScope) != cacheable {
		t.Errorf("%s cacheScope = %v, cacheable=%t: %v", label, got, cacheable, reply)
	}
}

// checkMCPLegacyResult holds a reply to the shape earlier versions define:
// none of the fields 2026-07-28 added.
func checkMCPLegacyResult(t *testing.T, label string, reply map[string]any) {
	t.Helper()
	for _, field := range []string{"resultType", "ttlMs", "cacheScope"} {
		if got := jsonAtPath(reply, "result", field); got != nil {
			t.Errorf("legacy %s carries %s=%v: %v", label, field, got, reply)
		}
	}
}

func TestMCPProtocol2026CacheableResultsCarryCachingHints(t *testing.T) {
	hermeticEnv(t)

	resp := driveMCPAs(t, false,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":3,"method":"prompts/list","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/list","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/templates/list","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":6,"method":"ping","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		mcp2026Call(7, `{"mode":"orient"}`),
		`{"jsonrpc":"2.0","id":8,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"legacy"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`,
	)
	for i, method := range []string{"server/discover", "tools/list", "prompts/list", "resources/list", "resources/templates/list"} {
		checkMCP2026Result(t, "deja", method, resp[i], true)
	}
	for i, method := range []string{"ping", "tools/call"} {
		checkMCP2026Result(t, "deja", method, resp[5+i], false)
	}
	// A legacy answer keeps the shape its protocol version defines.
	for i, method := range []string{"initialize", "tools/list"} {
		checkMCPLegacyResult(t, method, resp[7+i])
	}

	ctxResp := driveMCPAs(t, true,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":`+mcp2026StrictMeta+`}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"context_search","arguments":{"query":"x"},"_meta":`+mcp2026StrictMeta+`}}`,
	)
	for i, method := range []string{"server/discover", "tools/list"} {
		checkMCP2026Result(t, contextSearchServerName, "context-search "+method, ctxResp[i], true)
	}
	checkMCP2026Result(t, contextSearchServerName, "context-search tools/call", ctxResp[2], false)
}

func TestMCPProtocol2026StreamableHTTPCacheableResultsCarryCachingHints(t *testing.T) {
	hermeticEnv(t)
	h := newMCPHTTPHandler(t.TempDir(), false, "secret", false, nil)
	for _, method := range []string{"server/discover", "tools/list"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8788/mcp",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":{"_meta":`+mcp2026StrictMeta+`}}`))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2026-07-28")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var got map[string]any
		if json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: invalid json response (%d): %s", method, rec.Code, rec.Body.String())
		}
		checkMCP2026Result(t, "deja", "HTTP "+method, got, true)
	}
}

// server/discover exists only in 2026-07-28: a probe that names no version is
// answered with that version's complete shape all the same.
func TestMCPProtocol2026VersionlessDiscoverIsComplete(t *testing.T) {
	hermeticEnv(t)
	resp := driveMCP(t, `{"jsonrpc":"2.0","id":1,"method":"server/discover"}`)
	checkMCP2026Result(t, "deja", "versionless server/discover", resp[0], true)
}

// resources/read needs an indexed session to answer, so its hints are held
// where every cacheable method gets them.
func TestMCPProtocol2026WrapResultAddsCachingHintsPerMethod(t *testing.T) {
	orig := map[string]any{
		"contents": []map[string]string{{"uri": "deja://session/claude:abc", "mimeType": "text/markdown", "text": "ok"}},
		"_meta":    map[string]any{"custom": "keep"},
	}
	wrapped := typedOrFatal[map[string]any](t, wrapModernMCPResult(orig, "deja", "resources/read"))
	if wrapped["ttlMs"] != 0 || wrapped["cacheScope"] != "private" {
		t.Fatalf("resources/read hints = %v/%v, want 0/private: %v", wrapped["ttlMs"], wrapped["cacheScope"], wrapped)
	}
	if _, mutated := orig["ttlMs"]; mutated {
		t.Fatal("wrapModernMCPResult mutated original map")
	}
	if meta, _ := wrapped["_meta"].(map[string]any); meta["custom"] != "keep" {
		t.Fatalf("lost existing _meta key: %v", wrapped["_meta"])
	}

	plain := typedOrFatal[map[string]any](t, wrapModernMCPResult(map[string]any{"content": []any{}}, "deja", "tools/call"))
	if plain["resultType"] != "complete" || plain["ttlMs"] != nil || plain["cacheScope"] != nil {
		t.Fatalf("tools/call is not cacheable: %v", plain)
	}

	discover := mcpDiscoverResult(map[string]any{"tools": map[string]any{}}, "", "deja")
	if discover["ttlMs"] != 0 || discover["cacheScope"] != "private" || discover["resultType"] != "complete" {
		t.Fatalf("mcpDiscoverResult = %v", discover)
	}

	// modernMCPResult reads the version off the request it is given.
	modern := typedOrFatal[map[string]any](t, modernMCPResult(
		rpcRequest{Method: "tools/list", Params: json.RawMessage(`{"_meta":` + mcp2026StrictMeta + `}`)}, map[string]any{"tools": []any{}}, "deja"))
	if modern["resultType"] != "complete" || modern["ttlMs"] != 0 || modern["cacheScope"] != "private" {
		t.Fatalf("modern tools/list = %v", modern)
	}
	legacy := typedOrFatal[map[string]any](t, modernMCPResult(
		rpcRequest{Method: "tools/list", Params: json.RawMessage(`{"name":"deja"}`)}, map[string]any{"tools": []any{}}, "deja"))
	for _, field := range []string{"resultType", "ttlMs", "cacheScope", "_meta"} {
		if _, ok := legacy[field]; ok {
			t.Errorf("legacy tools/list gained %s: %v", field, legacy)
		}
	}
}

// The overdue note is written by the dispatch, never by the handler, and a
// kept answer comes back through the dispatch too: a strict 2026-07-28 client
// validates each of those replies and refuses one without resultType.
func TestMCPProtocol2026OverdueAndKeptRepliesCarryResultFields(t *testing.T) {
	hermeticEnv(t)
	h := &servedHandler{served: map[string]int{"wal checkpoint": 1}}
	h.install(t)
	setDeadline(t, 50*time.Millisecond)
	s := openMCPSession(t, t.TempDir())
	defer s.close()
	call := func(id int, q string) {
		s.send(mcp2026Call(id, `{"mode":"recall","query":"`+q+`"}`))
	}
	settle := func(q string) {
		t.Helper()
		close(h.gate(q))
		select {
		case <-h.done:
		case <-time.After(2 * time.Minute):
			t.Fatalf("%s never finished", q)
		}
		// The answer is kept under the lock the reply loop also takes.
		time.Sleep(100 * time.Millisecond)
	}

	// The note, to the call that is still running.
	call(1, "wal checkpoint")
	got := s.next(2 * time.Minute)
	if txt := replyText(got); !strings.Contains(txt, "has not finished") {
		t.Fatalf("deadline note = %q", txt)
	}
	checkMCP2026Result(t, "deja", "overdue note", got, false)
	settle("wal checkpoint")

	// The note to another slow call carries the first call's kept answer, and
	// keeps its own fields under it.
	call(2, "tide table")
	got = s.next(2 * time.Minute)
	if txt := replyText(got); !strings.HasPrefix(txt, `deja: earlier answer for recall "wal checkpoint"`) || !strings.Contains(txt, "has not finished") {
		t.Fatalf("the 2026 wait note should carry the late answer, got %q", txt)
	}
	checkMCP2026Result(t, "deja", "overdue note with a late answer", got, false)
	settle("tide table")

	// Asked again, the kept answer: at once, with its fields, and not run again.
	call(3, "tide table")
	got = s.next(2 * time.Minute)
	if txt := replyText(got); txt != "answer for tide table" {
		t.Fatalf("the same call asked again = %q, want the kept answer", txt)
	}
	checkMCP2026Result(t, "deja", "kept answer", got, false)
	if n := h.runs.Load(); n != 2 {
		t.Fatalf("handler ran %d times, want 2", n)
	}

	// The same note to a legacy call keeps the legacy shape.
	s.call(4, `{"mode":"recall","query":"ledger"}`)
	got = s.next(2 * time.Minute)
	if txt := replyText(got); !strings.Contains(txt, "has not finished") {
		t.Fatalf("legacy deadline note = %q", txt)
	}
	checkMCPLegacyResult(t, "overdue note", got)
	close(h.gate("ledger"))

	// The context-search profile answers the same way with its stable error.
	profileNote := func(params string) map[string]any {
		res, _, _ := mcpOverdueReply(true)(rpcRequest{Method: "tools/call", Params: json.RawMessage(params)}, "")
		out, _ := res.(map[string]any)
		return out
	}
	modernNote := profileNote(`{"name":"context_search","arguments":{"query":"x"},"_meta":` + mcp2026StrictMeta + `}`)
	if modernNote == nil || modernNote["isError"] != true {
		t.Fatalf("context-search overdue note = %v", modernNote)
	}
	checkMCP2026Result(t, contextSearchServerName, "context-search overdue note", map[string]any{"result": modernNote}, false)
	legacyNote := profileNote(`{"name":"context_search","arguments":{"query":"x"}}`)
	checkMCPLegacyResult(t, "context-search overdue note", map[string]any{"result": legacyNote})
}
