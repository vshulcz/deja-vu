package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func isolateGjcEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GJC_CODING_AGENT_DIR", "")
	t.Setenv("DEJA_GJC_ROOT", "")
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "")
	return home
}

func TestGjcEnvNormalization(t *testing.T) {
	home := isolateGjcEnv(t)

	if got, want := GjcConfigDir(), filepath.Join(home, ".gjc", "agent"); got != want {
		t.Fatalf("default GjcConfigDir() = %q, want %q", got, want)
	}
	if got, want := GjcRoot(), filepath.Join(home, ".gjc", "agent", "sessions"); got != want {
		t.Fatalf("default GjcRoot() = %q, want %q", got, want)
	}

	t.Setenv("GJC_CODING_AGENT_DIR", "  ~/custom-gjc/agent/  ")
	if got, want := GjcConfigDir(), filepath.Join(home, "custom-gjc", "agent"); got != want {
		t.Fatalf("tilde GjcConfigDir() = %q, want %q", got, want)
	}
	if got, want := GjcRoot(), filepath.Join(home, "custom-gjc", "agent", "sessions"); got != want {
		t.Fatalf("derived GjcRoot() = %q, want %q", got, want)
	}

	t.Setenv("DEJA_GJC_ROOT", "  ~/override-gjc//sessions/  ")
	if got, want := GjcRoot(), filepath.Join(home, "override-gjc", "sessions"); got != want {
		t.Fatalf("DEJA_GJC_ROOT GjcRoot() = %q, want %q", got, want)
	}

	t.Setenv("DEJA_GJC_ROOT", "   \t  ")
	if got, want := GjcRoot(), filepath.Join(home, "custom-gjc", "agent", "sessions"); got != want {
		t.Fatalf("whitespace DEJA_GJC_ROOT GjcRoot() = %q, want %q", got, want)
	}
}

func TestGjcUnderRootAndSubagentBoundaries(t *testing.T) {
	home := isolateGjcEnv(t)
	root := filepath.Join(home, "gjc-sessions")
	t.Setenv("DEJA_GJC_ROOT", root+string(filepath.Separator))

	parent := filepath.Join(root, "proj-a", "sess-1.jsonl")
	parentUpper := filepath.Join(root, "proj-a", "sess-2.JSONL")
	subagent := filepath.Join(root, "proj-a", "sess-1", "1-worker.jsonl")
	subagentUpper := filepath.Join(root, "proj-a", "sess-1", "2-worker.JSONL")
	sibling := filepath.Join(home, "gjc-sessions-other", "proj-a", "sess-1.jsonl")
	outside := filepath.Join(home, "other", "a", "b", "c.jsonl")
	nonJSONL := filepath.Join(root, "proj-a", "sess-1", "notes.txt")

	if !GjcUnderRoot(parent) {
		t.Fatalf("GjcUnderRoot(%q) = false, want true", parent)
	}
	if !GjcUnderRoot(parentUpper) {
		t.Fatalf("GjcUnderRoot(%q) = false, want true (case-insensitive .JSONL)", parentUpper)
	}
	if GjcUnderRoot(sibling) {
		t.Fatalf("GjcUnderRoot(%q) = true, want false (sibling dir)", sibling)
	}
	if GjcUnderRoot(outside) {
		t.Fatalf("GjcUnderRoot(%q) = true, want false (outside root)", outside)
	}
	if GjcUnderRoot(subagent) {
		t.Fatalf("GjcUnderRoot(%q) = true, want false when subagents excluded", subagent)
	}
	if GjcUnderRoot(nonJSONL) {
		t.Fatalf("GjcUnderRoot(%q) = true, want false (non-jsonl)", nonJSONL)
	}

	if GjcSubagentPath(parent) {
		t.Fatalf("GjcSubagentPath(%q) = true, want false", parent)
	}
	if !GjcSubagentPath(subagent) {
		t.Fatalf("GjcSubagentPath(%q) = false, want true", subagent)
	}
	if !GjcSubagentPath(subagentUpper) {
		t.Fatalf("GjcSubagentPath(%q) = false, want true (case-insensitive .JSONL)", subagentUpper)
	}
	if GjcSubagentPath(outside) {
		t.Fatalf("GjcSubagentPath(%q) = true, want false (outside root)", outside)
	}
	if GjcSubagentPath(sibling) {
		t.Fatalf("GjcSubagentPath(%q) = true, want false (sibling dir)", sibling)
	}
	if GjcSubagentPath(root) {
		t.Fatalf("GjcSubagentPath(%q) = true, want false (root itself)", root)
	}

	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "1")
	if !GjcUnderRoot(subagent) {
		t.Fatalf("GjcUnderRoot(%q) = false, want true with DEJA_INCLUDE_SUBAGENTS=1", subagent)
	}
	if !GjcUnderRoot(subagentUpper) {
		t.Fatalf("GjcUnderRoot(%q) = false, want true with DEJA_INCLUDE_SUBAGENTS=1", subagentUpper)
	}
}

