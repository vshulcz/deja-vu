package sources

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestIDEReadersRejectSiblingRoots(t *testing.T) {
	tmp := isolateIngestioConformanceEnv(t)
	zcode := filepath.Join(tmp, "zcode")
	t.Setenv("DEJA_ZCODE_ROOT", zcode)
	prime := filepath.Join(tmp, "prime", "sessions")
	t.Setenv("DEJA_PRIME_ROOT", prime)
	chat := filepath.Join(tmp, "chat")
	t.Setenv("DEJA_COPILOT_CHAT_ROOTS", chat)
	artifacts := PrimeArtifactsRoot()

	tests := []struct {
		name  string
		match func(string) bool
		path  string
		want  bool
	}{
		{"zcode inside", ZCodeUnderRoot, filepath.Join(zcode, "p", "s.jsonl"), true},
		{"zcode sibling", ZCodeUnderRoot, filepath.Join(zcode+"-alt", "p", "s.jsonl"), false},
		{"zcode root with a suffix", ZCodeUnderRoot, zcode + ".jsonl", false},
		{"zcode other extension", ZCodeUnderRoot, filepath.Join(zcode, "p", "s.json"), false},
		{"prime inside", isPrimeFile, filepath.Join(prime, "p", "s.jsonl"), true},
		{"prime sibling", isPrimeFile, filepath.Join(prime+"-alt", "p", "s.jsonl"), false},
		{"prime root with a suffix", isPrimeFile, prime + ".jsonl", false},
		{"prime child", isPrimeFile, filepath.Join(artifacts, "parent", "sub-1", "c.jsonl"), true},
		{"prime child event log", isPrimeFile, filepath.Join(artifacts, "parent", "sub-1", "semantic-edges.jsonl"), false},
		{"prime artifacts sibling", isPrimeFile, filepath.Join(artifacts+"-alt", "parent", "sub-1", "c.jsonl"), false},
		{"copilot chat inside", copilotChatMatch, filepath.Join(chat, "chatSessions", "s.json"), true},
		{"copilot chat sibling", copilotChatMatch, filepath.Join(chat+"-alt", "chatSessions", "s.json"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.match(tt.path); got != tt.want {
				t.Fatalf("match(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestIDEReadersListUppercaseExtensions(t *testing.T) {
	tmp := isolateIngestioConformanceEnv(t)
	zcode := filepath.Join(tmp, "zcode")
	t.Setenv("DEJA_ZCODE_ROOT", zcode)
	prime := filepath.Join(tmp, "prime", "sessions")
	t.Setenv("DEJA_PRIME_ROOT", prime)
	chat := filepath.Join(tmp, "chat")
	t.Setenv("DEJA_COPILOT_CHAT_ROOTS", chat)
	windsurf := filepath.Join(tmp, "windsurf")
	t.Setenv("DEJA_WINDSURF_ROOT", windsurf)

	tests := []struct {
		name  string
		path  string
		files func() []string
	}{
		{"zcode", filepath.Join(zcode, "p", "s.JSONL"), ZCodeTranscriptFiles},
		{"prime", filepath.Join(prime, "p", "s.JSONL"), PrimeSessionFiles},
		{"prime child", filepath.Join(PrimeArtifactsRoot(), "parent", "sub-1", "c.JSONL"), PrimeSessionFiles},
		{"copilot chat", filepath.Join(chat, "chatSessions", "s.JSON"), CopilotChatSessionFiles},
		{"windsurf", filepath.Join(windsurf, "cascade", "s.PB"), WindsurfSessionFiles},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustWriteFile(t, tt.path, []byte("{}\n"))
			if got := tt.files(); !slices.Contains(got, tt.path) {
				t.Fatalf("files = %v, want %s among them", got, tt.path)
			}
		})
	}
}

func TestIDEReadersDropUppercaseExtensionFromID(t *testing.T) {
	tmp := isolateIngestioConformanceEnv(t)
	zcode := filepath.Join(tmp, "zcode")
	t.Setenv("DEJA_ZCODE_ROOT", zcode)
	cursor := filepath.Join(tmp, "cursor")
	t.Setenv("DEJA_CURSOR_CLI_ROOT", cursor)

	p := filepath.Join(zcode, "p", "s1.JSONL")
	mustWriteFile(t, p, []byte(`{"role":"user","content":"hello"}`+"\n"))
	ss, err := ParseZCodeFile(p)
	if err != nil || len(ss) != 1 || ss[0].ID != "s1" {
		t.Fatalf("zcode sessions = %+v, err %v, want ID s1", ss, err)
	}

	p = filepath.Join(cursor, "projects", "w", "agent-transcripts", "c1.JSONL")
	mustWriteFile(t, p, []byte(`{"role":"user","message":{"content":[{"type":"text","text":"hello"}]}}`+"\n"))
	ss, err = ParseCursorTranscript(p)
	if err != nil || len(ss) != 1 || ss[0].ID != "c1" {
		t.Fatalf("cursor sessions = %+v, err %v, want ID c1", ss, err)
	}
	store := filepath.Join(cursor, "chats", "hash", "c1", "store.db")
	mustWriteFile(t, store, []byte("x"))
	if got := cursorStoreFor(p); got != store {
		t.Fatalf("cursorStoreFor = %q, want %q", got, store)
	}
}

func TestCopilotChatDropsUppercaseJSONBesideItsLog(t *testing.T) {
	files := []string{"a.jsonl", "a.JSON", "b.JSONL", "b.json", "c.JSON"}
	want := []string{"a.jsonl", "b.JSONL", "c.JSON"}
	if got := copilotChatDropJSONSiblings(files); !slices.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

func TestCopilotChatBaseNameKeepsLiteralPercent(t *testing.T) {
	for uri, want := range map[string]string{
		"file:///w/my%20notes.md":        "my notes.md",
		"file:///w/my%20notes%20100%.md": "my notes 100%.md",
		"file:///w/plain.md":             "plain.md",
	} {
		if got := copilotChatBaseName(uri); got != want {
			t.Errorf("copilotChatBaseName(%q) = %q, want %q", uri, got, want)
		}
	}
}
