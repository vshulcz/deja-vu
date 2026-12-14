package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestClineSessionDirKeepsForeignAbsolutePaths(t *testing.T) {
	tests := []struct {
		name string
		man  map[string]string
		want string
	}{
		{"posix", map[string]string{"cwd": "/home/alex/repo"}, "/home/alex/repo"},
		{"windows_backslash", map[string]string{"cwd": `C:\Users\alex\repo`}, `C:\Users\alex\repo`},
		{"windows_slash", map[string]string{"cwd": "D:/work/app"}, "D:/work/app"},
		{"unc_backslash", map[string]string{"cwd": `\\server\share\repo`}, `\\server\share\repo`},
		{"unc_slash", map[string]string{"workspace_root": "//server/share/repo"}, "//server/share/repo"},
		{"relative", map[string]string{"cwd": "repo"}, ""},
		{"drive_relative", map[string]string{"cwd": "C:repo"}, ""},
		{"empty", map[string]string{}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "sess1")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(tc.man)
			if err := os.WriteFile(filepath.Join(dir, "sess1.json"), b, 0o644); err != nil {
				t.Fatal(err)
			}
			if got := ClineSessionDir(filepath.Join(dir, "sess1.messages.json")); got != tc.want {
				t.Fatalf("ClineSessionDir = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIsAbsAnyOS(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"/a", true}, {`C:\a`, true}, {"d:/a", true}, {`\\s\h`, true}, {"//s/h", true},
		{"", false}, {"a", false}, {"C:a", false}, {"1:/a", false}, {`C:`, false},
	}
	for _, tc := range tests {
		if got := isAbsAnyOS(tc.in); got != tc.want {
			t.Errorf("isAbsAnyOS(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func FuzzParseClineTask(f *testing.F) {
	f.Add([]byte(`{"cwd":"C:\\Users\\a"}`))
	f.Add([]byte(`[{"role":"user","content":"hi"}]`))
	f.Add([]byte(`{`))
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := filepath.Join(t.TempDir(), "task1")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"api_conversation_history.json", "ui_messages.json", "task_metadata.json", "task1.json"} {
			if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, _ = ParseClineFile(filepath.Join(dir, "api_conversation_history.json"))
		_ = ClineSessionDir(filepath.Join(dir, "task1.messages.json"))
	})
}
