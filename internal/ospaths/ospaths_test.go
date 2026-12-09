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
		{name: "windows_unc_root_only", goos: "windows", path: `\\server\share`, want: true},
		{name: "windows_unc_root_slash", goos: "windows", path: `\\server\share\`, want: true},
		{name: "windows_unc_forward_slash", goos: "windows", path: `//server/share`, want: true},
		{name: "windows_unc_forward_slash_sub", goos: "windows", path: `//server/share/cfg`, want: true},
		{name: "windows_unc_mixed_slash", goos: "windows", path: `\\server/share/cfg`, want: true},
		{name: "windows_unc_missing_share", goos: "windows", path: `\\server`, want: false},
		{name: "windows_unc_trailing_sep_no_share", goos: "windows", path: `\\server\`, want: false},
		{name: "windows_unc_forward_missing_share", goos: "windows", path: `//server`, want: false},
		{name: "windows_unc_forward_trailing_sep_no_share", goos: "windows", path: `//server/`, want: false},
		{name: "windows_unc_empty_server", goos: "windows", path: `\\\server\share`, want: false},
		{name: "windows_unc_forward_empty_server", goos: "windows", path: `///server/share`, want: false},
		{name: "windows_unc_empty_share", goos: "windows", path: `\\server\\share`, want: false},
		{name: "windows_unc_forward_empty_share", goos: "windows", path: `//server//share`, want: false},
		{name: "windows_unc_double_backslash_only", goos: "windows", path: `\\`, want: false},
		{name: "windows_unc_double_slash_only", goos: "windows", path: `//`, want: false},
		{name: "windows_unc_dot_server", goos: "windows", path: `\\.\share`, want: false},
		{name: "windows_unc_dotdot_share", goos: "windows", path: `\\server\..`, want: false},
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
			switch goos {
			case "linux":
				home = "/home/alex"
			case "windows":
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
		linuxDefault := mkEnv("linux", "/home/alex", nil)
		if got := linuxDefault.DataHome(); got != "/home/alex/.local/share" {
			t.Fatalf("linux DataHome fallback = %q", got)
		}
		if got := linuxDefault.CacheHome(); got != "/home/alex/.cache" {
			t.Fatalf("linux CacheHome fallback = %q", got)
		}
		if got := linuxDefault.StateHome(); got != "/home/alex/.local/state" {
			t.Fatalf("linux StateHome fallback = %q", got)
		}

		darwin := mkEnv("darwin", "/Users/alex", nil)
		if got := darwin.AppConfigDir("Zed"); got != "/Users/alex/Library/Application Support/Zed" {
			t.Fatalf("darwin AppConfigDir = %q", got)
		}
		if got := darwin.AppDataDir("Zed"); got != "/Users/alex/Library/Application Support/Zed" {
			t.Fatalf("darwin AppDataDir = %q", got)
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

func TestHostCrossOSPathsAndWrappers(t *testing.T) {
	origHostGOOS := hostGOOS
	t.Cleanup(func() { hostGOOS = origHostGOOS })

	t.Run("simulated_windows_host_accepts_win_temp_for_unix_and_rejects_posix_for_windows", func(t *testing.T) {
		hostGOOS = "windows"
		winTemp := `C:\Users\RUNNER~1\AppData\Local\Temp\001`
		if !IsAbsEnvPath("linux", winTemp) || !IsAbsForOS("darwin", winTemp) {
			t.Fatalf("expected Windows temp dir accepted for simulated Unix env on Windows host")
		}
		if IsAbsEnvPath("linux", `C:rel`) {
			t.Fatalf("expected drive-relative path rejected for simulated Unix env on Windows host")
		}
		if IsAbsEnvPath("windows", "/tmp/posix") {
			t.Fatalf("expected POSIX path rejected for windows env on Windows host")
		}
		if got := (Env{GOOS: "linux", Home: winTemp}).AppConfigDir("goose"); got != `C:\Users\RUNNER~1\AppData\Local\Temp\001\.config\goose` {
			t.Fatalf("linux Env with Windows temp Home Join = %q", got)
		}
		if got := (Env{GOOS: "linux"}).AppConfigDir("zed"); got != ".config/zed" {
			t.Fatalf("homeless linux AppConfigDir = %q", got)
		}
	})

	t.Run("simulated_unix_host_rejects_win_drive_for_unix", func(t *testing.T) {
		hostGOOS = "linux"
		if IsAbsEnvPath("linux", `C:\Users\alex`) {
			t.Fatalf("expected Windows path rejected for linux on Unix host")
		}
		if IsAbsEnvPath("linux", `\\server\share`) {
			t.Fatalf("expected UNC path rejected for linux")
		}
		for _, badUNC := range []string{`\\server`, `\\server\`, `//server`, `//server/`, `//`, `///server/share`} {
			if IsAbsEnvPath("windows", badUNC) {
				t.Fatalf("expected incomplete UNC %q rejected for windows on Unix host", badUNC)
			}
		}
		for _, goodUNC := range []string{`\\server\share`, `//server/share`, `//server/share/cfg`} {
			if !IsAbsEnvPath("windows", goodUNC) {
				t.Fatalf("expected valid UNC %q accepted for windows on Unix host", goodUNC)
			}
		}
		if !IsAbsEnvPath("windows", "/tmp/posix-temp") {
			t.Fatalf("expected single-slash host POSIX temp dir accepted for windows on Unix host")
		}
	})

	t.Run("join_and_fallbacks_edge_cases", func(t *testing.T) {
		win := Env{GOOS: "windows"}
		if got := win.Join("", ""); got != "" {
			t.Fatalf("Join empty = %q", got)
		}
		if got := win.Join(`C:\`); got != `C:\` {
			t.Fatalf("Join drive root = %q", got)
		}
		if got := win.Join(`C:`, `a`, `\`, `b`); got != `C:\a\b` {
			t.Fatalf("Join C: = %q", got)
		}
		uncCases := []struct {
			elem []string
			want string
		}{
			{elem: []string{`\\server\share`}, want: `\\server\share`},
			{elem: []string{`\\server\share\`}, want: `\\server\share\`},
			{elem: []string{`//server/share`}, want: `\\server\share`},
			{elem: []string{`//server/share/`}, want: `\\server\share\`},
			{elem: []string{`//server/share`, `.config`, `deja`}, want: `\\server\share\.config\deja`},
			{elem: []string{`//server/share/`, `.config`, `deja`}, want: `\\server\share\.config\deja`},
			{elem: []string{`\\server\share\`, `.config`, `deja`}, want: `\\server\share\.config\deja`},
			{elem: []string{`//server/share/sub/`, `a/b`, `c`}, want: `\\server\share\sub\a\b\c`},
			{elem: []string{`\\server\share`, `..`, `x`}, want: `\\server\share\x`},
			{elem: []string{`//server/share/sub`, `..`, `..`}, want: `\\server\share\`},
			{elem: []string{`\\`, `server`, `share`}, want: `\\server\share`},
			{elem: []string{`//`, `server`, `share`}, want: `\\server\share`},
			{elem: []string{`//server`, `share`}, want: `\\server\share`},
			{elem: []string{`\`, `\server`, `share`}, want: `\server\share`},
		}
		for _, tc := range uncCases {
			if got := win.Join(tc.elem...); got != tc.want {
				t.Fatalf("win.Join(%q) = %q, want %q", tc.elem, got, tc.want)
			}
		}
		if got := (Env{GOOS: "windows", Home: `//server/share/`}).AppData(); got != `\\server\share\AppData\Roaming` {
			t.Fatalf("windows UNC Home AppData = %q", got)
		}
		if got := (Env{GOOS: "windows", Home: `//server/share`, Getenv: func(k string) string {
			if k == "APPDATA" {
				return `//server/share/Roaming`
			}
			return ""
		}}).AppConfigDir("deja"); got != `\\server\share\Roaming\deja` {
			t.Fatalf("windows UNC APPDATA AppConfigDir = %q", got)
		}
		if got := win.AppData(); got != "" {
			t.Fatalf("homeless win AppData = %q", got)
		}
		if got := win.LocalAppData(); got != "" {
			t.Fatalf("homeless win LocalAppData = %q", got)
		}
		if got := win.CacheHome(); got != ".cache" {
			t.Fatalf("homeless win CacheHome = %q", got)
		}
		if got := (Env{GOOS: "linux"}).goos(); got != "linux" {
			t.Fatalf("explicit goos() = %q", got)
		}
		if got := (Env{}).goos(); got != hostGOOS {
			t.Fatalf("default goos() = %q", got)
		}
	})

	t.Run("host_and_package_wrappers", func(t *testing.T) {
		hostGOOS = "linux"
		t.Setenv("HOME", "/home/alex")
		t.Setenv("USERPROFILE", "/home/alex")
		t.Setenv("XDG_CONFIG_HOME", "/etc/xdg-cfg")
		t.Setenv("XDG_DATA_HOME", "/srv/xdg-data")
		t.Setenv("XDG_CACHE_HOME", "/var/xdg-cache")
		t.Setenv("XDG_STATE_HOME", "/var/xdg-state")
		t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
		t.Setenv("APPDATA", `D:\AppData`)
		t.Setenv("LOCALAPPDATA", `D:\LocalAppData`)

		if got := XDGConfigHome(); got != "/etc/xdg-cfg" {
			t.Fatalf("XDGConfigHome = %q", got)
		}
		if got := XDGDataHome(); got != "/srv/xdg-data" {
			t.Fatalf("XDGDataHome = %q", got)
		}
		if got := XDGCacheHome(); got != "/var/xdg-cache" {
			t.Fatalf("XDGCacheHome = %q", got)
		}
		if got := XDGStateHome(); got != "/var/xdg-state" {
			t.Fatalf("XDGStateHome = %q", got)
		}
		if got := XDGRuntimeDir(); got != "/run/user/1000" {
			t.Fatalf("XDGRuntimeDir = %q", got)
		}
		if got := ConfigHome(); got != "/etc/xdg-cfg" {
			t.Fatalf("ConfigHome = %q", got)
		}
		if got := DataHome(); got != "/srv/xdg-data" {
			t.Fatalf("DataHome = %q", got)
		}
		if got := CacheHome(); got != "/var/xdg-cache" {
			t.Fatalf("CacheHome = %q", got)
		}
		if got := StateHome(); got != "/var/xdg-state" {
			t.Fatalf("StateHome = %q", got)
		}
		if got := AppData(); got != `D:\AppData` {
			t.Fatalf("AppData = %q", got)
		}
		if got := LocalAppData(); got != `D:\LocalAppData` {
			t.Fatalf("LocalAppData = %q", got)
		}
		if got := AppConfigDir("deja"); got != "/etc/xdg-cfg/deja" {
			t.Fatalf("AppConfigDir = %q", got)
		}
		if got := AppDataDir("deja"); got != "/srv/xdg-data/deja" {
			t.Fatalf("AppDataDir = %q", got)
		}
		if e := EnvForOS(""); e.goos() != hostGOOS {
			t.Fatalf("EnvForOS(\"\").goos() = %q", e.goos())
		}
		if e := EnvForOS("darwin"); e.goos() != "darwin" {
			t.Fatalf("EnvForOS(\"darwin\").goos() = %q", e.goos())
		}

		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		if h := Host(); h.Home != "" {
			t.Fatalf("Host().Home with empty HOME = %q", h.Home)
		}
	})
}