func TestGjcScopeFilesAndParseFromOffset(t *testing.T) {
	home := isolateGjcEnv(t)
	root := filepath.Join(home, "gjc-sessions")
	t.Setenv("DEJA_GJC_ROOT", root)

	projDir := filepath.Join(root, "v2-abc123")
	subDir := filepath.Join(projDir, "sess-1")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	scopePath := filepath.Join(projDir, ".gjc-managed-session-scope.v2.json")
	if err := os.WriteFile(scopePath, []byte(`{"cwd":"/tmp/demo"}`), 0o600); err != nil {
		t.Fatalf("write scope: %v", err)
	}

	line1 := `{"type":"session","id":"gjc-s1","timestamp":"2026-12-15T10:00:00Z","cwd":"/tmp/demo"}` + "\n"
	line2 := `{"type":"message","id":"m1","timestamp":"2026-12-15T10:00:01Z","message":{"role":"user","content":"hello gjc"}}` + "\n"
	line3 := `{"type":"message","id":"m2","timestamp":"2026-12-15T10:00:02Z","message":{"role":"assistant","content":"hi from gjc"}}` + "\n"

	sessPath := filepath.Join(projDir, "sess-1.jsonl")
	if err := os.WriteFile(sessPath, []byte(line1+line2), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	subPath := filepath.Join(subDir, "1-sub.jsonl")
	if err := os.WriteFile(subPath, []byte(line1+line2), 0o600); err != nil {
		t.Fatalf("write subagent: %v", err)
	}

	scopes := GjcScopeFiles()
	if len(scopes) != 1 || scopes[0] != scopePath {
		t.Fatalf("GjcScopeFiles() = %v, want [%q]", scopes, scopePath)
	}

	files := GjcSessionFiles()
	if len(files) != 1 || files[0] != sessPath {
		t.Fatalf("GjcSessionFiles() = %v, want [%q]", files, sessPath)
	}

	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "1")
	allFiles := GjcSessionFiles()
	if len(allFiles) != 2 {
		t.Fatalf("GjcSessionFiles() with subagents = %v, want 2 files", allFiles)
	}
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "")

	initial, err := ParseGjcFile(sessPath)
	if err != nil {
		t.Fatalf("ParseGjcFile err = %v", err)
	}
	if len(initial) != 1 || initial[0].Harness != "gjc" || len(initial[0].Messages) != 1 {
		t.Fatalf("ParseGjcFile = %+v, want 1 gjc session with 1 message", initial)
	}

	// Append a second message and read incrementally from the previous file size.
	offset := int64(len(line1) + len(line2))
	f, err := os.OpenFile(sessPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open for append: %v", err)
	}
	if _, err := f.WriteString(line3); err != nil {
		_ = f.Close()
		t.Fatalf("append: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	delta, err := ParseGjcFileFromOffset(sessPath, offset)
	if err != nil {
		t.Fatalf("ParseGjcFileFromOffset err = %v", err)
	}
	if len(delta) != 1 || len(delta[0].Messages) != 1 || delta[0].Messages[0].Role != "assistant" {
		t.Fatalf("ParseGjcFileFromOffset = %+v, want 1 assistant message", delta)
	}

	loaded := LoadGjc()
	if len(loaded) != 1 || len(loaded[0].Messages) != 2 {
		t.Fatalf("LoadGjc() = %+v, want 1 session with 2 messages", loaded)
	}
}
