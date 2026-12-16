package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const ompTestSep = string(filepath.Separator)

// setOmpTestHome points every location omp reads at fresh temp directories so
// the tests never see a contributor's real omp profiles.
func setOmpTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-unused"))
	t.Setenv("DEJA_OMP_ROOT", "")
	return home
}

func TestOmpRootNormalizesOverride(t *testing.T) {
	home := setOmpTestHome(t)
	root := filepath.Join(home, "omp-sessions")
	def := filepath.Join(home, ".omp", "agent", "sessions")
	tests := []struct {
		name string
		env  string
		want string
	}{
		{"unset", "", def},
		{"whitespace only", "  \t ", def},
		{"plain", root, root},
		{"trailing separator", root + ompTestSep, root},
		{"surrounding whitespace", "  " + root + ompTestSep + " ", root},
		{"tilde", "~" + ompTestSep + "omp-sessions", root},
		{"tilde trailing separator", "~" + ompTestSep + "omp-sessions" + ompTestSep, root},
		{"unclean", root + ompTestSep + "x" + ompTestSep + "..", root},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DEJA_OMP_ROOT", tt.env)
			if got := OmpRoot(); got != tt.want {
				t.Fatalf("OmpRoot() = %q, want %q", got, tt.want)
			}
			roots := OmpSessionRoots()
			if len(roots) == 0 || roots[0] != tt.want {
				t.Fatalf("OmpSessionRoots() = %v, want first root %q", roots, tt.want)
			}
			if tt.want == root && len(roots) != 1 {
				t.Fatalf("OmpSessionRoots() = %v, want only the override", roots)
			}
		})
	}
}

func TestOmpUnderRootOverrideBoundary(t *testing.T) {
	home := setOmpTestHome(t)
	root := filepath.Join(home, "omp")
	tests := []struct {
		name string
		env  string
		path string
		want bool
	}{
		{"file under root", root, filepath.Join(root, "-p", "s.jsonl"), true},
		{"trailing separator override", root + ompTestSep, filepath.Join(root, "-p", "s.jsonl"), true},
		{"tilde override", "~" + ompTestSep + "omp" + ompTestSep, filepath.Join(root, "-p", "s.jsonl"), true},
		{"unclean path", root, root + ompTestSep + "x" + ompTestSep + ".." + ompTestSep + "-p" + ompTestSep + "s.jsonl", true},
		{"dot-dot escape", root, root + ompTestSep + ".." + ompTestSep + "omp-other" + ompTestSep + "s.jsonl", false},
		{"sibling prefix", root, filepath.Join(home, "omp-other", "-p", "s.jsonl"), false},
		{"sibling prefix with trailing separator override", root + ompTestSep, filepath.Join(home, "omp-other", "-p", "s.jsonl"), false},
		{"root itself", root, root, false},
		{"default root ignored under override", root, filepath.Join(home, ".omp", "agent", "sessions", "-p", "s.jsonl"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DEJA_OMP_ROOT", tt.env)
			if got := underOmpRoot(tt.path); got != tt.want {
				t.Fatalf("underOmpRoot(%q) with DEJA_OMP_ROOT=%q = %v, want %v", tt.path, tt.env, got, tt.want)
			}
		})
	}
}

func TestOmpUnderRootDefaultProfilesAndXDG(t *testing.T) {
	home := setOmpTestHome(t)
	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_DATA_HOME", xdg)
	for _, dir := range []string{
		filepath.Join(home, ".omp", "profiles", "work", "agent", "sessions"),
		filepath.Join(xdg, "omp", "profiles", "side", "sessions"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"default profile", filepath.Join(home, ".omp", "agent", "sessions", "-p", "s.jsonl"), true},
		{"named profile", filepath.Join(home, ".omp", "profiles", "work", "agent", "sessions", "-p", "s.jsonl"), true},
		{"xdg root", filepath.Join(xdg, "omp", "sessions", "-p", "s.jsonl"), true},
		{"xdg profile", filepath.Join(xdg, "omp", "profiles", "side", "sessions", "-p", "s.jsonl"), true},
		{"unclean default path", filepath.Join(home, ".omp", "agent", "sessions") + ompTestSep + "." + ompTestSep + "-p" + ompTestSep + "s.jsonl", true},
		{"dot-dot escape from default root", filepath.Join(home, ".omp", "agent", "sessions") + ompTestSep + ".." + ompTestSep + "elsewhere" + ompTestSep + "s.jsonl", false},
		{"sibling of default root", filepath.Join(home, ".omp", "agent", "sessions-old", "-p", "s.jsonl"), false},
		{"unknown profile", filepath.Join(home, ".omp", "profiles", "gone", "agent", "sessions", "-p", "s.jsonl"), false},
		{"not omp", filepath.Join(home, ".pi", "agent", "sessions", "-p", "s.jsonl"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := underOmpRoot(tt.path); got != tt.want {
				t.Fatalf("underOmpRoot(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestOmpSessionFilesMatchesJSONLCaseInsensitively(t *testing.T) {
	home := setOmpTestHome(t)
	root := filepath.Join(home, "omp-sessions")
	t.Setenv("DEJA_OMP_ROOT", "~"+ompTestSep+"omp-sessions"+ompTestSep)
	proj := filepath.Join(root, "-p")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jsonl", "b.JSONL", "c.JsonL", "d.json", "e.txt"} {
		if err := os.WriteFile(filepath.Join(proj, name), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := OmpSessionFiles()
	got := make([]string, 0, len(files))
	for _, p := range files {
		got = append(got, filepath.Base(p))
	}
	slices.Sort(got)
	want := []string{"a.jsonl", "b.JSONL", "c.JsonL"}
	if !slices.Equal(got, want) {
		t.Fatalf("OmpSessionFiles() = %v, want %v", got, want)
	}
}

func TestOmpParseFileFromOffsetUnderNormalizedRoot(t *testing.T) {
	home := setOmpTestHome(t)
	t.Setenv("DEJA_OMP_ROOT", " ~"+ompTestSep+"omp-sessions"+ompTestSep+" ")
	path := writeOmpSession(t, filepath.Join(home, "omp-sessions", "-work-a"), "off-1", "/work/a")
	files := OmpSessionFiles()
	if len(files) != 1 || files[0] != path {
		t.Fatalf("OmpSessionFiles() = %v, want [%s]", files, path)
	}
	if !underOmpRoot(path) {
		t.Fatalf("underOmpRoot(%q) = false", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		offset int64
		want   int
	}{
		{"from start", 0, 1},
		{"at end", int64(len(data)), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ss, err := ParseOmpFileFromOffset(path, tt.offset)
			if err != nil {
				t.Fatal(err)
			}
			msgs := 0
			for _, s := range ss {
				msgs += len(s.Messages)
			}
			if msgs != tt.want {
				t.Fatalf("ParseOmpFileFromOffset(%d) gave %d messages, want %d: %#v", tt.offset, msgs, tt.want, ss)
			}
			if tt.offset == 0 && (ss[0].ID != "off-1" || ss[0].Harness != "omp") {
				t.Fatalf("session = %+v, want id off-1 from omp", ss[0])
			}
		})
	}
}
