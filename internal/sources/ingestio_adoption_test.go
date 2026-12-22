package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAgentReadersAdoptIngestioGuards(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)

	kiroRoot := filepath.Join(base, "kiro")
	doubaoRoot := filepath.Join(base, "doubao")
	qwenRoot := filepath.Join(base, "qwen")
	t.Setenv("DEJA_KIRO_ROOT", kiroRoot)
	t.Setenv("DEJA_DOUBAO_ROOT", doubaoRoot)
	t.Setenv("DEJA_QWEN_ROOT", qwenRoot)

	t.Run("kiro root containment and uppercase extension", func(t *testing.T) {
		cases := []struct {
			name string
			path string
			want bool
		}{
			{"cli lowercase jsonl", filepath.Join(kiroRoot, "cli", "s1.jsonl"), true},
			{"cli uppercase JSONL", filepath.Join(kiroRoot, "cli", "s1.JSONL"), true},
			{"cli sibling root-alt", filepath.Join(kiroRoot, "cli-alt", "s1.jsonl"), false},
			{"root sibling root-alt", filepath.Join(kiroRoot+"-alt", "cli", "s1.jsonl"), false},
			{"cli wrong ext", filepath.Join(kiroRoot, "cli", "s1.json"), false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := KiroUnderCLI(tc.path); got != tc.want {
					t.Fatalf("KiroUnderCLI(%q) = %v, want %v", tc.path, got, tc.want)
				}
			})
		}

		ideOK := filepath.Join(kiroRoot, "sess_abc", "messages.jsonl")
		ideAlt := filepath.Join(kiroRoot+"-alt", "sess_abc", "messages.jsonl")
		if !KiroUnderIDE(ideOK) {
			t.Fatalf("KiroUnderIDE(%q) = false, want true", ideOK)
		}
		if KiroUnderIDE(ideAlt) {
			t.Fatalf("KiroUnderIDE(%q) = true, want false", ideAlt)
		}
	})

	t.Run("doubao root containment and uppercase extension", func(t *testing.T) {
		origin := doubaoChatOrigin + "_0" + DoubaoIndexedDbSuffix
		cases := []struct {
			name string
			path string
			want bool
		}{
			{"ldb lowercase", filepath.Join(doubaoRoot, "Default", "IndexedDB", origin, "000001.ldb"), true},
			{"ldb uppercase", filepath.Join(doubaoRoot, "Default", "IndexedDB", origin, "000001.LDB"), true},
			{"log uppercase", filepath.Join(doubaoRoot, "Default", "IndexedDB", origin, "000002.LOG"), true},
			{"sibling root-alt", filepath.Join(doubaoRoot+"-alt", "Default", "IndexedDB", origin, "000001.ldb"), false},
			{"wrong ext", filepath.Join(doubaoRoot, "Default", "IndexedDB", origin, "MANIFEST-000001"), false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := IsDoubaoLevelDbFile(tc.path); got != tc.want {
					t.Fatalf("IsDoubaoLevelDbFile(%q) = %v, want %v", tc.path, got, tc.want)
				}
			})
		}
	})

	t.Run("qwen root containment and uppercase extensions", func(t *testing.T) {
		projRoot := filepath.Join(qwenRoot, "projects")
		chatUpper := filepath.Join(projRoot, "p1", "chats", "s1.JSONL")
		subUpper := filepath.Join(projRoot, "p1", "subagents", "s1", "agent-1.JSONL")
		subMetaUpper := filepath.Join(projRoot, "p1", "subagents", "s1", "agent-1.META.JSON")
		runtimeUpper := filepath.Join(projRoot, "p1", "s1.RUNTIME.JSON")
		for _, f := range []string{chatUpper, subUpper, subMetaUpper, runtimeUpper} {
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", f, err)
			}
			if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
				t.Fatalf("write %s: %v", f, err)
			}
		}

		if got := qwenFamilyProjectsUnder(qwenRoot, filepath.Join(qwenRoot+"-alt", "projects", "p1", "chats", "s1.jsonl")); got {
			t.Fatalf("qwenFamilyProjectsUnder accepted sibling root-alt path")
		}
		if got := qwenFamilyProjectsUnder(qwenRoot, filepath.Join(projRoot+"-alt", "p1", "chats", "s1.jsonl")); got {
			t.Fatalf("qwenFamilyProjectsUnder accepted projects-alt path")
		}
		if !qwenFamilySubagentFile(qwenRoot, subUpper) {
			t.Fatalf("qwenFamilySubagentFile rejected uppercase .JSONL path %q", subUpper)
		}

		sessions := QwenSessionFiles()
		for _, want := range []string{chatUpper, subUpper} {
			if !containsPath(sessions, want) {
				t.Fatalf("QwenSessionFiles() missing %q in %v", want, sessions)
			}
		}
		sidecars := QwenSidecarFiles()
		for _, want := range []string{subMetaUpper, runtimeUpper} {
			if !containsPath(sidecars, want) {
				t.Fatalf("QwenSidecarFiles() missing %q in %v", want, sidecars)
			}
		}
	})
}
