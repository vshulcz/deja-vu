package main

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/mcpserver"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// rpcRequest is one JSON-RPC request as it moves from the transport into the
// dispatch. The shape — and the validation a frame goes through before
// anything answers it — lives in internal/mcpserver now; this alias keeps the
// names the handlers were written against.
type rpcRequest = mcpserver.Request

// mcpSessionScope adapts a client session to the server's Scope, so dispatch
// keys a call by the session it came in on.
type mcpSessionScope struct {
	sess        *mcpClientSession
	cwd         string
	cwdCaptured bool
}

func (s mcpSessionScope) ConnID() string      { return mcpSessionConnKey(s.sess) }
func (s mcpSessionScope) ClientName() string  { return mcpActiveClientNameFor(s.sess) }
func (s mcpSessionScope) ClientToken() string { return mcpActiveClientTokenFor(s.sess) }
func (s mcpSessionScope) WorkingDir() string {
	if s.cwdCaptured {
		return s.cwd
	}
	return mcpWorkingDirFor(s.sess)
}

func (s mcpSessionScope) Snapshot(method string) mcpserver.Scope {
	if s.cwdCaptured || method == "initialize" {
		return s
	}
	s.cwd = mcpWorkingDirFor(s.sess)
	s.cwdCaptured = true
	return s
}

// mcpSessionOf unwraps the session a request carried, or nil for the unnamed
// stdio client.
func mcpSessionOf(req rpcRequest) *mcpClientSession {
	if s, ok := req.Scope.(mcpSessionScope); ok {
		return s.sess
	}
	return nil
}

const mcpMaxFrame = 10 * 1024 * 1024

func serveMCP(dir string, r io.Reader, w io.Writer) error {
	return serveMCPAs(dir, r, w, false, nil)
}

// serveMCPAs serves either deja's own tool or, with contextOnly, the single
// context_search tool of Qwen Code's External Context MCP Profile v1.
func serveMCPAs(dir string, r io.Reader, w io.Writer, contextOnly bool, idle *idleRelease) error {
	sess := newMCPClientSession(newMCPConn())
	mcpConn.Store(sess.connIDValue())
	br := bufio.NewReaderSize(r, 64*1024)
	return serveMCPBuffered(dir, br, w, contextOnly, sess, "", idle)
}

func serveMCPBuffered(dir string, br *bufio.Reader, w io.Writer, contextOnly bool, sess *mcpClientSession, authToken string, idle *idleRelease) error {
	if sess == nil {
		sess = newMCPClientSession(newMCPConn())
	}
	enc := json.NewEncoder(w)
	srv := newMCPSurface(dir, enc, contextOnly, idle)
	for {
		if werr := srv.WriteErr(); werr != nil {
			srv.Wait()
			return werr
		}
		line, overlong, err := mcpserver.ReadLine(br, mcpMaxFrame)
		if overlong {
			// One oversized frame is reported as a parse error and skipped; the
			// server keeps serving instead of tearing down the whole session.
			srv.Refuse(nil, -32700, "parse error")
		} else if trimmed := strings.TrimSpace(string(line)); trimmed != "" {
			serveMCPFrame(srv, sess, authToken, trimmed)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && os.Getenv("DEJA_DEBUG") == "1" {
				fmt.Fprintf(os.Stderr, "deja mcp read error: %v\n", err)
			}
			// Input is over, but requests already read are still owed their
			// answers.
			srv.Wait()
			return srv.WriteErr()
		}
	}
}

func serveMCPFrame(srv *mcpserver.Server, sess *mcpClientSession, authToken, trimmed string) {
	if trimmed == "" {
		return
	}
	if batch, isBatch := mcpserver.ParseBatch(trimmed); isBatch {
		// A batch is valid JSON, and answering -32700 told a client its
		// bytes were corrupt when they were not — with a null id, so it
		// could not tell which of its requests died either. deja serves
		// one request per frame; the refusal says so (#1795). A batch
		// carrying nothing but notifications gets no reply at all, as a
		// notification does on its own line: the spec forbids answering
		// one, inside a batch or out of it.
		if id, answer := mcpserver.BatchReply(batch); answer {
			if authToken != "" && !sess.isAuthed() {
				srv.Refuse(id, -32001, "unauthorized")
				return
			}
			srv.Refuse(id, -32600, "batch requests are not supported — send one request per line")
		}
		return
	}
	var req rpcRequest
	if uerr := json.Unmarshal([]byte(trimmed), &req); uerr != nil {
		srv.Refuse(nil, -32700, "parse error")
		return
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		// The member that says which protocol the frame speaks. An
		// absent one is still served — clients in the wild omit it and
		// the request is unambiguous — but "1.0" asks for a protocol
		// this server does not speak and used to be answered anyway.
		srv.Refuse(req.ID, -32600, "unsupported jsonrpc version "+req.JSONRPC+" — this server speaks 2.0")
		return
	}
	if msg := mcpserver.IDProblem(req); msg != "" {
		srv.Refuse(nil, -32600, msg)
		return
	}
	if authToken != "" && !sess.isAuthed() {
		if !mcpRequestMatchesAuthToken(req.Params, authToken) {
			if !mcpserver.IsNotification(req.ID) {
				srv.Refuse(req.ID, -32001, "unauthorized")
			}
			return
		}
		sess.setAuthed(true)
	}
	meta, hasMeta := parseMCPRequestMeta(req.Params)
	reqSess := sess
	if meta.hasProtocolVersion || (req.Method == "server/discover" && hasMeta) {
		if sess != nil && !sess.isInitialized() && mcpWorkingDirFor(sess) == "" {
			if cleaned, ok := validMCPWorkingDir(meta.cwd); ok {
				setMCPWorkingDirFor(sess, cleaned)
			}
		}
		reqSess = deriveRequestMCPSession(sess, meta)
	}
	req.Scope = mcpSessionScope{sess: reqSess}
	switch {
	case !mcpserver.IsNotification(req.ID) && req.Method == "":
		srv.Refuse(req.ID, -32600, "request has no method")
	case !mcpserver.IsNotification(req.ID):
		srv.Serve(req)
	case req.Method == "notifications/cancelled":
		var sc mcpserver.Scope
		if reqSess != nil {
			sc = mcpSessionScope{sess: reqSess}
		}
		srv.CancelFor(sc, req.Params)
	}
}

func stripMCPBearer(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 7 && strings.EqualFold(s[:7], "Bearer ") {
		return strings.TrimSpace(s[7:])
	}
	return s
}

func mcpRequestMatchesAuthToken(params json.RawMessage, authToken string) bool {
	if authToken == "" {
		return true
	}
	var p struct {
		Token         string `json:"token"`
		Auth          string `json:"auth"`
		Authorization string `json:"authorization"`
		Meta          struct {
			Token         string `json:"token"`
			Auth          string `json:"auth"`
			Authorization string `json:"authorization"`
		} `json:"_meta"`
	}
	if len(bytes.TrimSpace(params)) > 0 {
		_ = json.Unmarshal(params, &p)
	}
	candidates := []string{
		strings.TrimSpace(p.Token),
		strings.TrimSpace(p.Meta.Token),
		stripMCPBearer(p.Authorization),
		stripMCPBearer(p.Meta.Authorization),
		stripMCPBearer(p.Auth),
		stripMCPBearer(p.Meta.Auth),
	}
	for _, cand := range candidates {
		if cand != "" && subtle.ConstantTimeCompare([]byte(cand), []byte(authToken)) == 1 {
			return true
		}
	}
	return false
}

func applyMCPInitializeClient(params json.RawMessage) {
	var p struct {
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
		ClientToken string `json:"clientToken"`
		Meta        struct {
			ClientToken     string `json:"clientToken"`
			DejaClientToken string `json:"dejaClientToken"`
			CWD             string `json:"dejaCwd"`
		} `json:"_meta"`
	}
	// A malformed or missing clientInfo only loses the client-specific
	// sentence; initialize itself must still succeed.
	_ = json.Unmarshal(params, &p)
	setMCPWorkingDir(p.Meta.CWD)
	// A repeated initialize on a multi-session transport must not rebind the
	// identity and token the session was authorized with.
	if sess := currentMCPClientSession(); sess != nil && sess.markInitialized() {
		return
	}
	name := strings.TrimSpace(p.ClientInfo.Name)
	if name != "" || currentMCPClientSession() == nil {
		setMCPClient(name)
	}
	tok := strings.TrimSpace(p.ClientToken)
	if tok == "" {
		tok = strings.TrimSpace(p.Meta.ClientToken)
	}
	if tok == "" {
		tok = strings.TrimSpace(p.Meta.DejaClientToken)
	}
	if tok != "" {
		setMCPClientToken(tok)
	}
}

func handleMCP(dir string, req rpcRequest) (any, int, string) {
	meta, _ := parseMCPRequestMeta(req.Params)
	if data, code, msg := validateMCPMetaProtocol(meta); code != 0 {
		return data, code, msg
	}
	if meta.protocolVersion == mcpModernProtocolVersion && req.Method == "initialize" {
		return nil, -32601, "method not found"
	}
	var res any
	var code int
	var msg string
	withMCPClientSession(mcpSessionOf(req), func() {
		res, code, msg = handleMCPSession(dir, req)
	})
	if code == 0 && meta.protocolVersion == mcpModernProtocolVersion {
		res = wrapModernMCPResult(res, "deja")
	}
	return res, code, msg
}

