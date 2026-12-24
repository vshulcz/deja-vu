package mcpserver

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func TestProtocolIDs(t *testing.T) {
	if !IsNotification([]byte(" null ")) {
		t.Error("padded null should be a notification")
	}
	for _, id := range []string{"1abc", `"unterminated`, "01", "-", "1 2", "true", "[]", "{}"} {
		if IDProblem(Request{ID: []byte(id)}) == "" {
			t.Errorf("accepted %q", id)
		}
	}
	for _, id := range []string{"true", "[]", "{}", `"ok"`, "-1.2e+3000"} {
		elems, _ := ParseBatch(`[{"id":` + id + ` }]`)
		got, reply := BatchReply(elems)
		want := id
		if id == "true" || id == "[]" || id == "{}" {
			want = ""
		}
		if !reply || string(got) != want {
			t.Errorf("id %s: got %s, %v", id, got, reply)
		}
	}
}

func FuzzReadLine(f *testing.F) {
	f.Add(strings.Repeat("x", 40) + "\nnext")
	f.Add("short\n")
	f.Fuzz(func(t *testing.T, input string) {
		source := strings.NewReader(input)
		r := bufio.NewReaderSize(source, 16)
		want, _, found := strings.Cut(input, "\n")
		if found {
			want += "\n"
		}
		line, long, err := ReadLine(r, 24)
		if (err == nil) != found || (long && len(want) <= 24) || (!long && string(line) != want) || source.Len()+r.Buffered() != len(input)-len(want) {
			t.Fatal("incorrect frame boundary")
		}
	})
}

func FuzzBatchAndID(f *testing.F) {
	f.Add(`[{"id":true}]`)
	f.Add("1abc")
	f.Add(`[{"id":false},{"id":42}]`)
	f.Add(`[{"id":"x"}]`)
	f.Fuzz(func(t *testing.T, input string) {
		raw := []byte(input)
		if !IsNotification(raw) && IDProblem(Request{ID: raw}) == "" && !json.Valid([]byte(strings.TrimSpace(input))) {
			t.Fatal("accepted malformed id")
		}
		if elems, ok := ParseBatch(input); ok {
			id, reply := BatchReply(elems)
			if id != nil && (!reply || IsNotification(id) || IDProblem(Request{ID: id}) != "") {
				t.Fatal("invalid reply id")
			}
		}
	})
}
