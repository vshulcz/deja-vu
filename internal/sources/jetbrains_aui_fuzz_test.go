package sources

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestJetBrainsAUITerminalNegativeExitCodes(t *testing.T) {
	t.Setenv("DEJA_NO_COMMANDS", "")
	t.Setenv("DEJA_NO_TOOL_OUTPUT", "")

	base := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		exitCode any
		hasKey   bool
		wantCmd  string
	}{
		{name: "sigkill_int", exitCode: -9, hasKey: true, wantCmd: "$ make test  → exit -9"},
		{name: "sigterm_int", exitCode: -15, hasKey: true, wantCmd: "$ make test  → exit -15"},
		{name: "sigkill_float", exitCode: float64(-9), hasKey: true, wantCmd: "$ make test  → exit -9"},
		{name: "sigterm_float", exitCode: float64(-15), hasKey: true, wantCmd: "$ make test  → exit -15"},
		{name: "minus_one", exitCode: -1, hasKey: true, wantCmd: "$ make test  → exit -1"},
		{name: "min_bound", exitCode: -255, hasKey: true, wantCmd: "$ make test  → exit -255"},
		{name: "negative_string", exitCode: " -15 ", hasKey: true, wantCmd: "$ make test  → exit -15"},
		{name: "zero", exitCode: 0, hasKey: true, wantCmd: "$ make test  → exit 0"},
		{name: "positive", exitCode: 2, hasKey: true, wantCmd: "$ make test  → exit 2"},
		{name: "max_bound", exitCode: 255, hasKey: true, wantCmd: "$ make test  → exit 255"},
		{name: "below_min_clamps_to_1", exitCode: -256, hasKey: true, wantCmd: "$ make test  → exit 1"},
		{name: "above_max_clamps_to_1", exitCode: 256, hasKey: true, wantCmd: "$ make test  → exit 1"},
		{name: "absent", hasKey: false, wantCmd: "$ make test"},
		{name: "nil_value", exitCode: nil, hasKey: true, wantCmd: "$ make test"},
		{name: "empty_string", exitCode: "", hasKey: true, wantCmd: "$ make test"},
		{name: "non_numeric_string", exitCode: "killed", hasKey: true, wantCmd: "$ make test"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{
				"stepId":  "s1",
				"command": "make test",
				"output":  "some output",
			}
			if tc.hasKey {
				body["exitCode"] = tc.exitCode
			}
			msgs := auiRecords([]auiEvent{
				{Kind: "TerminalBlockUpdatedEvent", Body: body, At: base},
			}, "/work/repo")
			if len(msgs) != 2 {
				t.Fatalf("len(msgs) = %d, want 2 (%#v)", len(msgs), msgs)
			}
			if msgs[0].Role != RoleCommand || msgs[0].Text != tc.wantCmd {
				t.Errorf("command record = (%q, %q), want (%q, %q)", msgs[0].Role, msgs[0].Text, RoleCommand, tc.wantCmd)
			}
			if msgs[1].Role != RoleToolOutput || msgs[1].Text != "some output" {
				t.Errorf("output record = (%q, %q), want (%q, %q)", msgs[1].Role, msgs[1].Text, RoleToolOutput, "some output")
			}
		})
	}
}

