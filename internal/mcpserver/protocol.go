// Package mcpserver holds the transport-independent half of deja's MCP
// server: the JSON-RPC request shape, the validation a frame goes through
// before anything answers it, and the dispatch state machine that runs
// requests beside each other, drops cancelled ones, and keeps answers that
// came in after their deadline. What a request actually does — the tools,
// the index, the CLI flags — stays with the caller, which hands the server
// its handler and a few policy hooks.
package mcpserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// Scope identifies the client a request came from, so the same question
// asked twice within one session is one piece of work while distinct clients
// on a shared HTTP or Unix-socket server stay isolated. A nil Scope is the
// single unnamed stdio client.
type Scope interface {
	ConnID() string
	ClientName() string
	ClientToken() string
	WorkingDir() string
}

// Request is one JSON-RPC request, plus the per-request state the server
// and the handler share.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	// Scope identifies the client session the request came from.
	Scope Scope `json:"-"`
	// Served, when set, is told how many sessions a recall answered from, so
	// the server knows whether an answer it kept is worth handing on.
	Served *int `json:"-"`
}

// IsNotification reports whether a request omitted id (a JSON-RPC notification,
// which must get no reply). A literal null id counts as absent too.
func IsNotification(id json.RawMessage) bool {
	id = bytes.TrimSpace(id)
	return len(id) == 0 || string(id) == "null"
}

// IDProblem says what is wrong with a request's id, or nothing. MCP ids
// are strings or numbers: an object or a bool echoed back is not one, and a
// null id on a request (not a notification) went unanswered, which a client
// waits on forever.
func IDProblem(req Request) string {
	id := bytes.TrimSpace(req.ID)
	if len(id) == 0 {
		return ""
	}
	if string(id) == "null" {
		if strings.HasPrefix(req.Method, "notifications/") {
			return ""
		}
		return "id must be a string or a number, not null"
	}
	if json.Valid(id) {
		switch c := id[0]; {
		case c == '"', c == '-', c >= '0' && c <= '9':
			return ""
		}
	}
	return "id must be a string or a number"
}

// ParseBatch reports whether a frame is an array of requests, and returns them.
// A frame that only starts like one — a truncated `[` — is not a batch and
// keeps its parse error.
func ParseBatch(frame string) ([]json.RawMessage, bool) {
	if !strings.HasPrefix(frame, "[") {
		return nil, false
	}
	var elems []json.RawMessage
	if err := json.Unmarshal([]byte(frame), &elems); err != nil {
		return nil, false
	}
	return elems, true
}

// BatchReply says whether a batch is owed an answer and which id to put on it.
// The id is the first valid string or number in request order, so the refusal can
// be matched to something the client sent. A batch of nothing but notifications
// is owed no answer — the spec forbids replying to one, inside a batch or out
// of it — while an empty or malformed array is an invalid request like any
// other and gets the refusal with a null id.
func BatchReply(elems []json.RawMessage) (json.RawMessage, bool) {
	notificationsOnly := len(elems) > 0
	for _, elem := range elems {
		var req Request
		if !bytes.HasPrefix(bytes.TrimSpace(elem), []byte("{")) || json.Unmarshal(elem, &req) != nil {
			// Not a request object at all, so it asked for nothing and is not
			// a notification either: the array is malformed and says so.
			notificationsOnly = false
			continue
		}
		if IDProblem(req) != "" {
			notificationsOnly = false
			continue
		}
		if !IsNotification(req.ID) {
			return req.ID, true
		}
	}
	return nil, !notificationsOnly
}

// ReadLine reads one newline-delimited frame. A frame longer than most is
// drained and reported via overlong=true rather than buffered whole, so a
// hostile or corrupt client can't exhaust memory or kill the loop.
func ReadLine(br *bufio.Reader, most int) (line []byte, overlong bool, err error) {
	for {
		chunk, e := br.ReadSlice('\n')
		if errors.Is(e, bufio.ErrBufferFull) {
			if len(line)+len(chunk) > most {
				// Drain the rest of this overlong frame up to the next newline.
				for errors.Is(e, bufio.ErrBufferFull) {
					_, e = br.ReadSlice('\n')
				}
				return nil, true, e
			}
			line = append(line, chunk...)
			continue
		}
		line = append(line, chunk...)
		return line, false, e
	}
}

// WriteError writes one JSON-RPC error reply. The encode error comes back so
// a caller that keeps one (the server's write-error slot) can record it, and
// so a dropped reply is never silently ignored.
func WriteError(enc *json.Encoder, id any, code int, msg string) error {
	return WriteErrorWithData(enc, id, code, msg, nil)
}

// WriteErrorWithData writes one JSON-RPC error reply, attaching data when it is
// non-nil.
func WriteErrorWithData(enc *json.Encoder, id any, code int, msg string, data any) error {
	errObj := map[string]any{"code": code, "message": msg}
	if data != nil {
		errObj["data"] = data
	}
	return enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   errObj,
	})
}

// IDKey renders one request id as the string it is keyed by.
func IDKey(id any) string {
	b, err := json.Marshal(id)
	if err != nil {
		return ""
	}
	return string(b)
}
