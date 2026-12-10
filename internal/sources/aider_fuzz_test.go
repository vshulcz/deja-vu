package sources

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAiderCommonMarkFenceTracking(t *testing.T) {
	t.Run("four_backtick_wraps_three_backtick_and_fake_markers", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".aider.chat.history.md")
		doc := strings.Join([]string{
			"# aider chat started at 2026-08-01 10:00:00",
			"",
			"#### explain nested fences",
			"",
			"Here is a markdown snippet:",
			"",
			"````markdown",
			"```go",
			"# aider chat started at 2099-01-01 00:00:00",
			"#### fake user inside inner fence",
			"> Applied edit to fake.go",
			"```",
			"```not-a-closing-fence",
			"#### still inside four backticks",
			"````",
			"",
			"#### real follow-up",
			"",
			"got it",
		}, "\n")
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseAiderFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 1 {
			t.Fatalf("sessions = %d, want 1", len(ss))
		}
		var users, assistants, files []string
		for _, m := range ss[0].Messages {
			switch m.Role {
			case "user":
				users = append(users, m.Text)
			case "assistant":
				assistants = append(assistants, m.Text)
			case RoleFiles:
				files = append(files, m.Text)
			}
		}
		if len(users) != 2 || users[0] != "explain nested fences" || users[1] != "real follow-up" {
			t.Fatalf("unexpected user turns: %#v", users)
		}
		if len(files) != 0 {
			t.Fatalf("unexpected file messages from inside fence: %#v", files)
		}
		if len(assistants) != 2 || !strings.Contains(assistants[0], "#### still inside four backticks") {
			t.Fatalf("unexpected assistant turns: %#v", assistants)
		}
	})

	t.Run("tilde_fences_and_mismatched_chars", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".aider.chat.history.md")
		doc := strings.Join([]string{
			"# aider chat started at 2026-08-01 10:00:00",
			"",
			"#### show tilde fence",
			"",
			"~~~~md",
			"~~~",
			"```",
			"# aider chat started at 2099-01-01 00:00:00",
			"#### fake inside tilde",
			"~~~not-closing",
			"~~~~~",
			"",
			"#### real after tilde",
			"",
			"done",
		}, "\n")
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseAiderFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 1 {
			t.Fatalf("sessions = %d, want 1", len(ss))
		}
		var users []string
		for _, m := range ss[0].Messages {
			if m.Role == "user" {
				users = append(users, m.Text)
			}
		}
		if len(users) != 2 || users[0] != "show tilde fence" || users[1] != "real after tilde" {
			t.Fatalf("unexpected user turns: %#v", users)
		}
	})

	t.Run("backtick_info_string_with_backtick_and_indentation", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".aider.chat.history.md")
		doc := strings.Join([]string{
			"# aider chat started at 2026-08-01 10:00:00",
			"",
			"#### first question",
			"",
			"```` ```",
			"#### second question after inline code",
			"",
			"   ```go",
			"#### fake inside 3-space indented fence",
			"    ```",
			"   ```",
			"",
			"#### third question",
			"",
			"ok",
		}, "\n")
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseAiderFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 1 {
			t.Fatalf("sessions = %d, want 1", len(ss))
		}
		var users []string
		for _, m := range ss[0].Messages {
			if m.Role == "user" {
				users = append(users, m.Text)
			}
		}
		want := []string{
			"first question",
			"second question after inline code",
			"third question",
		}
		if strings.Join(users, "|") != strings.Join(want, "|") {
			t.Fatalf("user turns = %#v, want %#v", users, want)
		}
	})
}