func handleMCPSession(dir string, req rpcRequest) (any, int, string) {
	switch req.Method {
	case "server/discover":
		return mcpDiscoverResult(
			map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
			mcpInstructions(dir, mcpActiveClientName()),
			"deja",
		), 0, ""
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		applyMCPInitializeClient(req.Params)
		return map[string]any{
			"protocolVersion": negotiateLegacyMCPVersion(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
			"serverInfo":      map[string]any{"name": "deja", "version": version},
			"instructions":    mcpInstructions(dir, mcpActiveClientName()),
		}, 0, ""
	case "tools/list":
		return map[string]any{"tools": []map[string]any{dejaTool()}}, 0, ""
	case "ping":
		// Part of the spec at the version we claim, and both sides must
		// answer it with an empty result. A host that pings for keepalive
		// is entitled to read an error as a stale connection and drop the
		// server, so this cannot fall through to -32601.
		return map[string]any{}, 0, ""
	case "resources/templates/list":
		// We declare a resources capability, so clients ask for its
		// templates. deja exposes concrete session resources and no URI
		// templates, and the empty list is the shape that says so —
		// an error here reads as a broken capability.
		return map[string]any{"resourceTemplates": []map[string]any{}}, 0, ""
	case "prompts/list":
		if err := checkMCPAccess(dir, "read", ""); err != nil {
			return nil, -32603, err.Error()
		}
		return map[string]any{"prompts": []map[string]any{dejaPrompt()}}, 0, ""
	case "prompts/get":
		return mcpPromptGet(dir, req.Params)
	case "resources/list":
		return mcpResourcesList(dir)
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, -32602, "invalid params"
		}
		return mcpResourceRead(dir, p.URI)
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, -32602, "invalid params"
		}
		text, err := callMCPToolServed(dir, p.Name, p.Arguments, req.Served)
		// A call the agent got wrong is invalid params. A tool that ran and
		// failed — a notes file it cannot write — is a result marked isError,
		// which the client hands to the model rather than to its own logs.
		var bad *mcpArgError
		if errors.As(err, &bad) {
			return nil, -32602, err.Error()
		}
		if err != nil {
			out := toolText(err.Error())
			out["isError"] = true
			return out, 0, ""
		}
		if stageMCPToolResult(dir, mcpClientName(), p.Name, p.Arguments, text) {
			return map[string]any{"content": []map[string]string{}}, 0, ""
		}
		return toolText(text), 0, ""
	default:
		return nil, -32601, "method not found"
	}
}

// mcpArgError is a tool call the caller can correct: an argument missing, of
// the wrong type, or naming something that is not there.
type mcpArgError struct{ msg string }

func (e *mcpArgError) Error() string { return e.msg }

func argErrorf(format string, args ...any) error {
	return &mcpArgError{fmt.Sprintf(format, args...)}
}

func asArgError(err error) error {
	if err == nil {
		return nil
	}
	return &mcpArgError{err.Error()}
}

func toolText(text string) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}
}

// decodeToolArgs reads a tool call's arguments. The field is optional in the
// protocol, so an absent one is an empty object rather than an error, and a
// decode failure is reported in terms of the argument the caller sent — an
// agent can fix `"query" must be a string`, it can do nothing with
// `json: cannot unmarshal number into Go struct field .query` (#1723).
func decodeToolArgs(tool string, raw json.RawMessage, into any) error {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	err := json.Unmarshal(raw, into)
	if err == nil {
		return nil
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		return argErrorf("%s: %q must be %s", tool, strings.TrimPrefix(typeErr.Field, "."), jsonTypeName(typeErr.Type.Kind()))
	}
	// A field's own decoder failing is not a malformed argument object, and
	// saying "arguments must be an object" about `{"limit":"five"}` sent the
	// agent to rewrite the one part of the call that was right. mcpNumber's
	// message names what it wanted; carry it rather than replacing it.
	if isJSONObject(raw) {
		return argErrorf("%s: %v", tool, err)
	}
	return argErrorf("%s: arguments must be an object", tool)
}

// isJSONObject reports whether the arguments really are a JSON object, so the
// two failures above can be told apart.
func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

// jsonTypeName names a Go kind the way the tool schema does, so the message
// matches what the caller was asked for rather than how it is stored.
func jsonTypeName(k reflect.Kind) string {
	switch k { //nolint:exhaustive // the schema only names these; every other kind it accepts is a number
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Map, reflect.Struct:
		return "an object"
	default:
		return "a number"
	}
}

// harnessFilterDescription names the filter's options without going stale.
// The description used to carry nine hand-written names and stood while
// sixteen more harnesses landed, so an agent reading the schema had no way to
// know it could ask for zed, cline or hermes — the filter takes any of them
// (#3382). A few names and a count cost a fraction of what listing them all
// would, and the count comes from the registry.
func harnessFilterDescription() string {
	var names []string
	for _, h := range sources.Registry() {
		// The notes source is deja's own; it is not an agent that wrote a session.
		if h.Name == "deja" {
			continue
		}
		names = append(names, h.Name)
	}
	if len(names) <= 4 {
		return "Agent: " + strings.Join(names, ", ") + "."
	}
	return fmt.Sprintf("Agent: %s and %d more (`deja doctor --sources`).",
		strings.Join(names[:4], ", "), len(names)-4)
}

// dejaToolDescription returns the consolidated MCP description embedded in the
// deja tool definition.
func dejaToolDescription() string {
	var b strings.Builder
	b.WriteString("This user's past sessions across AI coding tools here. " +
		"Skip for general docs/stdlib unrelated to this repo or history. " +
		"Call BEFORE your first edit in a task (blame/how/recall), BEFORE any plan/review or recommendation (inline constraints), BEFORE claiming absence, AFTER failures (fix), and BEFORE calling work done (recall). " +
		"Mid-task on concrete names/errors, batch recall with reads.\n" +
		"Modes:\n")
	for _, spec := range mcpModeSpecs {
		b.WriteString("- ")
		b.WriteString(spec.Mode)
		b.WriteString(": ")
		b.WriteString(spec.Summary)
		b.WriteByte('\n')
	}
	b.WriteString("Bracketed markers show later user judgement: avoid rejected paths; markers permit nothing. " +
		"If a hit helps, open with one line: \"déjà vu: <what> — used it (deja:<id>)\". Say nothing about recalls that did not help.")
	return b.String()
}

// dejaTool is the whole surface as one tool with a mode.
//
// Six tools were six envelopes: the same query, harness, project and limit
// declared six times, and six descriptions each arguing they were the entry
// point — which is how `how` lost to `recall` on a question about a command
// (#1298). One envelope costs less and asks the model an easier question:
// which capability, not which tool.
//
// The old names still answer for a client that has them wired; they are not
// listed, so they cost nothing per session.
func dejaTool() map[string]any {
	return map[string]any{
		"name":        "deja",
		"description": dejaToolDescription(),
		"annotations": map[string]any{"title": "This user's past sessions", "openWorldHint": false},
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"mode":    map[string]any{"type": "string", "enum": declaredModeNames()},
				"q":       map[string]any{"type": "string", "description": "Query terms, session id, path/rev, error, or fact."},
				"scope":   map[string]any{"type": "string", "enum": []string{"all", "personal", "team", "auto"}, "description": "Read/write store scope."},
				"kind":    map[string]any{"type": "string", "enum": []string{"decision", "gotcha", "fix", "topic", "handoff"}, "description": "Team card kind."},
				"topic":   map[string]any{"type": "string", "description": "Revision topic key."},
				"body":    map[string]any{"type": "string", "description": "Team Markdown body."},
				"harness": map[string]any{"type": "string", "description": harnessFilterDescription()},
				"project": map[string]any{"type": "string", "description": "Project filter or remember target."},
				"since":   map[string]any{"type": "string"},
				"role":    map[string]any{"type": "string", "enum": []string{model.RoleUser, model.RoleAssistant}},
				"limit":   map[string]any{"type": "number", "description": "Recall: int ≥1"},
				"offset":  map[string]any{"type": "number", "minimum": 0},
			},
			"required": []string{"mode"},
		},
	}
}

// declaredModes is the mode list as the schema declares it, for the error a
// model reads when it invents one.
func declaredModes() []string {
	schema, _ := dejaTool()["inputSchema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	mode, _ := props["mode"].(map[string]any)
	if list, ok := mode["enum"].([]string); ok && len(list) > 0 {
		return list
	}
	return []string{"recall"}
}

// dispatcherModes maps a mode onto the call that implements it. The old tool
// names are the same strings, which is why a client with them wired keeps
// working.
var dispatcherModes = buildDispatcherModes()

// qField is the argument each mode reads its subject from. One declared `q`
// stands for all of them: five per-mode strings in the schema cost more than
// the description does, and the model still has to pick the right one after
// picking the mode. The old names keep working — they are accepted here and
// simply not listed, the same way the pre-#1298 tool names still answer.
// Keyed by the call a mode resolves to, not by the mode: keyed by mode, every
// alias needed its own row and two of them never got one. `search` and
// `digest` were accepted by the dispatcher and then answered "query required",
// because the field to copy q into was looked up under a name only the
// canonical modes had.
var qField = buildQField()

// qAliases lists the argument names models write when they do not write "q" or
// the mode's older field name. Leads that say "with its session id" or "for
// blame a path" draw "session_id", "id", or "file", and a strict error there
// wastes a call when the intent is unambiguous.
var qAliases = map[string][]string{
	"query":   {"q", "session_id", "session", "id"},
	"path":    {"q", "file_path", "filepath", "file", "rev", "range", "commit", "ref", "query"},
	"error":   {"q", "output", "stderr", "query"},
	"what":    {"q", "command", "cmd", "query"},
	"text":    {"q", "fact", "note", "content", "query"},
	"session": {"q", "session_id", "id", "query"},
	"rev":     {"q", "range", "commit", "ref", "query"},
}

func nonEmptyJSONValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && string(trimmed) != `""` && string(trimmed) != "null"
}

// spreadQ copies q (or a common alias for the mode's subject) into the field
// the mode reads, unless the caller already named that field itself.
func spreadQ(mode string, raw json.RawMessage) json.RawMessage {
	field, ok := qField[dispatcherModes[mode]]
	if !ok || field == "" {
		return raw
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return raw
	}
	if cur, taken := args[field]; taken && nonEmptyJSONValue(cur) {
		return raw
	}
	var val json.RawMessage
	for _, key := range qAliases[field] {
		if v, exists := args[key]; exists && nonEmptyJSONValue(v) {
			val = v
			break
		}
	}
	if len(val) == 0 {
		return raw
	}
	args[field] = val
	out, err := json.Marshal(args)
	if err != nil {
		return raw
	}
	return out
}

