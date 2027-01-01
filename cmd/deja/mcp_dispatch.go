package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/mcpserver"
)

// The dispatch used to answer one request at a time, in the order they came.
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
// the next reply instead. The state machine behind all of it lives in
// internal/mcpserver; what stays here is what a request does — the handler,
// the deadline, and the shaping a reply gets on its way out.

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
var (
	mcpHandlerMu sync.RWMutex
	mcpHandler   = handleMCP
)

func getMCPHandler() func(string, mcpserver.Request) (any, int, string) {
	mcpHandlerMu.RLock()
	h := mcpHandler
	mcpHandlerMu.RUnlock()
	return h
}

func setMCPHandler(fn func(string, mcpserver.Request) (any, int, string)) func() {
	mcpHandlerMu.Lock()
	prev := mcpHandler
	mcpHandler = fn
	mcpHandlerMu.Unlock()
	return func() {
		mcpHandlerMu.Lock()
		mcpHandler = prev
		mcpHandlerMu.Unlock()
	}
}

// newMCPSurface builds the dispatch server for one session: the handler that
// answers requests — deja's tool, or the profile's context_search when
// contextOnly — plus the idle hook, the deadline, and the shaping a reply
// gets on its way out.
func newMCPSurface(dir string, enc *json.Encoder, contextOnly bool, idle *idleRelease) *mcpserver.Server {
	var idleHook mcpserver.Idle
	if idle != nil {
		idleHook = mcpIdleHook{idle}
	}
	return mcpserver.New(dir, enc, mcpserver.Config{
		Handler: func(req mcpserver.Request) (any, int, string) {
			var res any
			var code int
			var msg string
			dispatch := func() {
				if contextOnly {
					res, code, msg = handleContextMCP(dir, req)
					return
				}
				res, code, msg = getMCPHandler()(dir, req)
			}
			withMCPClientSession(mcpSessionOf(req), func() {
				if sc, ok := req.Scope.(mcpSessionScope); ok && sc.cwdCaptured {
					withMCPWorkingDir(sc.cwd, dispatch)
					return
				}
				dispatch()
			})
			return res, code, msg
		},
		Idle:        idleHook,
		Deadline:    mcpSurfaceDeadline(contextOnly),
		TrackServed: !contextOnly,
		LateLabel:   mcpLateLabel,
		Decorate:    mcpLateDecorate(contextOnly),
		OverdueNote: mcpOverdueReply(contextOnly),
		Building:    mcpBuildingLine,
	})
}

// mcpSurfaceDeadline is how long a tools/call may run before it is answered.
// The profile wants a stable answer well inside the client's call timeout, so
// its budget caps whatever DEJA_MCP_DEADLINE says.
func mcpSurfaceDeadline(contextOnly bool) time.Duration {
	if contextOnly && (mcpDeadline <= 0 || mcpDeadline > contextSearchBudget) {
		return contextSearchBudget
	}
	return mcpDeadline
}

// mcpIdleHook hands the server the session's idle watcher. The wrapper keeps a
// nil release legal: a session without a watcher calls into nothing.
type mcpIdleHook struct{ r *idleRelease }

func (h mcpIdleHook) Begin() { h.r.begin() }
func (h mcpIdleHook) End()   { h.r.end() }

// mcpLateDecorate is the reply shaping: kept answers of other recalls ride on
// top of a tools/call reply. The profile shapes nothing.
func mcpLateDecorate(contextOnly bool) func(mcpserver.LateView, string, any) any {
	if contextOnly {
		return nil
	}
	return withLateAnswers
}

// mcpOverdueReply is what a tools/call is answered with when it runs past the
// deadline. The note never passes the handler, so it gets its protocol
// version's result fields here.
func mcpOverdueReply(contextOnly bool) func(mcpserver.Request, string) (any, int, string) {
	return func(req mcpserver.Request, building string) (any, int, string) {
		if contextOnly {
			return modernMCPResult(req, contextSearchError(contextSearchSlow), contextSearchServerName), 0, ""
		}
		return modernMCPResult(req, toolText(mcpOverdueNote(mcpDeadline, building)), "deja"), 0, ""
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

func mcpSessionConnKey(sess *mcpClientSession) string {
	if sess != nil {
		if id := sess.connIDValue(); id != "" {
			return id
		}
	}
	return mcpConnID()
}
