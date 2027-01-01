package mcpserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// The server used to answer one request at a time, in the order they came.
// Agents send tool calls in parallel, so a slow call held up every call behind
// it, and a client times each call from its own send. A cancelled request kept
// its place in the queue, and nothing the server did put an upper bound on the
// wait.
//
// Now requests that touch the index run beside each other, a few at a time; a
// cancelled one that has not started is dropped; and a tools/call that is
// still running at the deadline is answered with a note instead of a timeout.
// The work keeps going, and the same call asked again joins it or picks up its
// answer.

// Idle is told of every call that may touch the index, so a caller that
// releases resources once the server goes quiet knows a call is running.
// It may be nil.
type Idle interface {
	Begin()
	End()
}

// Handler answers one request. It runs on whichever surface the server
// serves; the session the request came in on rides on req.Scope.
type Handler func(req Request) (any, int, string)

// Answer is one tools/call answer the server kept after everyone who asked
// was already answered.
type Answer struct {
	Result any
	Code   int
	Msg    string
	// At is when the answer was kept; it is handed on only while it is
	// fresher than the server's keep window.
	At time.Time
	// Served is how many sessions the answer came from; an answer that came
	// from no session told the agent nothing it needs to read twice.
	Served int
	// Label names the call, for an agent that has moved on to another.
	Label string
}

// LateAnswer is one kept answer together with the call key it is stored
// under, so the reply shaping can consume exactly what it used.
type LateAnswer struct {
	Key string
	Answer
}

// LateView is the server's store of kept answers, as the reply shaping sees
// it. A view is only valid from inside a reply: the server shapes replies
// holding its lock, and the view reads the store without taking it again.
type LateView interface {
	// Answers returns the kept answers in the call key's scope, oldest
	// first, excluding the call key itself and answers past the keep window.
	Answers(callKey string) []LateAnswer
	// Consume drops one kept answer, after it rode on a reply.
	Consume(callKey string)
	// SplitCallKey splits a call key into its scope prefix (including the
	// trailing NUL) and the method+params tail.
	SplitCallKey(callKey string) (scope, rest string, ok bool)
}

// Config tunes a Server. Zero values select the package defaults.
type Config struct {
	// Handler answers one request. Required.
	Handler Handler
	// Inline are the methods answered on the read loop. They must not wait
	// behind a tool call. nil selects the standard set.
	Inline map[string]bool
	// Idle is told of calls that may touch the index. May be nil.
	Idle Idle
	// Workers is how many requests may run at once. 0 selects 4.
	Workers int
	// Deadline is how long a tools/call may run before it is answered with
	// the overdue note. 0 turns it off.
	Deadline time.Duration
	// LateTTL is how long a kept answer waits for the agent to ask again.
	// 0 selects 10 minutes.
	LateTTL time.Duration
	// TrackServed fills req.Served for tools/call, so the reply shaping can
	// tell answers that came from sessions.
	TrackServed bool
	// LateLabel names a kept answer. May be nil.
	LateLabel func(req Request) string
	// Decorate shapes a reply before it goes out; it may put kept answers of
	// other calls on top. May be nil.
	Decorate func(view LateView, callKey string, result any) any
	// OverdueNote is what a tools/call is answered with when it passes the
	// deadline: the request that asked, and building, what Building said is
	// slow, or "". Required when Deadline is above zero. It runs with the
	// server lock held, which every reply waits on, so it must not block.
	OverdueNote func(req Request, building string) (result any, code int, msg string)
	// Building describes why calls are slow right now, or "". May be nil.
	Building func(dir string) string
}

// Server dispatches requests: the pending/work/late state machine around an
// injected handler. Answers go out through the encoder, one at a time.
type Server struct {
	dir         string
	enc         *json.Encoder
	handler     Handler
	inline      map[string]bool
	idle        Idle
	lateLabel   func(Request) string
	decorate    func(LateView, string, any) any
	overdueNote func(Request, string) (any, int, string)
	building    func(string) string
	deadline    time.Duration
	lateTTL     time.Duration
	trackServed bool

	slots   chan struct{}
	open    sync.WaitGroup // requests not answered yet
	workers sync.WaitGroup // background run goroutines still executing

	mu      sync.Mutex
	werr    error
	pending map[string]*pending // by request id
	running map[string]*work    // by call key
	late    map[string]Answer   // by call key
}

