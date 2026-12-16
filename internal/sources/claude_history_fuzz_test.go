package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeHistoryBOMStrippedAtOffsetZero(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEJA_CLAUDE_ROOT", dir)

	bom := "\xef\xbb\xbf"
	lines := strings.Join([]string{
		bom + `{"sessionId":"s-claude-bom","display":"first prompt","project":"/tmp/p1","timestamp":1700000001000}`,
		`{"session_id":"s-codex","text":"second prompt"}`,
		`{"sessionId":"s-claude-2","display":"third prompt","project":"/tmp/p1","timestamp":1700000002000}`,
	}, "\n") + "\n"

	path := filepath.Join(dir, "history.jsonl")
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	ids, err := PromptLogSessionIDs(path, 0, int64(len(lines)))
	if err != nil {
		t.Fatalf("PromptLogSessionIDs: %v", err)
	}
	for _, want := range []string{"s-claude-bom", "s-codex", "s-claude-2"} {
		if !ids[want] {
			t.Errorf("PromptLogSessionIDs missing %q; got %v", want, ids)
		}
	}

	sessions, err := ParseClaudeHistoryFromOffset(path, 0)
	if err != nil {
		t.Fatalf("ParseClaudeHistoryFromOffset: %v", err)
	}
	if len(sessions) != 2 || sessions[0].ID != "s-claude-bom" {
		t.Fatalf("ParseClaudeHistoryFromOffset = %+v, want first session s-claude-bom", sessions)
	}
	if len(sessions[0].Messages) != 1 || sessions[0].Messages[0].Text != "first prompt" {
		t.Errorf("first session messages = %+v, want 'first prompt'", sessions[0].Messages)
	}

	// Also verify BOM stripping when the opening line exceeds jsonlBuffer.
	longDisplay := strings.Repeat("a", jsonlBuffer+4096)
	longLine := bom + `{"display":"` + longDisplay + `","sessionId":"s-long-bom","project":"/tmp/p1","timestamp":1700000003000}` + "\n"
	longPath := filepath.Join(dir, "long_bom.jsonl")
	if err := os.WriteFile(longPath, []byte(longLine), 0o600); err != nil {
		t.Fatal(err)
	}
	longIDs, err := PromptLogSessionIDs(longPath, 0, int64(len(longLine)))
	if err != nil {
		t.Fatalf("PromptLogSessionIDs(long BOM): %v", err)
	}
	if !longIDs["s-long-bom"] {
		t.Errorf("PromptLogSessionIDs(long BOM) missing s-long-bom; got %v", longIDs)
	}
	longSessions, err := ParseClaudeHistoryFromOffset(longPath, 0)
	if err != nil {
		t.Fatalf("ParseClaudeHistoryFromOffset(long BOM): %v", err)
	}
	if len(longSessions) != 1 || longSessions[0].ID != "s-long-bom" {
		t.Fatalf("ParseClaudeHistoryFromOffset(long BOM) = %+v, want s-long-bom", longSessions)
	}
}

