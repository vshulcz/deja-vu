package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPHTTPSessionEnforcesServerIssuedIDsAnd128BitEntropy(t *testing.T) {
	dir := t.TempDir()
	h := newMCPHTTPHandler(dir, false, "", false, nil)

	post := func(body string, hdrs map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		rec, _ := serveHTTPHandlerPOST(t, h, body, hdrs)
		return rec
	}

	del := func(hdrs map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "http://127.0.0.1:8788/mcp", nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unknown Mcp-Session-Id is rejected with 404 across normal RPCs, notifications, initialize (fixation), and DELETE.
	unknownHdrs := map[string]string{"Mcp-Session-Id": "mcp:clientchosen01"}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{"notifications/initialized", `{"jsonrpc":"2.0","method":"notifications/initialized"}`},
		{"notifications/cancelled", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`},
		{"initialize", `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"clientInfo":{"name":"codex"}}}`},
	} {
		rec := post(tc.body, unknownHdrs)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s with unknown Mcp-Session-Id status = %d; want 404 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
	if rec := del(unknownHdrs); rec.Code != http.StatusNotFound {
		t.Errorf("DELETE with unknown Mcp-Session-Id status = %d; want 404", rec.Code)
	}

	// 2. Malformed Mcp-Session-Id is rejected with 400 on POST and DELETE.
	for _, bad := range []string{
		"bad\nid",
		"bad id",
		strings.Repeat("a", 129),
	} {
		if rec := post(`{"jsonrpc":"2.0","id":3,"method":"ping"}`, map[string]string{"Mcp-Session-Id": bad}); rec.Code != http.StatusBadRequest {
			t.Errorf("POST malformed Mcp-Session-Id %q status = %d; want 400", bad, rec.Code)
		}
		if rec := del(map[string]string{"Mcp-Session-Id": bad}); rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE malformed Mcp-Session-Id %q status = %d; want 400", bad, rec.Code)
		}
	}

	// 3. Valid initialize mints >=128-bit mcp:<32hex> ID; DELETE removes it; subsequent POST/DELETE return 404.
	initRec := post(`{"jsonrpc":"2.0","id":10,"method":"initialize","params":{"clientInfo":{"name":"codex"}}}`, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize status = %d; want 200", initRec.Code)
	}
	sessID := initRec.Header().Get("Mcp-Session-Id")
	rawHex, ok := strings.CutPrefix(sessID, "mcp:")
	if !ok || len(rawHex) != 32 {
		t.Fatalf("Mcp-Session-Id = %q; want mcp:<32hex> (128-bit CSPRNG)", sessID)
	}
	if _, err := hex.DecodeString(rawHex); err != nil {
		t.Fatalf("Mcp-Session-Id suffix %q is not valid hex: %v", rawHex, err)
	}

	if pingRec := post(`{"jsonrpc":"2.0","id":11,"method":"ping"}`, map[string]string{"Mcp-Session-Id": sessID}); pingRec.Code != http.StatusOK {
		t.Fatalf("ping with issued Mcp-Session-Id status = %d; want 200", pingRec.Code)
	}
	if delRec := del(map[string]string{"Mcp-Session-Id": sessID}); delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE issued Mcp-Session-Id status = %d; want 204", delRec.Code)
	}
	if postAfterDel := post(`{"jsonrpc":"2.0","id":12,"method":"ping"}`, map[string]string{"Mcp-Session-Id": sessID}); postAfterDel.Code != http.StatusNotFound {
		t.Errorf("POST after DELETE status = %d; want 404", postAfterDel.Code)
	}
	if delAgain := del(map[string]string{"Mcp-Session-Id": sessID}); delAgain.Code != http.StatusNotFound {
		t.Errorf("second DELETE status = %d; want 404", delAgain.Code)
	}
}

func TestMCPHTTPClientBindingAndFailedInitialize(t *testing.T) {
	dir := t.TempDir()
	h := newMCPHTTPHandler(dir, false, "", false, nil)

	post := func(body string, hdrs map[string]string) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		return serveHTTPHandlerPOST(t, h, body, hdrs)
	}

	// Named session rejects a different X-Deja-Client with 403, while allowing matching or omitted X-Deja-Client.
	namedInit, _ := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, map[string]string{
		"X-Deja-Client": "claude-code",
	})
	if namedInit.Code != http.StatusOK {
		t.Fatalf("named initialize status = %d; want 200", namedInit.Code)
	}
	namedID := namedInit.Header().Get("Mcp-Session-Id")
	if namedID == "" {
		t.Fatal("missing Mcp-Session-Id on named initialize")
	}
	if rec, _ := post(`{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{
		"Mcp-Session-Id": namedID,
		"X-Deja-Client":  "codex",
	}); rec.Code != http.StatusForbidden {
		t.Errorf("mismatched X-Deja-Client on named session status = %d; want 403", rec.Code)
	}
	if rec, _ := post(`{"jsonrpc":"2.0","id":3,"method":"ping"}`, map[string]string{
		"Mcp-Session-Id": namedID,
	}); rec.Code != http.StatusOK {
		t.Errorf("omitted X-Deja-Client on named session status = %d; want 200", rec.Code)
	}
	if rec, _ := post(`{"jsonrpc":"2.0","id":4,"method":"ping"}`, map[string]string{
		"Mcp-Session-Id": namedID,
		"X-Deja-Client":  "claude-code",
	}); rec.Code != http.StatusOK {
		t.Errorf("matching X-Deja-Client on named session status = %d; want 200", rec.Code)
	}

	// Anonymous session (no client header or clientInfo.name) also rejects switching X-Deja-Client with 403.
	anonInit, _ := post(`{"jsonrpc":"2.0","id":5,"method":"initialize","params":{}}`, nil)
	if anonInit.Code != http.StatusOK {
		t.Fatalf("anonymous initialize status = %d; want 200", anonInit.Code)
	}
	anonID := anonInit.Header().Get("Mcp-Session-Id")
	if anonID == "" {
		t.Fatal("missing Mcp-Session-Id on anonymous initialize")
	}
	if rec, _ := post(`{"jsonrpc":"2.0","id":6,"method":"ping"}`, map[string]string{
		"Mcp-Session-Id": anonID,
		"X-Deja-Client":  "claude-code",
	}); rec.Code != http.StatusForbidden {
		t.Errorf("adding X-Deja-Client to anonymous session status = %d; want 403", rec.Code)
	}

	// Failed initialize (error reply) must not emit Mcp-Session-Id or store the session.
	store := newMCPHTTPSessionStore()
	srv := newMCPSurface(dir, json.NewEncoder(io.Discard), false, nil)
	origSrvHandler := mcpHandler
	mcpHandler = func(_ string, _ rpcRequest) (any, int, string) {
		return nil, -32603, "init refused"
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8788/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	serveMCPHTTPPost(rec, req, srv, store)
	if gotID := rec.Header().Get("Mcp-Session-Id"); gotID != "" {
		t.Errorf("failed initialize emitted Mcp-Session-Id = %q; want empty", gotID)
	}
	store.mu.Lock()
	stored := len(store.sessions)
	store.mu.Unlock()
	if stored != 0 {
		t.Errorf("failed initialize stored %d sessions; want 0", stored)
	}

	// Canceled initialize must also store nothing.
	mcpHandler = origSrvHandler
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:8788/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":8,"method":"initialize","params":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	cRec := httptest.NewRecorder()
	serveMCPHTTPPost(cRec, cReq, srv, store)
	if gotID := cRec.Header().Get("Mcp-Session-Id"); gotID != "" {
		t.Errorf("canceled initialize emitted Mcp-Session-Id = %q; want empty", gotID)
	}
	store.mu.Lock()
	storedAfterCancel := len(store.sessions)
	store.mu.Unlock()
	if storedAfterCancel != 0 {
		t.Errorf("canceled initialize stored %d sessions; want 0", storedAfterCancel)
	}
}

func TestMCPHTTPSessionStoreOrderCleanupOnDeleteCycles(t *testing.T) {
	store := newMCPHTTPSessionStore()
	anchor := "mcp:" + strings.Repeat("ff", 16)
	store.set(newMCPClientSession(anchor))
	for i := range 2000 {
		id := fmt.Sprintf("mcp:%032x", i)
		store.set(newMCPClientSession(id))
		store.delete(id)
	}
	store.mu.Lock()
	orderLen := len(store.order)
	sessLen := len(store.sessions)
	store.mu.Unlock()
	if orderLen != 1 || sessLen != 1 {
		t.Fatalf("after 2000 set+delete cycles with anchor: len(order)=%d, len(sessions)=%d; want 1, 1", orderLen, sessLen)
	}
	store.delete(anchor)
	store.mu.Lock()
	orderLen = len(store.order)
	sessLen = len(store.sessions)
	store.mu.Unlock()
	if orderLen != 0 || sessLen != 0 {
		t.Fatalf("after deleting anchor: len(order)=%d, len(sessions)=%d; want 0, 0", orderLen, sessLen)
	}
}