func candidatePathWithoutLine(s string) string {
	if head, tail, ok := strings.Cut(s, "#L"); ok && head != "" && tail != "" {
		start, end, hasRange := strings.Cut(tail, "-")
		end = strings.TrimPrefix(end, "L")
		if search.IsAllDigitsWord(start) && (!hasRange || search.IsAllDigitsWord(end)) {
			return head
		}
	}
	cur := s
	for range 2 {
		i := strings.LastIndexByte(cur, ':')
		if i <= 0 {
			break
		}
		suf := cur[i+1:]
		start, end, hasDash := strings.Cut(suf, "-")
		if search.IsAllDigitsWord(suf) || (hasDash && search.IsAllDigitsWord(start) && search.IsAllDigitsWord(end)) {
			cur = cur[:i]
			continue
		}
		break
	}
	return cur
}

func looksLikeExistingFileForBlameIn(cwd, subj string) bool {
	if strings.ContainsAny(subj, "\r\n") {
		return false
	}
	cand := candidatePathWithoutLine(strings.TrimSpace(subj))
	if cand == "" || (!strings.ContainsAny(cand, "/\\") && filepath.Ext(cand) == "") {
		return false
	}
	p := cand
	if !filepath.IsAbs(p) {
		if cwd == "" {
			cwd = howCwd()
		}
		if cwd == "" {
			return false
		}
		p = filepath.Join(cwd, p)
	}
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func inferAutoMCPMode(raw json.RawMessage) string {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return "orient"
	}
	var subj string
	for _, key := range []string{"q", "query", "path", "file_path", "filepath", "file", "error", "output", "stderr", "what", "command", "cmd", "session", "session_id", "id"} {
		v, ok := args[key]
		if !ok || !nonEmptyJSONValue(v) {
			continue
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			if s = strings.TrimSpace(s); s != "" {
				subj = s
				break
			}
		}
	}
	if subj == "" {
		return "orient"
	}
	checkCWD := howCwd()
	if projRaw, ok := args["project"]; ok && nonEmptyJSONValue(projRaw) {
		var proj string
		if json.Unmarshal(projRaw, &proj) == nil && strings.TrimSpace(proj) != "" {
			if ps, err := resolveQueryScope(QueryScopeInput{CWD: checkCWD, Project: proj, Activation: policy.ActivationMCP}); err == nil && ps.ProjectDir != "" {
				checkCWD = ps.ProjectDir
			}
		}
	}
	if looksLikeExistingFileForBlameIn(checkCWD, subj) {
		return "blame"
	}
	if _, ok := index.FrictionLine(subj); ok {
		return "fix"
	}
	if strings.ContainsRune(subj, '\n') {
		for line := range strings.SplitSeq(subj, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				if _, ok := index.FrictionLine(trimmed); ok {
					return "fix"
				}
			}
		}
	}
	return "recall"
}

func callMCPTool(dir, name string, raw json.RawMessage) (string, error) {
	return callMCPToolServed(dir, name, raw, nil)
}

// callMCPToolServed is callMCPTool that also sets *served, when served is not
// nil, to the number of sessions a recall answered from.
func callMCPToolServed(dir, name string, raw json.RawMessage, served *int) (string, error) {
	out, err := callMCPToolRaw(dir, name, raw, served)
	// An index the switch will not rebuild is something only the user can
	// act on, so the agent gets it as an answer to pass on (#5385).
	if index.IsManualStop(err) {
		return "deja: " + err.Error() + " — tell the user to run it.", nil
	}
	if err != nil {
		return out, err
	}
	return maybePrependMCPTeamAlert(dir, name, raw, out), nil
}

var recallDecimal = regexp.MustCompile(`^([+-]?[0-9]+)(?:\.([0-9]*))?(?:[eE]([+-]?[0-9]+))?$`)

// Parse the original decimal: float64 can round a fraction to an integer
// or move an offset to another page. Hosts also send quoted numbers.
func recallPageInt(raw json.RawMessage, fallback, minimum int, constraint string) (int, error) {
	s := string(raw)
	if len(raw) != 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, asArgError(err)
		}
		s = strings.TrimSpace(s)
	}
	if s == "" || string(raw) == "null" {
		return fallback, nil
	}
	n, ok := exactRecallInt(s)
	if ok && n >= minimum {
		return n, nil
	}
	if !ok {
		if _, err := strconv.ParseFloat(s, 64); errors.Is(err, strconv.ErrSyntax) {
			return 0, argErrorf("%s", constraint)
		}
	}
	return 0, errors.New(constraint)
}

func exactRecallInt(s string) (int, bool) {
	if n, err := strconv.Atoi(s); err == nil {
		return n, true
	}
	parts := recallDecimal.FindStringSubmatch(s)
	if parts == nil {
		return 0, false
	}
	exp, err := strconv.ParseInt(parts[3], 10, 32)
	if err != nil && parts[3] != "" {
		return 0, false
	}
	digits := parts[1] + parts[2]
	trimmed := strings.TrimRight(digits, "0")
	if trimmed == "" || trimmed == "+" || trimmed == "-" {
		return 0, true
	}
	zeros := exp + int64(len(digits)-len(trimmed)-len(parts[2]))
	if zeros < 0 || zeros > 18 {
		return 0, false
	}
	n, err := strconv.Atoi(trimmed + strings.Repeat("0", int(zeros)))
	return n, err == nil
}

func callMCPRecall(dir string, raw json.RawMessage, served *int) (string, error) {
	var a mcpRecallArgs
	if err := decodeToolArgs("recall", raw, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.Query) == "" {
		return "", argErrorf("query required")
	}
	limit, err := recallPageInt(a.Limit, defaultRecallLimit, 1, "recall limit must be a positive integer")
	if err != nil {
		return "", err
	}
	offset, err := recallPageInt(a.Offset, 0, 0, "recall offset must be a nonnegative integer")
	if err != nil {
		return "", err
	}
	if windowErr := checkRecallWindow(limit, offset); windowErr != nil {
		return "", windowErr
	}
	if harnessErr := checkHarness(&a.Harness); harnessErr != nil {
		return "", asArgError(harnessErr)
	}
	if line := buildingNowForAgent(dir); line != "" {
		return frameRecall(line), nil
	}
	env, deliverEnv := environmentOnce(dir)
	dated := ""
	if line := manualIndexLine(dir); line != "" {
		dated = line + "\n\n"
	}
	scope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", err
	}
	text, brief, blameHead, sessions, rawBytes, ids, projects, err := recallWithHeadersScopedIn(dir, a.Query, a.Harness, a.Project, limit, offset, env, dated, scope)
	if err == nil {
		text = dated + sealRecallForMCP(dir, frameRecall(app.AssembleRecallBody(text, brief, blameHead, env)))
		deliverEnv()
		if served != nil {
			*served = sessions
		}
		usage.RecordServedQueryFromInto(dir, usage.KindRecall, a.Query, text, mcpConnID(), sessions, rawBytes, ids, projects, policy.Load().Describe(policy.ActivationMCP))
	}
	return text, err
}

func callMCPDejaDispatch(dir string, raw json.RawMessage, served *int) (string, error) {
	var a struct {
		Mode string `json:"mode"`
	}
	if err := decodeToolArgs("deja", raw, &a); err != nil {
		return "", err
	}
	mode := strings.ToLower(strings.TrimSpace(a.Mode))
	if mode == "" || mode == "auto" {
		mode = inferAutoMCPMode(raw)
	}
	switch mode {
	case "origin":
		return "", argErrorf("mode %q was folded into \"blame\" — pass the commit or range in q with mode: \"blame\"", a.Mode)
	case "wip":
		return "", argErrorf("mode %q was folded into \"handoff\" — omit q with mode: \"handoff\" to pick up active work", a.Mode)
	}
	target, ok := dispatcherModes[mode]
	if !ok {
		// Named, not guessed at: a model that invents a mode gets the list
		// rather than an empty answer it will read as "no history".
		// Named from what the tool declares rather than spelled out here:
		// the seventh mode landed and this sentence still listed six.
		return "", argErrorf("mode %q is not one of %s", a.Mode, strings.Join(declaredModes(), ", "))
	}
	return callMCPToolRaw(dir, target, spreadQ(mode, raw), served)
}

func checkMCPReadToolAccess(dir, name string, raw json.RawMessage) error {
	if isMCPReadTarget(name) {
		var scope struct {
			Project string `json:"project"`
		}
		_ = json.Unmarshal(raw, &scope)
		return checkMCPAccess(dir, "read", scope.Project)
	}
	return nil
}

func callMCPToolRaw(dir, name string, raw json.RawMessage, served *int) (string, error) {
	if name == "deja" {
		return callMCPDejaDispatch(dir, raw, served)
	}
	raw = spreadQ(name, raw)
	if err := checkMCPReadToolAccess(dir, name, raw); err != nil {
		return "", err
	}
	switch name {
	case "recall":
		return callMCPRecall(dir, raw, served)
	case "recall_context":
		return mcpRecallContextTool(dir, name, raw, served)
	case "show":
		return mcpShowTool(dir, raw, served)
	case "blame":
		return mcpBlameTool(dir, name, raw)
	case "fix":
		// Recorded like blame and the resource reader: `deja log` is what deja
		// put in front of an agent, and this is the surface that hands one a
		// command to run (#2858).
		return recordedMCPAnswerServed(dir, usage.KindFix, func() (string, int, []string, []string, error) { return mcpFixScoped(dir, name, raw) })
	case "how":
		return recordedMCPAnswerServed(dir, usage.KindHow, func() (string, int, []string, []string, error) { return mcpHowScoped(dir, name, raw) })
	case "orient":
		return recordedMCPAnswerServed(dir, usage.KindOrient, func() (string, int, []string, []string, error) { return mcpOrientScoped(dir, name, raw) })
	case "handoff":
		return recordedMCPAnswerServed(dir, usage.KindHandoff, func() (string, int, []string, []string, error) { return mcpHandoffScoped(dir, name, raw) })
	case "wip":
		return "", argErrorf("wip was folded into handoff — omit q to pick up active work")
	case "review":
		return recordedMCPAnswerServed(dir, usage.KindReview, func() (string, int, []string, []string, error) { return mcpReviewScoped(dir, name, raw) })
	case "origin":
		return "", argErrorf("origin was folded into blame — pass a commit or range to blame")
	case "remember":
		return mcpRememberTool(dir, name, raw)
	default:
		return "", argErrorf("unknown tool %q", name)
	}
}

