package ospaths

import (
	"path/filepath"
	"testing"
)

func TestIsAbsEnvPath(t *testing.T) {
	tests := []struct {
		name string
		goos string
		path string
		want bool
	}{
		{name: "empty", goos: "linux", path: "", want: false},
		{name: "whitespace", goos: "linux", path: "   ", want: false},
		{name: "dot", goos: "linux", path: ".", want: false},
		{name: "dotdot", goos: "linux", path: "..", want: false},
		{name: "rel_plain", goos: "linux", path: "relcfg", want: false},
		{name: "rel_hidden", goos: "linux", path: ".config", want: false},
		{name: "rel_dotslash", goos: "linux", path: "./cfg", want: false},
		{name: "rel_dotdotslash", goos: "linux", path: "../cfg", want: false},
		{name: "linux_abs", goos: "linux", path: "/var/tmp/xdg", want: true},
		{name: "linux_padded", goos: "linux", path: "  /var/tmp/xdg  ", want: true},
		{name: "darwin_abs", goos: "darwin", path: "/Users/alex/.cfg", want: true},
		{name: "darwin_rel", goos: "darwin", path: "relcfg", want: false},
		{name: "windows_drive_backslash", goos: "windows", path: `C:\Users\alex\cfg`, want: true},
		{name: "windows_drive_slash", goos: "windows", path: `C:/Users/alex/cfg`, want: true},
		{name: "windows_unc", goos: "windows", path: `\\server\share\cfg`, want: true},
		{name: "windows_drive_relative", goos: "windows", path: `C:rel`, want: false},
		{name: "windows_drive_colon_only", goos: "windows", path: `C:`, want: false},
		{name: "windows_root_relative", goos: "windows", path: `\rel`, want: false},
		{name: "windows_rel_plain", goos: "windows", path: `relcfg`, want: false},
		{name: "windows_rel_dot", goos: "windows", path: `.\cfg`, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAbsEnvPath(tc.goos, tc.path); got != tc.want {
				t.Fatalf("IsAbsEnvPath(%q, %q) = %v, want %v", tc.goos, tc.path, got, tc.want)
			}
		})
	}

	// Host temp dirs passed on Unix CI runners for simulated Windows envs must work cleanly.
	tmp := t.TempDir()
	if !IsAbsEnvPath("windows", tmp) {
		t.Fatalf("IsAbsEnvPath(windows, %q) = false on host", tmp)
	}
}

func TestEnvXDGAndAppDirsAcrossOS(t *testing.T) {
	mkEnv := func(goos, home string, vars map[string]string) Env {
		return Env{
			GOOS:   goos,
			Home:   home,
			Getenv: func(k string) string { return vars[k] },
		}
	}

	t.Run("relative_xdg_rejected_everywhere", func(t *testing.T) {
		for _, goos := range []string{"linux", "darwin", "windows"} {
			home := "/Users/alex"
			if goos == "linux" {
				home = "/home/alex"
			} else if goos == "windows" {
				home = `C:\Users\alex`
			}
			for _, bad := range []string{"", "relcfg", ".config", "./cfg", "../cfg", `C:rel`, `\rel`} {
				env := mkEnv(goos, home, map[string]string{
					"XDG_CONFIG_HOME": bad,
					"XDG_DATA_HOME":   bad,
					"XDG_CACHE_HOME":  bad,
					"XDG_STATE_HOME":  bad,
				})
				if got := env.XDGConfigHome(); got != "" {
					t.Fatalf("%s XDGConfigHome(%q) = %q, want empty", goos, bad, got)
				}
				if got := env.XDGDataHome(); got != "" {
					t.Fatalf("%s XDGDataHome(%q) = %q, want empty", goos, bad, got)
				}
				if got := env.XDGCacheHome(); got != "" {
					t.Fatalf("%s XDGCacheHome(%q) = %q, want empty", goos, bad, got)
				}
				if got := env.XDGStateHome(); got != "" {
					t.Fatalf("%s XDGStateHome(%q) = %q, want empty", goos, bad, got)
				}
			}
		}
	})

	t.Run("empty_home_preserves_relative_fallback_for_homeless_refusal", func(t *testing.T) {
		env := mkEnv("linux", "", map[string]string{"XDG_CONFIG_HOME": "relcfg"})
		got := env.ConfigHome()
		if got != ".config" || filepath.IsAbs(got) {
			t.Fatalf("ConfigHome() with empty Home and relative XDG = %q, want relative .config", got)
		}
	})

	t.Run("valid_overrides_and_fallbacks", func(t *testing.T) {
		linux := mkEnv("linux", "/home/alex", map[string]string{
			"XDG_CONFIG_HOME": " /etc/xdg-custom ",
			"XDG_DATA_HOME":   "/srv/data",
			"XDG_CACHE_HOME":  "/var/cache/alex",
			"XDG_STATE_HOME":  "/var/state/alex",
		})
		if got := linux.ConfigHome(); got != "/etc/xdg-custom" {
			t.Fatalf("linux ConfigHome = %q", got)
		}
		if got := linux.AppConfigDir("zed"); got != "/etc/xdg-custom/zed" {
			t.Fatalf("linux AppConfigDir = %q", got)
		}
		if got := linux.AppDataDir("opencode"); got != "/srv/data/opencode" {
			t.Fatalf("linux AppDataDir = %q", got)
		}

		darwin := mkEnv("darwin", "/Users/alex", nil)
		if got := darwin.AppConfigDir("Zed"); got != "/Users/alex/Library/Application Support/Zed" {
			t.Fatalf("darwin AppConfigDir = %q", got)
		}
		if got := darwin.CacheHome(); got != "/Users/alex/Library/Caches" {
			t.Fatalf("darwin CacheHome = %q", got)
		}

		win := mkEnv("windows", `C:\Users\alex`, map[string]string{
			"APPDATA":      `D:\Roaming`,
			"LOCALAPPDATA": `D:\Local`,
		})
		if got := win.AppConfigDir("Zed"); got != `D:\Roaming\Zed` {
			t.Fatalf("windows AppConfigDir = %q", got)
		}
		if got := win.AppDataDir("Zed"); got != `D:\Local\Zed` {
			t.Fatalf("windows AppDataDir = %q", got)
		}
		if got := win.CacheHome(); got != `D:\Local` {
			t.Fatalf("windows CacheHome = %q", got)
		}

		winDefault := mkEnv("windows", `C:\Users\alex`, map[string]string{
			"APPDATA": "relative-appdata",
		})
		if got := winDefault.AppData(); got != `C:\Users\alex\AppData\Roaming` {
			t.Fatalf("windows AppData fallback = %q", got)
		}
		if got := winDefault.LocalAppData(); got != `C:\Users\alex\AppData\Local` {
			t.Fatalf("windows LocalAppData fallback = %q", got)
		}
	})
}
