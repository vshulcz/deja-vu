package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeScope is a client session that says only what the test set.
type fakeScope struct{ conn, name, token, cwd string }

func (s fakeScope) ConnID() string      { return s.conn }
func (s fakeScope) ClientName() string  { return s.name }
func (s fakeScope) ClientToken() string { return s.token }
func (s fakeScope) WorkingDir() string  { return s.cwd }

// replies collects answers given to a reply callback. Callbacks run both
// under the server's lock and without it, so the collector locks itself.
type replies struct {
	mu  sync.Mutex
	got []string
}

func (r *replies) collect() func(id any, result any, code int, msg string) {
	return func(id any, result any, code int, msg string) {
		// The id arrives as the raw request id (json.RawMessage). Render it
		// as its JSON text — what a client matches a reply by — rather than
		// %v's byte dump, whose shape differs between Go versions.
		if raw, ok := id.(json.RawMessage); ok {
			id = string(raw)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, fmt.Sprintf("%v|%v|%d|%s", id, result, code, msg))
	}
}

func (r *replies) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

func (r *replies) last() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.got) == 0 {
		return ""
	}
	return r.got[len(r.got)-1]
}

// waitFor spins until check holds or the test times out.
func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("never %s", what)
}

func TestInlineMethodsAnswerAtOnce(t *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			return map[string]any{"ok": true}, 0, ""
		},
	})
	srv.Serve(Request{ID: json.RawMessage("1"), Method: "ping"})
	srv.Wait()
	var reply struct {
		ID     float64        `json:"id"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(buf.Bytes(), &reply); err != nil || reply.ID != 1 || reply.Result["ok"] != true {
		t.Fatalf("ping reply = %s (%v)", buf.String(), err)
	}
}

// A tools/call that runs past the deadline is answered with the note the
// config asked for; the work keeps going, and the same call asked again picks
// up the kept answer without running again.
func TestAnOverdueCallIsAnsweredWithTheNoteAndKeepsItsAnswer(t *testing.T) {
	var buf syncBuffer
	slow := make(chan struct{})
	var calls atomic.Int32
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			if calls.Add(1) == 1 {
				<-slow
			}
			return "answer", 0, ""
		},
		Deadline: 5 * time.Millisecond,
		OverdueNote: func(req Request, building string) (any, int, string) {
			// The note is handed the call that asked, so a surface can give it
			// the shape that call's protocol version requires.
			if req.Method != "tools/call" || string(req.Params) != `{"q":"a"}` {
				t.Errorf("overdue note asked about %s %s", req.Method, req.Params)
			}
			return "wait note: " + building, 0, ""
		},
		Building: func(_ string) string { return "the index is building" },
	})
	srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"q":"a"}`)}, rp.collect())
	waitFor(t, "the wait note", func() bool { return rp.len() == 1 })
	if got := rp.last(); got != "1|wait note: the index is building|0|" {
		t.Fatalf("overdue reply = %q", got)
	}
	close(slow)
	waitFor(t, "the kept answer", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.late) == 1
	})
	srv.ServeRequest(Request{ID: json.RawMessage("2"), Method: "tools/call", Params: json.RawMessage(`{"q":"a"}`)}, rp.collect())
	waitFor(t, "the kept answer on ask again", func() bool { return rp.len() == 2 })
	if got := rp.last(); got != "2|answer|0|" {
		t.Fatalf("ask-again reply = %q, want the kept answer", got)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("the call ran %d times, want 1", n)
	}
	// A different call is not handed the kept answer.
	srv.ServeRequest(Request{ID: json.RawMessage("3"), Method: "tools/call", Params: json.RawMessage(`{"q":"b"}`)}, rp.collect())
	waitFor(t, "the fresh answer", func() bool { return rp.len() == 3 })
	if got := rp.last(); got != "3|answer|0|" {
		t.Fatalf("other-call reply = %q", got)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("the calls ran %d times, want 2", n)
	}
}

