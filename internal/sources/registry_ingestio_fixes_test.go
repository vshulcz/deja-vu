package sources

import (
	"path/filepath"
	"testing"
)

// TestSiblingPrefixFixRejectsRootLookalikes pins the #6903 sibling-prefix fix:
// the claude-mem database and the DeepSeek session log used to match a path
// under a directory sharing the configured root's prefix (root+"-alt").
func TestSiblingPrefixFixRejectsRootLookalikes(t *testing.T) {
	t.Run("claude-mem", func(t *testing.T) {
		tmp := isolateIngestioConformanceEnv(t)
		root := filepath.Join(tmp, "claude-mem")
		db := filepath.Join(root, "claude-mem.db")
		t.Setenv("DEJA_CLAUDE_MEM_DB", db)

		k := findKind(t, allHarnesses(), "claude-mem")
		if !k.Match(db) {
			t.Fatalf("Match(%q) = false, want true", db)
		}
		for _, sibling := range []string{
			filepath.Join(root+"-alt", "claude-mem.db"),
			filepath.Join(root+"-alt", "nested", "claude-mem.db"),
		} {
			if k.Match(sibling) {
				t.Errorf("Match(sibling %q) = true, want false", sibling)
			}
		}
	})

	t.Run("deepseek", func(t *testing.T) {
		tmp := isolateIngestioConformanceEnv(t)
		root := filepath.Join(tmp, "deepseek")
		t.Setenv("DEJA_DEEPSEEK_ROOT", root)

		valid := filepath.Join(root, "s1", "session.v4.jsonl.zstd")
		if !isDeepSeekLog(valid) {
			t.Fatalf("isDeepSeekLog(%q) = false, want true", valid)
		}
		if !isDeepSeekLogName(valid) {
			t.Fatalf("isDeepSeekLogName(%q) = false, want true", valid)
		}
		sibling := filepath.Join(root+"-alt", "s1", "session.v4.jsonl.zstd")
		if isDeepSeekLog(sibling) {
			t.Errorf("isDeepSeekLog(sibling %q) = true, want false", sibling)
		}
		// The name grammar itself still matches; only the root claim is refused.
		if !isDeepSeekLogName(sibling) {
			t.Errorf("isDeepSeekLogName(sibling %q) = false, want true", sibling)
		}
		if got := findKind(t, allHarnesses(), "deepseek").Match(sibling); got {
			t.Errorf("deepseek kind Match(sibling %q) = true, want false", sibling)
		}
	})
}

// TestUppercaseExtensionFixAcceptsVariants pins the #6903 extension-case fix,
// one direct predicate assertion per reader.
func TestUppercaseExtensionFixAcceptsVariants(t *testing.T) {
	t.Run("codebuddy", func(t *testing.T) {
		if !codeBuddyMainParts([]string{"proj", "s1.JSONL"}) {
			t.Error("codeBuddyMainParts rejected s1.JSONL")
		}
		if !codeBuddySubagentParts([]string{"proj", "s1", "subagents", "agent-1.JSONL"}) {
			t.Error("codeBuddySubagentParts rejected agent-1.JSONL")
		}
	})

	t.Run("codewhale", func(t *testing.T) {
		tmp := isolateIngestioConformanceEnv(t)
		root := filepath.Join(tmp, "codewhale")
		t.Setenv("DEJA_CODEWHALE_ROOT", root)
		if !isCodeWhaleSession(filepath.Join(root, "s1.JSON")) {
			t.Error("isCodeWhaleSession rejected s1.JSON")
		}
	})

	t.Run("commandcode", func(t *testing.T) {
		if !commandCodeIsTranscript(filepath.Join("proj", "s1.JSONL")) {
			t.Error("commandCodeIsTranscript rejected s1.JSONL")
		}
		if commandCodeIsTranscript(filepath.Join("proj", "s1.checkpoints.JSONL")) {
			t.Error("commandCodeIsTranscript accepted a checkpoints stream")
		}
	})

	t.Run("jetbrains", func(t *testing.T) {
		tmp := isolateIngestioConformanceEnv(t)
		root := filepath.Join(tmp, "jetbrains")
		t.Setenv("DEJA_JETBRAINS_ROOT", root)
		if !isJetBrainsWorkspace(filepath.Join(root, "GoLand2026.1", "workspace", "demo.XML")) {
			t.Error("isJetBrainsWorkspace rejected demo.XML")
		}
	})

	t.Run("openclaw", func(t *testing.T) {
		tmp := isolateIngestioConformanceEnv(t)
		root := filepath.Join(tmp, "openclaw")
		if !openclawTranscript(root, filepath.Join(root, "main", "sessions", "s1.JSONL")) {
			t.Error("openclawTranscript rejected s1.JSONL")
		}
		if got := openclawArchiveLive("s1.JSONL.deleted.123"); got != "s1.JSONL" {
			t.Errorf("openclawArchiveLive(s1.JSONL.deleted.123) = %q, want s1.JSONL", got)
		}
	})

	t.Run("reasonix", func(t *testing.T) {
		if !isReasonixTranscriptName("s1.JSONL") {
			t.Error("isReasonixTranscriptName rejected s1.JSONL")
		}
		if isReasonixTranscriptName("s1.EVENTS.JSONL") {
			t.Error("isReasonixTranscriptName accepted an uppercase sidecar stream")
		}
	})
}
