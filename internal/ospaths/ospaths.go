// Package ospaths resolves OS-aware user, XDG, and Windows Known Folder base
// directories, rejecting relative overrides per the XDG Base Directory Spec.
package ospaths

import (
	"os"
	"path"
	"runtime"
	"strings"
)

var hostGOOS = runtime.GOOS

// Env parameterizes base-directory resolution over target OS, home directory,
// and environment lookup so Linux, macOS, and Windows layouts are testable from
// any host without mutating process globals.
type Env struct {
	GOOS   string
	Home   string
	Getenv func(string) string
}

// Host returns an Env bound to the running operating system and process environment.
func Host() Env {
	h, _ := os.UserHomeDir()
	if h == "" {
		h = os.Getenv("HOME")
	}
	return Env{
		GOOS:   hostGOOS,
		Home:   h,
		Getenv: os.Getenv,
	}
}

// EnvForOS returns an Env for a specified target GOOS using the process home
// and environment variables.
func EnvForOS(goos string) Env {
	e := Host()
	if strings.TrimSpace(goos) != "" {
		e.GOOS = goos
	}
	return e
}

func (e Env) goos() string {
	if strings.TrimSpace(e.GOOS) == "" {
		return hostGOOS
	}
	return e.GOOS
}

func (e Env) getenv(k string) string {
	if e.Getenv != nil {
		return e.Getenv(k)
	}
	return ""
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isWindowsSep(b byte) bool {
	return b == '\\' || b == '/'
}

func hasWindowsDrivePrefix(p string) bool {
	return len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':'
}

func hasUNCPrefix(p string) bool {
	return len(p) >= 2 && isWindowsSep(p[0]) && isWindowsSep(p[1])
}

// splitPlainUNCSegments reports whether afterLead starts with <server>\<share>
// (or / with either slash), requiring non-empty server and share segments that
// are not dot traversal segments.
func splitPlainUNCSegments(afterLead string) bool {
	sep1 := strings.IndexAny(afterLead, `\/`)
	if sep1 <= 0 {
		return false
	}
	server := afterLead[:sep1]
	afterServer := afterLead[sep1+1:]
	if afterServer == "" {
		return false
	}
	sep2 := strings.IndexAny(afterServer, `\/`)
	if sep2 == 0 {
		return false
	}
	share := afterServer
	if sep2 > 0 {
		share = afterServer[:sep2]
	}
	if strings.TrimSpace(server) == "" || server == "." || server == ".." {
		return false
	}
	if strings.TrimSpace(share) == "" || share == "." || share == ".." {
		return false
	}
	return true
}

// splitWindowsUNCRoot reports whether p has a valid Windows UNC or device root
// (such as \\<server>\<share>, \\?\<drive>:\, or \\?\UNC\<server>\<share>).
func splitWindowsUNCRoot(p string) bool {
	if !hasUNCPrefix(p) {
		return false
	}
	afterLead := p[2:]
	if len(afterLead) >= 2 && (afterLead[0] == '?' || afterLead[0] == '.') && isWindowsSep(afterLead[1]) {
		rest := afterLead[2:]
		if len(rest) >= 3 && strings.EqualFold(rest[:3], "UNC") {
			return len(rest) >= 4 && isWindowsSep(rest[3]) && splitPlainUNCSegments(rest[4:])
		}
		if hasWindowsDrivePrefix(rest) {
			return len(rest) >= 3 && isWindowsSep(rest[2])
		}
		return splitPlainUNCSegments(rest)
	}
	return splitPlainUNCSegments(afterLead)
}

func isWindowsAbsPath(p string) bool {
	if hasWindowsDrivePrefix(p) {
		return len(p) >= 3 && isWindowsSep(p[2])
	}
	return splitWindowsUNCRoot(p)
}

// IsAbsEnvPath reports whether p is an absolute environment override for goos.
// Relative paths, dot segments, bare drive-relative paths ("C:rel"),
// root-relative single backslashes ("\rel"), and incomplete UNC paths
// ("\\server", "\\server\", "//server", "//server/") return false.
func IsAbsEnvPath(goos, p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || strings.HasPrefix(trimmed, ".") {
		return false
	}
	if goos == "windows" {
		if isWindowsAbsPath(trimmed) {
			return true
		}
		// Allow host POSIX temp directories when simulating Windows on Unix CI runners,
		// without treating incomplete UNC-prefixed paths ("//server") as POSIX paths.
		return hostGOOS != "windows" && strings.HasPrefix(trimmed, "/") && !hasUNCPrefix(trimmed)
	}
	if hasWindowsDrivePrefix(trimmed) {
		// Allow host Windows temp directories (drive paths) when simulating Unix on Windows CI runners.
		return hostGOOS == "windows" && isWindowsAbsPath(trimmed)
	}
	return strings.HasPrefix(trimmed, "/")
}

// IsAbsForOS is an alias for IsAbsEnvPath.
func IsAbsForOS(goos, p string) bool {
	return IsAbsEnvPath(goos, p)
}

func (e Env) validEnvPath(keys ...string) string {
	goos := e.goos()
	for _, k := range keys {
		if raw := strings.TrimSpace(e.getenv(k)); IsAbsEnvPath(goos, raw) {
			return raw
		}
	}
	return ""
}

func windowsUNCLen(p string, prefixLen int) int {
	count := 0
	for i := prefixLen; i < len(p); i++ {
		if p[i] == '\\' {
			count++
			if count == 2 {
				return i
			}
		}
	}
	return len(p)
}

func windowsVolumeLen(p string) int {
	switch {
	case hasWindowsDrivePrefix(p):
		return 2
	case len(p) < 2 || p[0] != '\\' || p[1] != '\\':
		return 0
	case len(p) >= 8 && (strings.EqualFold(p[:8], `\\?\UNC\`) || strings.EqualFold(p[:8], `\\.\UNC\`)):
		return windowsUNCLen(p, 8)
	default:
		return windowsUNCLen(p, 2)
	}
}

func cleanWindowsPath(p string) string {
	volLen := windowsVolumeLen(p)
	vol := p[:volLen]
	rest := p[volLen:]
	if rest == "" {
		if volLen >= 2 && vol[0] == '\\' && vol[1] == '\\' {
			return vol
		}
		return vol + "."
	}
	rooted := rest[0] == '\\'
	var segs []string
	for part := range strings.SplitSeq(rest, `\`) {
		switch part {
		case "", ".":
		case "..":
			if len(segs) > 0 && segs[len(segs)-1] != ".." {
				segs = segs[:len(segs)-1]
			} else if !rooted {
				segs = append(segs, "..")
			}
		default:
			segs = append(segs, part)
		}
	}
	if rooted {
		return vol + `\` + strings.Join(segs, `\`)
	}
	if len(segs) == 0 {
		return vol + "."
	}
	if vol == "" && strings.ContainsRune(segs[0], ':') {
		return `.\` + strings.Join(segs, `\`)
	}
	return vol + strings.Join(segs, `\`)
}

// Join joins path elements using Windows separators when e models a Windows
// native root (drive letter or UNC) or runs natively on Windows, and host
// separators otherwise so Unix CI tests using t.TempDir() work unchanged.
func (e Env) Join(elem ...string) string {
	parts := make([]string, 0, len(elem))
	for _, s := range elem {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	first := parts[0]
	useBackslash := isWindowsAbsPath(first) || strings.ContainsRune(first, '\\') ||
		(e.goos() == "windows" && (hasUNCPrefix(first) || !strings.HasPrefix(first, "/")))
	if !useBackslash {
		return path.Join(parts...)
	}
	var b strings.Builder
	var lastChar byte
	for i, raw := range parts {
		p := strings.ReplaceAll(raw, "/", `\`)
		if i == 0 {
			if hasWindowsDrivePrefix(p) && len(p) == 2 {
				p += `\`
			}
			b.WriteString(p)
			lastChar = p[len(p)-1]
			continue
		}
		if lastChar == '\\' {
			p = strings.TrimLeft(p, `\`)
			if p == "" {
				continue
			}
		} else {
			b.WriteByte('\\')
		}
		b.WriteString(p)
		lastChar = p[len(p)-1]
	}
	return cleanWindowsPath(b.String())
}

// XDGConfigHome returns the trimmed XDG_CONFIG_HOME override when absolute for
// the environment's OS, or "".
func (e Env) XDGConfigHome() string { return e.validEnvPath("XDG_CONFIG_HOME") }

// XDGDataHome returns the trimmed XDG_DATA_HOME override when absolute for the
// environment's OS, or "".
func (e Env) XDGDataHome() string { return e.validEnvPath("XDG_DATA_HOME") }

// XDGCacheHome returns the trimmed XDG_CACHE_HOME override when absolute for the
// environment's OS, or "".
func (e Env) XDGCacheHome() string { return e.validEnvPath("XDG_CACHE_HOME") }

// XDGStateHome returns the trimmed XDG_STATE_HOME override when absolute for the
// environment's OS, or "".
func (e Env) XDGStateHome() string { return e.validEnvPath("XDG_STATE_HOME") }

// XDGRuntimeDir returns the trimmed XDG_RUNTIME_DIR override when absolute for
// the environment's OS, or "".
func (e Env) XDGRuntimeDir() string { return e.validEnvPath("XDG_RUNTIME_DIR") }

// ConfigHome returns XDG_CONFIG_HOME when valid and absolute, or Join(Home, ".config").
func (e Env) ConfigHome() string {
	if v := e.XDGConfigHome(); v != "" {
		return v
	}
	return e.Join(e.Home, ".config")
}

// DataHome returns XDG_DATA_HOME when valid and absolute, or Join(Home, ".local", "share").
func (e Env) DataHome() string {
	if v := e.XDGDataHome(); v != "" {
		return v
	}
	return e.Join(e.Home, ".local", "share")
}

// CacheHome returns XDG_CACHE_HOME when valid and absolute, or the OS cache directory.
func (e Env) CacheHome() string {
	if v := e.XDGCacheHome(); v != "" {
		return v
	}
	switch e.goos() {
	case "darwin":
		return e.Join(e.Home, "Library", "Caches")
	case "windows":
		if v := e.LocalAppData(); v != "" {
			return v
		}
		return e.Join(e.Home, ".cache")
	default:
		return e.Join(e.Home, ".cache")
	}
}

// StateHome returns XDG_STATE_HOME when valid and absolute, or Join(Home, ".local", "state").
func (e Env) StateHome() string {
	if v := e.XDGStateHome(); v != "" {
		return v
	}
	return e.Join(e.Home, ".local", "state")
}

// AppData returns the validated APPDATA directory when absolute, or
// Home/AppData/Roaming when Home is set.
func (e Env) AppData() string {
	if raw := strings.TrimSpace(e.getenv("APPDATA")); IsAbsEnvPath("windows", raw) {
		return raw
	}
	if e.Home == "" {
		return ""
	}
	return e.Join(e.Home, "AppData", "Roaming")
}

// LocalAppData returns the validated LOCALAPPDATA directory when absolute, or
// Home/AppData/Local when Home is set.
func (e Env) LocalAppData() string {
	if raw := strings.TrimSpace(e.getenv("LOCALAPPDATA")); IsAbsEnvPath("windows", raw) {
		return raw
	}
	if e.Home == "" {
		return ""
	}
	return e.Join(e.Home, "AppData", "Local")
}

// AppConfigDir returns the per-application OS config directory for app.
func (e Env) AppConfigDir(app string) string {
	switch e.goos() {
	case "darwin":
		return e.Join(e.Home, "Library", "Application Support", app)
	case "windows":
		return e.Join(e.AppData(), app)
	default:
		return e.Join(e.ConfigHome(), app)
	}
}

// AppDataDir returns the per-application OS local data directory for app.
func (e Env) AppDataDir(app string) string {
	switch e.goos() {
	case "darwin":
		return e.Join(e.Home, "Library", "Application Support", app)
	case "windows":
		return e.Join(e.LocalAppData(), app)
	default:
		return e.Join(e.DataHome(), app)
	}
}

// XDGConfigHome returns Host().XDGConfigHome().
func XDGConfigHome() string { return Host().XDGConfigHome() }

// XDGDataHome returns Host().XDGDataHome().
func XDGDataHome() string { return Host().XDGDataHome() }

// XDGCacheHome returns Host().XDGCacheHome().
func XDGCacheHome() string { return Host().XDGCacheHome() }

// XDGStateHome returns Host().XDGStateHome().
func XDGStateHome() string { return Host().XDGStateHome() }

// XDGRuntimeDir returns Host().XDGRuntimeDir().
func XDGRuntimeDir() string { return Host().XDGRuntimeDir() }

// ConfigHome returns Host().ConfigHome().
func ConfigHome() string { return Host().ConfigHome() }

// DataHome returns Host().DataHome().
func DataHome() string { return Host().DataHome() }

// CacheHome returns Host().CacheHome().
func CacheHome() string { return Host().CacheHome() }

// StateHome returns Host().StateHome().
func StateHome() string { return Host().StateHome() }

// AppData returns Host().AppData().
func AppData() string { return Host().AppData() }

// LocalAppData returns Host().LocalAppData().
func LocalAppData() string { return Host().LocalAppData() }

// AppConfigDir returns Host().AppConfigDir(app).
func AppConfigDir(app string) string { return Host().AppConfigDir(app) }

// AppDataDir returns Host().AppDataDir(app).
func AppDataDir(app string) string { return Host().AppDataDir(app) }