type pending struct {
	id         any
	pendingKey string
	key        string
	req        Request
	answered   bool
	cancelled  bool
	timer      *time.Timer
	reply      func(id any, result any, code int, msg string)
	onCancel   func()
}

type work struct {
	key     string
	waiters []*pending
}

type snapshotScope interface {
	Snapshot(method string) Scope
}

// inlineDefaults are the methods answered on the read loop.
var inlineDefaults = map[string]bool{
	"initialize": true, "server/discover": true, "ping": true, "tools/list": true,
	"prompts/list": true, "resources/templates/list": true,
}

// New builds a server writing to enc. cfg.Handler must be set.
func New(dir string, enc *json.Encoder, cfg Config) *Server {
	workers := cfg.Workers
	if workers <= 0 {
		workers = 4
	}
	lateTTL := cfg.LateTTL
	if lateTTL <= 0 {
		lateTTL = 10 * time.Minute
	}
	inline := cfg.Inline
	if inline == nil {
		inline = inlineDefaults
	}
	return &Server{
		dir:         dir,
		enc:         enc,
		handler:     cfg.Handler,
		inline:      inline,
		idle:        cfg.Idle,
		lateLabel:   cfg.LateLabel,
		decorate:    cfg.Decorate,
		overdueNote: cfg.OverdueNote,
		building:    cfg.Building,
		deadline:    cfg.Deadline,
		lateTTL:     lateTTL,
		trackServed: cfg.TrackServed,
		slots:       make(chan struct{}, workers),
		pending:     map[string]*pending{},
		running:     map[string]*work{},
		late:        map[string]Answer{},
	}
}

// WriteErr is the first failed write, which ends the session.
func (s *Server) WriteErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.werr
}

// Deadline is how long a tools/call may run before it is answered.
func (s *Server) Deadline() time.Duration {
	return s.deadline
}

// WaitWorkers waits for all background handler goroutines to finish.
// Wait only waits for open requests to receive a reply (including overdue
// notes); callers shutting down a server or restoring shared test state should
// call WaitWorkers.
func (s *Server) WaitWorkers() {
	s.workers.Wait()
}

// replyLocked writes one answer. s.mu is held, so replies never interleave.
func (s *Server) replyLocked(id any, result any, code int, msg string) {
	if code != 0 {
		if err := WriteErrorWithData(s.enc, id, code, msg, result); err != nil && s.werr == nil {
			s.werr = err
		}
		return
	}
	if err := s.enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil && s.werr == nil {
		s.werr = err
	}
}

func (s *Server) replyPendingLocked(p *pending, result any, code int, msg string) {
	if p.reply != nil {
		p.reply(p.id, result, code, msg)
		return
	}
	s.replyLocked(p.id, result, code, msg)
}

// decorateLocked shapes a reply the way the caller asked, or passes it
// through. s.mu is held.
func (s *Server) decorateLocked(callKey string, result any) any {
	if s.decorate == nil {
		return result
	}
	return s.decorate(s, callKey, result)
}

// Serve answers one request that is owed a reply.
func (s *Server) Serve(req Request) {
	s.ServeRequest(req, nil)
}

// ServeRequest queues one request, answering it through reply when that is
// set and on the encoder otherwise. It returns the pending entry, which a
// caller may hand to Cancel.
func (s *Server) ServeRequest(req Request, reply func(id any, result any, code int, msg string)) *Pending {
	return s.ServeRequestWithCancel(req, reply, nil)
}