// The shaping runs holding the server's lock, so consuming a kept answer from
// inside it must not take the lock again.
func TestDecorateMayConsumeKeptAnswers(t *testing.T) {
	var buf syncBuffer
	release := make(chan struct{})
	var calls atomic.Int32
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(req Request) (any, int, string) {
			if req.Served != nil {
				*req.Served = 1
			}
			if calls.Add(1) == 1 {
				<-release
			}
			return map[string]any{"page": calls.Load()}, 0, ""
		},
		Deadline: 5 * time.Millisecond,
		OverdueNote: func(Request, string) (any, int, string) {
			return "wait note", 0, ""
		},
		TrackServed: true,
		Decorate: func(view LateView, key string, result any) any {
			// Answers of other calls ride on top, once each.
			for _, l := range view.Answers(key) {
				if l.Served > 0 {
					view.Consume(l.Key)
				}
			}
			return result
		},
	})
	srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"q":"a"}`)}, rp.collect())
	waitFor(t, "the wait note", func() bool { return rp.len() == 1 })
	close(release)
	waitFor(t, "two kept answers", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.late) == 1
	})
	srv.ServeRequest(Request{ID: json.RawMessage("2"), Method: "tools/call", Params: json.RawMessage(`{"q":"b"}`)}, rp.collect())
	waitFor(t, "the reply that consumes", func() bool { return rp.len() == 2 })
	waitFor(t, "the consumed answer", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.late) == 0
	})
}

// A kept answer waits for the agent only as long as its keep window.
func TestKeptAnswersExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf syncBuffer
		var calls atomic.Int32
		release := make(chan struct{})
		rp := &replies{}
		srv := New("dir", json.NewEncoder(&buf), Config{
			Handler: func(_ Request) (any, int, string) {
				if calls.Add(1) == 1 {
					<-release
				}
				return fmt.Sprintf("answer %d", calls.Load()), 0, ""
			},
			Deadline: 5 * time.Millisecond,
			OverdueNote: func(Request, string) (any, int, string) {
				return "wait note", 0, ""
			},
			LateTTL: time.Minute,
		})
		srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"q":"a"}`)}, rp.collect())
		waitFor(t, "the wait note", func() bool { return rp.len() == 1 })
		close(release)
		waitFor(t, "the kept answer", func() bool {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			return len(srv.late) == 1
		})
		time.Sleep(2 * time.Minute)
		srv.ServeRequest(Request{ID: json.RawMessage("2"), Method: "tools/call", Params: json.RawMessage(`{"q":"a"}`)}, rp.collect())
		waitFor(t, "the fresh answer", func() bool { return rp.len() == 2 })
		if got := rp.last(); got != "2|answer 2|0|" {
			t.Fatalf("an expired answer was handed on: %q", got)
		}
		if n := calls.Load(); n != 2 {
			t.Fatalf("the call ran %d times, want 2", n)
		}
	})
}

