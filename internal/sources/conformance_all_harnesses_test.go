package sources

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolateConformanceEnv(t *testing.T) (tmp string, origHome string) {
	t.Helper()
	origHome = os.Getenv("HOME")
	tmp = t.TempDir()
	for _, kv := range []struct{ k, v string }{
		{"HOME", filepath.Join(tmp, "home")},
		{"USERPROFILE", filepath.Join(tmp, "home")},
		{"APPDATA", filepath.Join(tmp, "appdata")},
		{"LOCALAPPDATA", filepath.Join(tmp, "localappdata")},
		{"XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-config")},
		{"XDG_DATA_HOME", filepath.Join(tmp, "xdg-data")},
		{"XDG_STATE_HOME", filepath.Join(tmp, "xdg-state")},
		{"XDG_CACHE_HOME", filepath.Join(tmp, "xdg-cache")},
		{"DEJA_STORES", ""},
		{"DEJA_EXCLUDE_HARNESSES", ""},
	} {
		t.Setenv(kv.k, kv.v)
	}
	return tmp, origHome
}

func findKind(t *testing.T, harnesses []Harness, name string) FileKind {
	t.Helper()
	for _, h := range harnesses {
		for _, k := range h.Kinds {
			if k.Name == name {
				return k
			}
		}
	}
	t.Fatalf("kind %q not found in registry", name)
	return FileKind{}
}

func siblingDir(dir string) string {
	clean := filepath.Clean(dir)
	return clean + "-sibling"
}

