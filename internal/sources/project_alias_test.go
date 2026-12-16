package sources

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeAliasFile writes an alias file at the active ProjectAliasPath and makes
// sure loadProjectAliases will notice the change (distinct size or mod time).
func writeAliasFile(t *testing.T, content string) {
	t.Helper()
	path := ProjectAliasPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write alias file: %v", err)
	}
	// Force a reload even if size and mod time happen to match a prior write.
	projectAliases.Store(nil)
}

func useAliasHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	return home
}

// absRoot builds an absolute path that filepath.IsAbs accepts on the current
// OS (a drive letter on Windows, a leading slash elsewhere).
func absRoot(parts ...string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(append([]string{`C:\`}, parts...)...)
	}
	return filepath.Join(append([]string{string(filepath.Separator)}, parts...)...)
}

// TestProjectAliasBOMFirstLine reproduces issue #6733: a leading UTF-8 BOM
// makes the first alias line fail filepath.IsAbs and get dropped.
func TestProjectAliasBOMFirstLine(t *testing.T) {
	useAliasHome(t)
	root := absRoot("work", "repo")
	// LINE 1 carries the BOM and must still be parsed.
	content := "\xef\xbb\xbf" + root + " = app\n"
	writeAliasFile(t, content)

	aliases := loadProjectAliases()
	if len(aliases) != 1 {
		t.Fatalf("BOM-prepared alias file parsed %d aliases, want 1: %+v", len(aliases), aliases)
	}
	if aliases[0].name != "app" {
		t.Fatalf("alias name = %q, want app", aliases[0].name)
	}
}

// TestProjectAliasAfterLongLine reproduces issue #6733: a line larger than the
// default 64 KiB scanner buffer stops scanning and drops all following aliases.
func TestProjectAliasAfterLongLine(t *testing.T) {
	useAliasHome(t)
	root1 := absRoot("work", "one")
	root2 := absRoot("work", "two")
	// A comment line longer than 64 KiB, then a valid alias after it.
	content := "# " + strings.Repeat("x", 70*1024) + "\n" + root2 + " = two\n" + root1 + " = one\n"
	writeAliasFile(t, content)

	aliases := loadProjectAliases()
	if len(aliases) != 2 {
		t.Fatalf("alias file with a >64 KiB line parsed %d aliases, want 2: %+v", len(aliases), aliases)
	}
	found := map[string]bool{}
	for _, a := range aliases {
		found[a.name] = true
	}
	if !found["one"] || !found["two"] {
		t.Fatalf("aliases after long line were dropped: %+v", aliases)
	}
}

// TestProjectAliasForFileURIAndTilde reproduces issue #6733: aliasFor does not
// decode file:// URIs or expand ~/ before matching a directory.
func TestProjectAliasForFileURIAndTilde(t *testing.T) {
	useAliasHome(t)
	if runtime.GOOS == "windows" {
		t.Skip("file URI drive spelling is covered by TestProjectAliasForWindowsFileURI")
	}
	root := absRoot("work", "repo")
	writeAliasFile(t, root+" = app\n")

	// Plain absolute path must match (baseline).
	if name, ok := aliasFor(root + "/sub"); !ok || name != "app" {
		t.Fatalf("aliasFor(abs) = %q,%v, want app,true", name, ok)
	}
	// file:// URI must be decoded before matching.
	uri := "file://" + root
	if name, ok := aliasFor(uri); !ok || name != "app" {
		t.Fatalf("aliasFor(file URI %q) = %q,%v, want app,true", uri, name, ok)
	}
	// A directory boundary must not match a sibling prefix.
	if name, ok := aliasFor(root + "2"); ok {
		t.Fatalf("aliasFor(sibling %q) = %q,%v, want no match", root+"2", name, ok)
	}
}

// TestProjectAliasForWindowsFileURI reproduces issue #6733 on Windows, where a
// file URI is spelled file:///C:/work/repo and aliasFor must decode it and
// normalize the leading slash before matching. Also checks the sibling boundary.
func TestProjectAliasForWindowsFileURI(t *testing.T) {
	useAliasHome(t)
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	root := `C:\work\repo`
	writeAliasFile(t, root+" = app\n")

	if name, ok := aliasFor(root + `\sub`); !ok || name != "app" {
		t.Fatalf("aliasFor(abs) = %q,%v, want app,true", name, ok)
	}
	uri := "file:///C:/work/repo"
	if name, ok := aliasFor(uri); !ok || name != "app" {
		t.Fatalf("aliasFor(file URI %q) = %q,%v, want app,true", uri, name, ok)
	}
	if name, ok := aliasFor(`C:\work\repo2`); ok {
		t.Fatalf("aliasFor(sibling) = %q,%v, want no match", name, ok)
	}
}

// TestProjectAliasForTildeHome reproduces the ~/ expansion part of issue #6733.
func TestProjectAliasForTildeHome(t *testing.T) {
	home := useAliasHome(t)
	writeAliasFile(t, "~/proj = homeproj\n")
	dir := filepath.Join(home, "proj", "sub")
	if name, ok := aliasFor(dir); !ok || name != "homeproj" {
		t.Fatalf("aliasFor(%q under ~/proj) = %q,%v, want homeproj,true", dir, name, ok)
	}
}