func mcpRecallContextTool(dir, name string, raw json.RawMessage, served *int) (string, error) {
	var a mcpContextArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.Query) == "" {
		return "", argErrorf("query required")
	}
	if err := checkHarness(&a.Harness); err != nil {
		return "", asArgError(err)
	}
	if line := buildingNowForAgent(dir); line != "" {
		return frameRecall(line), nil
	}
	scope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", asArgError(err)
	}
	text, sessions, rawBytes, ids, projects, note, byID, err := recallContextResultScopedInServed(dir, a.Query, a.Harness, a.Project, scope)
	if err == nil {
		// Above the frame, the way the resource reader puts its own note:
		// inside it, deja's statement of fact would read as recalled text
		// the agent has just been told not to trust. Its room comes out of
		// the budget before the trim, not after — added afterwards it put
		// the reply over the size this tool documents, which is what
		// #1797 fixed for the frame itself.
		lead := ""
		if note != "" {
			lead = "deja: " + note + "\n\n"
		}
		if line := manualIndexLine(dir); line != "" {
			lead = line + "\n\n" + lead
		}
		budget := contextMCPBudget - recallFrameOverhead - len(lead)
		if !strings.HasPrefix(firstID(ids), "team:") || len(text) > budget {
			text = fitContextDigest(text, a.Query, firstID(ids), budget)
		}
		text = lead + sealRecallForMCP(dir, frameRecall(text))
		if served != nil {
			*served = sessions
		}
		recordedQuery := a.Query
		if byID {
			recordedQuery = ""
		}
		usage.RecordServedQueryFromInto(dir, usage.KindContext, recordedQuery, text, mcpConnID(), sessions, rawBytes, ids, projects, policy.Load().Describe(policy.ActivationMCP))
	}
	return text, err
}

func mcpBlameTool(dir, name string, raw json.RawMessage) (string, error) {
	var a mcpBlameArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", err
	}
	readScope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", asArgError(err)
	}
	if strings.TrimSpace(a.Path) == "" {
		return "", argErrorf("path required")
	}
	if err = checkHarness(&a.Harness); err != nil {
		return "", asArgError(err)
	}
	var since time.Duration
	if a.Since != "" {
		since, err = parseDur(a.Since)
		if err != nil {
			return "", asArgError(err)
		}
	}
	// The agent-facing blame reads without waiting, the way recall does:
	// it is the tool called before editing a file, so declining for the
	// length of a refresh means the edit happens without the history
	// (#1784). Only a store deja cannot answer from at all still gets the
	// sentence (#1306).
	if readScope != query.ScopeTeam {
		if line := buildingNowForAgent(dir); line != "" {
			return line, nil
		}
	}
	projDir := howCwd()
	if strings.TrimSpace(a.Project) != "" {
		if ps, psErr := resolveQueryScope(QueryScopeInput{CWD: projDir, Project: a.Project, Activation: policy.ActivationMCP}); psErr == nil && ps.ProjectDir != "" {
			projDir = ps.ProjectDir
		}
	}
	if rev := strings.TrimSpace(a.Path); isBlameCommitOrRange(projDir, rev) {
		return recordedMCPAnswerServed(dir, usage.KindBlame, func() (string, int, []string, []string, error) {
			return mcpBlameOriginScoped(dir, projDir, rev, a.Harness, a.Project, since, int(a.Limit), a.All, readScope)
		})
	}
	text, hits, ids, projects, err := blameTextResultServedScopedIn(dir, howCwd(), search.BlameOptions{Harness: a.Harness, Project: a.Project, Since: since, All: a.All}, a.Path, int(a.Limit), readScope)
	if err == nil {
		text = sealRecallForMCP(dir, text)
		// blame answers the agent the way recall does, and hands over more
		// than either — whole sessions rather than budgeted snippets. Not
		// recording it left `deja log` understating what the agent was
		// given (#682).
		usage.RecordServedQueryFromInto(dir, usage.KindBlame, a.Path, text, mcpConnID(), hits, 0, ids, projects, policy.Load().Describe(policy.ActivationMCP))
	}
	return text, err
}

func mcpRememberTool(dir, name string, raw json.RawMessage) (string, error) {
	var a mcpRememberArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", err
	}
	rawProject := strings.TrimSpace(a.Project)
	rawText := strings.TrimSpace(a.Text)
	if strings.EqualFold(rawProject, "repo") ||
		strings.HasPrefix(strings.ToLower(rawProject), "repo:") ||
		(rawProject == "" && strings.HasPrefix(strings.ToLower(rawText), "repo:")) {
		return "", argErrorf("repo-scoped memory was removed — use `deja team` instead")
	}
	mcpCWD, _ := mcpWorkingDir()
	if strings.TrimSpace(mcpCWD) == "" {
		mcpCWD = howCwd()
	}
	resolvedScope, err := resolveRememberScope(mcpCWD, a.Scope, a.Team)
	if err != nil {
		return "", asArgError(err)
	}
	targetProject := rawProject
	if targetProject == "" {
		targetProject = "notes"
		if p := sources.ClaudeProjectName(mcpCWD); p != "" {
			targetProject = p
		}
	} else {
		targetProject = normalizeProjectName(targetProject, mcpCWD)
	}
	if accessErr := checkMCPAccess(dir, "write", targetProject); accessErr != nil {
		return "", accessErr
	}
	if rawText == "" {
		return "", argErrorf("text required")
	}
	if resolvedScope == "team" {
		if len(a.Tags) > 0 {
			return "", argErrorf("tags cannot be used with team scope; use kind or topic")
		}
		if k := strings.ToLower(strings.TrimSpace(a.Kind)); k != "" && !team.ValidKind(k) {
			return "", argErrorf("remember: kind must be decision, gotcha, fix, topic, or handoff (got %q)", a.Kind)
		}
		res, entry, rErr := rememberTeamCard(dir, mcpCWD, rawText, rawProject, a.Kind, a.Topic, a.Body, a.Team)
		if rErr != nil {
			return "", rErr
		}
		usage.RecordResult(dir, usage.KindRemember, len(a.Text)+len(a.Body), 1, false)
		if res.Queued {
			return fmt.Sprintf("Queued team %s card team:%s for manual approval (%s).", res.Event.Kind, res.Event.ID, entry.ID), nil
		}
		return fmt.Sprintf("Remembered team %s card team:%s (%s).", res.Event.Kind, res.Event.ID, entry.ID), nil
	}
	if strings.TrimSpace(a.Kind) != "" || strings.TrimSpace(a.Body) != "" || strings.TrimSpace(a.Team) != "" {
		return "", argErrorf("kind, body, and team require scope \"team\"")
	}
	if topicTag := sources.FormatTopicTag(a.Topic); topicTag != "" {
		a.Tags = append([]string{topicTag}, a.Tags...)
	}
	if strings.TrimSpace(a.Project) == "" {
		// Filed where `deja remember` files it, under the project the
		// server runs in, so the hooks there serve it back.
		a.Project = "notes"
		if p := sources.ClaudeProjectName(mcpCWD); p != "" {
			a.Project = p
		}
	} else {
		a.Project = targetProject
	}
	switch rErr := sources.AppendNoteTagged(a.Project, a.Text, a.Tags, time.Now()); {
	case errors.Is(rErr, sources.ErrNoteExists):
		// Not an error to the agent: the fact it wanted stored is stored.
		// Saying so stops it retrying, and stops one fact costing a line of
		// every later recall (#1736).
		return fmt.Sprintf("Already remembered under %s.", projectForEcho(a.Project)), nil
	case rErr != nil:
		return "", notesWriteError(rErr)
	}
	// Journalled here, where the write has just happened, rather than after
	// the index work below. `deja log` is where the user sees what an agent
	// did with their store, and the recorder sat on the one path where the
	// index was quiet — so a note stored while a rebuild was running, which
	// is the state this tool asks for itself, reached the disk and never
	// the journal.
	usage.RecordResult(dir, usage.KindRemember, len(a.Text), 1, false)
	// The note is on disk either way; what is left is making it findable.
	if index.Manual() {
		return "Saved. Automatic indexing is off on this machine, so the note becomes searchable after the next `deja index`.", nil
	}
	// On upgrade day that meant rebuilding the whole index inside the call
	// (#1309), so the agent is told instead — the detached warmup picks it
	// up with everything else.
	if line := buildingNowForBlockingTool(dir); line != "" {
		return "Saved. " + line, nil
	}
	// The check above cannot cover a rebuild that starts after it: it and a
	// blocking Ensure ask the same lock a moment apart, and what began in
	// between was waited out inside the client's call (#1804). One attempt
	// at the lock decides both.
	busy, err := index.EnsureNoteNoWait(dir, mcpProgress())
	if err != nil {
		return "", err
	}
	if busy {
		requestWarmup(dir)
		if line := buildingNowForBlockingTool(dir); line != "" {
			return "Saved. " + line, nil
		}
		return "Saved. " + rememberSavedNote(dir), nil
	}
	return fmt.Sprintf("Remembered under %s.", projectForEcho(a.Project)), nil
}

const mcpRecallBlameBudget = 480

// projectDirAncestorsOutermost returns parent directories of path from outermost
// down to the immediate parent, skipping the filesystem root.
func projectDirAncestorsOutermost(path string) []string {
	cleaned := filepath.Clean(path)
	var parents []string
	cur := filepath.Dir(cleaned)
	for cur != "" {
		next := filepath.Dir(cur)
		if cur == next {
			break
		}
		parents = append(parents, cur)
		cur = next
	}
	for i, j := 0, len(parents)-1; i < j; i, j = i+1, j-1 {
		parents[i], parents[j] = parents[j], parents[i]
	}
	return parents
}