// A request the client cancelled before a worker picked it up is dropped: no
// reply, and no work.
func TestACancelledRequestIsDropped(t *testing.T) {
	var buf syncBuffer
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			return "first", 0, ""
		},
		Workers: 1,
	})
	p1 := srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"q":"a"}`)}, rp.collect())
	<-started
	// A different call queues behind the one holding the only worker slot.
	p2 := srv.ServeRequest(Request{ID: json.RawMessage("2"), Method: "tools/call", Params: json.RawMessage(`{"q":"b"}`)}, rp.collect())
	srv.Cancel(p2)
	close(release)
	srv.Wait()
	if p1 == nil || p2 == nil {
		t.Fatal("ServeRequest returned no pending handle")
	}
	if rp.len() != 1 || rp.last() != "1|first|0|" {
		t.Fatalf("replies = %v", rp.gotLocked())
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("the handler ran %d times, want 1 — the cancelled call ran", n)
	}
}

// notifications/cancelled drops the request it names.
func TestCancelForDropsTheNamedRequest(t *testing.T) {
	var buf syncBuffer
	release := make(chan struct{})
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			<-release
			return "answer", 0, ""
		},
		Workers: 1,
	})
	p := srv.ServeRequest(Request{ID: json.RawMessage("9"), Method: "tools/call", Params: json.RawMessage(`{}`)}, rp.collect())
	srv.CancelFor(nil, json.RawMessage(`{"requestId":9,"reason":"timeout"}`))
	srv.Cancel(p) // a second cancel is a no-op
	close(release)
	srv.Wait()
	if rp.len() != 0 {
		t.Fatalf("the cancelled request was answered: %v", rp.gotLocked())
	}
}

// TrackServed tells the handler where to put how many sessions a recall
// answered from, and answers come back through the reply callback rather than
// the encoder.
func TestTrackServedAndReplyCallback(t *testing.T) {
	var buf syncBuffer
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(req Request) (any, int, string) {
			if req.Served != nil {
				*req.Served = 3
			}
			return "answer", 0, ""
		},
		TrackServed: true,
	})
	srv.ServeRequest(Request{ID: json.RawMessage("5"), Method: "tools/call", Params: json.RawMessage(`{}`)}, rp.collect())
	srv.Wait()
	if rp.len() != 1 || rp.last() != "5|answer|0|" {
		t.Fatalf("reply callback = %v", rp.gotLocked())
	}
	if buf.Len() != 0 {
		t.Fatalf("the encoder also wrote %q", buf.String())
	}
	// The kept answer carries the served count.
	srv.mu.Lock()
	var served int
	for _, l := range srv.late {
		served = l.Served
	}
	srv.mu.Unlock()
	// No waiter was told to come back, so nothing was kept; served only
	// matters through the decorate path, covered above.
	if served != 0 {
		t.Fatalf("an answered call kept a late entry with served=%d", served)
	}
}

// The same call asked twice within one session is one piece of work; the same
// call from another session is not.
func TestACallKeyIsScopedByTheSession(t *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	params := json.RawMessage(`{"name":"deja","arguments":{"mode":"recall","query":"auth"}}`)
	reqA := Request{ID: json.RawMessage("1"), Method: "tools/call", Params: params,
		Scope: fakeScope{conn: "conn1", name: "client", token: "tok", cwd: "/workspace-a"}}
	reqB := Request{ID: json.RawMessage("1"), Method: "tools/call", Params: params,
		Scope: fakeScope{conn: "conn1", name: "client", token: "tok", cwd: "/workspace-b"}}
	reqC := Request{ID: json.RawMessage("1"), Method: "tools/call", Params: params,
		Scope: fakeScope{conn: "conn1", name: "client", token: "tok", cwd: "/workspace-a"}}
	keyA, keyB, keyC := srv.callKey(reqA), srv.callKey(reqB), srv.callKey(reqC)
	if keyA != keyC {
		t.Fatal("the same call in the same session got two keys")
	}
	if keyA == keyB {
		t.Fatal("calls from sessions with different workspaces collided")
	}
	scopeA, restA, okA := splitCallKey(keyA)
	scopeB, restB, okB := splitCallKey(keyB)
	if !okA || !okB || scopeA == scopeB || restA != restB || !hasPrefix(restA, "tools/call\x00") {
		t.Fatalf("unexpected split results: (%q,%q,%v) vs (%q,%q,%v)", scopeA, restA, okA, scopeB, restB, okB)
	}
	// A nil scope is the unnamed stdio client, and its key still splits.
	keyN := srv.callKey(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: params})
	if scope, rest, ok := splitCallKey(keyN); !ok || scope != "\x00\x00\x00\x00" || !hasPrefix(rest, "tools/call\x00") {
		t.Fatalf("nil-scope key = %q splits to (%q, %q, %v)", keyN, scope, rest, ok)
	}
	// The token is not carried in the clear.
	keyT := srv.callKey(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: params,
		Scope: fakeScope{conn: "conn1", name: "client", token: "secret-token", cwd: "/workspace-a"}})
	if contains(keyT, "secret-token") {
		t.Fatal("the client token rode in the clear on the call key")
	}
}

// A session-scoped pending key keeps two clients on one transport from
// cancelling each other's requests.
func TestAPendingKeyIsScopedByTheSession(t *testing.T) {
	var buf syncBuffer
	release := make(chan struct{})
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			<-release
			return "answer", 0, ""
		},
		Workers: 1,
	})
	p := srv.ServeRequest(Request{ID: json.RawMessage("9"), Method: "tools/call", Params: json.RawMessage(`{}`),
		Scope: fakeScope{conn: "conn1"}}, rp.collect())
	// A cancel from another session names the same id; it must not drop
	// this one.
	srv.CancelFor(fakeScope{conn: "conn2"}, json.RawMessage(`{"requestId":9}`))
	select {
	case release <- struct{}{}:
	default:
	}
	close(release)
	srv.Wait()
	if rp.len() != 1 {
		t.Fatalf("another session's cancel dropped this one: %v", rp.gotLocked())
	}
	_ = p
}

// Wait returns once every request read so far has been answered, including
// one whose work was still running when Serve returned.
func TestWaitCoversCallsInFlight(t *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	srv.Serve(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{}`)})
	srv.Wait()
	var reply struct {
		ID     float64 `json:"id"`
		Result string  `json:"result"`
	}
	if err := json.Unmarshal(buf.Bytes(), &reply); err != nil || reply.ID != 1 || reply.Result != "answer" {
		t.Fatalf("reply = %s (%v)", buf.String(), err)
	}
}

