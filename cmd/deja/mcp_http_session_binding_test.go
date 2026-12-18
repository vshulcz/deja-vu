package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func deleteHTTPHandlerSession(t *testing.T, handler http.Handler, sessID string, headers map[string]string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "http://127.0.0.1:8788/mcp", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	req.Header.Set("Mcp-Session-Id", sessID)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Code
}

func initHTTPSession(t *testing.T, h http.Handler, params string, headers map[string]string) string {
	t.Helper()
	rec, _ := serveHTTPHandlerPOST(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":`+params+`}`, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize status = %d; want 200", rec.Code)
	}
	id := rec.Header().Get("Mcp-Session-Id")
	if id == "" {
		t.Fatal("initialize returned no Mcp-Session-Id")
	}
	return id
}

func TestMCPHTTPSessionHeaderBoundToken(t *testing.T) {
	h := newMCPHTTPHandler(t.TempDir(), false, "", false, nil)
	id := initHTTPSession(t, h, `{}`, map[string]string{"X-Deja-Client-Token": "secret-a"})

	ping := `{"jsonrpc":"2.0","id":2,"method":"ping"}`
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client-Token": "secret-a"}); rec.Code != http.StatusOK {
		t.Errorf("matching token POST status = %d; want 200", rec.Code)
	}
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id}); rec.Code != http.StatusForbidden {
		t.Errorf("omitted header-bound token POST status = %d; want 403", rec.Code)
	}
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client-Token": "secret-b"}); rec.Code != http.StatusForbidden {
		t.Errorf("mismatched token POST status = %d; want 403", rec.Code)
	}

	if code := deleteHTTPHandlerSession(t, h, id, nil); code != http.StatusForbidden {
		t.Errorf("omitted token DELETE status = %d; want 403", code)
	}
	if code := deleteHTTPHandlerSession(t, h, id, map[string]string{"X-Deja-Client-Token": "secret-b"}); code != http.StatusForbidden {
		t.Errorf("mismatched token DELETE status = %d; want 403", code)
	}
	if code := deleteHTTPHandlerSession(t, h, id, map[string]string{"X-Deja-Client-Token": "secret-a"}); code != http.StatusNoContent {
		t.Errorf("matching token DELETE status = %d; want 204", code)
	}
	if code := deleteHTTPHandlerSession(t, h, id, map[string]string{"X-Deja-Client-Token": "secret-a"}); code != http.StatusNotFound {
		t.Errorf("DELETE of removed session status = %d; want 404", code)
	}
}

func TestMCPHTTPSessionDeleteChecksClientHeader(t *testing.T) {
	h := newMCPHTTPHandler(t.TempDir(), false, "", false, nil)
	id := initHTTPSession(t, h, `{}`, map[string]string{"X-Deja-Client": "claude-code"})
	if code := deleteHTTPHandlerSession(t, h, id, map[string]string{"X-Deja-Client": "codex"}); code != http.StatusForbidden {
		t.Errorf("mismatched client DELETE status = %d; want 403", code)
	}
	if code := deleteHTTPHandlerSession(t, h, id, map[string]string{"X-Deja-Client-Token": "late"}); code != http.StatusForbidden {
		t.Errorf("token on tokenless session DELETE status = %d; want 403", code)
	}
	if code := deleteHTTPHandlerSession(t, h, id, map[string]string{"X-Deja-Client": "claude-code"}); code != http.StatusNoContent {
		t.Errorf("matching client DELETE status = %d; want 204", code)
	}
}

