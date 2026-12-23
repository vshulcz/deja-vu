package mcpserver

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseBatchAndReply(t *testing.T) {
	if _, ok := ParseBatch(`{"id":1,"method":"ping"}`); ok {
		t.Error("an object is not a batch")
	}
	// A frame that only starts like one keeps its parse error.
	if _, ok := ParseBatch(`[{"id":`); ok {
		t.Error("a truncated batch is not a batch")
	}
	elems, ok := ParseBatch(`[{"id":1,"method":"ping"},{"method":"notifications/initialized"}]`)
	if !ok || len(elems) != 2 {
		t.Fatalf("ParseBatch = %v, %v", elems, ok)
	}
	if id, answer := BatchReply(elems); !answer || string(id) != "1" {
		t.Errorf("BatchReply = %q, %v; want the first carried id and an answer", id, answer)
	}
	elems, ok = ParseBatch(`[{"method":"notifications/initialized"},{"method":"notifications/cancelled","params":{"requestId":1}}]`)
	if !ok || len(elems) != 2 {
		t.Fatalf("ParseBatch = %v, %v", elems, ok)
	}
	if id, answer := BatchReply(elems); answer || id != nil {
		t.Errorf("a batch of nothing but notifications is owed no answer, got %q, %v", id, answer)
	}
	if id, answer := BatchReply(nil); !answer || id != nil {
		t.Errorf("an empty array is an invalid request, got %q, %v", id, answer)
	}
	elems, _ = ParseBatch(`[{"method":"notifications/initialized"},{"id":7,"method":"ping"}]`)
	if id, answer := BatchReply(elems); !answer || string(id) != "7" {
		t.Errorf("BatchReply = %q, %v; want id 7", id, answer)
	}
}

func TestIDProblem(t *testing.T) {
	for frame, want := range map[string]string{
		`{"id":1,"method":"ping"}`:    "",
		`{"id":"a","method":"ping"}`:  "",
		`{"id":-2,"method":"ping"}`:   "",
		`{"id":null,"method":"ping"}`: "id must be a string or a number, not null",
		`{"id":true}`:                 "id must be a string or a number",
		`{"id":{}}`:                   "id must be a string or a number",
		`{"id":[]}`:                   "id must be a string or a number",
	} {
		var req Request
		if err := json.Unmarshal([]byte(frame), &req); err != nil {
			t.Fatalf("Unmarshal(%s): %v", frame, err)
		}
		if got := IDProblem(req); got != want {
			t.Errorf("IDProblem(%s) = %q, want %q", frame, got, want)
		}
	}
	// A null id on a notification is an absent one.
	var req Request
	if err := json.Unmarshal([]byte(`{"method":"notifications/initialized","id":null}`), &req); err != nil {
		t.Fatal(err)
	}
	if got := IDProblem(req); got != "" {
		t.Errorf("a notification's null id was objected to: %q", got)
	}
	// An omitted id is a notification.
	if got := IDProblem(Request{Method: "notifications/initialized"}); got != "" {
		t.Errorf("an omitted id was objected to: %q", got)
	}
}

func TestIsNotification(t *testing.T) {
	if !IsNotification(nil) || !IsNotification(json.RawMessage("null")) || !IsNotification(json.RawMessage("")) {
		t.Error("an absent or null id is a notification")
	}
	if IsNotification(json.RawMessage("1")) || IsNotification(json.RawMessage(`"a"`)) {
		t.Error("a carried id is not a notification")
	}
}