// splitCallKey on a key that is not one reports it.
func TestSplitCallKeyRejectsShortKeys(t *testing.T) {
	if _, _, ok := splitCallKey("no separators at all"); ok {
		t.Error("a key with no separators split")
	}
	if _, _, ok := splitCallKey("a\x00b\x00c"); ok {
		t.Error("a key with two separators split")
	}
}

// syncBuffer is an io.Writer safe for the server's reply lock holders; writes
// only happen under s.mu, but tests read concurrently.
type syncBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...)
}

func (b *syncBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.buf)
}

func (b *syncBuffer) String() string { return string(b.Bytes()) }

func (r *replies) gotLocked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

// errWriter is a client that takes nothing: every write fails, the way a
// closed pipe does.
type errWriter struct{}

func (errWriter) Write(_ []byte) (int, error) { return 0, errors.New("the pipe is gone") }

// A failed write is recorded once in the write-error slot — the first one,
// whichever reply hit it: an answer, an inline error reply, or a refusal from
// the read loop.
func TestWriteFailuresAreRecordedOnce(t *testing.T) {
	// The first failure is an answer the encoder could not write.
	answerSrv := New("dir", json.NewEncoder(errWriter{}), Config{
		Handler:  func(_ Request) (any, int, string) { return "answer", 0, "" },
		Deadline: time.Second,
	})
	answerSrv.Serve(Request{ID: json.RawMessage("1"), Method: "ping"})
	if err := answerSrv.WriteErr(); err == nil {
		t.Fatal("no write error was recorded")
	}
	if got := answerSrv.Deadline(); got != time.Second {
		t.Fatalf("Deadline() = %v, want the configured one", got)
	}
	// The first failure is an inline error reply.
	errSrv := New("dir", json.NewEncoder(errWriter{}), Config{
		Handler: func(_ Request) (any, int, string) { return nil, -32601, "no such tool" },
	})
	errSrv.Serve(Request{ID: json.RawMessage("2"), Method: "ping"})
	if err := errSrv.WriteErr(); err == nil {
		t.Fatal("no write error was recorded for the inline error reply")
	}
	// The first failure is a refusal written from the read loop.
	refuseSrv := New("dir", json.NewEncoder(errWriter{}), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	refuseSrv.Refuse("x", -32600, "no such thing")
	if err := refuseSrv.WriteErr(); err == nil {
		t.Fatal("no write error was recorded for the refusal")
	}
}

func TestWriteErrorWithDataAndServerDiscoverInline(t *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(req Request) (any, int, string) {
			if req.Method == "server/discover" {
				return map[string]any{"supported": []string{"2026-07-28"}}, -32022, "Unsupported protocol version"
			}
			return nil, -32601, "method not found"
		},
	})
	if p := srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "server/discover"}, nil); p != nil {
		t.Fatal("server/discover was not handled inline")
	}
	srv.RefuseWithData(json.RawMessage("2"), -32022, "Unsupported protocol version", map[string]any{"requested": "2099-01-01"})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines: %s", len(lines), buf.String())
	}
	var r1, r2 struct {
		Error struct {
			Code    int            `json:"code"`
			Message string         `json:"message"`
			Data    map[string]any `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatal(err)
	}
	if r1.Error.Code != -32022 || r1.Error.Data == nil {
		t.Fatalf("expected -32022 with data, got %+v", r1.Error)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatal(err)
	}
	if r2.Error.Code != -32022 || r2.Error.Data["requested"] != "2099-01-01" {
		t.Fatalf("expected -32022 with requested data, got %+v", r2.Error)
	}

	var plainBuf syncBuffer
	if err := WriteErrorWithData(json.NewEncoder(&plainBuf), 3, -32601, "method not found", nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainBuf.String(), `"data"`) {
		t.Fatalf("nil data should be omitted, got %s", plainBuf.String())
	}
}

// An inline request served with a reply callback never touches the encoder,
// and it has no pending handle to cancel.
func TestAnInlineMethodAnswersThroughTheReplyCallback(t *testing.T) {
	var buf syncBuffer
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	if p := srv.ServeRequest(Request{ID: json.RawMessage("7"), Method: "ping"}, rp.collect()); p != nil {
		t.Fatal("an inline request returned a pending handle")
	}
	if rp.len() != 1 || rp.last() != "7|answer|0|" {
		t.Fatalf("reply callback = %v", rp.gotLocked())
	}
	if buf.Len() != 0 {
		t.Fatalf("the encoder also wrote %q", buf.String())
	}
}

// The same call asked twice while the first runs is one piece of work: the
// second ask joins the first, and both get the one answer. Cancelling nothing
// disturbs neither.
func TestASecondAskJoinsTheCallAlreadyRunning(t *testing.T) {
	var buf syncBuffer
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			return "answer", 0, ""
		},
		Workers: 1,
	})
	params := json.RawMessage(`{"q":"a"}`)
	p1 := srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: params}, rp.collect())
	<-started
	p2 := srv.ServeRequest(Request{ID: json.RawMessage("2"), Method: "tools/call", Params: params}, rp.collect())
	srv.Cancel(nil)
	close(release)
	srv.Wait()
	if p1 == nil || p2 == nil {
		t.Fatal("ServeRequest returned no pending handle")
	}
	got := rp.gotLocked()
	if len(got) != 2 || got[0] != "1|answer|0|" || got[1] != "2|answer|0|" {
		t.Fatalf("replies = %v, want one answer per asker", got)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("the call ran %d times, want 1 — the second ask ran its own", n)
	}
}

// A call answered before its deadline pays the overdue timer no mind: the
// timer fires, sees the answer gone, and writes nothing. The gate holds the
// overdue path before its lock, so the answer is known to land first.
func TestAnAnsweredCallPaysItsOverdueTimerNoMind(t *testing.T) {
	var buf syncBuffer
	buildingGate := make(chan struct{})
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			time.Sleep(20 * time.Millisecond)
			return "answer", 0, ""
		},
		Deadline:    5 * time.Millisecond,
		OverdueNote: func(Request, string) (any, int, string) { return "wait note", 0, "" },
		Building:    func(string) string { <-buildingGate; return "" },
	})
	srv.Serve(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{}`)})
	waitFor(t, "the answer", func() bool { return contains(buf.String(), "answer") })
	close(buildingGate)
	time.Sleep(20 * time.Millisecond) // let the freed overdue path look at the answered call
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("%d replies went out (%q), want the one answer", n, buf.String())
	}
	if err := srv.WriteErr(); err != nil {
		t.Fatalf("the quiet timer wrote an error: %v", err)
	}
}

