package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPHTTPCancelNotificationWakesOriginalPOST(t *testing.T) {
	h := &slowHandler{}
	h.install(t)
	setDeadline(t, 0)
	ts := httptest.NewServer(newMCPHTTPHandler(t.TempDir(), false, "", false, nil))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { close(h.gate("hang")) })

	post := func(sessID, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if sessID != "" {
			req.Header.Set("Mcp-Session-Id", sessID)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	initResp := post("", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"test-http"}}}`)
	sessID := initResp.Header.Get("Mcp-Session-Id")
	_ = initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK || sessID == "" {
		t.Fatalf("initialize status=%d session=%q", initResp.StatusCode, sessID)
	}

	type result struct {
		status int
		body   string
	}
	done := make(chan result, 1)
	go func() {
		resp := post(sessID, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"deja","arguments":{"mode":"recall","query":"hang"}}}`)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		done <- result{status: resp.StatusCode, body: string(b)}
	}()

	waitDeadline := time.Now().Add(5 * time.Second)
	for h.calls.Load() < 1 && time.Now().Before(waitDeadline) {
		time.Sleep(time.Millisecond)
	}
	if h.calls.Load() < 1 {
		t.Fatal("tools/call handler did not start")
	}

	cancelResp := post(sessID, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	_ = cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusAccepted {
		t.Fatalf("notifications/cancelled status=%d, want 202", cancelResp.StatusCode)
	}

	select {
	case got := <-done:
		if got.status != http.StatusNoContent || got.body != "" {
			t.Fatalf("cancelled POST returned status=%d body=%q, want 204 empty", got.status, got.body)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("original HTTP POST stayed blocked after notifications/cancelled")
	}
}

func TestMCPServerSnapshotsWorkspaceAcrossMidFlightDrift(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	sess := newMCPClientSession("conn-snap")
	withMCPClientSession(sess, func() { setMCPWorkingDir(dirA) })

	entered := make(chan struct{})
	release := make(chan struct{})
	gotCWD := make(chan string, 1)
	var calls atomic.Int64

	prevHandler := mcpHandler
	t.Cleanup(func() { mcpHandler = prevHandler })
	mcpHandler = func(_ string, _ rpcRequest) (any, int, string) {
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		cwd, err := mcpWorkingDir()
		if err != nil {
			gotCWD <- "ERR:" + err.Error()
		} else {
			gotCWD <- cwd
		}
		return toolText(cwd), 0, ""
	}

	srv := newMCPSurface(t.TempDir(), json.NewEncoder(io.Discard), false, nil)
	params := json.RawMessage(`{"name":"deja","arguments":{"mode":"recall","query":"drift"}}`)
	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  "tools/call",
		Params:  params,
		Scope:   mcpSessionScope{sess: sess},
	}
	p := srv.ServeRequest(req, nil)
	<-entered

	// Mutate the session workspace while the worker is in flight, then cancel
	// the waiter so the completed response populates the late cache.
	withMCPClientSession(sess, func() { setMCPWorkingDir(dirB) })
	srv.Cancel(p)
	close(release)
	srv.Wait()

	select {
	case cwd := <-gotCWD:
		if cwd != dirA {
			t.Fatalf("in-flight handler saw cwd=%q, want admission snapshot %q", cwd, dirA)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight handler did not report cwd")
	}

	// Wait for the cancelled worker to finish and store its late answer, then
	// verify dirA hits the late cache without re-running mcpHandler, while dirB
	// stays isolated and invokes mcpHandler a second time.
	hitCh := make(chan any, 1)
	deadline := time.Now().Add(2 * time.Second)
	for {
		withMCPClientSession(sess, func() { setMCPWorkingDir(dirA) })
		reqA := rpcRequest{
			JSONRPC: "2.0",
			ID:      json.RawMessage("2"),
			Method:  "tools/call",
			Params:  params,
			Scope:   mcpSessionScope{sess: sess},
		}
		if p2 := srv.ServeRequest(reqA, func(_ any, result any, _ int, _ string) {
			hitCh <- result
		}); p2 != nil {
			srv.Cancel(p2)
			if time.Now().After(deadline) {
				t.Fatal("late cache did not serve dirA follow-up without re-running handler")
			}
			time.Sleep(2 * time.Millisecond)
			continue
		}
		break
	}
	<-hitCh
	if got := calls.Load(); got != 1 {
		t.Fatalf("dirA follow-up invoked handler %d times, want 1 (late cache hit)", got)
	}

	withMCPClientSession(sess, func() { setMCPWorkingDir(dirB) })
	reqB := rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage("3"),
		Method:  "tools/call",
		Params:  params,
		Scope:   mcpSessionScope{sess: sess},
	}
	doneB := make(chan struct{}, 1)
	srv.ServeRequest(reqB, func(_ any, _ any, _ int, _ string) { doneB <- struct{}{} })
	srv.Wait()
	<-doneB
	if got := calls.Load(); got != 2 {
		t.Fatalf("dirB follow-up invoked handler %d times, want 2 (isolated from dirA)", got)
	}
}
