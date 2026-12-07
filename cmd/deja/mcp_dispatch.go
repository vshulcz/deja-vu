package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

// The server used to answer one request at a time, in the order they came.
// Agents send tool calls in parallel, so a slow call held up every call behind
// it, and a client times each call from its own send: on opencode, whose limit
// is 30s, four blames sent together all died at 30.0s while the first one was
// still catching the index up. A cancelled request kept its place in the queue,
// and nothing the server did put an upper bound on the wait.
//
// Now requests that touch the index run beside each other, a few at a time; a
// cancelled one that has not started is dropped; and a tools/call that is
// still running at mcpDeadline is answered with a note instead of a timeout.
// The work keeps going, and the same call asked again joins it or picks up its
// answer. Agents rarely ask again: in real transcripts they repeated the call
// 2 times of 47 and moved on, so a recall that found something rides on top of
// the next reply instead.

// mcpWorkers is how many requests may read the index at once. Search is
// already parallel inside one query, so more than this buys little.
const mcpWorkers = 4

// mcpLateTTL is how long an answer that came in after its deadline waits for
// the agent to ask again.
const mcpLateTTL = 10 * time.Minute

// mcpDeadline is how long a tools/call may run before it is answered with a
// note. Clients give up at 30s (opencode) or 60s (Codex); the reply has to land
// before the first of them. DEJA_MCP_DEADLINE overrides it, in seconds or as a
// Go duration; 0 turns it off.
var mcpDeadline = mcpDurationFrom(os.Getenv("DEJA_MCP_DEADLINE"), 20*time.Second)

