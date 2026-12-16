package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const lookupHeader = "# aider chat started at 2026-08-01 10:00:00"

func checkAiderLookup(t *testing.T, body string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, aiderHistoryName)
	t.Setenv("AIDER_CHAT_HISTORY_FILE", path)
	t.Setenv("DEJA_AIDER_ROOTS", home)
	before := "~~~\n" + lookupHeader + "\n#### first\n" + body + "\n#### anchor\r\n"
	history := before + "\ufeff" + lookupHeader + "\r\n#### last"
	if len(body) > 64<<10 {
		history += strings.Repeat(" ", 128<<10)
	}
	if err := os.WriteFile(path, []byte(history), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err := ParseAiderFile(path)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("parsed %d sessions: %v", len(sessions), err)
	}
	last := sessions[len(sessions)-1]
	launch := sessions[0].Started
	if got := AiderSessionAt(path, int64(len(history)+1), launch); got != last.ID {
		t.Errorf("replaced history: got %q, parser returned %q", got, last.ID)
	}
	want := ""
	if msg := last.Messages[len(last.Messages)-1]; msg.Role == "user" && msg.Text == "last" {
		want = last.ID
	}
	if got := AiderSessionAt(path, int64(len(before)), launch); got != want {
		t.Errorf("at byte %d: got %q, want %q", len(before), got, want)
	}
	if got := AiderSessionAt(path, int64(len(before)+1), launch); got != "" {
		t.Errorf("past header: got %q", got)
	}
}

func TestAiderSessionAtFences(t *testing.T) {
	long := strings.Repeat("x", 128<<10)
	run := strings.Repeat("~", 8193)
	for name, body := range map[string]string{
		"nested":       "````md\n```\n" + lookupHeader + "\n````",
		"indented":     "   ~~~md\r\n" + lookupHeader + "\r\n  ~~~~\t",
		"mismatched":   "~~~\n```\n" + lookupHeader + "\n~~~",
		"short close":  "````\n```",
		"invalid info": "```go`",
		"long info":    "```" + long + "`",
		"split info":   "```" + long + "a\n" + lookupHeader + "\n```",
		"four spaces":  "    ```\n" + lookupHeader,
		"long close":   "~~~\n~~~" + strings.Repeat(" ", 8192) + "x",
		"long run":     run + "\n" + run[:8192] + "\n" + lookupHeader + "\n" + run,
		"long line":    long + lookupHeader + "\n" + long,
		"split stamp":  aiderSessionMark + strings.Repeat(" ", 4090-len(aiderSessionMark)) + "2026-08-01 10:00:00",
		"long stamp":   lookupHeader + strings.Repeat(" ", 8192) + "x",
		"padded stamp": lookupHeader + strings.Repeat(" ", 8192),
	} {
		t.Run(name, func(t *testing.T) { checkAiderLookup(t, body) })
	}
}

func FuzzAiderSessionAtMatchesParse(f *testing.F) {
	for _, seed := range []string{"", "   ~~~\n" + lookupHeader + "\n~~~", "````\n```\n" + lookupHeader, "```go`", "\ufeff~~~\r\n~~~\t", lookupHeader} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) <= 128<<10 {
			checkAiderLookup(t, body)
		}
	})
}
