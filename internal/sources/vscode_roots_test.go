package sources

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestVSCodeUserDirsLinuxFlatpakAndServer(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	xdgCfg := filepath.Join(home, ".config")

	got := vsCodeUserDirsFor("linux", home, "", xdgCfg, vsCodeHosts())
	want := []string{
		filepath.Join(xdgCfg, "Code", "User"),
		filepath.Join(home, ".var", "app", "com.visualstudio.code", "config", "Code", "User"),
		filepath.Join(home, ".vscode-server", "data", "User"),

		filepath.Join(xdgCfg, "Code - Insiders", "User"),
		filepath.Join(home, ".var", "app", "com.visualstudio.code-insiders", "config", "Code - Insiders", "User"),
		filepath.Join(home, ".vscode-server-insiders", "data", "User"),

		filepath.Join(xdgCfg, "VSCodium", "User"),
		filepath.Join(home, ".var", "app", "com.vscodium.codium", "config", "VSCodium", "User"),
		filepath.Join(home, ".vscodium-server", "data", "User"),

		filepath.Join(xdgCfg, "Cursor", "User"),
		filepath.Join(home, ".cursor-server", "data", "User"),

		filepath.Join(xdgCfg, "Windsurf", "User"),
		filepath.Join(home, ".windsurf-server", "data", "User"),
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("vsCodeUserDirsFor(linux) mismatch:\n got: %v\nwant: %v", got, want)
	}
}

func TestVSCodeUserDirsLinuxCopilotChatExcludesCursorAndWindsurf(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	got := vsCodeUserDirsFor("linux", home, "", "", copilotChatHosts())

	for _, p := range got {
		rel := strings.TrimPrefix(p, home)
		if strings.Contains(rel, "Cursor") || strings.Contains(rel, "Windsurf") ||
			strings.Contains(rel, ".cursor-server") || strings.Contains(rel, ".windsurf-server") {
			t.Fatalf("unexpected non-Copilot host directory %q in %v", p, got)
		}
	}
	if len(got) != 9 {
		t.Fatalf("expected 9 candidate dirs for 3 hosts (native, flatpak, server), got %d: %v", len(got), got)
	}
}

func TestVSCodeUserDirsLinuxDeduplicatesXDGOverlap(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	// Point XDG_CONFIG_HOME to the Flatpak config dir for Code to verify clean deduplication.
	overlapCfg := filepath.Join(home, ".var", "app", "com.visualstudio.code", "config")
	got := vsCodeUserDirsFor("linux", home, "", overlapCfg, []string{"Code"})

	want := []string{
		filepath.Join(home, ".var", "app", "com.visualstudio.code", "config", "Code", "User"),
		filepath.Join(home, ".vscode-server", "data", "User"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("deduplication mismatch:\n got: %v\nwant: %v", got, want)
	}
}

func TestVSCodeUserDirsDarwinAndWindows(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	appData := filepath.Join(home, "AppData", "Roaming")

	darwin := vsCodeUserDirsFor("darwin", home, "", "", []string{"Code", "Cursor"})
	wantDarwin := []string{
		filepath.Join(home, "Library", "Application Support", "Code", "User"),
		filepath.Join(home, "Library", "Application Support", "Cursor", "User"),
	}
	if !reflect.DeepEqual(darwin, wantDarwin) {
		t.Fatalf("darwin mismatch:\n got: %v\nwant: %v", darwin, wantDarwin)
	}

	win := vsCodeUserDirsFor("windows", home, appData, "", []string{"Code", "Cursor"})
	wantWin := []string{
		filepath.Join(appData, "Code", "User"),
		filepath.Join(appData, "Cursor", "User"),
	}
	if !reflect.DeepEqual(win, wantWin) {
		t.Fatalf("windows mismatch:\n got: %v\nwant: %v", win, wantWin)
	}
}

func TestVSCodeEnvRootOverrides(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")
	sep := string(os.PathListSeparator)
	val := dirA + sep + sep + filepath.Join(dirA, ".") + sep + dirB

	t.Setenv("DEJA_CLINE_ROOTS", val)
	t.Setenv("DEJA_ROO_ROOTS", val)
	t.Setenv("DEJA_KILO_ROOTS", val)
	t.Setenv("DEJA_COPILOT_CHAT_ROOTS", val)

	want := []string{filepath.Clean(dirA), filepath.Clean(dirB)}
	if got := ClineLegacyRoots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("ClineLegacyRoots override = %v, want %v", got, want)
	}
	if got := RooRoots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("RooRoots override = %v, want %v", got, want)
	}
	if got := KiloRoots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("KiloRoots override = %v, want %v", got, want)
	}
	if got := CopilotChatRoots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("CopilotChatRoots override = %v, want %v", got, want)
	}
}