// inferProjectDirFromIndex finds the repository directory for ps when
// ResolveQueryScope had no path-resolved ProjectDir, using indexed Touched paths.
func inferProjectDirFromIndex(dir string, ps QueryScope, pol policy.Policy) string {
	if dir == "" || ps.ProjectDir != "" || ps.Global || len(ps.Projects) == 0 {
		return ""
	}
	metas, err := index.AllMetaShared(dir)
	if err != nil || len(metas) == 0 {
		return ""
	}
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home != "" {
		home = filepath.Clean(home)
	}
	type rootScore struct {
		count   int
		updated time.Time
	}
	filter := newMetaFilter(pol, policy.ActivationMCP)
	scores := map[string]rootScore{}
	ancValid := map[string]bool{}
	ancMissing := map[string]bool{}
	for _, m := range metas {
		if len(m.Touched) == 0 || !filter.allow(m) {
			continue
		}
		if !query.ProjectAnyMatches(m.Project, m.From, ps.Projects) {
			continue
		}
		seenInSession := map[string]bool{}
		for _, tp := range m.Touched {
			if !filepath.IsAbs(tp) {
				continue
			}
			for _, anc := range projectDirAncestorsOutermost(tp) {
				if home != "" && anc == home {
					continue
				}
				if ancMissing[anc] {
					break
				}
				valid, ok := ancValid[anc]
				if !ok {
					fi, serr := os.Stat(anc)
					if serr != nil {
						if os.IsNotExist(serr) {
							ancMissing[anc] = true
							ancValid[anc] = false
							break
						}
						ancValid[anc] = false
						continue
					}
					if !fi.IsDir() || !orientClientAllowsCWD(pol, anc) {
						ancValid[anc] = false
						continue
					}
					for _, name := range app.ProjectNamesForDir(anc) {
						if query.ProjectAnyMatches(name, "", ps.Projects) {
							valid = true
							break
						}
					}
					ancValid[anc] = valid
				}
				if !valid {
					continue
				}
				if !seenInSession[anc] {
					seenInSession[anc] = true
					sc := scores[anc]
					sc.count++
					if m.Updated.After(sc.updated) {
						sc.updated = m.Updated
					}
					scores[anc] = sc
				}
				break
			}
		}
	}
	best := ""
	var bestScore rootScore
	for root, sc := range scores {
		if best == "" || sc.count > bestScore.count ||
			(sc.count == bestScore.count && sc.updated.After(bestScore.updated)) ||
			(sc.count == bestScore.count && sc.updated.Equal(bestScore.updated) && root < best) {
			best = root
			bestScore = sc
		}
	}
	return best
}

func splitTokenLineSuffix(tok string) (string, string) {
	trimmed := strings.TrimSpace(tok)
	trimmed = strings.Trim(trimmed, "\"'`(),;[]<>")
	if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.Contains(trimmed, "://") {
		return "", ""
	}
	base := candidatePathWithoutLine(trimmed)
	if base == "" {
		return "", ""
	}
	return base, strings.TrimPrefix(trimmed, base)
}

func resolveUniqueRepoSubpath(cwd, wantRel, suffix string) string {
	fi, err := os.Stat(cwd)
	if err != nil || !fi.IsDir() || filepath.Clean(cwd) == string(filepath.Separator) {
		return ""
	}
	wantSlash := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(wantRel)), "./")
	if wantSlash == "" || wantSlash == "." {
		return ""
	}
	const maxEntries = 4000
	visited := 0
	var matches []string
	errStop := errors.New("stop walk")
	_ = filepath.WalkDir(cwd, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // unreadable entries skipped during best-effort walk
		}
		name := d.Name()
		if d.IsDir() {
			if p != cwd && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "dist" || name == "build" || name == "target") {
				return filepath.SkipDir
			}
			return nil
		}
		visited++
		if visited > maxEntries {
			return errStop
		}
		if rel, relErr := filepath.Rel(cwd, p); relErr == nil {
			relSlash := filepath.ToSlash(rel)
			if relSlash == wantSlash || strings.HasSuffix(relSlash, "/"+wantSlash) {
				matches = append(matches, rel)
				if len(matches) > 1 {
					return errStop
				}
			}
		}
		return nil
	})
	if len(matches) == 1 {
		return matches[0] + suffix
	}
	return ""
}

// extractRecallFileBlameTarget finds a single existing file target (including
// unambiguous unique subpaths or basenames inside cwd) in a short recall query.
func extractRecallFileBlameTarget(cwd, q string) string {
	if looksLikeExistingFileForBlameIn(cwd, q) {
		return strings.TrimSpace(q)
	}
	fields := strings.Fields(q)
	if len(fields) == 0 || len(fields) > 6 {
		return ""
	}
	type relCandidate struct {
		base   string
		suffix string
	}
	var candidates []relCandidate
	for _, tok := range fields {
		base, suffix := splitTokenLineSuffix(tok)
		if base == "" {
			continue
		}
		cleanTok := base + suffix
		if looksLikeExistingFileForBlameIn(cwd, cleanTok) {
			return cleanTok
		}
		if !filepath.IsAbs(base) && filepath.Ext(base) != "" {
			candidates = append(candidates, relCandidate{base: base, suffix: suffix})
		}
	}
	if cwd == "" {
		return ""
	}
	for _, c := range candidates {
		if resolved := resolveUniqueRepoSubpath(cwd, c.base, c.suffix); resolved != "" {
			return resolved
		}
	}
	return ""
}

// recallHeaderBlocks computes the optional live repository brief and causal file
// blame header shared by CLI and MCP recall on the first page.
func recallHeaderBlocks(dir, harness, project string, offset int, query string) (string, string) {
	return recallHeaderBlocksWithScope(dir, harness, project, offset, query, nil, "")
}

func recallHeaderBlocksWithScope(dir, harness, project string, offset int, query string, preScope *QueryScope, preScopeCWD string) (string, string) {
	checkCWD := howCwd()
	var blameHead string
	var briefScope *QueryScope
	if offset == 0 {
		var ps QueryScope
		if preScope != nil && preScopeCWD == checkCWD && strings.TrimSpace(project) != "" {
			ps = *preScope
		} else {
			ps, _ = resolveQueryScope(QueryScopeInput{
				IndexDir:           dir,
				CWD:                checkCWD,
				Project:            project,
				IncludeLiveLineage: true,
				Activation:         policy.ActivationMCP,
			})
		}
		inferredChanged := false
		if ps.ProjectDir != "" {
			checkCWD = ps.ProjectDir
		} else if ps.ExplicitProject != "" || checkCWD == "" {
			if inferred := inferProjectDirFromIndex(dir, ps, policy.Load()); inferred != "" {
				inferredChanged = inferred != checkCWD
				checkCWD = inferred
			}
		}
		if !inferredChanged {
			briefScope = &ps
		}
		if blameTarget := extractRecallFileBlameTarget(checkCWD, query); blameTarget != "" {
			blameHead = recallFileBlameSummary(dir, harness, project, ps, checkCWD, blameTarget)
		}
	}
	stopBatch := index.EnterReadOnlyBatch()
	defer stopBatch()
	brief := liveRecallBriefWithScope(dir, checkCWD, project, offset, query, briefScope)
	return brief, blameHead
}

// recallFileBlameSummary returns a bounded causal blame block for a file query.
func recallFileBlameSummary(dir, harness, project string, ps QueryScope, cwd, rawPath string) string {
	target, err := search.ResolveBlamePathIn(cwd, rawPath)
	if err != nil {
		return ""
	}
	o := search.BlameOptions{
		Harness:  harness,
		Project:  project,
		Projects: ps.Projects,
	}
	if strings.TrimSpace(project) == "" {
		o.Projects = nil
	}
	hits, _, _, _, err := findBlameHitsStale(dir, target, o, policy.ActivationMCP, io.Discard)
	if err != nil || len(hits) == 0 {
		return ""
	}
	hits = app.FilterSliceByLive(hits, ps.ExcludeIDs, ps.ExcludeUpTo, func(h search.BlameHit) (string, time.Time) {
		return h.Session.ID, h.Session.Updated
	})
	if len(hits) == 0 {
		return ""
	}
	if strings.TrimSpace(project) == "" && len(ps.Projects) > 0 {
		hits = app.FilterBlameByScope(hits, ps.Projects).Filtered
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return (hits[i].Lifecycle != "") && (hits[j].Lifecycle == "")
	})
	var b strings.Builder
	fmt.Fprintf(&b, "Causal blame for %s (%d session%s):", search.SafePath(target.Base), len(hits), pluralS(len(hits)))
	for i, h := range hits {
		if i >= 3 {
			break
		}
		title := search.SafeLine(truncateRunes(firstNonEmpty(h.Title, h.Session.ID), 56))
		row := fmt.Sprintf("\n- [%s] %s · %s", h.Session.Harness, search.SafeLine(h.Session.ID), title)
		if h.Lifecycle != "" {
			note := search.SafeLine(truncateRunes(h.LifecycleNote, 80))
			if note != "" {
				row += fmt.Sprintf(" [%s: %s]", search.SafeLine(h.Lifecycle), note)
			} else {
				row += " [" + search.SafeLine(h.Lifecycle) + "]"
			}
		} else if len(h.Snippets) > 0 {
			row += " — " + search.SafeLine(truncateRunes(h.Snippets[0], 90))
		}
		if b.Len()+len(row) > mcpRecallBlameBudget {
			if i == 0 {
				b.WriteString(truncateUTF8Bytes(row, mcpRecallBlameBudget-b.Len()))
			}
			break
		}
		b.WriteString(row)
	}
	return truncateUTF8Bytes(b.String(), mcpRecallBlameBudget)
}

// blameTextResult returns the answer and how many sessions it names.
func blameTextResult(dir string, o search.BlameOptions, path string, limit int) (string, int, error) {
	body, n, _, _, err := blameTextResultServed(dir, o, path, limit)
	return body, n, err
}

// blameTextResultServed returns blameTextResult plus the served session IDs
// and deduplicated projects for usage accounting.
func blameTextResultServed(dir string, o search.BlameOptions, path string, limit int) (string, int, []string, []string, error) {
	return blameTextResultServedIn(dir, howCwd(), o, path, limit)
}

