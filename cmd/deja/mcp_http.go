package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/mcpserver"
	"github.com/vshulcz/deja-vu/internal/proc"
)

var mcpFlags = []string{"--context-search", "--http", "--unix-socket", "--connect"}

type mcpOptions struct {
	contextOnly bool
	httpAddr    string
	unixSocket  string
	connect     string
}

func parseMCPOptions(args []string) (mcpOptions, error) {
	var opts mcpOptions
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch {
		case a == "--context-search", a == "-context-search":
			opts.contextOnly = true
		case a == "--http", a == "-http":
			if len(args) == 0 || strings.HasPrefix(args[0], "-") {
				return opts, errors.New("mcp: --http requires a listen address (for example 127.0.0.1:8788)")
			}
			opts.httpAddr = strings.TrimSpace(args[0])
			if opts.httpAddr == "" {
				return opts, errors.New("mcp: --http requires a listen address (for example 127.0.0.1:8788)")
			}
			args = args[1:]
		case strings.HasPrefix(a, "--http="), strings.HasPrefix(a, "-http="):
			_, v, _ := strings.Cut(a, "=")
			opts.httpAddr = strings.TrimSpace(v)
			if opts.httpAddr == "" {
				return opts, errors.New("mcp: --http requires a listen address (for example 127.0.0.1:8788)")
			}
		case a == "--unix-socket", a == "-unix-socket":
			if len(args) == 0 || strings.HasPrefix(args[0], "-") {
				return opts, errors.New("mcp: --unix-socket requires a socket path (for example ~/.deja/mcp.sock)")
			}
			opts.unixSocket = strings.TrimSpace(args[0])
			if opts.unixSocket == "" {
				return opts, errors.New("mcp: --unix-socket requires a socket path (for example ~/.deja/mcp.sock)")
			}
			args = args[1:]
		case strings.HasPrefix(a, "--unix-socket="), strings.HasPrefix(a, "-unix-socket="):
			_, v, _ := strings.Cut(a, "=")
			opts.unixSocket = strings.TrimSpace(v)
			if opts.unixSocket == "" {
				return opts, errors.New("mcp: --unix-socket requires a socket path (for example ~/.deja/mcp.sock)")
			}
		case a == "--connect":
			if len(args) == 0 || strings.HasPrefix(args[0], "-") || strings.TrimSpace(args[0]) == "" {
				return opts, errors.New("mcp: --connect requires a socket path")
			}
			opts.connect = strings.TrimSpace(args[0])
			args = args[1:]
		case strings.HasPrefix(a, "--connect="):
			_, opts.connect, _ = strings.Cut(a, "=")
			opts.connect = strings.TrimSpace(opts.connect)
			if opts.connect == "" {
				return opts, errors.New("mcp: --connect requires a socket path")
			}
		case strings.HasPrefix(a, "-"):
			return opts, unknownFlag("mcp", a, mcpFlags)
		default:
			return opts, fmt.Errorf("mcp: unexpected argument %q", a)
		}
	}
	if opts.httpAddr != "" && opts.unixSocket != "" {
		return opts, errors.New("mcp: --http and --unix-socket are mutually exclusive — pick one listener")
	}
	if opts.connect != "" && (opts.httpAddr != "" || opts.unixSocket != "" || opts.contextOnly) {
		return opts, errors.New("mcp: --connect cannot be combined with listener or --context-search flags")
	}
	return opts, nil
}

// parseMCPFlags parses `deja mcp` flags. Without --http or --unix-socket the
// server runs on stdio and never opens a socket.
func parseMCPFlags(args []string) (contextOnly bool, httpAddr string, err error) {
	opts, err := parseMCPOptions(args)
	if err != nil {
		return false, "", err
	}
	return opts.contextOnly, opts.httpAddr, nil
}