func FuzzAiderParser(f *testing.F) {
	f.Add([]byte(
		"# aider chat started at 2026-08-01 10:00:00\n\n" +
			"#### /clear\n" +
			"#### fix 日本語 🦊\n\n" +
			"````markdown\n" +
			"```go\n" +
			"# aider chat started at 2099-01-01 00:00:00\n" +
			"#### fake user\n" +
			"```\n" +
			"```trailing\n" +
			"````\n\n" +
			"> Applied edit to main.go\n" +
			"#### /run go test ./...\n",
	))
	f.Add([]byte(
		"\xef\xbb\xbf# aider chat started at 2026-08-01 10:00:00\r\n" +
			"#### !git status\r\n" +
			"~~~~\r\n" +
			"~~~\r\n" +
			"#### fake\r\n" +
			"~~~~\r\n" +
			"# aider chat started at 2026-08-01 10:00:00\r\n" +
			"#### /undo\r\n" +
			"#### next\r\n",
	))
	f.Add([]byte("Applied edit to \xff\xfe/bad.go\nAdded 3 lines of output to the chat.\n/git status\n"))
	f.Add([]byte("\ufeff# aider chat started at 2026-08-01 10:00:00\r\n#### !git statu\xecs\r\n~~~~\r\n~~~\r\n#### fake\r\n~~~~\r\n"))
	f.Add([]byte("``\x00``"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 128<<10 {
			return
		}

		tmp := t.TempDir()
		path := filepath.Join(tmp, aiderHistoryName)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}

		ss, _ := ParseAiderFile(path)
		for i, s := range ss {
			assertValidSessionUTF8(t, fmt.Sprintf("aider[%d]", i), s)
		}

		s := string(raw)
		for line := range strings.SplitSeq(s, "\n") {
			outFile := aiderOutputFile(line)
			if utf8.ValidString(line) && !utf8.ValidString(outFile) {
				t.Fatalf("aiderOutputFile returned invalid UTF-8 for valid input")
			}
			_ = aiderSlashCommand(line)
			cmd, _ := aiderShellCommand(line)
			if utf8.ValidString(line) && !utf8.ValidString(cmd) {
				t.Fatalf("aiderShellCommand returned invalid UTF-8 for valid input")
			}
		}

		starts := map[string]int{}
		id1 := aiderSessionID(s, time.Time{}, 0, nil)
		id2 := aiderSessionID(s, time.Unix(int64(len(raw)), 0), len(raw), starts)
		id3 := aiderSessionID(s, time.Unix(int64(len(raw)), 0), len(raw)+1, starts)
		for _, id := range []string{id1, id2, id3} {
			if id == "" || !utf8.ValidString(id) {
				t.Fatalf("invalid aiderSessionID: %q", id)
			}
		}

		// Verify turn-splitting integrity inside a 4-backtick block even when
		// arbitrary fuzz bytes (with 4+ backtick runs neutralized) appear inside.
		safe := strings.ReplaceAll(s, "\x00", "")
		safe = strings.ReplaceAll(safe, "``", "` `")
		wrapped := "# aider chat started at 2026-08-01 10:00:00\n\n" +
			"#### before-fence\n\n" +
			"````markdown\n" +
			"```\n" +
			"# aider chat started at 2099-01-01 00:00:00\n" +
			"#### fake-in-fence\n" +
			"```\n" +
			safe + "\n" +
			"````\n\n" +
			"#### after-fence\n\nok\n"
		wrapPath := filepath.Join(tmp, "wrapped.md")
		if err := os.WriteFile(wrapPath, []byte(wrapped), 0o600); err != nil {
			t.Fatal(err)
		}
		wss, err := ParseAiderFile(wrapPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(wss) != 1 {
			t.Fatalf("4-backtick block split session: got %d sessions, want 1", len(wss))
		}
		assertValidSessionUTF8(t, "wrapped", wss[0])
		sawAfter := false
		for _, m := range wss[0].Messages {
			if m.Role == "user" {
				if m.Text == "fake-in-fence" {
					t.Fatalf("4-backtick block leaked fake-in-fence as user turn")
				}
				if m.Text == "after-fence" {
					sawAfter = true
				}
			}
		}
		if !sawAfter {
			t.Fatalf("missing after-fence user turn")
		}
	})
}
