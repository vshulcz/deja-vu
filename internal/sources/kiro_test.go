package sources

import (
	"path/filepath"
	"testing"
)

func TestKiroEnvPathsNormalized(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	for _, tc := range []struct {
		name string
		val  string
		want string
	}{
		{name: "tilde, spaces, trailing separator", val: "  ~/kiro-store/  ", want: filepath.Join(home, "kiro-store")},
		{name: "unset uses default", val: "", want: filepath.Join(home, ".kiro", "sessions")},
		{name: "blank uses default", val: "   ", want: filepath.Join(home, ".kiro", "sessions")},
	} {
		t.Run("root "+tc.name, func(t *testing.T) {
			t.Setenv("DEJA_KIRO_ROOT", tc.val)
			if got := KiroRoot(); got != tc.want {
				t.Errorf("KiroRoot() = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("db tilde and spaces", func(t *testing.T) {
		t.Setenv("DEJA_KIRO_DB", "  ~/kiro-data/custom.sqlite3  ")
		want := filepath.Join(home, "kiro-data", "custom.sqlite3")
		if got := KiroDB(); got != want {
			t.Errorf("KiroDB() = %q, want %q", got, want)
		}
	})

	t.Run("db blank uses default", func(t *testing.T) {
		t.Setenv("DEJA_KIRO_DB", "   ")
		want := filepath.Join(kiroDataDir(), "data.sqlite3")
		if got := KiroDB(); got != want {
			t.Errorf("KiroDB() = %q, want %q", got, want)
		}
	})
}

func TestKiroClaimsRespectDirectoryBoundaries(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_KIRO_ROOT", root)
	t.Setenv("DEJA_KIRO_DB", filepath.Join(root, "missing.sqlite3"))

	validCLI := filepath.Join(root, "cli", "session.jsonl")
	if !KiroUnderCLI(validCLI) {
		t.Errorf("KiroUnderCLI(%q) = false, want true", validCLI)
	}
	validIDE := filepath.Join(root, "workspace", "sess_1", "messages.jsonl")
	if !KiroUnderIDE(validIDE) {
		t.Errorf("KiroUnderIDE(%q) = false, want true", validIDE)
	}

	sep := string(filepath.Separator)
	for _, p := range []string{
		filepath.Join(root, "cli-backup", "session.jsonl"),
		root + sep + "cli" + sep + ".." + sep + "outside" + sep + "session.jsonl",
	} {
		if KiroUnderCLI(p) {
			t.Errorf("KiroUnderCLI(%q) = true, want false", p)
		}
	}

	for _, p := range []string{
		filepath.Join(root+"-backup", "workspace", "sess_1", "messages.jsonl"),
		filepath.Join(root, "workspace", "notes", "messages.jsonl"),
		root + sep + "workspace" + sep + ".." + sep + ".." + sep + "outside" + sep + "sess_1" + sep + "messages.jsonl",
	} {
		if KiroUnderIDE(p) {
			t.Errorf("KiroUnderIDE(%q) = true, want false", p)
		}
	}
}
