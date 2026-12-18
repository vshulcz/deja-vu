// Package testenv keeps a test binary off the developer's real agent stores.
package testenv

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// location matches a variable that names a place: a harness home, a store
// root, a database or a config file.
var location = regexp.MustCompile(`^[A-Z0-9]+(_[A-Z0-9]+)*_(HOME|DIR|DIRS|DIR_NAME|ROOT|ROOTS|DB|FILE|PATH|CONFIG)$`)

// toolchain names match location but point at the build tools, not at an
// agent; the suite needs them as the developer has them.
var toolchain = map[string]bool{
	"GIT_EXEC_PATH":     true,
	"PKG_CONFIG_PATH":   true,
	"SSL_CERT_FILE":     true,
	"SSL_CERT_DIR":      true,
	"LD_LIBRARY_PATH":   true,
	"DYLD_LIBRARY_PATH": true,
	"XDG_CACHE_HOME":    true,
	"XDG_RUNTIME_DIR":   true,
}

// secrets would let a test reach a real account.
var secrets = []string{"GITHUB_TOKEN", "OPENAI_API_KEY"}

// Redirects reports whether name can point deja at something outside the test.
// A name ending in _HELPER is a test talking to a copy of its own binary
// (DEJA_MCP_ORPHAN_HELPER), so it is never scrubbed: losing it made that child
// exit at once, which only Windows noticed. A DEJA_WRITE_ name tells a test to
// rewrite its checked-in files (DEJA_WRITE_EXTENSIONS) and is kept too, or the
// command the failing test prints could never work (#4989).
func Redirects(name string) bool {
	if toolchain[name] || strings.HasSuffix(name, "_HELPER") || strings.HasPrefix(name, "DEJA_WRITE_") {
		return false
	}
	if slices.Contains(secrets, name) {
		return true
	}
	return strings.HasPrefix(name, "DEJA_") || location.MatchString(name)
}

// Scrub unsets every variable Redirects names, except those starting with one
// of keep, then sets pinned. Hand-kept lists drifted twice: the notes keys
// (#1141) and HERMES_HOME (#4178) were honoured by the code before any
// TestMain cleared them, and the suite wrote into the developer's real stores.
// keep is for the variables a test passes to a copy of its own binary under
// a name that does not end in _HELPER.
func Scrub(pinned map[string]string, keep ...string) {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !Redirects(name) || kept(name, keep) {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
	for name, value := range pinned {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
}

// PrepareTempHome creates an isolated temp home directory, scrubs ambient
// agent/store environment overrides while preserving variables matching keep, and
// returns the temp root and a cleanup callback.
func PrepareTempHome(keep ...string) (string, func()) {
	root, err := os.MkdirTemp("", "deja-test-")
	if err != nil {
		panic(err)
	}
	Scrub(map[string]string{
		"HOME":            root,
		"USERPROFILE":     root,
		"USER":            "",
		"USERNAME":        "",
		"APPDATA":         filepath.Join(root, "AppData", "Roaming"),
		"LOCALAPPDATA":    filepath.Join(root, "AppData", "Local"),
		"XDG_CONFIG_HOME": "",
		"XDG_DATA_HOME":   "",
		"XDG_STATE_HOME":  "",
		"XDG_CACHE_HOME":  "",
		"DEJA_NOTES_FILE": "",
	}, keep...)
	return root, func() { _ = os.RemoveAll(root) }
}

// Main runs m inside an isolated temporary home with ambient store overrides
// scrubbed via PrepareTempHome.
func Main(m *testing.M, keep ...string) int {
	_, cleanup := PrepareTempHome(keep...)
	code := m.Run()
	cleanup()
	return code
}

func kept(name string, keep []string) bool {
	for _, p := range keep {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
