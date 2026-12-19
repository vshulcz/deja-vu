package sources

import (
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestHermesConversationRoles(t *testing.T) {
	h := newHermesSession(model.Session{})
	h.rows = []hermesRow{
		{role: "system", text: "instructions"},
		{role: "user", text: "question"},
		{role: "control", text: "checkpoint"},
		{role: "assistant", text: "answer"},
	}
	want := []model.Message{{Role: "user", Text: "question"}, {Role: "assistant", Text: "answer"}}
	if got := h.done().Messages; !slices.Equal(got, want) {
		t.Errorf("messages = %v, want %v", got, want)
	}
}

func TestHermesTerminalResult(t *testing.T) {
	for _, tc := range []struct {
		raw, output string
		errors      int
	}{
		{" \t\n" + `{"output":"ok","exit_code":0}`, "ok", 0},
		{" \ufeff\r\n" + `{"output":"failed","exit_code":1}`, "failed", 1},
		{`{"output":"killed","exit_code":-9}`, "killed", 1},
		{`{"error":"denied","exit_code":-1}`, "denied", 0},
		{`{"output":`, `{"output":`, 0},
	} {
		h := newHermesSession(model.Session{})
		h.result(tc.raw, "terminal", "", time.Time{})
		s := h.done()
		want := []model.Message{{Role: RoleToolOutput, Text: tc.output}}
		if !slices.Equal(s.Messages, want) || s.ToolErrors != tc.errors {
			t.Errorf("%q: messages = %v, errors = %d, want %v, %d", tc.raw, s.Messages, s.ToolErrors, want, tc.errors)
		}
	}
}

func TestHermesPatchCRLF(t *testing.T) {
	const patch = "*** Update File: a.py\r\n@@\r\n-first\r\n-second\r\n+new\r\n*** End Patch\r\n"
	block := map[string]any{"name": "patch", "input": map[string]any{"patch": patch}}
	want := []model.Message{{Role: RoleFiles, Text: "a.py"}, {Role: RoleEdit, Text: "a.py\nfirst\nsecond"}}
	if got := hermesPatchRecords(block, time.Time{}); !slices.Equal(got, want) {
		t.Errorf("patch records = %#v, want %#v", got, want)
	}
}

func FuzzHermesSession(f *testing.F) {
	f.Add("system", "instructions", "")
	f.Add("tool", "\ufeff "+`{"output":"killed","exit_code":-9}`, "")
	f.Add("assistant", "", `{"function":{"name":"patch","arguments":{"patch":"*** Update File: a.py\r\n-old\r\n"}}}`)
	f.Fuzz(func(t *testing.T, role, content, calls string) {
		h := newHermesSession(model.Session{})
		h.row(map[string]any{"role": role, "content": content, "tool_calls": calls})
		for _, m := range h.done().Messages {
			if m.IsSpoken() && m.Role != "user" && m.Role != "assistant" {
				t.Fatalf("unexpected conversation role %q", m.Role)
			}
		}
	})
}
