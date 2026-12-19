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
	// A file URI is decoded before it is matched against the alias root.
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
	// A literal tilde query must also be expanded before matching (#6742 review).
	if name, ok := aliasFor("~/proj/sub"); !ok || name != "homeproj" {
		t.Fatalf("aliasFor(literal ~/proj/sub) = %q,%v, want homeproj,true", name, ok)
	}
	if name, ok := aliasFor("  ~/proj/sub  "); !ok || name != "homeproj" {
		t.Fatalf("aliasFor(padded ~/proj/sub) = %q,%v, want homeproj,true", name, ok)
	}
}

// aliasExcludeHome points the exclude file at a temp config dir and returns a
// helper that writes patterns into it, forcing the excluder cache to refresh.
func aliasExcludeHome(t *testing.T, home string) func(pattern string) {
	t.Helper()
	path := filepath.Join(home, "config", "deja", "exclude")
	return func(pattern string) {
		t.Helper()
		if pattern == "" {
			_ = os.Remove(path)
		} else {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(path, []byte(pattern+"\n"), 0o644); err != nil {
				t.Fatalf("write exclude: %v", err)
			}
		}
		aliasExclude.Store(nil)
	}
}

// TestProjectAliasForLongestPrefix pins Task 3's "longest matching path wins":
// a subtree alias must beat its parent, and a bare parent query still resolves.
func TestProjectAliasForLongestPrefix(t *testing.T) {
	useAliasHome(t)
	parent := absRoot("work", "mono")
	child := absRoot("work", "mono", "service")
	writeAliasFile(t, parent+" = mono\n"+child+" = svc\n")

	if name, ok := aliasFor(child); !ok || name != "svc" {
		t.Fatalf("aliasFor(child) = %q,%v, want svc,true", name, ok)
	}
	if name, ok := aliasFor(parent); !ok || name != "mono" {
		t.Fatalf("aliasFor(parent) = %q,%v, want mono,true", name, ok)
	}
}

// TestProjectAliasExcludeOverride reproduces the #6742 review: the exclude file
// wins over an alias. Crucially the exclusion check must use the SAME normalized
// directory the alias lookup used, otherwise a literal "~/secret", file:// URI
// or whitespace-padded query names a different project and slips past the rule.
func TestProjectAliasExcludeOverride(t *testing.T) {
	home := useAliasHome(t)
	setExclude := aliasExcludeHome(t, home)
	defer setExclude("")

	secret := absRoot("work", "secret")
	writeAliasFile(t, secret+" = aliased\n")
	// Exclude the plain project name of that directory (last two segments).
	setExclude("work/secret")

	// Plain absolute query: baseline, must be excluded.
	if name, ok := ProjectAliasFor(secret); ok {
		t.Fatalf("ProjectAliasFor(abs) = %q,%v, want excluded", name, ok)
	}
	// The same directory via a file:// URI or padded path must be excluded too.
	if name, ok := ProjectAliasFor("file://" + filepath.ToSlash(secret)); ok {
		t.Fatalf("ProjectAliasFor(file URI) = %q,%v, want excluded (bypass)", name, ok)
	}
	if name, ok := ProjectAliasFor("  " + secret + "  "); ok {
		t.Fatalf("ProjectAliasFor(padded) = %q,%v, want excluded (bypass)", name, ok)
	}
}

// TestProjectAliasExcludeOverrideTilde is the #6742 regression: a literal tilde
// query normalizes to <home>/secret for the alias lookup, but the exclusion
// check used the RAW "~/secret", whose plain name is "~/secret" and never
// matches the real project's exclusion -> the excluded project slips through.
func TestProjectAliasExcludeOverrideTilde(t *testing.T) {
	home := useAliasHome(t)
	setExclude := aliasExcludeHome(t, home)
	defer setExclude("")

	writeAliasFile(t, "~/secret = tildealiased\n")
	// Exclude the real plain project name of ~/secret (home basename + secret).
	setExclude(filepath.Base(home) + "/secret")

	// The excluded check must be driven by the normalized directory, not the
	// raw "~/secret" query that ProjectAliasFor used to pass to plainCWDProjectName.
	if name, ok := ProjectAliasFor("~/secret"); ok {
		t.Fatalf("ProjectAliasFor(~/secret) = %q,%v, want excluded (tilde bypass)", name, ok)
	}
}