func TestAllHarnessesConformance(t *testing.T) {
	tmp, origHome := isolateConformanceEnv(t)
	harnesses := allHarnesses()
	if len(harnesses) < 55 {
		t.Fatalf("expected at least 55 registered harnesses, got %d", len(harnesses))
	}

	t.Run("registry_shape_and_empty_home_discovery", func(t *testing.T) {
		for _, h := range harnesses {
			if strings.TrimSpace(h.Name) == "" {
				t.Fatalf("harness has empty Name: %+v", h)
			}
			if h.Load == nil {
				t.Fatalf("harness %q has nil Load", h.Name)
			}
			if h.Files == nil {
				t.Fatalf("harness %q has nil Files", h.Name)
			}
			if len(h.Kinds) == 0 {
				t.Fatalf("harness %q has no FileKinds", h.Name)
			}
			for _, p := range h.Files() {
				if origHome != "" && origHome != filepath.Join(tmp, "home") && strings.HasPrefix(p, origHome+string(filepath.Separator)) {
					t.Errorf("harness %q Files() returned path under real HOME: %s", h.Name, p)
				}
			}
		}
	})

	t.Run("sibling_root_and_extension_case", func(t *testing.T) {
		t.Setenv("DEJA_ANTIGRAVITY_ROOT", filepath.Join(tmp, "ag-store"))
		t.Setenv("DEJA_CLINE_ROOTS", filepath.Join(tmp, "cline-store"))
		t.Setenv("DEJA_CHERRYSTUDIO_ROOTS", filepath.Join(tmp, "cherrystudio-store"))
		t.Setenv("DEJA_ROO_ROOTS", filepath.Join(tmp, "roo-store"))
		firstOrEmpty := func(roots []string) string {
			if len(roots) == 0 {
				return ""
			}
			return roots[0]
		}
		cases := []struct {
			kind    string
			root    string
			rel     string
			upper   string // non-empty when extension case is tested
			replace string // optional parent-dir suffix replacement for sibling path
		}{
			{kind: "claude", root: filepath.Join(ClaudeConfigDir(), claudeProjectsDirName()), rel: filepath.Join("proj", "s.jsonl"), upper: filepath.Join("proj", "s.JSONL")},
			{kind: "opencode-diff", root: OpencodeDiffDir(), rel: "ses_1.json", upper: "ses_1.JSON"},
			{kind: "amp", root: AmpRoot(), rel: filepath.Join("threads", "t.json"), upper: filepath.Join("threads", "t.JSON")},
			{kind: "gemini", root: filepath.Join(GeminiRoot(), "tmp"), rel: filepath.Join("proj", "chats", "s.json"), upper: filepath.Join("proj", "chats", "s.JSONL")},
			{kind: "cursor-db", root: CursorUserRoot(), rel: filepath.Join("globalStorage", "state.vscdb")},
			{kind: "cursor", root: filepath.Join(CursorCLIRoot(), "projects"), rel: filepath.Join("p", "agent-transcripts", "s.jsonl"), upper: filepath.Join("p", "agent-transcripts", "s.JSONL")},
			{kind: "antigravity", root: firstOrEmpty(AntigravityRoots()), rel: filepath.Join("conv", "transcript.jsonl")},
			{kind: "grok", root: filepath.Join(GrokRoot(), "sessions"), rel: filepath.Join("s1", "updates.jsonl")},
			{kind: "hermes", root: HermesProfilesRoot(), rel: filepath.Join("work", "state.db")},
			{kind: "goose-jsonl", root: firstOrEmpty(GooseSessionsDirs()), rel: "s.jsonl", upper: "s.JSONL"},
			{kind: "qwen", root: filepath.Join(QwenRoot(), "projects"), rel: filepath.Join("p", "chats", "s.jsonl"), upper: filepath.Join("p", "chats", "s.JSONL")},
			{kind: "gigacode", root: filepath.Join(GigaCodeRoot(), "projects"), rel: filepath.Join("p", "chats", "s.jsonl"), upper: filepath.Join("p", "chats", "s.JSONL")},
			{kind: "qoder", root: filepath.Join(QoderRoot(), "projects"), rel: filepath.Join("p", "s.jsonl"), upper: filepath.Join("p", "s.JSONL")},
			{kind: "kimi", root: filepath.Join(KimiRoot(), "sessions"), rel: filepath.Join("s1", "wire.jsonl")},
			{kind: "cline-sdk", root: ClineSessionsDir(), rel: "t1.messages.json", upper: "t1.MESSAGES.JSON"},
			{kind: "cline-vscode", root: firstOrEmpty(ClineLegacyRoots()), rel: filepath.Join("tasks", "t1", "api_conversation_history.json")},
			{kind: "cherrystudio", root: firstOrEmpty(CherryStudioRoots()), rel: filepath.Join(".claude", "projects", "p", "s.jsonl"), upper: filepath.Join(".claude", "projects", "p", "s.JSONL")},
			{kind: "senpi", root: SenpiRoot(), rel: filepath.Join("s", "session.jsonl"), upper: filepath.Join("s", "session.JSONL")},
			{kind: "roo", root: firstOrEmpty(RooRoots()), rel: filepath.Join("tasks", "t1", "api_conversation_history.json")},
			{kind: "continue", root: filepath.Join(ContinueRoot(), "sessions"), rel: "s1.json", upper: "s1.JSON"},
			{kind: "pi", root: PiRoot(), rel: filepath.Join("p", "s.jsonl"), upper: filepath.Join("p", "s.JSONL")},
			{kind: "omp", root: firstOrEmpty(OmpSessionRoots()), rel: filepath.Join("p", "s.jsonl"), upper: filepath.Join("p", "s.JSONL")},
			{kind: "openclaw-db", root: OpenClawRoot(), rel: filepath.Join("agents", "main", "openclaw-agent.sqlite")},
			{kind: "copilot", root: CopilotRoot(), rel: filepath.Join("session-state", "s1", "events.jsonl")},
			{kind: "teleagent", root: TeleAgentUsersDir(), rel: filepath.Join("acct", "teleagent.db")},
		}
		for _, tc := range cases {
			t.Run(tc.kind, func(t *testing.T) {
				if tc.root == "" {
					t.Fatalf("empty root for kind %q", tc.kind)
				}
				k := findKind(t, harnesses, tc.kind)
				valid := filepath.Join(tc.root, tc.rel)
				if !k.Match(valid) {
					t.Errorf("%s: Match(%q) = false, want true", tc.kind, valid)
				}
				sibling := filepath.Join(siblingDir(tc.root), tc.rel)
				if k.Match(sibling) {
					t.Errorf("%s: Match(sibling %q) = true, want false", tc.kind, sibling)
				}
				if tc.upper != "" {
					up := filepath.Join(tc.root, tc.upper)
					if !k.Match(up) {
						t.Errorf("%s: Match(uppercase ext %q) = false, want true", tc.kind, up)
					}
				}
			})
		}
	})

	t.Run("dirty_inputs_never_panic_or_hang", func(t *testing.T) {
		dirtyDir := filepath.Join(tmp, "dirty")
		if err := os.MkdirAll(dirtyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		corruptSQLite := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0xff}, 256)...)
		unterminated := append([]byte(`{"role":"user","content":"`), bytes.Repeat([]byte{'a'}, 65536)...)
		files := []struct {
			name string
			data []byte
		}{
			{"empty.jsonl", nil},
			{"bom_valid.jsonl", []byte("\xef\xbb\xbf{\"role\":\"user\",\"content\":\"hello\"}\n")},
			{"bom_broken.jsonl", []byte("\xef\xbb\xbf{\"broken\":")},
			{"binary_nul.bin", []byte("\x00\xff\xfe\x00corrupt-payload\x00\x01\x02")},
			{"unterminated_64k.jsonl", unterminated},
			{"corrupt_sqlite.db", corruptSQLite},
		}
		paths := make([]string, len(files))
		for i, f := range files {
			p := filepath.Join(dirtyDir, f.name)
			if err := os.WriteFile(p, f.data, 0o600); err != nil {
				t.Fatal(err)
			}
			paths[i] = p
		}
		runGuarded := func(label string, fn func()) error {
			done := make(chan any, 1)
			go func() {
				defer func() {
					if r := recover(); r != nil {
						done <- fmt.Errorf("panic: %v", r)
						return
					}
					done <- nil
				}()
				fn()
			}()
			select {
			case res := <-done:
				if err, ok := res.(error); ok {
					return fmt.Errorf("%s: %w", label, err)
				}
				return nil
			case <-time.After(5 * time.Second):
				return fmt.Errorf("%s: timed out after 5s", label)
			}
		}
		for _, h := range harnesses {
			for _, k := range h.Kinds {
				if k.Name == "hermes-pg" {
					continue
				}
				for _, p := range paths {
					if err := runGuarded(h.Name+"/"+k.Name+" Parse "+filepath.Base(p), func() {
						_, _ = k.Parse(p, 0)
					}); err != nil {
						t.Error(err)
					}
					if k.ParseFrom != nil {
						for _, off := range []int64{0, 3} {
							if err := runGuarded(fmt.Sprintf("%s/%s ParseFrom(%d) %s", h.Name, k.Name, off, filepath.Base(p)), func() {
								_, _ = k.ParseFrom(p, off, 0)
							}); err != nil {
								t.Error(err)
							}
						}
					}
				}
			}
		}
	})
}