func TestJetBrainsAUIBOMAndUnpaddedBase64(t *testing.T) {
	t.Setenv("DEJA_NO_COMMANDS", "")
	t.Setenv("DEJA_NO_TOOL_OUTPUT", "")

	base := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	promptJSON := `{"type":"com.intellij.ml.llm.ChatSessionUserPromptEvent","prompt":"run tests"}`
	termSigKillJSON := `{"type":"com.intellij.ml.llm.ChatSessionMessageBlockEvent","event":{"kind":"com.intellij.ml.llm.aui.events.api.TerminalBlockUpdatedEvent","stepId":"t1","command":"go test ./...","exitCode":-9,"output":"killed"}}`
	termSigTermJSON := `{"type":"com.intellij.ml.llm.ChatSessionMessageBlockEvent","event":{"kind":"com.intellij.ml.llm.aui.events.api.TerminalBlockUpdatedEvent","stepId":"t2","command":"make check","exitCode":-15,"output":"terminated"}}`

	rawPrompt := base64.RawStdEncoding.EncodeToString([]byte(promptJSON))
	rawKill := base64.RawStdEncoding.EncodeToString([]byte(termSigKillJSON))
	rawTerm := base64.RawStdEncoding.EncodeToString([]byte(termSigTermJSON))

	if len(rawPrompt)%4 == 0 && len(rawKill)%4 == 0 && len(rawTerm)%4 == 0 {
		t.Fatalf("test fixtures must include unpadded base64 lengths")
	}

	t.Run("bom_header_and_unpadded_payloads", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "task.events")
		content := strings.Join([]string{
			"\xef\xbb\xbfAUI_EVENTS_V1",
			"",
			rawPrompt,
			rawKill,
			base64.StdEncoding.EncodeToString([]byte(termSigTermJSON)),
		}, "\r\n") + "\r\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		events := jetBrainsTaskEvents(path, base)
		if len(events) != 3 {
			t.Fatalf("len(events) = %d, want 3 (%#v)", len(events), events)
		}
		msgs := auiRecords(events, "/work/repo")
		want := []struct {
			role string
			text string
		}{
			{"user", "run tests"},
			{RoleCommand, "$ go test ./...  → exit -9"},
			{RoleToolOutput, "killed"},
			{RoleCommand, "$ make check  → exit -15"},
			{RoleToolOutput, "terminated"},
		}
		if len(msgs) != len(want) {
			t.Fatalf("len(msgs) = %d, want %d (%#v)", len(msgs), len(want), msgs)
		}
		for i, w := range want {
			if msgs[i].Role != w.role || msgs[i].Text != w.text {
				t.Errorf("msgs[%d] = (%q, %q), want (%q, %q)", i, msgs[i].Role, msgs[i].Text, w.role, w.text)
			}
		}
	})

	t.Run("bom_before_first_record_without_header_and_skips_invalid_lines", func(t *testing.T) {
		pad2JSON := `{"type":"ChatSessionUserPromptEvent","prompt":"abc"}`
		pad1JSON := `{"type":"ChatSessionUserPromptEvent","prompt":"a"}`
		unpaddedMod2 := base64.RawStdEncoding.EncodeToString([]byte(pad2JSON))
		unpaddedMod3 := base64.RawStdEncoding.EncodeToString([]byte(pad1JSON))
		if len(unpaddedMod2)%4 != 2 {
			t.Fatalf("len(unpaddedMod2)%%4 = %d, want 2", len(unpaddedMod2)%4)
		}
		if len(unpaddedMod3)%4 != 3 {
			t.Fatalf("len(unpaddedMod3)%%4 = %d, want 3", len(unpaddedMod3)%4)
		}

		path := filepath.Join(t.TempDir(), "noheader.events")
		content := strings.Join([]string{
			"\xef\xbb\xbf" + unpaddedMod2,
			"\xef\xbb\xbf",
			unpaddedMod2 + "=",
			"!!!not-base64!!!",
			base64.StdEncoding.EncodeToString([]byte("not-json")),
			base64.RawStdEncoding.EncodeToString([]byte("null")),
			unpaddedMod3,
		}, "\n") + "\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		events := jetBrainsTaskEvents(path, base)
		if len(events) != 2 {
			t.Fatalf("len(events) = %d, want 2 (%#v)", len(events), events)
		}
		msgs := auiRecords(events, "/work/repo")
		if len(msgs) != 2 || msgs[0].Text != "abc" || msgs[1].Text != "a" {
			t.Fatalf("unexpected messages: %#v", msgs)
		}
	})

	t.Run("bom_header_padded_vs_unpadded_equivalence", func(t *testing.T) {
		dir := t.TempDir()
		paddedPath := filepath.Join(dir, "padded.events")
		unpaddedPath := filepath.Join(dir, "unpadded.events")

		padded := "AUI_EVENTS_V1\n" +
			base64.StdEncoding.EncodeToString([]byte(promptJSON)) + "\n" +
			base64.StdEncoding.EncodeToString([]byte(termSigKillJSON)) + "\n" +
			base64.StdEncoding.EncodeToString([]byte(termSigTermJSON)) + "\n"
		unpadded := "\xef\xbb\xbfAUI_EVENTS_V1\r\n" +
			rawPrompt + "\r\n" +
			rawKill + "\r\n" +
			rawTerm + "\r\n"

		if err := os.WriteFile(paddedPath, []byte(padded), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(unpaddedPath, []byte(unpadded), 0o600); err != nil {
			t.Fatal(err)
		}

		gotPadded := auiRecords(jetBrainsTaskEvents(paddedPath, base), "/work/repo")
		gotUnpadded := auiRecords(jetBrainsTaskEvents(unpaddedPath, base), "/work/repo")
		if len(gotPadded) != len(gotUnpadded) {
			t.Fatalf("padded=%d unpadded=%d", len(gotPadded), len(gotUnpadded))
		}
		for i := range gotPadded {
			if gotPadded[i] != gotUnpadded[i] {
				t.Errorf("msg[%d] mismatch: padded=%#v unpadded=%#v", i, gotPadded[i], gotUnpadded[i])
			}
		}
	})
}