// mcpDurationFrom reads one of the server's timing variables: seconds, or a
// Go duration, with 0 for off. A value that does not parse, or a negative
// one, keeps def.
func mcpDurationFrom(v string, def time.Duration) time.Duration {
	// A minus sign is refused before parsing: -0 and -0.5ns would parse as
	// zero and turn the timer off.
	if v == "" || strings.HasPrefix(v, "-") {
		return def
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 && n*float64(time.Second) < 1<<63 {
		return time.Duration(n * float64(time.Second))
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	return def
}

// mcpHandler answers one request. A variable so tests can make one slow.
var mcpHandler = handleMCP

// mcpInline are the methods answered on the read loop. They must not wait
// behind a tool call, though initialize reads the index for its instructions.
var mcpInline = map[string]bool{
	"initialize": true, "ping": true, "tools/list": true,
	"prompts/list": true, "resources/templates/list": true,
}

type mcpServer struct {
	dir   string
	enc   *json.Encoder
	slots chan struct{}
	open  sync.WaitGroup // requests not answered yet
	// contextOnly serves the External Context profile instead of deja's tool.
	contextOnly bool
	handler     func(string, rpcRequest) (any, int, string)
	// idle is told of every call that reads the index (mcp_idle.go).
	idle *idleRelease

	mu      sync.Mutex
	werr    error
	pending map[string]*mcpPending // by request id
	running map[string]*mcpWork    // by call key
	late    map[string]mcpLate     // by call key
}

type mcpPending struct {
	id         any
	pendingKey string
	key        string
	answered   bool
	cancelled  bool
	timer      *time.Timer
	reply      func(id any, result any, code int, msg string)
}

type mcpWork struct {
	waiters []*mcpPending
}

type mcpLate struct {
	result any
	code   int
	msg    string
	at     time.Time
	// served is how many sessions the answer came from; label names the
	// call for an agent that has moved on to another.
	served int
	label  string
}

func newMCPServer(dir string, enc *json.Encoder) *mcpServer {
	return &mcpServer{
		dir:     dir,
		enc:     enc,
		slots:   make(chan struct{}, mcpWorkers),
		handler: mcpHandler,
		pending: map[string]*mcpPending{},
		running: map[string]*mcpWork{},
		late:    map[string]mcpLate{},
	}
}

// writeErr is the first failed write, which ends the session.
func (s *mcpServer) writeErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.werr
}

// replyLocked writes one answer. s.mu is held, so replies never interleave.
func (s *mcpServer) replyLocked(id any, result any, code int, msg string) {
	if code != 0 {
		writeRPCError(s.enc, id, code, msg)
		return
	}
	if err := s.enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil && s.werr == nil {
		s.werr = err
	}
}

func (s *mcpServer) replyPendingLocked(p *mcpPending, result any, code int, msg string) {
	if p.reply != nil {
		p.reply(p.id, result, code, msg)
		return
	}
	s.replyLocked(p.id, result, code, msg)
}

// serve answers one request that is owed a reply.
func (s *mcpServer) serve(req rpcRequest) {
	s.serveRequest(req, nil)
}

func (s *mcpServer) serveRequest(req rpcRequest, reply func(id any, result any, code int, msg string)) *mcpPending {
	if mcpInline[req.Method] {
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
	pendingKey := mcpPendingKey(req.session, req.ID)
	key := mcpCallKey(req)
	p := &mcpPending{id: req.ID, pendingKey: pendingKey, key: key, reply: reply}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.late[key]; ok {
		delete(s.late, key)
		if time.Since(l.at) < mcpLateTTL {
			s.replyPendingLocked(p, s.withLateLocked(key, l.result), l.code, l.msg)
			return nil
		}
	}
	s.open.Add(1)
	s.pending[pendingKey] = p
	if d := s.deadline(); req.Method == "tools/call" && d > 0 {
		p.timer = time.AfterFunc(d, func() { s.overdue(p) })
	}
	if w, ok := s.running[key]; ok {
		// The same call is already in flight — an agent asking again after a
		// deadline note, or the same question sent twice. It gets that answer
		// rather than a second search.
		w.waiters = append(w.waiters, p)
		return p
	}
	w := &mcpWork{waiters: []*mcpPending{p}}
	s.running[key] = w
	go s.run(req, w)
	return p
}

func (s *mcpServer) cancelPending(p *mcpPending) {
	if p == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.answered {
		return
	}
	p.cancelled = true
	s.answerLocked(p)
}

func (s *mcpServer) run(req rpcRequest, w *mcpWork) {
	s.slots <- struct{}{}
	s.mu.Lock()
	wanted := false
	for _, p := range w.waiters {
		wanted = wanted || !p.cancelled
	}
	if !wanted {
		delete(s.running, mcpCallKey(req))
		s.mu.Unlock()
		<-s.slots
		return
	}
	s.mu.Unlock()

	var served int
	if req.Method == "tools/call" && !s.contextOnly {
		req.served = &served
	}
	result, code, msg := s.handle(req)
	<-s.slots

	s.mu.Lock()
	defer s.mu.Unlock()
	key := mcpCallKey(req)
	delete(s.running, key)
	delivered := false
	for _, p := range w.waiters {
		if p.answered {
			continue
		}
		s.answerLocked(p)
		out := result
		if !delivered && code == 0 {
			out = s.withLateLocked(key, result)
		}
		s.replyPendingLocked(p, out, code, msg)
		delivered = true
	}
	if !delivered && code == 0 {
		// Everyone who asked was told to come back. Keep the answer for them.
		s.pruneLateLocked()
		s.late[key] = mcpLate{result: result, code: code, msg: msg, at: time.Now(), served: served, label: mcpLateLabel(req)}
	}
}

// answerLocked marks p as done; it gets no further reply.
func (s *mcpServer) answerLocked(p *mcpPending) {
	if p.answered {
		return
	}
	p.answered = true
	if p.timer != nil {
		p.timer.Stop()
	}
	delete(s.pending, p.pendingKey)
	s.open.Done()
}

// overdue answers a tools/call that is still running at the deadline.
func (s *mcpServer) overdue(p *mcpPending) {
	// Read outside the lock: it looks at the index directory, and the lock is
	// what every reply waits on.
	building := mcpBuildingLine(s.dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.answered {
		return
	}
	s.answerLocked(p)
	if s.contextOnly {
		s.replyPendingLocked(p, contextSearchError(contextSearchSlow), 0, "")
		return
	}
	s.replyPendingLocked(p, s.withLateLocked(p.key, toolText(mcpOverdueNote(mcpDeadline, building))), 0, "")
}

// handle answers one request on whichever surface this server serves.
func (s *mcpServer) handle(req rpcRequest) (any, int, string) {
	if req.Method == "initialize" || !mcpInline[req.Method] {
		s.idle.begin()
		defer s.idle.end()
	}
	var res any
	var code int
	var msg string
	withMCPClientSession(req.session, func() {
		if s.contextOnly {
			res, code, msg = handleContextMCP(s.dir, req)
			return
		}
		if s.handler != nil {
			res, code, msg = s.handler(s.dir, req)
			return
		}
		res, code, msg = mcpHandler(s.dir, req)
	})
	return res, code, msg
}

// deadline is how long a tools/call may run before it is answered. The
// profile wants a stable answer well inside the client's call timeout, so
// its budget caps whatever DEJA_MCP_DEADLINE says.
func (s *mcpServer) deadline() time.Duration {
	if s.contextOnly && (mcpDeadline <= 0 || mcpDeadline > contextSearchBudget) {
		return contextSearchBudget
	}
	return mcpDeadline
}

// cancelFor handles notifications/cancelled for a client session. A request the
// client gave up on is owed no reply, and if nobody else is waiting on its
// work, the work is not started.
func (s *mcpServer) cancelFor(sess *mcpClientSession, params json.RawMessage) {
	var c struct {
		RequestID any `json:"requestId"`
	}
	if json.Unmarshal(params, &c) != nil || c.RequestID == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[mcpPendingKey(sess, c.RequestID)]
	if !ok && sess == nil {
		p, ok = s.pending[mcpIDKey(c.RequestID)]
	}
	if !ok {
		return
	}
	p.cancelled = true
	s.answerLocked(p)
}

// wait returns once every request read so far has been answered.
func (s *mcpServer) wait() { s.open.Wait() }

func (s *mcpServer) pruneLateLocked() {
	for k, l := range s.late {
		if time.Since(l.at) >= mcpLateTTL {
			delete(s.late, k)
		}
	}
}

// mcpOverdueNote is the reply to a call that ran past the deadline.
func mcpOverdueNote(d time.Duration, building string) string {
	var b bytes.Buffer
	b.WriteString("deja has not finished this call after " + d.Round(time.Second).String() + ", so this is not its answer.")
	if building != "" {
		b.WriteString(" " + building)
	} else {
		b.WriteString(" It is still running: call deja again with the same arguments in a minute and the answer comes back at once.")
	}
	return b.String()
}

// mcpBuildingLine is what an overdue call says when the reason is an index
// being built, as every other surface says it.
func mcpBuildingLine(dir string) string {
	if st := readWarmupStatus(dir); st != nil {
		return "deja is indexing this machine's history (" + st.progress() + "). Recall comes online when it finishes; ask again then."
	}
	if !index.HasManifest(dir) && index.RebuildInProgress(dir) {
		// A first run builds inside the call that found no index: 77s on a
		// 460 MB history, measured.
		return "deja is indexing this machine's history for the first time. Recall comes online when it finishes; ask again then."
	}
	return ""
}

func mcpIDKey(id any) string {
	b, err := json.Marshal(id)
	if err != nil {
		return ""
	}
	return string(b)
}

func mcpSessionConnKey(sess *mcpClientSession) string {
	if sess != nil {
		if id := sess.connIDValue(); id != "" {
			return id
		}
	}
	return mcpConnID()
}

func mcpPendingKey(sess *mcpClientSession, id any) string {
	key := mcpIDKey(id)
	if cid := mcpSessionConnKey(sess); cid != "" {
		return cid + "\x00" + key
	}
	return key
}

func sanitizeMCPKeyPart(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// mcpCallKey names a call by session/client scope and what it asks, so the
// same question asked twice within one session is one piece of work while
// distinct clients on a shared HTTP or Unix-socket server stay isolated.
func mcpCallKey(req rpcRequest) string {
	var b bytes.Buffer
	b.WriteString(sanitizeMCPKeyPart(mcpSessionConnKey(req.session)))
	b.WriteByte(0)
	b.WriteString(sanitizeMCPKeyPart(mcpActiveClientNameFor(req.session)))
	b.WriteByte(0)
	if tok := mcpActiveClientTokenFor(req.session); tok != "" {
		sum := sha256.Sum256([]byte(tok))
		b.WriteString(hex.EncodeToString(sum[:]))
	}
	b.WriteByte(0)
	b.WriteString(sanitizeMCPKeyPart(mcpWorkingDirFor(req.session)))
	b.WriteByte(0)
	b.WriteString(req.Method)
	b.WriteByte(0)
	if json.Compact(&b, req.Params) != nil {
		b.Write(req.Params)
	}
	return b.String()
}

// mcpSplitCallKey splits a key built by mcpCallKey into its session/client
// scope prefix (including the trailing NUL) and the method+params tail.
func mcpSplitCallKey(key string) (scope, rest string, ok bool) {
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

// refuse writes an error reply from the read loop.
func (s *mcpServer) refuse(id any, code int, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeRPCError(s.enc, id, code, msg)
}
