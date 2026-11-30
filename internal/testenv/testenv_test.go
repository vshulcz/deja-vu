package testenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain isolates testenv tests from ambient agent/store environment variables.
func TestMain(m *testing.M) {
	os.Exit(Main(m))
}

func TestRedirects(t *testing.T) {
	for name, want := range map[string]bool{
		"HERMES_HOME":                  true,
		"OPENCLAW_STATE_DIR":           true,
		"CLINE_MCP_SETTINGS_PATH":      true,
		"CLAUDE_CODE_PROJECT_DIR_NAME": true,
		"DEJA_HERMES_PG_DSN":           true,
		"GITHUB_TOKEN":                 true,
		"PATH":                         false,
		"HOME":                         false,
		"GOPATH":                       false,
		"GIT_EXEC_PATH":                false,
		"XDG_CACHE_HOME":               false,
		"TERM":                         false,
		"DEJA_MCP_ORPHAN_HELPER":       false,
		"DEJA_WRITE_EXTENSIONS":        false,
	} {
		if got := Redirects(name); got != want {
			t.Errorf("Redirects(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestScrubKeepsHelperSignalsAndPins(t *testing.T) {
	t.Setenv("HERMES_HOME", "/real/hermes")
	t.Setenv("DEJA_PASS_HOME", "/parent/home")
	t.Setenv("DEJA_EMBED_URL", "http://real")
	t.Setenv("DEJA_INDEX_DIR", "/real/index")
	Scrub(map[string]string{"DEJA_INDEX_DIR": "/tmp/index"}, "DEJA_PASS_")
	if _, ok := os.LookupEnv("HERMES_HOME"); ok {
		t.Error("HERMES_HOME survived")
	}
	if _, ok := os.LookupEnv("DEJA_EMBED_URL"); ok {
		t.Error("DEJA_EMBED_URL survived")
	}
	if got := os.Getenv("DEJA_PASS_HOME"); got != "/parent/home" {
		t.Errorf("kept prefix lost: %q", got)
	}
	if got := os.Getenv("DEJA_INDEX_DIR"); got != "/tmp/index" {
		t.Errorf("pin not applied: %q", got)
	}
}

func TestMainScrubsRedirectsAndPinsBlankXDG(t *testing.T) {
	saved := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			saved[k] = v
		}
	}
	t.Cleanup(func() {
		for _, kv := range os.Environ() {
			k, _, ok := strings.Cut(kv, "=")
			if ok {
				_ = os.Unsetenv(k)
			}
		}
		for k, v := range saved {
			_ = os.Setenv(k, v)
		}
	})

	_ = os.Setenv("HERMES_HOME", "/real/hermes")
	_ = os.Setenv("GITHUB_TOKEN", "ghp_secret")
	_ = os.Setenv("OPENAI_API_KEY", "sk-secret")
	_ = os.Setenv("DEJA_CUSTOM_HELPER", "keep-helper")
	_ = os.Setenv("DEJA_WRITE_EXTENSIONS", "1")
	_ = os.Setenv("DEJA_PASS_CUSTOM", "keep-pass")
	_ = os.Setenv("XDG_CONFIG_HOME", "/real/xdg/config")
	_ = os.Setenv("XDG_DATA_HOME", "/real/xdg/data")
	_ = os.Setenv("XDG_STATE_HOME", "/real/xdg/state")
	_ = os.Setenv("XDG_CACHE_HOME", "/real/xdg/cache")
	_ = os.Setenv("DEJA_NOTES_FILE", "/real/notes.jsonl")

	root, cleanup := PrepareTempHome("DEJA_PASS_")
	if root == "" {
		t.Fatal("PrepareTempHome returned empty root")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("temp root %q missing: %v", root, err)
	}

	if got := os.Getenv("HOME"); got != root {
		t.Errorf("HOME = %q, want %q", got, root)
	}
	if got := os.Getenv("USERPROFILE"); got != root {
		t.Errorf("USERPROFILE = %q, want %q", got, root)
	}
	if got := os.Getenv("APPDATA"); got != filepath.Join(root, "AppData", "Roaming") {
		t.Errorf("APPDATA = %q, want Roaming under root", got)
	}
	if got := os.Getenv("LOCALAPPDATA"); got != filepath.Join(root, "AppData", "Local") {
		t.Errorf("LOCALAPPDATA = %q, want Local under root", got)
	}
	for _, blankKey := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "DEJA_NOTES_FILE"} {
		if v, ok := os.LookupEnv(blankKey); !ok || v != "" {
			t.Errorf("%s = (%q, %v), want pinned empty string", blankKey, v, ok)
		}
	}
	for _, scrubbed := range []string{"HERMES_HOME", "GITHUB_TOKEN", "OPENAI_API_KEY"} {
		if v, ok := os.LookupEnv(scrubbed); ok {
			t.Errorf("%s survived scrub with %q", scrubbed, v)
		}
	}
	if got := os.Getenv("DEJA_CUSTOM_HELPER"); got != "keep-helper" {
		t.Errorf("DEJA_CUSTOM_HELPER = %q, want keep-helper", got)
	}
	if got := os.Getenv("DEJA_WRITE_EXTENSIONS"); got != "1" {
		t.Errorf("DEJA_WRITE_EXTENSIONS = %q, want 1", got)
	}
	if got := os.Getenv("DEJA_PASS_CUSTOM"); got != "keep-pass" {
		t.Errorf("DEJA_PASS_CUSTOM = %q, want keep-pass", got)
	}

	cleanup()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("cleanup left temp root %q (%v)", root, err)
	}
}