func blameTextResultServedIn(dir, cwd string, o search.BlameOptions, path string, limit int) (string, int, []string, []string, error) {
	return blameTextResultServedScopedIn(dir, cwd, o, path, limit, query.ScopeAll)
}

func blameTextResultServedScopedIn(dir, cwd string, o search.BlameOptions, path string, limit int, readScope string) (string, int, []string, []string, error) {
	var err error
	readScope, err = parseReadScope(readScope)
	if err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	checkCWD := strings.TrimSpace(cwd)
	if checkCWD == "" {
		checkCWD = howCwd()
	}
	ps, scopeErr := resolveQueryScope(QueryScopeInput{
		IndexDir:           dir,
		CWD:                checkCWD,
		Project:            o.Project,
		IncludeLiveLineage: true,
		Activation:         policy.ActivationMCP,
	})
	if strings.TrimSpace(o.Project) != "" && scopeErr == nil {
		o.Projects = ps.Projects
		if ps.ProjectDir != "" {
			checkCWD = ps.ProjectDir
		}
	}
	if scopeErr == nil {
		o.ExcludeSessions = ps.ExcludeIDs
		o.ExcludeUpTo = ps.ExcludeUpTo
		o.ExcludeFrom = ps.ExcludeFrom
	}
	target, err := search.ResolveBlamePathIn(checkCWD, path)
	if err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	if limit <= 0 {
		limit = 10
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, teamIDs, tErr = queryTeamForMode(dir, target.Base, "", readScope, "blame", o.Project, checkCWD, teamBlameFiles(checkCWD, target), limit)
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
	}
	teamProjects := teamHitProjects(teamHits)
	if readScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			return fmt.Sprintf("No team knowledge mentions %s.", target.Base), 0, nil, nil, nil
		}
		return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
	}
	scope := blameScope(checkCWD, target, o.Project, o.All)
	wantAll := o.All
	if len(scope) > 0 {
		o.All = true
	}
	hits, _, _, refreshing, err := findBlameHitsStale(dir, target, o, policy.ActivationMCP, mcpProgress())
	if err != nil {
		return "", 0, nil, nil, err
	}
	hits = app.FilterSliceByLive(hits, ps.ExcludeIDs, ps.ExcludeUpTo, func(h search.BlameHit) (string, time.Time) {
		return h.Session.ID, h.Session.Updated
	})
	elsewhere, onlyElsewhere := 0, false
	if len(scope) > 0 {
		scoped := app.FilterBlameByScope(hits, scope)
		hits = scoped.Filtered
		elsewhere = scoped.Elsewhere
		onlyElsewhere = scoped.OnlyElsewhere
		o.All = wantAll
	}
	found := len(hits)
	if !o.All && len(hits) > limit {
		hits = hits[:limit]
	}
	// Strip the embedded transcript. A hit carries the whole session, messages
	// and all, so one blame call returned 495 KB into an agent's context —
	// against the ~4 KB the other tools answer in. The snippets that sit beside
	// it are the part an agent reads; the full session is one recall_context
	// away when it genuinely needs it.
	//
	// The byte budget below is the same cap for every path into here. `all`
	// used to skip the truncation above and hand back 162 KB from a store where
	// 300 sessions touched one file (#1071); a cap that an argument can turn
	// off is not a cap.
	if len(hits) == 0 {
		if len(teamHits) > 0 {
			return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
		}
		// "Nobody touched this file" and "deja has nothing indexed at all" are
		// different answers (#2862), and a store full of history where nothing
		// touched it has to say so in a sentence rather than read as a tool
		// that failed (#3570).
		metas, err := index.AllMeta(dir)
		pol := policy.Load()
		active, visible := 0, 0
		for _, m := range metas {
			if sources.HarnessExcluded(m.Harness) {
				continue
			}
			active++
			if metaVisible(pol, policy.ActivationMCP, m) {
				visible++
			}
		}
		if err == nil && active == 0 {
			return emptyStoreSentence("so nothing can be found"), 0, nil, nil, nil
		}
		out := noBlameHistorySentence(target.Base, visible)
		if refreshing {
			c := index.SnapshotCoverage(dir)
			c.Stale = true
			out += " (" + coverageLine(c) + ")"
		}
		return out, 0, nil, nil, nil
	}
	scopeHead, scopeFoot := "", ""
	if onlyElsewhere {
		scopeHead = fmt.Sprintf("No session in %s mentions %s — these are from other projects.", howScopeName(scope), target.Base)
	} else if elsewhere > 0 {
		scopeFoot = fmt.Sprintf("%d session%s in other projects mention their own %s — pass all=true or project to inspect them.", elsewhere, pluralS(elsewhere), target.Base)
	}
	teamSection := ""
	if len(teamHits) > 0 {
		teamSection = formatTeamHitsSection("Team knowledge:", teamHits)
	}
	// Trimmed without the notes, then rebuilt with them: a session must not
	// be dropped to make room for a sentence about the index. The answer can
	// end up a note's length over the budget, about a hundred bytes and worth
	// more than the session it would otherwise cost.
	body := renderMCPBlame(path, target.Base, hits, 0, "")
	for len(body) > blameMCPBudget && len(hits) > 1 {
		hits = hits[:max(len(hits)*3/4, 1)]
		body = renderMCPBlame(path, target.Base, hits, 0, "")
	}
	if omitted := found - len(hits); omitted > 0 || refreshing || scopeHead != "" || scopeFoot != "" || teamSection != "" {
		// Silently returning the top slice let an agent conclude it had seen
		// every session that touched the file.
		stale := ""
		if refreshing {
			c := index.SnapshotCoverage(dir)
			c.Stale = true
			stale = coverageLine(c)
		}
		body = renderMCPBlameWithTeam(path, target.Base, hits, omitted, stale, scopeHead, scopeFoot, teamSection)
	}
	ids := make([]string, 0, len(hits))
	var projects []string
	seenProj := make(map[string]bool)
	for _, h := range hits {
		if h.Session.ID != "" {
			ids = append(ids, h.Session.ID)
		}
		if p := strings.TrimSpace(h.Session.Project); p != "" && !seenProj[p] {
			seenProj[p] = true
			projects = append(projects, p)
		}
	}
	if len(teamHits) > 0 {
		ids = appendUniqueIDs(ids, teamIDs)
		projects = appendUniqueIDs(projects, teamProjects)
	}
	return body, len(hits) + len(teamHits), ids, projects, nil
}

// recallMCPBudget is the whole recall reply: the framed page and, on the first
// call of a session, the environment block after it.
const recallMCPBudget = 4096

// contextDigestCut is the line that admits a digest was cut. Without it the
// reply ends mid-word and reads as the whole session, which is what an agent
// then tells the user it saw. It names `deja show`, the one read that prints a
// session whole: it pointed at `deja ctx`, which cuts at the same 8 KB, and at
// recall_context, a tool name the one-tool server no longer lists (#5392).
func contextDigestCut(id string) string {
	return app.ContextDigestCut(id)
}

// fitContextDigest trims a digest to budget, cutting at a line boundary where
// one is near enough and saying that it cut. The marker is reserved before the
// trim, the way recall reserves its paging line (#1726), so the thing that
// explains the cut is not itself the thing that gets cut.
func fitContextDigest(text, query, id string, budget int) string {
	return app.FitContextDigest(text, query, id, budget)
}

