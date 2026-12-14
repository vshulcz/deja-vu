package sources

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// continueFileURI is the file URI the Continue IDE writes for dir.
func continueFileURI(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func parseOneContinue(t *testing.T, path string) model.Session {
	t.Helper()
	ss, err := ParseContinueFile(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parsed %d sessions: %v", len(ss), err)
	}
	return ss[0]
}

func TestContinueEmptySessionIDReadsTheListEntryOfItsFileName(t *testing.T) {
	aliasHome(t)
	sid := "8f1c2a3e-0000-4000-8000-000000000000"
	path := writeContinueStore(t, t.TempDir(),
		map[string]any{
			"sessionId": "",
			"history": []any{
				map[string]any{"message": map[string]any{"role": "user", "content": "the retry loop drops the last attempt"}},
			},
		},
		[]any{map[string]any{
			"sessionId": sid, "title": "fix the retry bound",
			"dateCreated": "2026-08-02T10:00:00.000Z", "workspaceDirectory": "/w/api",
		}})

	s := parseOneContinue(t, path)
	if s.ID != sid || s.Title != "fix the retry bound" || s.Project != "w/api" {
		t.Errorf("session = {id:%q title:%q project:%q}, want the list entry of %s", s.ID, s.Title, s.Project, sid)
	}
	if want := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC); !s.Messages[0].Time.Equal(want) {
		t.Errorf("first turn at %s, want the list entry's dateCreated %s", s.Messages[0].Time, want)
	}
}

func TestContinueFileURIWorkspaceNamesTheProject(t *testing.T) {
	aliasHome(t)
	path := writeContinueStore(t, t.TempDir(),
		map[string]any{
			"sessionId":          "s1",
			"workspaceDirectory": "file:///Users/alex/My%20Repo",
			"history": []any{
				map[string]any{"message": map[string]any{"role": "user", "content": "rename the config loader"}},
			},
		}, nil)

	if got := parseOneContinue(t, path).Project; got != "alex/My Repo" {
		t.Errorf("project = %q, want alex/My Repo", got)
	}
}

func TestContinueToolPathsResolveAgainstTheWorkspace(t *testing.T) {
	aliasHome(t)
	workspace := filepath.Join(t.TempDir(), "alex", "My Repo")
	elsewhere := filepath.Join(t.TempDir(), "notes.md")
	call := func(name string, args map[string]any) map[string]any {
		return map[string]any{
			"status":     "done",
			"parsedArgs": args,
			"toolCall":   map[string]any{"function": map[string]any{"name": name}},
		}
	}
	for _, ws := range []string{workspace, continueFileURI(workspace)} {
		path := writeContinueStore(t, t.TempDir(),
			map[string]any{
				"sessionId":          "s1",
				"workspaceDirectory": ws,
				"history": []any{
					map[string]any{"message": map[string]any{"role": "user", "content": "rename the config loader"}},
					map[string]any{
						"message": map[string]any{"role": "assistant", "content": ""},
						"toolCallStates": []any{
							call("read_file", map[string]any{"filepath": filepath.Join("src", "app.ts")}),
							call("Edit", map[string]any{"file_path": "config.go", "old_string": "loadConfig", "new_string": "readConfig"}),
							call("read_file", map[string]any{"filepath": elsewhere}),
						},
					},
				},
			}, nil)

		ss := vocabParse(t, ParseContinueFile, path)
		vocabCheck(t, ss, []string{
			vocabFiles(strings.Join([]string{
				filepath.Join(workspace, "src", "app.ts"),
				filepath.Join(workspace, "config.go"),
				elsewhere,
			}, "\n")),
			vocabEdit(filepath.Join(workspace, "config.go"), "loadConfig"),
		}, nil)
	}
}

func TestContinueToolPathsStayRelativeWithoutAWorkspace(t *testing.T) {
	aliasHome(t)
	path := writeContinueStore(t, t.TempDir(),
		map[string]any{
			"sessionId": "s1",
			"history": []any{
				map[string]any{"message": map[string]any{"role": "user", "content": "read the app"}},
				map[string]any{
					"message": map[string]any{"role": "assistant", "content": ""},
					"toolCallStates": []any{map[string]any{
						"status":     "done",
						"parsedArgs": map[string]any{"filepath": "src/app.ts"},
						"toolCall":   map[string]any{"function": map[string]any{"name": "read_file"}},
					}},
				},
			},
		}, nil)

	vocabCheck(t, vocabParse(t, ParseContinueFile, path), []string{vocabFiles("src/app.ts")}, nil)
}

func FuzzParseContinueFile(f *testing.F) {
	f.Add(`{"sessionId":"","workspaceDirectory":"file:///Users/alex/My%20Repo","history":[{"message":{"role":"user","content":"hi"}}]}`,
		`[{"sessionId":"8f1c2a3e-0000-4000-8000-000000000000","title":"t","dateCreated":"2026-08-02T10:00:00.000Z"}]`)
	f.Add(`{"sessionId":"s1","workspaceDirectory":"file://host/share/x","history":[{"message":{"role":"assistant","content":""},"toolCallStates":[{"status":"done","parsedArgs":{"filepath":"../a.go","new_string":"x"},"toolCall":{"function":{"name":"Edit"}}}]}]}`, `[]`)
	f.Add(`{"workspaceDirectory":"file:///C:/proj","history":[{"message":{"role":"assistant","content":""},"toolCallStates":[{"toolCall":{"function":{"name":"create_new_file","arguments":"{\"filepath\":\"a\\nb\",\"contents\":\"x\"}"}}}]}]}`, `null`)
	f.Add(`{"workspaceDirectory":"file://%zz","history":[]}`, `{`)
	f.Add(`not json`, ``)

	f.Fuzz(func(t *testing.T, session, list string) {
		if len(session)+len(list) > 64<<10 {
			return
		}
		dir := filepath.Join(t.TempDir(), "sessions")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "8f1c2a3e-0000-4000-8000-000000000000.json")
		if err := os.WriteFile(path, []byte(session), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(list), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseContinueFile(path)
		if err != nil {
			t.Fatalf("ParseContinueFile: %v", err)
		}
		for _, s := range ss {
			if s.ID == "" || s.Harness != "continue" || s.Project == "" {
				t.Fatalf("session = {harness:%q id:%q project:%q}", s.Harness, s.ID, s.Project)
			}
			if len(s.Messages) == 0 {
				t.Fatal("a session with no messages was returned")
			}
		}
	})
}

// A session is read on whichever OS indexes it, not the one that wrote it, so
// the workspace is judged by the cross-OS rules on every host.
func TestContinueWorkspaceDirAcrossOperatingSystems(t *testing.T) {
	for ws, want := range map[string]string{
		"/w/api":                       "/w/api",
		"file:///Users/alex/My%20Repo": "/Users/alex/My Repo",
		"FILE:///tmp/proj":             "/tmp/proj",
		"file:///C:/work/app":          "C:/work/app",
		`C:\work\app`:                  `C:\work\app`,
		"file://server/share/proj":     "//server/share/proj",
		"relative/dir":                 "",
		"":                             "",
	} {
		if got := continueWorkspaceDir(ws); got != want {
			t.Errorf("continueWorkspaceDir(%q) = %q, want %q", ws, got, want)
		}
	}
}