func FuzzJetBrainsAUI(f *testing.F) {
	encStd := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	encRaw := func(s string) string { return base64.RawStdEncoding.EncodeToString([]byte(s)) }

	prompt := `{"type":"com.intellij.ml.llm.ChatSessionUserPromptEvent","prompt":"fix bug"}`
	termNeg9 := `{"type":"com.intellij.ml.llm.ChatSessionMessageBlockEvent","event":{"kind":"com.intellij.ml.llm.aui.events.api.TerminalBlockUpdatedEvent","stepId":"s1","command":"go test ./...","exitCode":-9,"output":"SIGKILL"}}`
	termNeg15 := `{"type":"com.intellij.ml.llm.ChatSessionMessageBlockEvent","event":{"kind":"TerminalBlockUpdatedEvent","stepId":"s2","command":"make build","exitCode":-15,"output":"SIGTERM"}}`
	termZero := `{"type":"ChatSessionMessageBlockEvent","event":{"kind":"TerminalBlockUpdatedEvent","stepId":"s3","command":"go vet ./...","exitCode":0}}`
	mdStream := `{"type":"ChatSessionMessageBlockEvent","event":{"kind":"MarkdownBlockUpdatedEvent","stepId":"m1","textChunk":"hello "}}`
	mdEnd := `{"type":"ChatSessionMessageBlockEvent","event":{"kind":"MarkdownBlockUpdatedEvent","stepId":"m1","textChunk":"world"}}`
	resultEv := `{"type":"ChatSessionMessageBlockEvent","event":{"kind":"ResultBlockUpdatedEvent","stepId":"r1","result":"<additional_context>hook</additional_context>done"}}`
	viewEv := `{"type":"ChatSessionMessageBlockEvent","event":{"kind":"ViewFilesBlockUpdatedEvent","stepId":"v1","files":[{"relativePath":"a.go"},{"path":"b.go"}]}}`
	changeEv := `{"type":"ChatSessionMessageBlockEvent","event":{"kind":"FileChangesBlockUpdatedEvent","stepId":"c1","changes":[{"afterRelativePath":"a.go","beforeContent":{"text":"old\nline"},"afterContent":{"text":"new\nline"}}]}}`

	f.Add("AUI_EVENTS_V1\n" + encStd(prompt) + "\n" + encStd(termNeg9) + "\n" + encStd(mdStream) + "\n" + encStd(mdEnd) + "\n")
	f.Add("\xef\xbb\xbfAUI_EVENTS_V1\r\n" + encRaw(prompt) + "\r\n" + encRaw(termNeg15) + "\r\n" + encRaw(termZero) + "\r\n")
	f.Add("\xef\xbb\xbf" + encRaw(resultEv) + "\n" + encRaw(viewEv) + "\n" + encRaw(changeEv) + "\n")
	f.Add("\xef\xbb\xbfAUI_EVENTS_V1\n" + encRaw(`{"type":"ChatSessionMessageBlockEvent","event":null}`) + "\n" + encRaw(`null`) + "\n")
	f.Add("AUI_EVENTS_V1\n!!!bad!!!\n" + encRaw(prompt) + "=\n")
	f.Add("\xef\xbb\xbf\n\xff\xfe\n")
	f.Add("")

	base := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	dir := f.TempDir()
	var seq atomic.Uint64

	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 64<<10 {
			return
		}

		id := strconv.FormatUint(seq.Add(1), 10)
		path := filepath.Join(dir, id+".events")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		events := jetBrainsTaskEvents(path, base)
		_ = os.Remove(path)
		for i := 1; i < len(events); i++ {
			if events[i].At.Before(events[i-1].At) {
				t.Fatalf("non-monotonic event timestamps: %v before %v", events[i].At, events[i-1].At)
			}
		}

		msgs := auiRecords(events, "/work/project")
		for i, m := range msgs {
			if !utf8.ValidString(m.Role) || !utf8.ValidString(m.Text) {
				t.Fatalf("invalid UTF-8 in message %d: role=%q text=%q", i, m.Role, m.Text)
			}
		}

		_ = auiKind(raw)
		_, _ = auiExitCode(raw)
		_ = withoutAdditionalContext(raw)
		_, _ = changedLines(raw, raw+"\n")

		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) == nil && obj != nil {
			if code, ok := auiExitCode(obj["exitCode"]); ok {
				if code < -255 || code > 255 {
					t.Fatalf("auiExitCode out of range: %d", code)
				}
			}
			bStd := base64.StdEncoding.EncodeToString([]byte(raw))
			bRaw := base64.RawStdEncoding.EncodeToString([]byte(raw))
			p1 := filepath.Join(dir, id+"-std.events")
			p2 := filepath.Join(dir, id+"-raw.events")
			if err := os.WriteFile(p1, []byte("AUI_EVENTS_V1\n"+bStd+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p2, []byte("\xef\xbb\xbfAUI_EVENTS_V1\r\n"+bRaw+"\r\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e1 := jetBrainsTaskEvents(p1, base)
			e2 := jetBrainsTaskEvents(p2, base)
			_ = os.Remove(p1)
			_ = os.Remove(p2)
			if len(e1) != len(e2) {
				t.Fatalf("BOM/unpadded event count mismatch: std=%d raw=%d", len(e1), len(e2))
			}
		}
	})
}
