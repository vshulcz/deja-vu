package ospaths

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWindowsFilepathCrossCheck(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows filepath cross-check runs on Windows")
	}

	validUNCs := []string{
		`\\server\share`,
		`\\server\share\`,
		`\\server\share\dir`,
		`//server/share`,
		`//server/share/`,
		`//server/share/dir`,
		`\\server/share/dir`,
		`//server\share\dir`,
	}
	for _, p := range validUNCs {
		if !IsAbsEnvPath("windows", p) {
			t.Fatalf("IsAbsEnvPath(windows, %q) = false, want true", p)
		}
		if !filepath.IsAbs(p) {
			t.Fatalf("filepath.IsAbs(%q) = false on Windows", p)
		}
	}

	for _, p := range []string{`\\?\C:\`, `\\?\C:\dir`, `\\?\UNC\server\share`, `\\.\C:\dir`} {
		if !IsAbsEnvPath("windows", p) {
			t.Fatalf("IsAbsEnvPath(windows, %q) = false, want true", p)
		}
	}
	for _, p := range []string{`\\?\C:`, `\\?\UNC`, `\\?\UNC\server`, `\\?\UNC\server\`, `\\.\share`} {
		if IsAbsEnvPath("windows", p) {
			t.Fatalf("IsAbsEnvPath(windows, %q) = true, want false", p)
		}
	}

	win := Env{GOOS: "windows"}
	joinCases := [][]string{
		{`\\server\share`},
		{`\\server\share\`},
		{`//server/share`},
		{`//server/share/`},
		{`\\server\share`, `.config`, `deja`},
		{`//server/share`, `.config`, `deja`},
		{`//server/share/`, `.config`, `deja`},
		{`//server/share/sub`, `..`, `x`},
		{`\\server\share\sub`, `..`, `..`},
		{`C:\`},
		{`C:/`},
		{`C:\Users\alex\`, `.config`},
	}
	for _, elem := range joinCases {
		got := win.Join(elem...)
		want := filepath.Join(elem...)
		if got != want {
			t.Fatalf("win.Join(%q) = %q, want Windows filepath.Join %q", elem, got, want)
		}
		if cleaned := filepath.Clean(got); cleaned != got {
			t.Fatalf("filepath.Clean(%q) = %q, expected idempotent clean output", got, cleaned)
		}
	}
}

func sanitizeUNCSegment(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\\' || r == '/' || r == 0 {
			return -1
		}
		return r
	}, s)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." || cleaned == "?" {
		return ""
	}
	return cleaned
}

func FuzzOSPathsWindowsAndXDG(f *testing.F) {
	seeds := []struct {
		rawPath string
		elem1   string
		elem2   string
		goos    string
		app     string
	}{
		{`\\server\share`, `.config`, `deja`, `windows`, `deja`},
		{`//server/share`, `.config`, `deja`, `windows`, `deja`},
		{`\\server\share\`, `AppData`, `Roaming`, `windows`, `Zed`},
		{`//server/share/`, `AppData/Local`, `cache`, `windows`, `Zed`},
		{`\\server\share\sub`, `..`, `target`, `windows`, `goose`},
		{`//server/share/sub`, `..`, `..`, `windows`, `goose`},
		{`\\server`, `share`, `cfg`, `windows`, `deja`},
		{`\\server\`, `share`, `cfg`, `windows`, `deja`},
		{`//server`, `share`, `cfg`, `windows`, `deja`},
		{`//server/`, `share`, `cfg`, `windows`, `deja`},
		{`\\`, `server`, `share`, `windows`, `deja`},
		{`//`, `server`, `share`, `windows`, `deja`},
		{`\\\server\share`, `a`, `b`, `windows`, `deja`},
		{`///server/share`, `a`, `b`, `windows`, `deja`},
		{`\\server\\share`, `a`, `b`, `windows`, `deja`},
		{`//server//share`, `a`, `b`, `windows`, `deja`},
		{`\\.\share`, `a`, `b`, `windows`, `deja`},
		{`\\?\C:`, `a`, `b`, `windows`, `deja`},
		{`\\?\C:\`, `a`, `b`, `windows`, `deja`},
		{`\\?\UNC`, `a`, `b`, `windows`, `deja`},
		{`\\?\UNC\server`, `a`, `b`, `windows`, `deja`},
		{`\\?\UNC\server\share`, `a`, `b`, `windows`, `deja`},
		{`\\server\..`, `a`, `b`, `windows`, `deja`},
		{`C:\Users\alex`, `.config`, `deja`, `windows`, `deja`},
		{`C:/Users/alex/`, `a/b`, `c`, `windows`, `deja`},
		{`C:`, `a`, `\`, `windows`, `deja`},
		{`C:rel`, `a`, `b`, `windows`, `deja`},
		{`\rel`, `a`, `b`, `windows`, `deja`},
		{`/var/tmp/xdg`, `sub`, `leaf`, `linux`, `deja`},
		{`  /Users/alex/cfg  `, `sub`, `leaf`, `darwin`, `deja`},
		{`../rel`, `.`, `..`, ``, ``},
		{``, ``, ``, `windows`, `deja`},
		{`   `, `\`, `/`, `linux`, `日本語🦊`},
	}
	for _, s := range seeds {
		f.Add(s.rawPath, s.elem1, s.elem2, s.goos, s.app)
	}

	f.Fuzz(func(t *testing.T, rawPath, elem1, elem2, goosRaw, app string) {
		if len(rawPath) > 4096 || len(elem1) > 1024 || len(elem2) > 1024 || len(goosRaw) > 64 || len(app) > 256 {
			return
		}

		if IsAbsEnvPath(goosRaw, rawPath) != IsAbsForOS(goosRaw, rawPath) {
			t.Fatalf("IsAbsEnvPath and IsAbsForOS disagreed for (%q, %q)", goosRaw, rawPath)
		}

		trimmed := strings.TrimSpace(rawPath)
		winAbs := IsAbsEnvPath("windows", rawPath)
		if winAbs && !strings.HasPrefix(trimmed, ".") && hasUNCPrefix(trimmed) {
			if !splitWindowsUNCRoot(trimmed) {
				t.Fatalf("IsAbsEnvPath(windows, %q) returned true for invalid UNC root", rawPath)
			}
		}
		if runtime.GOOS == "windows" && trimmed != "" {
			// IsAbsEnvPath is strictly at least as conservative as filepath.IsAbs
			// (it rejects incomplete UNC, \\?\, and non-letter drive roots that
			// filepath.IsAbs accepts), and must match filepath.IsAbs on ASCII drive paths.
			if winAbs && !filepath.IsAbs(trimmed) {
				t.Fatalf("IsAbsEnvPath(windows, %q) = true, but filepath.IsAbs(%q) = false", rawPath, trimmed)
			}
			if hasWindowsDrivePrefix(trimmed) && winAbs != filepath.IsAbs(trimmed) {
				t.Fatalf("IsAbsEnvPath(windows, %q) = %v, filepath.IsAbs(%q) = %v", rawPath, winAbs, trimmed, filepath.IsAbs(trimmed))
			}
		}

		// Derived incomplete UNC paths must always be rejected on Windows regardless of hostGOOS.
		srv := sanitizeUNCSegment(rawPath)
		shr := sanitizeUNCSegment(elem1)
		if srv != "" {
			for _, bad := range []string{`\\` + srv, `\\` + srv + `\`, `//` + srv, `//` + srv + `/`} {
				if IsAbsEnvPath("windows", bad) {
					t.Fatalf("IsAbsEnvPath(windows, %q) = true, want false for incomplete UNC", bad)
				}
			}
		}

		winEnv := Env{GOOS: "windows", Home: rawPath}
		_ = winEnv.Join(rawPath, elem1, elem2)

		if srv != "" && shr != "" {
			uncBack := `\\` + srv + `\` + shr
			uncSlash := `//` + srv + `/` + shr
			if !IsAbsEnvPath("windows", uncBack) || !IsAbsEnvPath("windows", uncSlash) {
				t.Fatalf("valid UNC roots (%q, %q) were rejected", uncBack, uncSlash)
			}
			if IsAbsEnvPath("linux", uncBack) {
				t.Fatalf("backslash UNC %q accepted for linux", uncBack)
			}

			gotBack := winEnv.Join(uncBack, elem1, elem2)
			gotSlash := winEnv.Join(uncSlash, elem1, elem2)
			if gotBack != gotSlash {
				t.Fatalf("Env.Join UNC mismatch: %q vs %q", gotBack, gotSlash)
			}
			if !strings.HasPrefix(gotBack, uncBack) {
				t.Fatalf("Env.Join(%q, %q, %q) = %q escaped UNC root %q", uncSlash, elem1, elem2, gotBack, uncBack)
			}
			if strings.ContainsRune(gotBack, '/') {
				t.Fatalf("Env.Join(%q, %q, %q) = %q left forward slash", uncSlash, elem1, elem2, gotBack)
			}
			if runtime.GOOS == "windows" {
				if !filepath.IsAbs(uncBack) || !filepath.IsAbs(uncSlash) {
					t.Fatalf("Windows filepath.IsAbs rejected valid UNC (%q, %q)", uncBack, uncSlash)
				}
				if cleaned := filepath.Clean(gotBack); cleaned != gotBack {
					t.Fatalf("filepath.Clean(%q) = %q, expected idempotent Windows clean path", gotBack, cleaned)
				}
			}
		}

		env := Env{
			GOOS: goosRaw,
			Home: rawPath,
			Getenv: func(k string) string {
				switch k {
				case "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "APPDATA", "LOCALAPPDATA":
					return rawPath
				default:
					return ""
				}
			},
		}

		wantXDG := ""
		if IsAbsEnvPath(env.goos(), rawPath) {
			wantXDG = trimmed
		}
		if got := env.XDGConfigHome(); got != wantXDG {
			t.Fatalf("XDGConfigHome = %q, want %q", got, wantXDG)
		}
		if got := env.XDGDataHome(); got != wantXDG {
			t.Fatalf("XDGDataHome = %q, want %q", got, wantXDG)
		}
		if got := env.XDGCacheHome(); got != wantXDG {
			t.Fatalf("XDGCacheHome = %q, want %q", got, wantXDG)
		}
		if got := env.XDGStateHome(); got != wantXDG {
			t.Fatalf("XDGStateHome = %q, want %q", got, wantXDG)
		}
		if got := env.XDGRuntimeDir(); got != wantXDG {
			t.Fatalf("XDGRuntimeDir = %q, want %q", got, wantXDG)
		}

		_ = env.ConfigHome()
		_ = env.DataHome()
		_ = env.CacheHome()
		_ = env.StateHome()
		appData := env.AppData()
		localAppData := env.LocalAppData()
		if IsAbsEnvPath("windows", rawPath) {
			if appData != trimmed || localAppData != trimmed {
				t.Fatalf("AppData/LocalAppData = (%q, %q), want %q", appData, localAppData, trimmed)
			}
		} else if rawPath == "" && (appData != "" || localAppData != "") {
			t.Fatalf("homeless invalid AppData/LocalAppData = (%q, %q), want empty", appData, localAppData)
		}
		_ = env.AppConfigDir(app)
		_ = env.AppDataDir(app)
	})
}