func TestVSCodeSyntheticFixturesOnDisk(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appData := filepath.Join(tmp, "appdata")
	xdgCfg := filepath.Join(home, ".config")

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", appData)
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)
	t.Setenv("DEJA_CLINE_ROOTS", "")
	t.Setenv("DEJA_ROO_ROOTS", "")
	t.Setenv("DEJA_KILO_ROOTS", "")
	t.Setenv("DEJA_COPILOT_CHAT_ROOTS", "")

	var nativeUserDir string
	switch runtime.GOOS {
	case "darwin":
		nativeUserDir = filepath.Join(home, "Library", "Application Support", "Code", "User")
	case "windows":
		nativeUserDir = filepath.Join(appData, "Code", "User")
	default:
		nativeUserDir = filepath.Join(xdgCfg, "Code", "User")
	}

	clineNative := filepath.Join(nativeUserDir, "globalStorage", "saoudrizwan.claude-dev")
	rooNative := filepath.Join(nativeUserDir, "globalStorage", RooExtensionID)
	kiloNative := filepath.Join(nativeUserDir, "globalStorage", KiloExtensionID)

	dirsToCreate := []string{clineNative, rooNative, kiloNative}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		flatpakCodeUser := filepath.Join(home, ".var", "app", "com.visualstudio.code", "config", "Code", "User")
		serverVSCodiumUser := filepath.Join(home, ".vscodium-server", "data", "User")
		serverCursorUser := filepath.Join(home, ".cursor-server", "data", "User")
		dirsToCreate = append(dirsToCreate,
			filepath.Join(flatpakCodeUser, "globalStorage", "saoudrizwan.claude-dev"),
			filepath.Join(serverVSCodiumUser, "globalStorage", RooExtensionID),
			filepath.Join(serverCursorUser, "globalStorage", KiloExtensionID),
			flatpakCodeUser,
			serverVSCodiumUser,
			serverCursorUser,
		)
	}
	for _, d := range dirsToCreate {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", d, err)
		}
	}

	clineGot := ClineLegacyRoots()
	if !containsPath(clineGot, clineNative) {
		t.Fatalf("ClineLegacyRoots() missing native dir %q in %v", clineNative, clineGot)
	}
	rooGot := RooRoots()
	if !containsPath(rooGot, rooNative) {
		t.Fatalf("RooRoots() missing native dir %q in %v", rooNative, rooGot)
	}
	kiloGot := KiloRoots()
	if !containsPath(kiloGot, kiloNative) {
		t.Fatalf("KiloRoots() missing native dir %q in %v", kiloNative, kiloGot)
	}
	copilotGot := CopilotChatRoots()
	if !containsPath(copilotGot, nativeUserDir) {
		t.Fatalf("CopilotChatRoots() missing native dir %q in %v", nativeUserDir, copilotGot)
	}

	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		flatpakCline := filepath.Join(home, ".var", "app", "com.visualstudio.code", "config", "Code", "User", "globalStorage", "saoudrizwan.claude-dev")
		serverRoo := filepath.Join(home, ".vscodium-server", "data", "User", "globalStorage", RooExtensionID)
		serverKilo := filepath.Join(home, ".cursor-server", "data", "User", "globalStorage", KiloExtensionID)
		if !containsPath(clineGot, flatpakCline) {
			t.Fatalf("ClineLegacyRoots() missing flatpak dir %q in %v", flatpakCline, clineGot)
		}
		if !containsPath(rooGot, serverRoo) {
			t.Fatalf("RooRoots() missing server dir %q in %v", serverRoo, rooGot)
		}
		if !containsPath(kiloGot, serverKilo) {
			t.Fatalf("KiloRoots() missing server dir %q in %v", serverKilo, kiloGot)
		}
		// Copilot Chat must not discover .cursor-server even when it exists on disk.
		if containsPath(copilotGot, filepath.Join(home, ".cursor-server", "data", "User")) {
			t.Fatalf("CopilotChatRoots() unexpectedly included .cursor-server in %v", copilotGot)
		}
	}
}

func containsPath(list []string, target string) bool {
	cleanTarget := filepath.Clean(target)
	for _, p := range list {
		if filepath.Clean(p) == cleanTarget {
			return true
		}
	}
	return false
}
