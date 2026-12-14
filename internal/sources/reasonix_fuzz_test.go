package sources

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// reasonixEnv isolates a test from the contributor's own Reasonix setup.
func reasonixEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("REASONIX_HOME", "")
	t.Setenv("REASONIX_STATE_HOME", "")
	t.Setenv("DEJA_REASONIX_ROOT", "")
	return home
}

func writeReasonixConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReasonixConfiguredState(t *testing.T) {
	home := reasonixEnv(t)
	tests := []struct {
		name   string
		config string
		want   string
	}{
		{"basic string", "[storage]\nstate = \"/srv/reasonix\"\n", "/srv/reasonix"},
		{"literal string", "[storage]\nstate = '/srv/reasonix'\n", "/srv/reasonix"},
		{"windows path in a basic string", "[storage]\nstate = \"C:\\\\Users\\\\alex\\\\.reasonix\\\\state\"\n", `C:\Users\alex\.reasonix\state`},
		{"windows path in a literal string", "[storage]\nstate = 'C:\\Users\\alex\\.reasonix\\state'\n", `C:\Users\alex\.reasonix\state`},
		{"escaped quote does not end the value", "[storage]\nstate = \"/srv/a\\\"b\"\n", `/srv/a"b`},
		{"unicode escapes", "[storage]\nstate = \"/srv/caf\\u00e9/\\U0001F600\"\n", "/srv/café/\U0001F600"},
		{"slash escape", "[storage]\nstate = \"\\/srv\\/r\"\n", "/srv/r"},
		{"inline comment", "[storage]\nstate = \"/srv/r\" # moved\n", "/srv/r"},
		{"byte order mark", "\ufeff[storage]\nstate = \"/srv/r\"\n", "/srv/r"},
		{"spaces inside the header", "[ storage ]\nstate = \"/srv/r\"\n", "/srv/r"},
		{"tab inside the header and a comment after it", "[\tstorage\t] # where\nstate = \"/srv/r\"\n", "/srv/r"},
		{"home shorthand", "[storage]\nstate = \"~/r\"\n", filepath.Join(home, "r")},
		{"other table", "[ui]\nstate = \"/srv/r\"\n", ""},
		{"array of tables", "[[storage]]\nstate = \"/srv/r\"\n", ""},
		{"single backslashes are read as written", "[storage]\nstate = \"C:\\Users\\alex\\state\"\n", `C:\Users\alex\state`},
		{"unknown escape is read as written", "[storage]\nstate = \"/srv/\\q\"\n", `/srv/\q`},
		{"short unicode escape is read as written", "[storage]\nstate = \"/srv/\\u00\"\n", `/srv/\u00`},
		{"escape above the unicode range is read as written", "[storage]\nstate = \"/srv/\\UFFFFFFFF\"\n", `/srv/\UFFFFFFFF`},
		{"surrogate escape is read as written", "[storage]\nstate = \"/srv/\\ud800\"\n", `/srv/\ud800`},
		{"unterminated", "[storage]\nstate = \"/srv/r\n", ""},
		{"text after the value", "[storage]\nstate = \"/srv/r\" extra\n", ""},
		{"multi-line string", "[storage]\nstate = \"\"\"/srv/r\"\"\"\n", ""},
		{"empty", "[storage]\nstate = \"\"\n", ""},
		{"bare value", "[storage]\nstate = /srv/r\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if want != "" && !strings.HasPrefix(want, `C:\`) {
				want = filepath.Clean(want)
			}
			if strings.HasPrefix(want, `C:\`) && runtime.GOOS != "windows" {
				// filepath.Clean leaves backslashes alone off Windows.
				want = tt.want
			}
			if got := reasonixConfiguredState(writeReasonixConfig(t, tt.config)); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestReasonixConfiguredStateLongLine(t *testing.T) {
	reasonixEnv(t)
	long := "# " + strings.Repeat("x", 200*1024) + "\n"
	path := writeReasonixConfig(t, long+"[storage]\nstate = \"/srv/r\"\n")
	if got, want := reasonixConfiguredState(path), filepath.Clean("/srv/r"); got != want {
		t.Fatalf("a 200 KiB comment line hid the setting: got %q, want %q", got, want)
	}
	tooLong := "# " + strings.Repeat("x", reasonixConfigMaxLine+1) + "\n"
	path = writeReasonixConfig(t, tooLong+"[storage]\nstate = \"/srv/r\"\n")
	if got := reasonixConfiguredState(path); got != "" {
		t.Fatalf("a line past the bound should leave the default: got %q", got)
	}
}

func TestReasonixStateRootReadsConfig(t *testing.T) {
	home := reasonixEnv(t)
	rhome := filepath.Join(home, "rx")
	if err := os.MkdirAll(rhome, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "state")
	cfg := "\ufeff[ storage ]\nstate = '" + state + "'\n"
	if err := os.WriteFile(filepath.Join(rhome, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REASONIX_HOME", rhome)
	if got := ReasonixStateRoot(); got != filepath.Clean(state) {
		t.Fatalf("ReasonixStateRoot = %q, want %q", got, state)
	}
}

func TestReasonixSessionLoads(t *testing.T) {
	reasonixEnv(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s1.jsonl")
	lines := strings.Join([]string{
		`{"role":"user","content":"fix the build","createdAt":1795000000000}`,
		`{"role":"assistant","content":"done","createdAt":1795000001000}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseReasonixFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].ID != "s1" || ss[0].Harness != "reasonix" {
		t.Fatalf("sessions = %+v", ss)
	}
	texts := make([]string, 0, len(ss[0].Messages))
	for _, m := range ss[0].Messages {
		texts = append(texts, m.Role+":"+m.Text)
	}
	if strings.Join(texts, "|") != "user:fix the build|assistant:done" {
		t.Fatalf("messages = %v", texts)
	}
}

func FuzzReasonixConfigAndSession(f *testing.F) {
	f.Add([]byte("[storage]\nstate = \"C:\\\\Users\\\\a\"\n"), []byte(`{"role":"user","content":"hi"}`))
	f.Add([]byte("\ufeff[ storage ]\nstate = '/x' # c\n"), []byte(`{"role":"assistant","content":[{"type":"text","text":"ok"}]}`))
	f.Add([]byte("[storage]\nstate = \"\\u00e9\\U0001F600\\x41\"\n"), []byte("{\"role\":\"tool\"}\n{broken"))
	f.Fuzz(func(t *testing.T, config, session []byte) {
		reasonixEnv(t)
		dir := t.TempDir()
		cfg := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(cfg, config, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = reasonixConfiguredState(cfg)
		if len(config) > 0 {
			if s, ok := reasonixTOMLString(strings.TrimSpace(string(config))); ok && strings.HasPrefix(strings.TrimSpace(string(config)), "'") && strings.ContainsRune(s, '\'') {
				t.Fatalf("literal string %q decoded to %q, which holds its closing quote", config, s)
			}
		}
		path := filepath.Join(dir, "s.jsonl")
		if err := os.WriteFile(path, session, 0o600); err != nil {
			t.Fatal(err)
		}
		_, _ = ParseReasonixFile(path)
	})
}