func TestReadLine(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader("{\"id\":1}\nrest\n"), 16)
	line, overlong, err := ReadLine(br, 64)
	if err != nil || overlong || string(line) != "{\"id\":1}\n" {
		t.Fatalf("ReadLine = %q, %v, %v", line, overlong, err)
	}
	// A frame longer than most is drained, not buffered whole.
	in := strings.NewReader(strings.Repeat("x", 40) + "\n" + "{\"id\":2}\n")
	br = bufio.NewReaderSize(in, 16)
	line, overlong, err = ReadLine(br, 8)
	if err != nil || !overlong || line != nil {
		t.Fatalf("ReadLine = %q, %v, %v; want a drained overlong frame", line, overlong, err)
	}
	line, overlong, err = ReadLine(br, 8)
	if err != nil || overlong || string(line) != "{\"id\":2}\n" {
		t.Fatalf("the frame after an overlong one = %q, %v, %v", line, overlong, err)
	}
	// Exactly the limit still buffers.
	br = bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 8)+"\n"), 16)
	line, overlong, err = ReadLine(br, 8)
	if err != nil || overlong || string(line) != strings.Repeat("x", 8)+"\n" {
		t.Fatalf("a frame at the limit = %q, %v, %v", line, overlong, err)
	}
	// Input ending without a newline is handed over as read.
	br = bufio.NewReaderSize(strings.NewReader("tail"), 16)
	line, overlong, err = ReadLine(br, 64)
	if overlong || string(line) != "tail" {
		t.Fatalf("a final partial line = %q, %v, %v", line, overlong, err)
	}
}

// A batch element that is not a request object at all makes the array
// malformed: it asked for nothing, so it is no notification, and the array is
// owed a refusal even when every other element is one.
func TestBatchReplyToleratesElementsThatAreNotRequests(t *testing.T) {
	if id, answer := BatchReply([]json.RawMessage{json.RawMessage(`5`)}); !answer || id != nil {
		t.Errorf("a malformed array's reply = %q, %v; want a null-id refusal", id, answer)
	}
	elems := []json.RawMessage{
		json.RawMessage(`5`),
		json.RawMessage(`{"id":2,"method":"ping"}`),
	}
	if id, answer := BatchReply(elems); !answer || string(id) != "2" {
		t.Errorf("BatchReply = %q, %v; want id 2", id, answer)
	}
	elems = []json.RawMessage{
		json.RawMessage(`5`),
		json.RawMessage(`{"method":"notifications/initialized"}`),
	}
	if id, answer := BatchReply(elems); !answer || id != nil {
		t.Errorf("a malformed element stops a notifications-only batch: %q, %v", id, answer)
	}
}

// An id json cannot marshal is keyed by the empty string, like any other
// unusable id.
func TestIDKeyReportsWhatItCannotMarshal(t *testing.T) {
	if got := IDKey(make(chan int)); got != "" {
		t.Errorf("IDKey of a channel = %q, want an empty string", got)
	}
}

// A frame longer than the read buffer but shorter than most is buffered from
// its chunks and read whole.
func TestReadLineBuffersFramesUnderTheLimitInChunks(t *testing.T) {
	frame := strings.Repeat("x", 40) + "\n"
	br := bufio.NewReaderSize(strings.NewReader(frame+`{"id":2}`+"\n"), 16)
	line, overlong, err := ReadLine(br, 64)
	if err != nil || overlong || string(line) != frame {
		t.Fatalf("ReadLine = %d bytes, %v, %v; want the whole 41-byte frame", len(line), overlong, err)
	}
	line, overlong, err = ReadLine(br, 64)
	if err != nil || overlong || string(line) != "{\"id\":2}\n" {
		t.Fatalf("the next frame = %q, %v, %v", line, overlong, err)
	}
}

func TestIDKeyAndWriteError(t *testing.T) {
	if got := IDKey("a"); got != `"a"` {
		t.Errorf("IDKey string = %s", got)
	}
	if got := IDKey(4); got != "4" {
		t.Errorf("IDKey number = %s", got)
	}
	var raw any
	if err := json.Unmarshal([]byte("7"), &raw); err != nil {
		t.Fatal(err)
	}
	if got := IDKey(raw); got != "7" {
		t.Errorf("IDKey float 7 = %s, want 7", got)
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	_ = WriteError(enc, "x", -32600, "bad frame")
	var out struct {
		ID    any `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(buf.String()), &out); err != nil {
		t.Fatalf("WriteError wrote %q: %v", buf.String(), err)
	}
	if out.ID != "x" || out.Error.Code != -32600 || out.Error.Message != "bad frame" {
		t.Errorf("WriteError wrote %s", buf.String())
	}
}