func firstID(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// contextMCPBudget is the whole framed recall_context reply, matching the
// "~8KB" its tool description promises an agent. recall has been exact since it
// passed 4096-recallFrameOverhead; this path passed no budget at all, so the
// digest header — which carries a project name and a session id, neither of
// them bounded — pushed an ordinary reply to 8221 bytes and a long-named one to
// 8335 (#1797). The frame's header grew by 339 bytes when it started saying
// which recalled lines to follow and how to verify recalled facts, and the
// budget grew with it, or the digest lost its own end note to the trim.
const contextMCPBudget = 8192 + 339

// recordedMCPAnswerServed journals what a tool handed the agent, whatever it was:
// "no session ran a command after that error" is an answer the agent acts on
// as much as a remedy is, and a log that held only the successful calls
// understated what deja said (#2858).
func recordedMCPAnswerServed(dir, kind string, answer func() (string, int, []string, []string, error)) (string, error) {
	text, found, ids, projects, err := answer()
	if err == nil {
		text = sealRecallForMCP(dir, text)
		usage.RecordServedFromInto(dir, kind, text, mcpConnID(), found, 0, ids, projects, policy.Load().Describe(policy.ActivationMCP))
	}
	return text, err
}

func mcpFix(dir, name string, raw json.RawMessage) (string, int, error) {
	text, count, _, _, err := mcpFixScoped(dir, name, raw)
	return text, count, err
}

func mcpFixScoped(dir, name string, raw json.RawMessage) (string, int, []string, []string, error) {
	var a mcpFixArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, nil, nil, err
	}
	readScope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	if strings.TrimSpace(a.Error) == "" {
		return "", 0, nil, nil, argErrorf("error text required")
	}
	if index.IsInlineOrBareSyntaxFailure("", a.Error) {
		if readScope == query.ScopeTeam {
			return "No team knowledge mentions a fix for that error.", 0, nil, nil, nil
		}
		return "No session on this machine ran a command after that error." + emptyStoreNote(dir), 0, nil, nil, nil
	}
	cwd := howCwd()
	teamLimit := int(a.Limit)
	if teamLimit <= 0 {
		teamLimit = 5
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, teamIDs, tErr = queryTeamForMode(dir, a.Error, "", readScope, "fix", "", cwd, nil, teamLimit)
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
	}
	teamProjects := teamHitProjects(teamHits)
	if readScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			return "No team knowledge mentions a fix for that error.", 0, nil, nil, nil
		}
		return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
	}
	// Before the read, not after: the rebuild used to happen first and the
	// guard ran when there was nothing left to report (#1306, #1309).
	if line := buildingNowForAgent(dir); line != "" {
		return line, 0, nil, nil, nil
	}
	if _, err = index.EnsureForSearchStale(dir, search.Options{}, mcpProgress()); err != nil {
		return "", 0, nil, nil, err
	}
	pol := policy.Load()
	pairs := index.FixesFor(dir, a.Error, int(a.Limit), func(project string) bool {
		return policyAllowsProject(pol, policy.ActivationMCP, project)
	})
	if len(pairs) == 0 {
		if near := nearestRecordedError(dir, a.Error, func(project string) bool {
			return policyAllowsProject(pol, policy.ActivationMCP, project)
		}); near != "" {
			pairs = index.FixesFor(dir, near, int(a.Limit), func(project string) bool {
				return policyAllowsProject(pol, policy.ActivationMCP, project)
			})
		}
	}
	if len(pairs) == 0 {
		if len(teamHits) > 0 {
			return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
		}
		// Nothing to look in is not nothing found (#5395). What sessions
		// said about the error still helps.
		if note := fixDataNote(dir); note != "" {
			note = "deja: " + note + "."
			if text, n := fixFallsBackToRecall(dir, a.Error); n > 0 {
				return note + "\n\n" + text, n, nil, nil, nil
			}
			return note, 0, nil, nil, nil
		}
		// What the heuristic is for is mining pairs out of a transcript, where
		// a false positive costs a bad pair. Used on the caller it accuses the
		// agent of passing the wrong thing: measured against twenty error lines
		// a tool actually prints, it refused ten — `connection refused`,
		// `permission denied`, `segmentation fault`, `OOMKilled`, `Exit code
		// 137` among them — and the CLI took all twenty (#3580). So the
		// guidance stays and the accusation goes: the sentence says what is
		// true either way, and what to do if it really was a summary.
		if !index.LooksLikeError(a.Error) {
			if text, n := fixFallsBackToRecall(dir, a.Error); n > 0 {
				return text, n, nil, nil, nil
			}
			return "No session on this machine ran a command after that error. If that was a summary rather than the failing output, pass the output itself." + emptyStoreNote(dir), 0, nil, nil, nil
		}
		// Held-but-unconfirmed is not never-seen, and the agent asking is
		// the one that would otherwise re-derive the remedy (#2282).
		if index.FixCandidateSeen(dir, a.Error, func(project string) bool {
			return policyAllowsProject(pol, policy.ActivationMCP, project)
		}) {
			return "Something was run after that error before, and nothing has confirmed it worked - deja names no remedy until something does.", 0, nil, nil, nil
		}
		// A remedy exists and was held back because it cannot be taken back;
		// saying nothing ran would be false. What sessions said still helps.
		if index.FixWithheldAsIrreversible(dir, a.Error, func(project string) bool {
			return policyAllowsProject(pol, policy.ActivationMCP, project)
		}) {
			const withheld = "What ran after that error on this machine was a merge, a force push or a deletion - deja does not hand those over as a fix."
			if text, n := fixFallsBackToRecall(dir, a.Error); n > 0 {
				return withheld + "\n\n" + text, n, nil, nil, nil
			}
			return withheld, 0, nil, nil, nil
		}
		if text, n := fixFallsBackToRecall(dir, a.Error); n > 0 {
			return text, n, nil, nil, nil
		}
		return "No session on this machine ran a command after that error." + emptyStoreNote(dir), 0, nil, nil, nil
	}
	var fb strings.Builder
	app.WriteFixEntries(&fb, buildFixEntries(dir, cwd, pairs), true)
	out := strings.TrimRight(fb.String(), "\n")
	if len(teamHits) > 0 {
		out += "\n\n" + formatTeamHitsSection("Team knowledge:", teamHits)
	}
	// Framed like `how` (#2844) and for a sharper reason: this hands an agent a
	// command at the moment it has just hit an error, which is the moment it is
	// most likely to run it without reading. The command came out of a
	// transcript, which recall_frame.go names as data an attacker may have
	// influenced.
	return frameRecall(out), len(pairs) + len(teamHits), teamIDs, teamProjects, nil
}

func mcpHowScoped(dir, name string, raw json.RawMessage) (string, int, []string, []string, error) {
	var a mcpHowArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, nil, nil, err
	}
	readScope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	if strings.TrimSpace(a.What) == "" {
		return "", 0, nil, nil, argErrorf("what required")
	}
	// The project of the working directory unless the caller named one: the
	// agent asking is standing in the repository it means, and a machine-wide
	// answer put another project's wrapper at the top (#3705).
	cwd := howCwd()
	if cwd != "" && !orientClientAllowsCWD(policy.Load(), cwd) {
		cwd = ""
	}
	limit := int(a.Limit)
	if limit <= 0 {
		limit = 8
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, teamIDs, tErr = queryTeamForMode(dir, a.What, "", readScope, "how", a.Project, cwd, nil, limit)
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
	}
	teamProjects := teamHitProjects(teamHits)
	if readScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			return fmt.Sprintf("No verified team knowledge mentions %q.", a.What), 0, nil, nil, nil
		}
		return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
	}
	if line := buildingNowForAgent(dir); line != "" {
		return line, 0, nil, nil, nil
	}
	if _, err = index.EnsureForSearchStale(dir, search.Options{}, mcpProgress()); err != nil {
		return "", 0, nil, nil, err
	}
	resolvedScope, _ := resolveQueryScope(QueryScopeInput{
		CWD:        cwd,
		Project:    a.Project,
		Activation: policy.ActivationMCP,
	})
	scope := resolvedScope.Projects
	entries, hidden, ignored, _, err := howEntriesWithFallback(dir, strings.Fields(a.What), scope, resolvedScope.CanWidenToMachine(), policy.ActivationMCP)
	if err != nil {
		return "", 0, nil, nil, err
	}
	if len(entries) == 0 {
		if len(teamHits) > 0 {
			return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
		}
		// The same reasoning one line down, for the other rule: an agent
		// told nothing exists invents one, and the ignore rule is exactly
		// the case where something does exist (#2630).
		if note := ignoredHiddenNoteFor("answer", ignored); note != "" {
			return strings.TrimSpace(note), 0, nil, nil, nil
		}
		// Not a flat negative when the policy is what emptied the answer:
		// an agent told nothing exists invents one, and here something does
		// exist. The CLI has said so since the note was written; this
		// surface was returning the negative regardless.
		if note := policyHiddenNote(policy.ActivationMCP, hidden); note != "" {
			return strings.TrimSpace(note), 0, nil, nil, nil
		}
		if note := howDataNote(); note != "" {
			return "deja: " + note + ".", 0, nil, nil, nil
		}
		return fmt.Sprintf("No command on this machine mentions %q.", a.What) + emptyStoreNote(dir), 0, nil, nil, nil
	}
	entries = app.CollapseHowScreenEntries(entries)
	var hb strings.Builder
	// The same lines the CLI prints, from the same writer: this tool used
	// to keep its own copy of the loop, so a note the CLI learned never
	// reached the agent (#1634).
	writeHowEntries(&hb, entries, limit, ", last ")
	out := strings.TrimRight(hb.String(), "\n")
	if note := howCapNote(len(entries), limit, "call again with a higher limit for the rest"); note != "" {
		// The agent cannot ask a follow-up of its own, so the cut has to
		// travel with the answer rather than to a terminal it never sees.
		out += "\n\n" + note
	}
	if len(teamHits) > 0 {
		out += "\n\n" + formatTeamHitsSection("Team knowledge:", teamHits)
	}
	// Framed like every other agent-facing recall: these are command lines
	// lifted out of transcripts, which recall_frame.go names as data an
	// attacker may have influenced — and they are the most directly actionable
	// thing deja serves, since an agent may run them (#2827's sweep).
	return frameRecall(out), len(entries) + len(teamHits), teamIDs, teamProjects, nil
}

// blameMCPBudget bounds one blame answer. Higher than recall's ~4 KB because a
// hit is a whole session rather than a snippet, and well under what an agent
// can absorb from one tool call.
const blameMCPBudget = 8192

// blameTouchedCap bounds the files a blame row names beside the one asked about.
//
// The manifest holds up to forty per session, ordered by how often the session
// touched them, and the whole list was served: In real-world stores, that
// was 3186 of an 8044-byte answer — 40% of the second most-called tool's
// payload — about files the question did not ask about. Three is what the
// documented field says it is, "the few files this session worked on most", and
// the head of that list is the most-touched ones. A co-change line was weighed
// instead and dropped: over eight real paths the recurring neighbour appeared
// in one session of one.
const blameTouchedCap = 3

// renderMCPBlame is the blame answer in the shape recall answers in: one
// framed page, a header naming what was asked and how many sessions follow,
// and a numbered row per session in the same [harness] project · id form.
// It answered in JSON until #4634, the one agent-facing mode that did: on a
// real store 65% of an answer was keys, transcript paths and float scores,
// and the decision-taken-back line blame attaches never reached the agent.
func renderMCPBlame(asked, base string, hits []search.BlameHit, omitted int, stale string) string { //nolint:unparam // keeps 5-arg signature for existing tests; blameTextResultServed calls renderMCPBlameScoped
	return renderMCPBlameScoped(asked, base, hits, omitted, stale, "", "")
}

func renderMCPBlameScoped(asked, base string, hits []search.BlameHit, omitted int, stale, scopeHead, scopeFoot string) string {
	return renderMCPBlameWithTeam(asked, base, hits, omitted, stale, scopeHead, scopeFoot, "")
}

