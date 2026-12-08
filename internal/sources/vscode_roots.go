package sources

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// vsCodeHosts are the editors that load a VS Code extension, in the order the
// Roo reader has used since it was written.
func vsCodeHosts() []string {
	return []string{"Code", "Code - Insiders", "VSCodium", "Cursor", "Windsurf"}
}

// copilotChatHosts are the VS Code-compatible editors that ship Copilot Chat.
func copilotChatHosts() []string {
	return []string{"Code", "Code - Insiders", "VSCodium"}
}

// vsCodeUserDir is a host's native User directory on this platform.
func vsCodeUserDir(host string) string {
	return vsCodeUserDirFor(runtime.GOOS, Home(), os.Getenv("APPDATA"), ospaths.XDGConfigHome(), host)
}

func vsCodeUserDirFor(goos, home, appData, xdgConfig, host string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", host, "User")
	case "windows":
		app := appData
		if app == "" {
			app = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(app, host, "User")
	default:
		cfg := xdgConfig
		if cfg == "" {
			cfg = filepath.Join(home, ".config")
		}
		return filepath.Join(cfg, host, "User")
	}
}

var flatpakAppByHost = map[string]string{
	"Code":            "com.visualstudio.code",
	"Code - Insiders": "com.visualstudio.code-insiders",
	"VSCodium":        "com.vscodium.codium",
}

var serverDirByHost = map[string]string{
	"Code":            ".vscode-server",
	"Code - Insiders": ".vscode-server-insiders",
	"VSCodium":        ".vscodium-server",
	"Cursor":          ".cursor-server",
	"Windsurf":        ".windsurf-server",
}

// vsCodeUserDirs returns deduplicated candidate User directories for the given
// hosts in priority order, including Linux Flatpak and Remote-SSH / WSL server
// locations on non-Windows/non-macOS platforms.
func vsCodeUserDirs(hosts []string) []string {
	return vsCodeUserDirsFor(runtime.GOOS, Home(), os.Getenv("APPDATA"), ospaths.XDGConfigHome(), hosts)
}

func vsCodeUserDirsFor(goos, home, appData, xdgConfig string, hosts []string) []string {
	seen := make(map[string]bool, len(hosts)*3)
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	for _, host := range hosts {
		add(vsCodeUserDirFor(goos, home, appData, xdgConfig, host))
		if goos != "darwin" && goos != "windows" && home != "" {
			if appID, ok := flatpakAppByHost[host]; ok {
				add(filepath.Join(home, ".var", "app", appID, "config", host, "User"))
			}
			if serverDir, ok := serverDirByHost[host]; ok {
				add(filepath.Join(home, serverDir, "data", "User"))
			}
		}
	}
	return out
}

// envRootOverride parses a path-list environment variable override, returning
// cleaned, deduplicated entries and whether the variable was set.
func envRootOverride(envVar string) ([]string, bool) {
	list := os.Getenv(envVar)
	if list == "" {
		return nil, false
	}
	seen := make(map[string]bool)
	var out []string
	for _, p := range filepath.SplitList(list) {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, true
}

// existingDirs returns the cleaned, deduplicated subset of paths that exist
// and are directories.
func existingDirs(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			continue
		}
		if fi, err := os.Stat(clean); err == nil && fi.IsDir() {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}