func TestMCPHTTPSessionInitializeParamTokenMayOmitHeader(t *testing.T) {
	h := newMCPHTTPHandler(t.TempDir(), false, "", false, nil)
	id := initHTTPSession(t, h, `{"clientToken":"param-tok"}`, nil)

	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`
	if rec, _ := serveHTTPHandlerPOST(t, h, call, map[string]string{"Mcp-Session-Id": id}); rec.Code != http.StatusOK {
		t.Errorf("omitted header on initialize-param session status = %d; want 200", rec.Code)
	}
	if rec, _ := serveHTTPHandlerPOST(t, h, call, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client-Token": "param-tok"}); rec.Code != http.StatusOK {
		t.Errorf("matching header on initialize-param session status = %d; want 200", rec.Code)
	}
	if rec, _ := serveHTTPHandlerPOST(t, h, call, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client-Token": "other"}); rec.Code != http.StatusForbidden {
		t.Errorf("mismatched header on initialize-param session status = %d; want 403", rec.Code)
	}
	if code := deleteHTTPHandlerSession(t, h, id, nil); code != http.StatusNoContent {
		t.Errorf("omitted header DELETE on initialize-param session status = %d; want 204", code)
	}
}

func TestMCPHTTPSessionAnonymousRejectsLateToken(t *testing.T) {
	h := newMCPHTTPHandler(t.TempDir(), false, "", false, nil)
	id := initHTTPSession(t, h, `{}`, nil)
	ping := `{"jsonrpc":"2.0","id":2,"method":"ping"}`
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client-Token": "late"}); rec.Code != http.StatusForbidden {
		t.Errorf("late token on anonymous session status = %d; want 403", rec.Code)
	}
	// The rejected request must not have bound the token: the session stays
	// usable without it.
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id}); rec.Code != http.StatusOK {
		t.Errorf("anonymous session after rejected token status = %d; want 200", rec.Code)
	}
}

func TestMCPHTTPSessionRejectsRepeatedInitialize(t *testing.T) {
	h := newMCPHTTPHandler(t.TempDir(), false, "", false, nil)
	id := initHTTPSession(t, h, `{"clientInfo":{"name":"claude-code"},"clientToken":"tok-a"}`, nil)

	rec, parsed := serveHTTPHandlerPOST(t, h,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"clientInfo":{"name":"codex"},"clientToken":"tok-b"}}`,
		map[string]string{"Mcp-Session-Id": id})
	if rec.Code != http.StatusOK {
		t.Fatalf("repeated initialize status = %d; want 200 with JSON-RPC error", rec.Code)
	}
	errObj, _ := parsed["error"].(map[string]any)
	if code, _ := errObj["code"].(float64); code != -32600 {
		t.Errorf("repeated initialize error = %v; want code -32600", parsed["error"])
	}

	// The session keeps its original identity and token.
	ping := `{"jsonrpc":"2.0","id":3,"method":"ping"}`
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client": "codex"}); rec.Code != http.StatusForbidden {
		t.Errorf("client from repeated initialize was bound: status = %d; want 403", rec.Code)
	}
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client-Token": "tok-b"}); rec.Code != http.StatusForbidden {
		t.Errorf("token from repeated initialize was bound: status = %d; want 403", rec.Code)
	}
	if rec, _ := serveHTTPHandlerPOST(t, h, ping, map[string]string{"Mcp-Session-Id": id, "X-Deja-Client": "claude-code", "X-Deja-Client-Token": "tok-a"}); rec.Code != http.StatusOK {
		t.Errorf("original identity status = %d; want 200", rec.Code)
	}

	// An unknown session id still answers 404, not the initialize refusal.
	if rec, _ := serveHTTPHandlerPOST(t, h, `{"jsonrpc":"2.0","id":4,"method":"initialize","params":{}}`,
		map[string]string{"Mcp-Session-Id": strings.Repeat("a", 32)}); rec.Code != http.StatusNotFound {
		t.Errorf("initialize on unknown session status = %d; want 404", rec.Code)
	}
}

func TestMCPClientSessionRepeatedInitializeOnRawStream(t *testing.T) {
	sess := newMCPClientSession(newMCPConn())
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"claude-code"},"clientToken":"tok-a"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"clientInfo":{"name":"codex"},"clientToken":"tok-b"}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := serveMCPBuffered(t.TempDir(), bufio.NewReader(strings.NewReader(in)), &out, false, sess, "", nil); err != nil {
		t.Fatalf("serveMCPBuffered: %v", err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		var rep map[string]any
		if err := json.Unmarshal([]byte(line), &rep); err != nil {
			t.Fatalf("decode reply %q: %v", line, err)
		}
	}
	if got := sess.clientName(); got != "claude-code" {
		t.Errorf("client after repeated initialize = %q; want claude-code", got)
	}
	if got := sess.tokenValue(); got != "tok-a" {
		t.Errorf("token after repeated initialize = %q; want tok-a", got)
	}
}
