package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// privacyHome points the config directory at a temp dir with no exclusions.
func privacyHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	if err := os.MkdirAll(filepath.Dir(ExcludePath()), 0o700); err != nil {
		t.Fatal(err)
	}
}

func writeExcludeFile(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(ExcludePath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPrivacyHarnessLineIsNotAProjectPattern(t *testing.T) {
	privacyHome(t)
	writeExcludeFile(t, "harness:continue\n")

	if !HarnessExcluded("continue") {
		t.Fatal("harness:continue does not exclude the continue store")
	}
	if ex := NewExcluder(); !ex.Empty() {
		t.Fatalf("NewExcluder kept a harness line as a project pattern: %v", ex.patterns)
	}
	for _, project := range []string{"continue-deploy", "harness:continue", "imported:harness:continue"} {
		if ExcludedProject(project) {
			t.Errorf("ExcludedProject(%q) = true for a harness line", project)
		}
	}
}

func TestPrivacySubstringReadsTheBareProject(t *testing.T) {
	privacyHome(t)
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "import, repo, pay*")

	cases := []struct {
		project string
		want    bool
	}{
		{model.ImportedPrefix + "payments", true},
		{model.ImportedPrefix + "billing", false},
		{model.ImportedPrefix + "import-tool", true},
		{"import-tool", true},
		{model.RepoOriginPrefix + "billing", false},
		{model.RepoOriginPrefix + "repo-tools", true},
		{"billing", false},
	}
	for _, c := range cases {
		if got := ExcludedProject(c.project); got != c.want {
			t.Errorf("ExcludedProject(%q) = %v, want %v", c.project, got, c.want)
		}
	}
}

func TestPrivacyFingerprintCountsExcludedHarnesses(t *testing.T) {
	privacyHome(t)
	if got := ExclusionFingerprint(); got != "none" {
		t.Fatalf("fingerprint with no exclusions = %q, want none", got)
	}

	t.Setenv("DEJA_EXCLUDE_HARNESSES", "OpenCode")
	fromEnv := ExclusionFingerprint()
	if fromEnv == "none" {
		t.Fatal("DEJA_EXCLUDE_HARNESSES did not change the fingerprint")
	}

	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	writeExcludeFile(t, "harness:opencode\n")
	fromFile := ExclusionFingerprint()
	if fromFile != fromEnv {
		t.Errorf("one store excluded two ways: file %q, env %q", fromFile, fromEnv)
	}

	t.Setenv("DEJA_EXCLUDE_HARNESSES", "opencode")
	if both := ExclusionFingerprint(); both != fromFile {
		t.Errorf("the same store named twice changed the fingerprint: %q, want %q", both, fromFile)
	}

	t.Setenv("DEJA_EXCLUDE_HARNESSES", "zed")
	if other := ExclusionFingerprint(); other == fromFile {
		t.Error("excluding another store left the fingerprint unchanged")
	}
}

func FuzzExcluderMatch(f *testing.F) {
	f.Add("import", "imported:payments")
	f.Add("pay*", "imported:payments")
	f.Add("*secret*", "repo:secret-svc")
	f.Add("[", "imported:[")
	f.Add("svc/*", "imported:svc/ledgerd")
	f.Add("", "")

	f.Fuzz(func(t *testing.T, pattern, project string) {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" || strings.HasPrefix(project, model.ImportedPrefix) {
			return
		}
		ex := Excluder{patterns: []string{pattern}}
		// An import keeps the local name behind its prefix, so whatever
		// excludes the local session excludes the imported one too.
		if ex.Match(project) && !ex.Match(model.ImportedPrefix+project) {
			t.Fatalf("%q excludes %q but not its import", pattern, project)
		}
	})
}