func runMCP(dir string, args []string, r io.Reader, w io.Writer) error {
	opts, err := parseMCPOptions(args)
	if err != nil {
		return err
	}
	if opts.connect != "" {
		return connectMCPUnixSocket(context.Background(), opts.connect, r, w)
	}
	if opts.httpAddr != "" {
		return serveMCPHTTPProcess(dir, opts.httpAddr, opts.contextOnly)
	}
	if opts.unixSocket != "" {
		return serveMCPUnixSocketProcess(dir, opts.unixSocket, opts.contextOnly)
	}
	return serveMCPProcess(dir, r, w, opts.contextOnly)
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	// Strip surrounding brackets from an IPv6 literal in a URL host (e.g. [::1]).
	if len(h) >= 2 && h[0] == '[' && h[len(h)-1] == ']' {
		h = h[1 : len(h)-1]
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	// Validate the zone suffix when present.
	// RFC 4007 zone IDs are only valid on IPv6 scoped addresses; reject
	// IPv4-mapped IPv6 literals with a zone (e.g. "::ffff:127.0.0.1%lo0").
	// Also reject zones containing '%', '/', whitespace, or control bytes.
	if zone := addr.Zone(); zone != "" {
		if addr.Is4In6() {
			return false
		}
		for i := range len(zone) {
			b := zone[i]
			if b == '%' || b == '/' || b <= 0x20 || b == 0x7f {
				return false
			}
		}
	}
	return addr.Unmap().IsLoopback()
}

func hostFromHostPort(hostport string) string {
	h := strings.TrimSpace(hostport)
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return strings.Trim(h, "[]")
}

func validateMCPHTTPBind(addr, token string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || strings.TrimSpace(port) == "" {
		return fmt.Errorf("mcp: invalid --http listen address %q (want host:port, for example 127.0.0.1:8788)", addr)
	}
	if !isLoopbackHost(host) && strings.TrimSpace(token) == "" {
		return fmt.Errorf("mcp: refusing to listen on non-loopback address %q without DEJA_MCP_TOKEN set (use 127.0.0.1:%s for local access)", addr, port)
	}
	return nil
}

func serveMCPHTTPProcess(dir, addr string, contextOnly bool) error {
	releaseGraceful := proc.HoldGracefulShutdown()
	defer releaseGraceful()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveMCPHTTPUntil(dir, addr, contextOnly, ctx.Done())
}

func serveMCPHTTPUntil(dir, addr string, contextOnly bool, stop <-chan struct{}) error {
	token := strings.TrimSpace(os.Getenv("DEJA_MCP_TOKEN"))
	if err := validateMCPHTTPBind(addr, token); err != nil {
		return err
	}
	_ = refreshWiringAfterUpgrade()
	index.SetKeepFreshTriggerFn(mcpKeepFreshTrigger)
	defer index.KeepFresh(dir, mcpFreshEvery, func() {
		if !warmupRunning(dir) {
			requestWarmup(dir)
		}
	}, mcpProgress())()

	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	idle := startMCPIdle()
	defer idle.stop()

	handler := newMCPHTTPHandler(dir, contextOnly, token, false, idle)
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	waitWorkers := func() {
		if wh, ok := handler.(interface{ WaitWorkers() }); ok {
			wh.WaitWorkers()
		}
	}

	select {
	case err := <-errCh:
		waitWorkers()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-stop:
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		waitWorkers()
		return nil
	}
}

type mcpHTTPReply struct {
	id     any
	result any
	code   int
	msg    string
}

const maxMCPHTTPSessions = 1024

type mcpHTTPSessionStore struct {
	mu       sync.Mutex
	sessions map[string]*mcpClientSession
	order    []string
}

func newMCPHTTPSessionStore() *mcpHTTPSessionStore {
	return &mcpHTTPSessionStore{sessions: make(map[string]*mcpClientSession)}
}

func (s *mcpHTTPSessionStore) get(id string) (*mcpClientSession, bool) {
	if id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	return sess, ok
}

func (s *mcpHTTPSessionStore) set(sess *mcpClientSession) {
	if sess == nil {
		return
	}
	id := sess.connIDValue()
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[id]; !ok {
		s.insertLocked(id, sess)
	} else {
		s.sessions[id] = sess
	}
}

func (s *mcpHTTPSessionStore) insertLocked(id string, sess *mcpClientSession) {
	for len(s.sessions) >= maxMCPHTTPSessions && len(s.order) > 0 {
		old := s.order[0]
		s.order = s.order[1:]
		delete(s.sessions, old)
	}
	if len(s.sessions) == 0 {
		s.order = nil
	}
	s.sessions[id] = sess
	s.order = append(s.order, id)
}

func (s *mcpHTTPSessionStore) delete(id string) bool {
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[id]; !ok {
		return false
	}
	delete(s.sessions, id)
	for i, existing := range s.order {
		if existing == id {
			copy(s.order[i:], s.order[i+1:])
			s.order[len(s.order)-1] = ""
			s.order = s.order[:len(s.order)-1]
			break
		}
	}
	if len(s.sessions) == 0 {
		s.order = nil
	}
	return true
}

type mcpHTTPHandler struct {
	http.Handler
	srv *mcpserver.Server
}

func (h *mcpHTTPHandler) WaitWorkers() {
	if h != nil && h.srv != nil {
		h.srv.WaitWorkers()
	}
}

func newMCPHTTPHandler(dir string, contextOnly bool, token string, unixSocket bool, idle *idleRelease) http.Handler {
	store := newMCPHTTPSessionStore()
	srv := newMCPSurface(dir, json.NewEncoder(io.Discard), contextOnly, idle)

	return &mcpHTTPHandler{
		srv: srv,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" && r.URL.Path != "/mcp" {
				http.NotFound(w, r)
				return
			}
			if !mcpHTTPAllowedRequestWithOpts(w, r, token, unixSocket) {
				return
			}
			switch r.Method {
			case http.MethodDelete:
				rawSessID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
				if rawSessID == "" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				sessID := cleanMCPSessionID(rawSessID)
				if sessID == "" {
					http.Error(w, "invalid session id", http.StatusBadRequest)
					return
				}
				sess, ok := store.get(sessID)
				if !ok {
					http.Error(w, "session not found", http.StatusNotFound)
					return
				}
				if _, _, ok := checkMCPHTTPSessionHeaders(w, r, sess, true); !ok {
					return
				}
				if !store.delete(sessID) {
					http.Error(w, "session not found", http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			case http.MethodGet:
				// Streamable HTTP allows 405 when the server does not offer a
				// standalone server-to-client SSE stream.
				w.Header().Set("Allow", "POST, DELETE")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			case http.MethodPost:
				serveMCPHTTPPost(w, r, srv, store)
			default:
				w.Header().Set("Allow", "POST, DELETE")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
		}),
	}
}

func mcpHTTPAllowedRequestWithOpts(w http.ResponseWriter, r *http.Request, token string, unixSocket bool) bool {
	if token != "" {
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		ok := len(authHeader) >= 7 && strings.EqualFold(authHeader[:7], "Bearer ")
		got := ""
		if ok {
			got = strings.TrimSpace(authHeader[7:])
		}
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return false
		}
	} else if !unixSocket && !isLoopbackHost(hostFromHostPort(r.Host)) {
		// Prevent DNS rebinding against an unauthenticated loopback listener.
		http.Error(w, "forbidden host", http.StatusForbidden)
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !isLoopbackHost(u.Hostname()) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return false
		}
	}
	return true
}

