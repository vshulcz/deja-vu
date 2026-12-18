package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// CodexRoots should always return the primary Codex root first and only
// include the macOS Xcode CodingAssistant store when that directory exists,
// so Linux and fresh machines do not report or scan a nonexistent Xcode path.
func TestCodexRootsIncludesXcodeOnlyWhenDirExists(t *testing.T) {
	cases := []struct {
		name        string
		makePrimary bool
		makeXcode   bool
		wantXcode   bool
	}{
		{name: "only_primary_exists", makePrimary: true},
		{name: "primary_and_xcode_exist", makePrimary: true, makeXcode: true, wantXcode: true},
		{name: "nothing_exists"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			home := filepath.Join(tmp, "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CODEX_HOME", "")
			t.Setenv("DEJA_CODEX_ROOT", "")
			t.Setenv("DEJA_XCODE_CODEX_ROOT", "")
			t.Setenv("DEJA_HOME_ROOTS", "")

			primary := filepath.Join(home, ".codex")
			xcode := filepath.Join(home, "Library", "Developer", "Xcode", "CodingAssistant", "codex")
			if tc.makePrimary {
				if err := os.MkdirAll(primary, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.makeXcode {
				if err := os.MkdirAll(xcode, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			want := []string{primary}
			if tc.wantXcode {
				want = append(want, xcode)
			}
			if got := CodexRoots(); !slices.Equal(got, want) {
				t.Fatalf("CodexRoots() = %v, want %v", got, want)
			}
		})
	}
}