// Without a note of its own, a call still running at the deadline is answered
// with the package's plain note.
func TestTheDefaultOverdueNoteAnswersPlainly(t *testing.T) {
	var buf syncBuffer
	release := make(chan struct{})
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler:  func(_ Request) (any, int, string) { <-release; return "answer", 0, "" },
		Deadline: 5 * time.Millisecond,
	})
	srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{}`)}, rp.collect())
	waitFor(t, "the default wait note", func() bool { return rp.len() == 1 })
	if got := rp.last(); got != `1|map[error:the call did not finish in time]|0|` {
		t.Fatalf("the default note = %q", got)
	}
	close(release)
	srv.Wait()
}

// idleTally counts what the server told it.
type idleTally struct {
	mu     sync.Mutex
	begins int
	ends   int
}

func (c *idleTally) Begin() { c.mu.Lock(); c.begins++; c.mu.Unlock() }
func (c *idleTally) End()   { c.mu.Lock(); c.ends++; c.mu.Unlock() }

// Idle hears of initialize and of every call a worker picks up, but not of
// the inline methods that never touch the index.
func TestIdleIsToldOfEveryIndexTouchingCall(t *testing.T) {
	var buf syncBuffer
	idle := &idleTally{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
		Idle:    idle,
	})
	srv.Serve(Request{ID: json.RawMessage("1"), Method: "initialize"})
	srv.Serve(Request{ID: json.RawMessage("2"), Method: "ping"})
	srv.Serve(Request{ID: json.RawMessage("3"), Method: "tools/call", Params: json.RawMessage(`{}`)})
	srv.Wait()
	idle.mu.Lock()
	defer idle.mu.Unlock()
	if idle.begins != 2 || idle.ends != 2 {
		t.Fatalf("idle was told %d begins and %d ends, want 2 and 2", idle.begins, idle.ends)
	}
}

// A kept answer carries the label the config asked for.
func TestKeptAnswersCarryTheLabelTheConfigAsksFor(t *testing.T) {
	var buf syncBuffer
	release := make(chan struct{})
	rp := &replies{}
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler:     func(_ Request) (any, int, string) { <-release; return "answer", 0, "" },
		Deadline:    5 * time.Millisecond,
		OverdueNote: func(Request, string) (any, int, string) { return "wait note", 0, "" },
		LateLabel:   func(_ Request) string { return "search: auth" },
	})
	srv.ServeRequest(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"q":"auth"}`)}, rp.collect())
	waitFor(t, "the wait note", func() bool { return rp.len() == 1 })
	close(release)
	waitFor(t, "the kept answer", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.late) == 1
	})
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, l := range srv.late {
		if l.Label != "search: auth" {
			t.Fatalf("the kept answer's label = %q", l.Label)
		}
	}
}

