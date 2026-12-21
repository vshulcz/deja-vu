package sources

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// CodexRoots lists the primary first when present and falls back to it
// when no store exists. It includes Xcode only when its directory exists
// so doctor omits the absent macOS path on Linux.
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

func TestCodexRootDiscoveryAndMembership(t *testing.T) {
	// KindForPath also consults other harnesses, whose overrides could claim a rollout.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "DEJA_") {
			t.Setenv(key, "")
		}
	}
	for _, tc := range []struct {
		name                       string
		overrideCLI, overrideXcode bool
		createCLI, createXcode     bool
		peer                       bool
	}{
		{name: "cli_only", createCLI: true},
		{name: "xcode_only", createXcode: true},
		{name: "explicit_cli_only", overrideCLI: true, overrideXcode: true, createCLI: true},
		{name: "explicit_xcode_only", overrideCLI: true, overrideXcode: true, createXcode: true},
		{name: "missing_override", overrideCLI: true, createXcode: true},
		{name: "existing_override", overrideCLI: true, createCLI: true, createXcode: true},
		{name: "missing_peer", peer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			t.Setenv("CODEX_HOME", "")
			t.Setenv("DEJA_CODEX_ROOT", "")
			t.Setenv("DEJA_XCODE_CODEX_ROOT", "")
			t.Setenv("DEJA_HOME_ROOTS", "")
			if tc.overrideCLI {
				t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "custom"))
			}
			if tc.overrideXcode {
				t.Setenv("DEJA_XCODE_CODEX_ROOT", filepath.Join(tmp, "explicit"))
			}
			cli, xcode := CodexRoot(), XcodeCodexRoot()
			for root, create := range map[string]bool{cli: tc.createCLI, xcode: tc.createXcode} {
				if create {
					if err := os.MkdirAll(root, 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}

			target, wantRoot, wantKind := xcode, cli, "codex"
			switch {
			case tc.peer:
				peer := filepath.Join(tmp, "peer")
				t.Setenv("DEJA_HOME_ROOTS", peer)
				target = filepath.Join(peer, ".codex")
			case tc.overrideCLI && !tc.overrideXcode:
				wantKind = ""
			case tc.createXcode:
				target, wantRoot = cli, xcode
			}
			if got := CodexRoots(); !slices.Equal(got, []string{wantRoot}) {
				t.Errorf("CodexRoots() = %v, want [%s]", got, wantRoot)
			}
			for _, dir := range []string{"sessions/2026", "archived_sessions"} {
				path := filepath.Join(target, dir, "rollout-a.jsonl")
				if got := KindForPath(path); got != wantKind {
					t.Errorf("%s: KindForPath = %q, want %q", dir, got, wantKind)
				}
			}
		})
	}
}