// ServeRequestWithCancel queues one request like ServeRequest and calls
// onCancel if the pending request is cancelled before being answered.
func (s *Server) ServeRequestWithCancel(req Request, reply func(id any, result any, code int, msg string), onCancel func()) *Pending {
	if snap, ok := req.Scope.(snapshotScope); ok {
		req.Scope = snap.Snapshot(req.Method)
	}
	if s.inline[req.Method] {
		result, code, msg := s.handle(req)
		if reply != nil {
			reply(req.ID, result, code, msg)
			return nil
		}
		s.mu.Lock()
		s.replyLocked(req.ID, result, code, msg)
		s.mu.Unlock()
		return nil
	}
	pendingKey := reqPendingKey(req.Scope, req.ID)
	key := s.callKey(req)
	p := &pending{id: req.ID, pendingKey: pendingKey, key: key, req: req, reply: reply, onCancel: onCancel}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.late[key]; ok {
		delete(s.late, key)
		if time.Since(l.At) < s.lateTTL {
			s.replyPendingLocked(p, s.decorateLocked(key, l.Result), l.Code, l.Msg)
			return nil
		}
	}
	s.open.Add(1)
	s.pending[pendingKey] = p
	if d := s.deadline; req.Method == "tools/call" && d > 0 {
		p.timer = time.AfterFunc(d, func() { s.overdue(p) })
	}
	if w, ok := s.running[key]; ok {
		// The same call is already in flight — an agent asking again after a
		// deadline note, or the same question sent twice. It gets that answer
		// rather than a second search.
		w.waiters = append(w.waiters, p)
		return (*Pending)(p)
	}
	w := &work{key: key, waiters: []*pending{p}}
	s.running[key] = w
	s.workers.Add(1)
	go s.run(req, w)
	return (*Pending)(p)
}

// Pending is the handle Cancel takes to drop one queued request.
type Pending pending

// Cancel drops one queued request: a request the client gave up on is owed
// no reply, and if nobody else is waiting on its work, the work is not
// started.
func (s *Server) Cancel(p *Pending) {
	if p == nil {
		return
	}
	s.mu.Lock()
	if p.answered {
		s.mu.Unlock()
		return
	}
	p.cancelled = true
	onCancel := p.onCancel
	p.onCancel = nil
	s.answerLocked((*pending)(p))
	s.mu.Unlock()
	if onCancel != nil {
		onCancel()
	}
}

func (s *Server) run(req Request, w *work) {
	defer s.workers.Done()
	s.slots <- struct{}{}
	s.mu.Lock()
	wanted := false
	for _, p := range w.waiters {
		wanted = wanted || !p.cancelled
	}
	if !wanted {
		delete(s.running, w.key)
		s.mu.Unlock()
		<-s.slots
		return
	}
	s.mu.Unlock()

	var served int
	if req.Method == "tools/call" && s.trackServed {
		req.Served = &served
	}
	result, code, msg := s.handle(req)
	<-s.slots

	s.mu.Lock()
	defer s.mu.Unlock()
	key := w.key
	delete(s.running, key)
	delivered := false
	for _, p := range w.waiters {
		if p.answered {
			continue
		}
		// The reply goes out before the pending entry is retired, so Wait
		// returns only once every answer read so far has been written.
		out := result
		if !delivered && code == 0 {
			out = s.decorateLocked(key, result)
		}
		s.replyPendingLocked(p, out, code, msg)
		s.answerLocked(p)
		delivered = true
	}
	if !delivered && code == 0 {
		// Everyone who asked was told to come back. Keep the answer for them.
		s.pruneLateLocked()
		label := ""
		if s.lateLabel != nil {
			label = s.lateLabel(req)
		}
		s.late[key] = Answer{Result: result, Code: code, Msg: msg, At: time.Now(), Served: served, Label: label}
	}
}

// answerLocked marks p as done; it gets no further reply.
func (s *Server) answerLocked(p *pending) {
	if p.answered {
		return
	}
	p.answered = true
	p.onCancel = nil
	if p.timer != nil {
		p.timer.Stop()
	}
	delete(s.pending, p.pendingKey)
	s.open.Done()
}