func TestClaudeHistoryBoundedLineReads(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEJA_CLAUDE_ROOT", dir)

	// Malformed newline-free line larger than jsonlBuffer followed by a valid record.
	malformed := strings.Repeat("x", jsonlBuffer+64<<10)
	valid := `{"sessionId":"s-after-long","display":"recovered prompt","project":"/tmp/p2","timestamp":1700000004000}`
	// Also a valid >jsonlBuffer JSONL line with sessionId after a huge field.
	hugeValid := `{"display":"` + strings.Repeat("y", jsonlBuffer+8192) + `","sessionId":"s-huge-valid","project":"/tmp/p2","timestamp":1700000005000}`
	data := malformed + "\n" + valid + "\n" + hugeValid + "\n"

	path := filepath.Join(dir, "bounded.jsonl")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	ids, err := PromptLogSessionIDs(path, 0, int64(len(data)))
	if err != nil {
		t.Fatalf("PromptLogSessionIDs: %v", err)
	}
	if !ids["s-after-long"] || !ids["s-huge-valid"] {
		t.Errorf("PromptLogSessionIDs = %v, want s-after-long and s-huge-valid", ids)
	}

	sessions, err := ParseClaudeHistoryFromOffset(path, 0)
	if err != nil {
		t.Fatalf("ParseClaudeHistoryFromOffset: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("ParseClaudeHistoryFromOffset got %d sessions, want 2", len(sessions))
	}
	if sessions[0].ID != "s-after-long" || sessions[1].ID != "s-huge-valid" {
		t.Errorf("sessions = [%s, %s], want [s-after-long, s-huge-valid]", sessions[0].ID, sessions[1].ID)
	}

	// Unterminated malformed range > jsonlBuffer without any newline.
	noNewlinePath := filepath.Join(dir, "unterminated.jsonl")
	if err := os.WriteFile(noNewlinePath, []byte(malformed), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyIDs, err := PromptLogSessionIDs(noNewlinePath, 0, int64(len(malformed)))
	if err != nil {
		t.Fatalf("PromptLogSessionIDs(unterminated): %v", err)
	}
	if len(emptyIDs) != 0 {
		t.Errorf("PromptLogSessionIDs(unterminated) = %v, want empty", emptyIDs)
	}
}

func TestClaudeHistoryTextDeterministicNonNumericPastedOrder(t *testing.T) {
	record := map[string]any{
		"display": "prompt [Pasted text #2 +1 lines]",
		"pastedContents": map[string]any{
			"z-hash": map[string]any{"type": "text", "content": "paste-z"},
			"a-hash": map[string]any{"type": "text", "content": "paste-a"},
			"m-hash": map[string]any{"type": "text", "content": "paste-m"},
			"10":     map[string]any{"type": "text", "content": "paste-10"},
			"2":      map[string]any{"id": float64(2), "type": "text", "content": "paste-2"},
			"1":      map[string]any{"id": float64(1), "type": "text", "content": "paste-1"},
		},
	}

	want := "prompt paste-2\n\npaste-a\n\npaste-m\n\npaste-z\n\npaste-1\n\npaste-10"
	for i := range 50 {
		got := claudeHistoryText(record)
		if got != want {
			t.Fatalf("iteration %d: claudeHistoryText = %q, want %q", i, got, want)
		}
	}
}

func FuzzClaudeHistory(f *testing.F) {
	f.Add([]byte("\xef\xbb\xbf{\"sessionId\":\"s1\",\"display\":\"hi\",\"project\":\"/p\",\"timestamp\":1700000000000}\n"), uint16(0))
	f.Add([]byte("{\"session_id\":\"c1\",\"text\":\"one\"}\n{broken\n{\"sessionId\":\"s2\",\"display\":\"[Pasted text #1]\",\"pastedContents\":{\"b\":{\"type\":\"text\",\"content\":\"B\"},\"a\":{\"type\":\"text\",\"content\":\"A\"}}}\n"), uint16(10))
	f.Add([]byte("{\"display\":\"x\",\"pastedContents\":{\"z\":{\"content\":\"Z\"},\"a\":{\"content\":\"A\"}}}"), uint16(0))

	f.Fuzz(func(t *testing.T, raw []byte, offsetSeed uint16) {
		dir := t.TempDir()
		t.Setenv("DEJA_CLAUDE_ROOT", dir)

		path := filepath.Join(dir, "history.jsonl")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}

		to := int64(len(raw))
		off := int64(offsetSeed) % (to + 1)
		_, _ = PromptLogSessionIDs(path, 0, to)
		_, _ = PromptLogSessionIDs(path, off, to)
		_, _ = ParseClaudeHistory(path)
		_, _ = ParseClaudeHistoryFromOffset(path, off)

		trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		var m map[string]any
		if json.Unmarshal(trimmed, &m) == nil && m != nil {
			first := claudeHistoryText(m)
			second := claudeHistoryText(m)
			if first != second {
				t.Fatalf("claudeHistoryText nondeterministic:\nfirst:  %q\nsecond: %q", first, second)
			}
		}
	})
}