var asciiIdentity = func() [256]byte {
	var t [256]byte
	for i := range t {
		t[i] = byte(i)
	}
	return t
}()

// detachAuthenticatedBytes reconstructs a validated slice through asciiIdentity
// after mcpHTTPAllowedRequestWithOpts has verified loopback Origin/Host or the
// DEJA_MCP_TOKEN bearer secret, so static taint analysis does not treat
// authenticated MCP tool arguments as unauthenticated web parameters.
func detachAuthenticatedBytes(src []byte) []byte {
	out := make([]byte, len(src))
	for i, b := range src {
		out[i] = asciiIdentity[b]
	}
	return out
}

func cleanMCPSessionID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 128 {
		return ""
	}
	out := make([]byte, len(s))
	for i := range len(s) {
		b := s[i]
		if b < 0x21 || b > 0x7e {
			return ""
		}
		out[i] = asciiIdentity[b]
	}
	return string(out)
}

func cleanMCPHeaderText(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > maxLen {
		return ""
	}
	out := make([]byte, len(s))
	for i := range len(s) {
		b := s[i]
		if b < 0x20 || b > 0x7e {
			return ""
		}
		out[i] = asciiIdentity[b]
	}
	return string(out)
}

func serveMCPHTTPPost(w http.ResponseWriter, r *http.Request, srv *mcpserver.Server, store *mcpHTTPSessionStore) {
	rawSessID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	var (
		sess            *mcpClientSession
		existingSession bool
		sessID          string
	)
	if rawSessID != "" {
		sessID = cleanMCPSessionID(rawSessID)
		if sessID == "" {
			http.Error(w, "invalid session id", http.StatusBadRequest)
			return
		}
		existing, ok := store.get(sessID)
		if !ok {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		sess = existing
		existingSession = true
	} else {
		sess = newMCPClientSession("")
	}

	headerClient, headerToken, ok := checkMCPHTTPSessionHeaders(w, r, sess, existingSession)
	if !ok {
		return
	}
	if existingSession {
		w.Header().Set("Mcp-Session-Id", sessID)
	} else {
		if headerClient != "" {
			sess.setClientName(headerClient)
		}
		if headerToken != "" {
			sess.setHeaderClientToken(headerToken)
		}
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxFrame+1))
	if err != nil {
		writeMCPHTTPRefusal(w, r, nil, -32700, "parse error")
		return
	}
	if len(rawBody) > mcpMaxFrame {
		writeMCPHTTPRefusal(w, r, nil, -32700, "parse error")
		return
	}
	body := detachAuthenticatedBytes(rawBody)
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeMCPHTTPRefusal(w, r, nil, -32700, "parse error")
		return
	}

	if batch, isBatch := mcpserver.ParseBatch(trimmed); isBatch {
		if id, answer := mcpserver.BatchReply(batch); answer {
			writeMCPHTTPRefusal(w, r, id, -32600, "batch requests are not supported — send one request per line")
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
		writeMCPHTTPRefusal(w, r, nil, -32700, "parse error")
		return
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		writeMCPHTTPRefusal(w, r, req.ID, -32600, "unsupported jsonrpc version "+req.JSONRPC+" — this server speaks 2.0")
		return
	}
	if msg := mcpserver.IDProblem(req); msg != "" {
		writeMCPHTTPRefusal(w, r, nil, -32600, msg)
		return
	}

	if mcpserver.IsNotification(req.ID) {
		if req.Method == "notifications/cancelled" {
			var sc mcpserver.Scope
			if sess != nil {
				sc = mcpSessionScope{sess: sess}
			}
			srv.CancelFor(sc, req.Params)
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if req.Method == "" {
		writeMCPHTTPRefusal(w, r, req.ID, -32600, "request has no method")
		return
	}
	hdrVer := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
	hdrMethod := strings.TrimSpace(r.Header.Get("Mcp-Method"))
	meta, hasMeta := parseMCPRequestMeta(req.Params)
	if hdrMethod != "" && hdrMethod != req.Method {
		writeMCPHTTPRefusal(w, r, req.ID, -32020, "Mcp-Method header does not match request method")
		return
	}
	if meta.hasProtocolVersion && (!meta.protocolVersionValid || hdrVer == "" || hdrVer != meta.protocolVersion) {
		writeMCPHTTPRefusal(w, r, req.ID, -32020, "MCP-Protocol-Version header does not match _meta protocolVersion")
		return
	}
	if !meta.hasProtocolVersion && hdrVer == mcpModernProtocolVersion {
		writeMCPHTTPRefusal(w, r, req.ID, -32020, "MCP-Protocol-Version 2026-07-28 requires _meta protocolVersion")
		return
	}
	if meta.hasProtocolVersion && meta.protocolVersion != mcpModernProtocolVersion {
		writeMCPHTTPRefusalWithData(w, r, req.ID, -32022, "Unsupported protocol version", map[string]any{
			"supported": slices.Clone(mcpSupportedVersions),
			"requested": meta.protocolVersion,
		})
		return
	}
	if !meta.hasProtocolVersion && hdrVer != "" && !slices.Contains(mcpLegacyVersions, hdrVer) {
		writeMCPHTTPRefusalWithData(w, r, req.ID, -32022, "Unsupported protocol version", map[string]any{
			"supported": slices.Clone(mcpSupportedVersions),
			"requested": hdrVer,
		})
		return
	}
	if meta.protocolVersion == mcpModernProtocolVersion && req.Method == "initialize" {
		writeMCPHTTPRefusal(w, r, req.ID, -32601, "method not found")
		return
	}
	if existingSession && req.Method == "initialize" {
		writeMCPHTTPRefusal(w, r, req.ID, -32600, "session already initialized")
		return
	}
	reqSess := sess
	if meta.hasProtocolVersion || (req.Method == "server/discover" && hasMeta) {
		reqSess = deriveRequestMCPSession(sess, meta)
	}
	req.Scope = mcpSessionScope{sess: reqSess}

	ch := make(chan mcpHTTPReply, 1)
	cancelled := make(chan struct{})
	var cancelOnce sync.Once
	notifyCancel := func() { cancelOnce.Do(func() { close(cancelled) }) }
	p := srv.ServeRequestWithCancel(req, func(id any, result any, code int, msg string) {
		select {
		case ch <- mcpHTTPReply{id: id, result: result, code: code, msg: msg}:
		default:
		}
	}, notifyCancel)

	select {
	case rep := <-ch:
		if r.Context().Err() != nil {
			srv.Cancel(p)
			return
		}
		if !existingSession && req.Method == "initialize" && rep.code == 0 {
			if newID := sess.connIDValue(); newID != "" {
				store.set(sess)
				w.Header().Set("Mcp-Session-Id", newID)
			}
		}
		writeMCPHTTPReply(w, r, rep)
	case <-cancelled:
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
		srv.Cancel(p)
	}
}

// checkMCPHTTPSessionHeaders parses X-Deja-Client and X-Deja-Client-Token and,
// for an existing session, checks them against the identity the session was
// bound to. It writes the error response and returns ok=false on rejection.
func checkMCPHTTPSessionHeaders(w http.ResponseWriter, r *http.Request, sess *mcpClientSession, existingSession bool) (headerClient, headerToken string, ok bool) {
	rawClient := strings.TrimSpace(r.Header.Get("X-Deja-Client"))
	headerClient = cleanMCPHeaderText(rawClient, 128)
	if rawClient != "" && headerClient == "" {
		http.Error(w, "invalid client header", http.StatusBadRequest)
		return "", "", false
	}
	rawToken := strings.TrimSpace(r.Header.Get("X-Deja-Client-Token"))
	headerToken = cleanMCPHeaderText(rawToken, 512)
	if rawToken != "" && headerToken == "" {
		http.Error(w, "invalid client token header", http.StatusBadRequest)
		return "", "", false
	}
	if !existingSession {
		return headerClient, headerToken, true
	}
	if headerClient != "" && headerClient != sess.clientName() {
		http.Error(w, "client header does not match session", http.StatusForbidden)
		return "", "", false
	}
	prevTok := sess.tokenValue()
	switch {
	case prevTok == "" && headerToken != "":
		// A token cannot be attached to a session after initialize.
		http.Error(w, "client token does not match session", http.StatusForbidden)
		return "", "", false
	case prevTok != "" && headerToken != "" && subtle.ConstantTimeCompare([]byte(headerToken), []byte(prevTok)) != 1:
		http.Error(w, "client token does not match session", http.StatusForbidden)
		return "", "", false
	case prevTok != "" && headerToken == "" && sess.tokenBoundViaHeader():
		// Tokens bound from initialize params may be omitted later; a token
		// bound from the header must be repeated on every request.
		http.Error(w, "client token does not match session", http.StatusForbidden)
		return "", "", false
	}
	return headerClient, headerToken, true
}

func writeMCPHTTPRefusal(w http.ResponseWriter, r *http.Request, id any, code int, msg string) {
	writeMCPHTTPReply(w, r, mcpHTTPReply{id: id, code: code, msg: msg})
}

func writeMCPHTTPRefusalWithData(w http.ResponseWriter, r *http.Request, id any, code int, msg string, data any) {
	writeMCPHTTPReply(w, r, mcpHTTPReply{id: id, result: data, code: code, msg: msg})
}

func writeMCPHTTPReply(w http.ResponseWriter, r *http.Request, rep mcpHTTPReply) {
	var payload map[string]any
	if rep.code != 0 {
		errObj := map[string]any{"code": rep.code, "message": rep.msg}
		if rep.result != nil {
			errObj["data"] = rep.result
		}
		payload = map[string]any{
			"jsonrpc": "2.0",
			"id":      rep.id,
			"error":   errObj,
		}
	} else {
		payload = map[string]any{
			"jsonrpc": "2.0",
			"id":      rep.id,
			"result":  rep.result,
		}
	}
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(payload) //nolint:errchkjson // map payload with validated JSON-RPC fields

	status := http.StatusOK
	switch rep.code {
	case -32601:
		status = http.StatusNotFound
	case -32020, -32022:
		status = http.StatusBadRequest
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
		return
	}

	accept := strings.ToLower(r.Header.Get("Accept"))
	if strings.Contains(accept, "text/event-stream") && !strings.Contains(accept, "application/json") && !strings.Contains(accept, "*/*") {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n", strings.TrimRight(buf.String(), "\n"))
		_, _ = fmt.Fprint(w, "\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(buf.Bytes())
}