// notifications/cancelled params a server cannot read name no request.
func TestCancelForIgnoresParamsItCannotRead(_ *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	srv.CancelFor(nil, json.RawMessage(`{"request`))
	srv.CancelFor(nil, json.RawMessage(`{"reason":"client moved on"}`))
}

// answerLocked is idempotent: an entry answered twice counts the open work
// once.
func TestAnswerLockedIgnoresAnAnsweredEntry(_ *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	p := &pending{id: json.RawMessage("1"), pendingKey: "1"}
	srv.mu.Lock()
	srv.open.Add(1)
	srv.answerLocked(p)
	srv.answerLocked(p) // the second call is a no-op
	srv.mu.Unlock()
	srv.Wait()
}

// The kept-answer view hands out only the fresh answers of the view's own
// scope, oldest first, whatever order the store holds them in.
func TestTheKeptAnswerViewFiltersAndOrders(t *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
		LateTTL: time.Hour,
	})
	scopeA := "c1\x00\x00\x00\x00"
	scopeB := "c2\x00\x00\x00\x00"
	now := time.Now()
	srv.mu.Lock()
	srv.late[scopeA+"tools/call\x00stale"] = Answer{Result: "stale", At: now.Add(-2 * time.Hour)}
	srv.late[scopeA+"tools/call\x00m1"] = Answer{Result: "m1", At: now.Add(-time.Minute)}
	srv.late[scopeA+"tools/call\x00m2"] = Answer{Result: "m2", At: now.Add(-5 * time.Minute)}
	srv.late[scopeA+"tools/call\x00m3"] = Answer{Result: "m3", At: now.Add(-3 * time.Minute)}
	srv.late[scopeB+"tools/call\x00other"] = Answer{Result: "other", At: now}
	srv.late["not-a-key"] = Answer{Result: "junk", At: now}
	// The keep window's pruning drops only the expired entries.
	srv.pruneLateLocked()
	if len(srv.late) != 5 {
		srv.mu.Unlock()
		t.Fatalf("%d answers survived the prune, want 5", len(srv.late))
	}
	// An answer that expires between prunes is skipped by the view, too.
	srv.late[scopeA+"tools/call\x00older"] = Answer{Result: "older", At: now.Add(-2 * time.Hour)}
	if got := srv.Answers("junk"); got != nil {
		srv.mu.Unlock()
		t.Fatalf("the view of a key that is not one held %v", got)
	}
	var view []LateAnswer
	for range 10 {
		view = srv.Answers(scopeA + "tools/call\x00self")
		if len(view) != 3 {
			srv.mu.Unlock()
			t.Fatalf("the view held %d answers, want the three fresh ones of this scope", len(view))
		}
		if view[0].Key != scopeA+"tools/call\x00m2" || view[1].Key != scopeA+"tools/call\x00m3" || view[2].Key != scopeA+"tools/call\x00m1" {
			t.Fatalf("the view answered %v, %v, %v; want oldest first", view[0].Key, view[1].Key, view[2].Key)
		}
	}
	scope, rest, ok := srv.SplitCallKey(scopeA + "tools/call\x00m1")
	if !ok || scope != scopeA || rest != "tools/call\x00m1" {
		t.Fatalf("SplitCallKey = (%q, %q, %v)", scope, rest, ok)
	}
	if _, _, ok := srv.SplitCallKey("junk"); ok {
		t.Error("a junk key split")
	}
	srv.Consume(scopeA + "tools/call\x00m1")
	_, still := srv.late[scopeA+"tools/call\x00m1"]
	srv.mu.Unlock()
	if still {
		t.Error("the consumed answer stayed")
	}
}

