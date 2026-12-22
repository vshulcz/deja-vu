package mcpserver

import (
	"encoding/json"
	"fmt"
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
		OverdueNote: func(building string) (any, int, string) {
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
		OverdueNote: func(string) (any, int, string) {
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
			OverdueNote: func(string) (any, int, string) {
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

func hasPrefix(s, prefix string) bool { return len(s) >= len(prefix) && s[:len(prefix)] == prefix }

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