func renderMCPBlameWithTeam(asked, base string, hits []search.BlameHit, omitted int, stale, scopeHead, scopeFoot, teamSection string) string {
	var b strings.Builder
	if stale != "" {
		fmt.Fprintln(&b, "("+stale+")")
	}
	if scopeHead != "" {
		fmt.Fprintln(&b, scopeHead)
	}
	fmt.Fprintf(&b, "deja blame for %q (%d session%s, the one that names it most specifically first)\n", recallListingLine(asked), len(hits), pluralS(len(hits)))
	for i, h := range hits {
		// A note's title carries no bound into the index (#2092), and this
		// page is read by an agent whose context it spends.
		fmt.Fprintf(&b, "\n%d. [%s] %s · %s · %d mention%s", i+1,
			recallListingLine(h.Session.Harness), recallListingLine(h.Session.Project), recallListingLine(h.Session.ID), h.Count, pluralS(h.Count))
		if !h.Session.Updated.IsZero() {
			fmt.Fprintf(&b, " · updated %s (%s)", h.Session.Updated.Local().Format("2006-01-02"), search.RelativeDate(h.Session.Updated))
		}
		fmt.Fprintln(&b)
		if t := search.SafeNoteTitle(h.Session.Title); t != "" {
			fmt.Fprintf(&b, "title: %s\n", recallListingLine(t))
		}
		// blame is asked "who decided this", and a decision taken back has to
		// say so where the agent reads it (#1017).
		if line := lifecycleLine(search.Hit{Lifecycle: h.Lifecycle, LifecycleAt: h.LifecycleAt, LifecycleNote: h.LifecycleNote}); line != "" {
			fmt.Fprintln(&b, line)
		}
		if h.Tier != "" && h.Tier != search.TierExact {
			fmt.Fprintf(&b, "[%s]\n", recallListingLine(h.Tier))
		}
		if also := otherTouched(h.Session.Touched, base); len(also) > 0 {
			fmt.Fprintf(&b, "also worked on: %s\n", strings.Join(also, ", "))
		}
		for _, sn := range h.Snippets {
			fmt.Fprintf(&b, "- %s\n", recallListingLine(sn))
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "\n%d more session%s touch this path and were left out to stay within one answer — narrow with project, harness or since, or call the deja tool in \"context\" mode (or recall_context) on one of the above.\n",
			omitted, pluralS(omitted))
	}
	if scopeFoot != "" {
		fmt.Fprintf(&b, "\n%s\n", scopeFoot)
	}
	if teamSection != "" {
		fmt.Fprintf(&b, "\n%s\n", teamSection)
	}
	return frameRecall(strings.TrimRight(b.String(), "\n"))
}

// otherTouched names the files a session worked on most besides the one asked
// about, by base name: the full paths were 40% of a blame answer (see
// blameTouchedCap), and the name is what tells the agent what else moved.
func otherTouched(paths []string, base string) []string {
	// Either separator, whatever this machine uses: a synced session from
	// Windows names its files with backslashes.
	leafName := func(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }
	var out []string
	for _, p := range paths {
		name := leafName(p)
		if name == "" || name == base {
			continue
		}
		out = append(out, recallListingLine(name))
		if len(out) == blameTouchedCap {
			break
		}
	}
	return out
}

func mcpProgress() io.Writer {
	if os.Getenv("DEJA_DEBUG") == "1" {
		return os.Stderr
	}
	return io.Discard
}

// dropsAWord is whether the search answered without one of the query's words.
func dropsAWord(variants map[string][]string) bool {
	return index.DroppedAWord(variants)
}

func fuzzySummary(variants map[string][]string) []string {
	var out []string
	for token, values := range variants {
		for _, value := range values {
			if value == "" {
				out = append(out, token+" (ignored: no session matches it with the rest)")
				continue
			}
			if value != token {
				out = append(out, token+" -> "+value)
			}
		}
	}
	sort.Strings(out)
	return out
}

// mcpNumber accepts a number or a numeric string. Models emit both — the
// schema says number, but a client that stringifies its arguments would
// otherwise get a Go type error back instead of a result, and the error text
// leaks internal field names into a protocol surface.
type mcpNumber float64

func (n *mcpNumber) UnmarshalJSON(b []byte) error {
	var f float64
	if err := json.Unmarshal(b, &f); err == nil {
		*n = mcpNumber(f)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("want a number, got %s", strings.TrimSpace(string(b)))
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return fmt.Errorf("want a number, got %q", s)
	}
	*n = mcpNumber(f)
	return nil
}

// rebuildRefusedForAgent is what an agent is told when this build cannot read
// the index and cannot start a rebuild itself.
//
// Which of the two states it is decides the sentence, the way it does at
// session start: a rebuild writes the new index beside the old directory and
// replaces it, so a read-only index directory inside a writable parent is
// rebuilt by `deja index` — measured in #2502. Saying it "cannot be rebuilt"
// there denied in one half what the other half advised (#2506).
func rebuildRefusedForAgent(dir string) string {
	if dirWritable(filepath.Dir(dir)) {
		return "deja's index was written by another version of deja and this session cannot rebuild it. Tell the user to run `deja index`; recall is quiet until they do."
	}
	return "deja's index was written by another version of deja and " + unwritableIndexDir(dir) + " is not writable, so it cannot be rebuilt. Tell the user to run `deja index`, which says what to change."
}

// buildingNowForAgent explains the one state an agent cannot ask a human about:
// the index is not there yet because it is being built. Without this the tool
// call failed with `manifest: open /…/manifest.gob: no such file or directory`
// — an internal path and an errno, handed to a model as a broken tool (#972).
// Every other surface says the same thing in words.
func buildingNowForAgent(dir string) string {
	// With automatic indexing off the agent cannot start a build, and "ask
	// again then" would never come true (#5385).
	if index.Manual() {
		return manualIndexNoteForAgent(dir)
	}
	// A refresh is not an empty index. The snapshot on disk is published by an
	// atomic swap and stays readable throughout one, which is why readers take
	// tryLockDir rather than waiting — so answer from it and let recall say a
	// refresh is running. Sending the agent away for the length of every
	// refresh cost it the history it has: an agent does not ask again, it
	// concludes there is none (#1733). The sentence below is for the state it
	// was written for — nothing to answer from yet.
	if index.HasManifest(dir) && !indexNeedsRebuild(dir) {
		return ""
	}
	// The same holds for the rebuild a version bump starts: the old snapshot
	// stays readable until the swap, and the search layer already serves it
	// (#3552). Checked after the status file below, this sent 72 of 82
	// no-answer recalls in real transcripts to "ask again", and agents rarely
	// do. Only while a build runs: with none running, the branch further down
	// asks for one first.
	if warmupRunning(dir) && index.HasManifest(dir) && index.AnswersWhileRebuilding(dir) && !index.Damaged(dir) {
		return ""
	}
	if st := readWarmupStatus(dir); st != nil {
		return "deja is indexing this machine's history (" + st.progress() + "). Recall comes online when it finishes; ask again then."
	}
	if index.RebuildInProgress(dir) || warmupJustRequested(dir) {
		return "deja is indexing this machine's history. Recall comes online when it finishes; ask again then."
	}
	// An index this build cannot read is not one it can answer from, and that
	// is the state a version bump leaves behind. HasManifest called it present,
	// so the first agent call after an upgrade rebuilt 16000 sessions inside
	// the tool call — 2.86s against 0.22s steady state, nothing said, and MCP
	// clients have timeouts (#1309). Hand it to the detached warmup, the way
	// every other surface repairs this, and say so.
	if index.HasManifest(dir) && indexNeedsRebuild(dir) {
		// "Ask again then" has to be true. A read-only index directory is the
		// one state that never repairs itself, and telling an agent to come
		// back would loop it forever (the shape #1048 fixed at session start).
		if !indexDirWritable(dir) {
			return rebuildRefusedForAgent(dir)
		}
		requestWarmup(dir)
		// A stale content version is not an unreadable store. When the layout is
		// the one this build writes, answer from the snapshot and let the
		// detached rebuild catch up — the same choice #1733 made for a refresh,
		// for the same reason: In practice, 8 of the 56 recalls an
		// agent actually made landed in this sentence, and an agent does not ask
		// again, it concludes there is no history. Of the last four upgrades,
		// three changed only what deja derives from a transcript.
		damaged := index.Damaged(dir)
		if !damaged && index.ReadableSnapshot(dir) {
			return ""
		}
		// A store that will not read is not an upgrade, and saying "for this
		// version" sent the reader looking at versions.
		if damaged {
			return "deja's index could not be read and is being rebuilt. Recall comes online shortly; ask again then."
		}
		return "deja is rebuilding its index for this version of deja. Recall comes online shortly; ask again then."
	}
	// Nothing indexed yet and nothing building: this is a first run, and
	// building it here is how an install with no hooks ever gets an index.
	return ""
}

// warmupRunning reports a build in flight or just asked for: its status file,
// the index lock, a fresh sentinel, or a claim whose owner is still running.
func warmupRunning(dir string) bool {
	return readWarmupStatus(dir) != nil || index.RebuildInProgress(dir) || warmupJustRequested(dir) || warmupOwnerLive(dir)
}

// buildingNowForBlockingTool is buildingNowForAgent for the two tools that
// still reach a blocking index.EnsureForSearch — blame and remember. Every
// other tool reads through the non-blocking path and answers from the snapshot
// while a refresh runs (#1733); these two would wait out the whole rebuild
// inside the call, so for them a refresh in flight is still a reason to say so
// rather than to hang.
func buildingNowForBlockingTool(dir string) string {
	if st := readWarmupStatus(dir); st != nil {
		return "deja is indexing this machine's history (" + st.progress() + "). Recall comes online when it finishes; ask again then."
	}
	if index.RebuildInProgress(dir) || warmupJustRequested(dir) {
		return "deja is indexing this machine's history. Recall comes online when it finishes; ask again then."
	}
	// Everything else these two have to say — an index written by another
	// version, an index directory nobody can write — is the same sentence the
	// reading tools get, so it is answered in one place rather than copied.
	return buildingNowForAgent(dir)
}

// projectsOf names the project a session belongs to, as a list, for the digest
// record. Empty for a session that carries none.
func projectsOf(s model.Session) []string {
	if s.Project == "" {
		return nil
	}
	return []string{s.Project}
}

// rememberSavedNote is what a remember says when the index is mid-refresh. Not
// "in a few seconds": the same build measured 59 seconds on a 177 MB index, and
// what the writer needs to know is that the note is safe and will be findable,
// not how long that takes (#2598).
func rememberSavedNote(dir string) string {
	if line := buildingNowForBlockingTool(dir); line != "" {
		return line
	}
	return "deja is refreshing its index; this note becomes findable when that finishes."
}