// Params that are not valid JSON cannot be compacted, so the key keeps them
// as they came.
func TestTheCallKeyKeepsParamsItCannotCompact(t *testing.T) {
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) { return "answer", 0, "" },
	})
	k := srv.callKey(Request{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"q":`)})
	if !contains(k, `{"q":`) {
		t.Fatalf("a key for uncompactable params dropped them: %q", k)
	}
	if _, _, ok := splitCallKey(k); !ok {
		t.Error("the raw-params key did not split")
	}
}

type mutableScope struct {
	conn string
	cwd  atomic.Value
}

func (m *mutableScope) ConnID() string      { return m.conn }
func (m *mutableScope) ClientName() string  { return "client" }
func (m *mutableScope) ClientToken() string { return "" }
func (m *mutableScope) WorkingDir() string {
	v, _ := m.cwd.Load().(string)
	return v
}

func TestServerCallKeyStabilityAndCancelHook(t *testing.T) {
	scope := &mutableScope{conn: "conn-1"}
	scope.cwd.Store("workspace-a")

	entered := make(chan struct{})
	release := make(chan struct{})
	var buf syncBuffer
	srv := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			close(entered)
			<-release
			return "ok", 0, ""
		},
	})

	cancelCalled := make(chan struct{}, 1)
	p := srv.ServeRequestWithCancel(Request{
		ID:     json.RawMessage("1"),
		Method: "tools/call",
		Params: json.RawMessage(`{"q":"x"}`),
		Scope:  scope,
	}, nil, func() {
		// Verify srv.mu is unlocked and the pending entry is already retired when onCancel runs.
		srv.mu.Lock()
		pendingLen := len(srv.pending)
		srv.mu.Unlock()
		if pendingLen != 0 {
			t.Errorf("pending = %d inside onCancel, want 0", pendingLen)
		}
		cancelCalled <- struct{}{}
	})
	<-entered

	scope.cwd.Store("workspace-b")
	srv.Cancel(p)
	select {
	case <-cancelCalled:
	case <-time.After(time.Second):
		t.Fatal("onCancel was not invoked by Cancel")
	}
	close(release)
	srv.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for {
		srv.mu.Lock()
		running := len(srv.running)
		lateLen := len(srv.late)
		var lateKey string
		for k := range srv.late {
			lateKey = k
		}
		srv.mu.Unlock()
		if running == 0 && lateLen == 1 {
			if !contains(lateKey, "workspace-a") || contains(lateKey, "workspace-b") {
				t.Fatalf("late key = %q, want workspace-a (not workspace-b)", lateKey)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected running=0 and late=1, got running=%d late=%d", running, lateLen)
		}
		time.Sleep(time.Millisecond)
	}

	// Verify CancelFor also fires onCancel outside srv.mu.
	entered2 := make(chan struct{})
	release2 := make(chan struct{})
	srv2 := New("dir", json.NewEncoder(&buf), Config{
		Handler: func(_ Request) (any, int, string) {
			close(entered2)
			<-release2
			return "ok", 0, ""
		},
	})
	cancelForCalled := make(chan struct{}, 1)
	srv2.ServeRequestWithCancel(Request{
		ID:     json.RawMessage("2"),
		Method: "tools/call",
		Params: json.RawMessage(`{"q":"y"}`),
		Scope:  scope,
	}, nil, func() {
		// Verify srv2.mu is unlocked and the pending entry is already retired when onCancel runs.
		srv2.mu.Lock()
		pendingLen := len(srv2.pending)
		srv2.mu.Unlock()
		if pendingLen != 0 {
			t.Errorf("pending = %d inside onCancel, want 0", pendingLen)
		}
		cancelForCalled <- struct{}{}
	})
	<-entered2
	srv2.CancelFor(scope, json.RawMessage(`{"requestId":2}`))
	select {
	case <-cancelForCalled:
	case <-time.After(time.Second):
		t.Fatal("onCancel was not invoked by CancelFor")
	}
	close(release2)
	srv2.Wait()
}

func hasPrefix(s, prefix string) bool { return len(s) >= len(prefix) && s[:len(prefix)] == prefix }

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