// overdue answers a tools/call that is still running at the deadline.
func (s *Server) overdue(p *pending) {
	// Read outside the lock: it looks at the index directory, and the lock is
	// what every reply waits on.
	var building string
	if s.building != nil {
		building = s.building(s.dir)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.answered {
		return
	}
	s.answerLocked(p)
	if s.overdueNote == nil {
		s.replyPendingLocked(p, map[string]any{"error": "the call did not finish in time"}, 0, "")
		return
	}
	result, code, msg := s.overdueNote(p.req, building)
	s.replyPendingLocked(p, s.decorateLocked(p.key, result), code, msg)
}

// handle answers one request.
func (s *Server) handle(req Request) (any, int, string) {
	if s.idle != nil {
		if req.Method == "initialize" || !s.inline[req.Method] {
			s.idle.Begin()
			defer s.idle.End()
		}
	}
	return s.handler(req)
}

// CancelFor handles notifications/cancelled for a client session.
func (s *Server) CancelFor(scope Scope, params json.RawMessage) {
	var c struct {
		RequestID any `json:"requestId"`
	}
	if json.Unmarshal(params, &c) != nil || c.RequestID == nil {
		return
	}
	s.mu.Lock()
	p, ok := s.pending[reqPendingKey(scope, c.RequestID)]
	if !ok && scope == nil {
		p, ok = s.pending[IDKey(c.RequestID)]
	}
	if !ok || p.answered {
		s.mu.Unlock()
		return
	}
	p.cancelled = true
	onCancel := p.onCancel
	p.onCancel = nil
	s.answerLocked(p)
	s.mu.Unlock()
	if onCancel != nil {
		onCancel()
	}
}

// Wait returns once every request read so far has been answered.
func (s *Server) Wait() { s.open.Wait() }

func (s *Server) pruneLateLocked() {
	for k, l := range s.late {
		if time.Since(l.At) >= s.lateTTL {
			delete(s.late, k)
		}
	}
}

// Refuse writes an error reply from the read loop.
func (s *Server) Refuse(id any, code int, msg string) {
	s.RefuseWithData(id, code, msg, nil)
}

// RefuseWithData writes an error reply with optional error data from the read loop.
func (s *Server) RefuseWithData(id any, code int, msg string, data any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := WriteErrorWithData(s.enc, id, code, msg, data); err != nil && s.werr == nil {
		s.werr = err
	}
}

// Answers implements LateView. Like every LateView method it is meant for a
// reply being shaped, so it does not take the server's lock again.
func (s *Server) Answers(callKey string) []LateAnswer {
	scope, _, ok := splitCallKey(callKey)
	if !ok {
		return nil
	}
	cutoff := time.Now().Add(-s.lateTTL)
	var out []LateAnswer
	for k, l := range s.late {
		if k == callKey || l.At.Before(cutoff) {
			continue
		}
		if kscope, _, kok := splitCallKey(k); !kok || kscope != scope {
			continue
		}
		out = append(out, LateAnswer{Key: k, Answer: l})
	}
	// Oldest first, so a reply carries answers in the order they finished.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].At.Before(out[j-1].At); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Consume implements LateView. Like every LateView method it is meant for a
// reply being shaped, so it does not take the server's lock again.
func (s *Server) Consume(callKey string) {
	delete(s.late, callKey)
}

// SplitCallKey implements LateView.
func (s *Server) SplitCallKey(callKey string) (scope, rest string, ok bool) {
	return splitCallKey(callKey)
}

func sanitizeKeyPart(part string) string {
	return strings.ReplaceAll(part, "\x00", "")
}

func reqPendingKey(scope Scope, id any) string {
	key := IDKey(id)
	if scope != nil {
		if cid := sanitizeKeyPart(scope.ConnID()); cid != "" {
			return cid + "\x00" + key
		}
	}
	return key
}

// callKey names a call by session/client scope and what it asks, so the
// same question asked twice within one session is one piece of work while
// distinct clients on a shared HTTP or Unix-socket server stay isolated.
func (s *Server) callKey(req Request) string {
	var connID, name, tok, cwd string
	if req.Scope != nil {
		connID = sanitizeKeyPart(req.Scope.ConnID())
		name = sanitizeKeyPart(req.Scope.ClientName())
		tok = req.Scope.ClientToken()
		cwd = sanitizeKeyPart(req.Scope.WorkingDir())
	}
	var b bytes.Buffer
	b.WriteString(connID)
	b.WriteByte(0)
	b.WriteString(name)
	b.WriteByte(0)
	if tok != "" {
		sum := sha256.Sum256([]byte(tok))
		b.WriteString(hex.EncodeToString(sum[:]))
	}
	b.WriteByte(0)
	b.WriteString(cwd)
	b.WriteByte(0)
	b.WriteString(req.Method)
	b.WriteByte(0)
	if json.Compact(&b, req.Params) != nil {
		b.Write(req.Params)
	}
	return b.String()
}

// splitCallKey splits a key built by callKey into its session/client
// scope prefix (including the trailing NUL) and the method+params tail.
func splitCallKey(key string) (scope, rest string, ok bool) {
	n := 0
	for i := range len(key) {
		if key[i] == 0 {
			n++
			if n == 4 {
				return key[:i+1], key[i+1:], true
			}
		}
	}
	return "", "", false
}
