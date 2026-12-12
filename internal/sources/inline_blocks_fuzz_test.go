package sources

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSplitInlineBlocksEdgeCases(t *testing.T) {
	t.Run("CRLF line endings stripped across headers and payloads", func(t *testing.T) {
		in := "hello world\r\n[thinking]\r\nstep one\r\nstep two\r\n[tool_use Read] {\r\n  \"path\": \"a.go\"\r\n}\r\n[tool_result]\r\nline 1\r\nline 2\r\n"
		blks, speech := splitInlineBlocks(in)
		if speech != "hello world" {
			t.Fatalf("speech = %q, want %q", speech, "hello world")
		}
		if len(blks) != 3 {
			t.Fatalf("len(blks) = %d, want 3", len(blks))
		}
		if blks[0].typ != "thinking" || strings.Contains(blks[0].text, "\r") || blks[0].text != "step one\nstep two" {
			t.Fatalf("thinking block = %#v", blks[0])
		}
		if blks[1].typ != "tool_use" || blks[1].name != "Read" || strings.Contains(string(blks[1].input), "\r") {
			t.Fatalf("tool_use block = %#v", blks[1])
		}
		if blks[2].typ != "tool_result" || strings.Contains(blks[2].text, "\r") || blks[2].text != "line 1\nline 2" {
			t.Fatalf("tool_result block = %#v", blks[2])
		}
	})

	t.Run("multi-line JSON larger than 40 lines", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("[tool_use Write] {\n")
		for i := range 65 {
			fmt.Fprintf(&sb, "  \"key_%02d\": \"val_%02d\",\n", i, i)
		}
		sb.WriteString("  \"last\": true\n}\n[tool_result]\ndone")

		blks, speech := splitInlineBlocks(sb.String())
		if speech != "" {
			t.Fatalf("speech = %q, want empty", speech)
		}
		if len(blks) != 2 || blks[0].typ != "tool_use" || blks[0].name != "Write" || blks[1].typ != "tool_result" {
			t.Fatalf("unexpected blocks: %#v", blks)
		}
		var parsed map[string]any
		if err := json.Unmarshal(blks[0].input, &parsed); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		if len(parsed) != 66 {
			t.Fatalf("parsed keys = %d, want 66", len(parsed))
		}
	})

	t.Run("opening brace on next line and nested braces", func(t *testing.T) {
		in := "[tool_use Patch]\n\n{\n  \"nested\": {\n    \"deep\": {\"x\": [1, 2, 3]}\n  }\n}\n[thinking]\nverified"
		blks, speech := splitInlineBlocks(in)
		if speech != "" || len(blks) != 2 {
			t.Fatalf("got %d blocks, speech=%q", len(blks), speech)
		}
		if blks[0].typ != "tool_use" || blks[0].name != "Patch" || !json.Valid(blks[0].input) {
			t.Fatalf("tool_use = %#v", blks[0])
		}
		if blks[1].typ != "thinking" || blks[1].text != "verified" {
			t.Fatalf("thinking = %#v", blks[1])
		}
	})

	t.Run("embedded markers and escaped quotes inside JSON string", func(t *testing.T) {
		in := "[tool_use Edit] {\n  \"old_string\": \"foo \\\"}\\\"\\n[tool_result]\\n[thinking]\\n[tool_use Fake] {}\",\n  \"new_string\": \"bar\"\n}\n[tool_result]\nExit code 1\nfailed"
		blks, speech := splitInlineBlocks(in)
		if speech != "" || len(blks) != 2 {
			t.Fatalf("got %d blocks, speech=%q", len(blks), speech)
		}
		if blks[0].typ != "tool_use" || blks[0].name != "Edit" || !json.Valid(blks[0].input) {
			t.Fatalf("tool_use = %#v", blks[0])
		}
		if blks[1].typ != "tool_result" || !blks[1].isErr {
			t.Fatalf("tool_result = %#v", blks[1])
		}
	})

	t.Run("oversized unclosed JSON falls back safely", func(t *testing.T) {
		huge := "[tool_use Huge] {\n  \"blob\": \"" + strings.Repeat("a", maxInlineToolJSONBytes+128) + "\"\n}\n[thinking]\nrecovered"
		blks, speech := splitInlineBlocks(huge)
		if len(blks) != 1 || blks[0].typ != "thinking" || blks[0].text != "recovered" {
			t.Fatalf("expected safe recovery to thinking block, got %#v", blks)
		}
		if !strings.HasPrefix(speech, "[tool_use Huge]") {
			t.Fatalf("expected oversized unclosed payload to fall back to speech, got %q", speech[:min(len(speech), 40)])
		}

		singleLineHuge := "[tool_use Huge1] {" + strings.Repeat("a", maxInlineToolJSONBytes+16)
		blks, speech = splitInlineBlocks(singleLineHuge)
		if len(blks) != 0 || speech != singleLineHuge {
			t.Fatalf("single-line oversized fallback failed: blks=%d", len(blks))
		}
	})

	t.Run("malformed tool_use headers and invalid JSON shapes fall back to speech", func(t *testing.T) {
		cases := []struct {
			name  string
			input string
		}{
			{
				name:  "unclosed bracket in header",
				input: "[tool_use Read\n{\"a\": 1}",
			},
			{
				name:  "empty tool name",
				input: "[tool_use ]\n{\"a\": 1}",
			},
			{
				name:  "tool name with space",
				input: "[tool_use Bad Name]\n{\"a\": 1}",
			},
			{
				name:  "header at EOF with no body",
				input: "[tool_use Read]\n   ",
			},
			{
				name:  "header followed by non-JSON text",
				input: "[tool_use Read]\nnot a json object",
			},
			{
				name:  "trailing non-whitespace after closing brace",
				input: "[tool_use Read] {\n  \"a\": 1\n} trailing",
			},
			{
				name:  "balanced braces but invalid JSON syntax",
				input: "[tool_use Read] {\n  unquoted_key: 1\n}",
			},
			{
				name:  "unclosed quote on a line inside JSON",
				input: "[tool_use Read] {\n  \"a\": \"unterminated\n}",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				blks, speech := splitInlineBlocks(tc.input)
				if len(blks) != 0 {
					t.Fatalf("got %d blocks, want 0: %#v", len(blks), blks)
				}
				if speech != strings.TrimSpace(tc.input) {
					t.Fatalf("speech = %q, want %q", speech, strings.TrimSpace(tc.input))
				}
			})
		}
	})
}

func FuzzSplitInlineBlocks(f *testing.F) {
	f.Add("hello\r\n[thinking]\r\nthought\r\n[tool_use Read] {\r\n  \"a\": 1\r\n}\r\n[tool_result]\r\nok")
	f.Add("[tool_use Edit]\n{\n  \"text\": \"line1\\n[tool_result]\\n[thinking]\\n}\"\n}\n[tool_result]\nExit code 2\nerr")
	f.Add("[tool_use Bad] {\n  \"unclosed\": 1\n[thinking]\ncheck")
	f.Add("[tool_use Empty]\n   \n{\n  \"nested\": {\"k\": \"v\"}\n}")
	f.Add("plain prose without markers\r\nsecond line")
	f.Add("")

	f.Fuzz(func(_ *testing.T, data string) {
		blks, _ := splitInlineBlocks(data)
		for _, blk := range blks {
			if blk.typ == "tool_use" && !json.Valid(blk.input) {
				panic("splitInlineBlocks emitted invalid JSON in tool_use input")
			}
		}
	})
}
