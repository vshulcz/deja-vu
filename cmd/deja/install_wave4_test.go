package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestUninstallNonEmptyWriteKeepsUserBackupMentioningDeja(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "real")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(link, "cordis.patch.yml")
	old := "# deja mcp:start\n- insert:\n    - id: mcp-deja\n      command: \"deja\"\n# deja mcp:end\nplugins:\n  - name: keep-me\n"
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	// Pre-existing snapshot that happens to mention deja wiring; deja did not take it.
	bak := "# deja mcp:start\n- insert:\n    - id: mcp-deja\n      command: \"deja\"\n# deja mcp:end\n"
	if err := os.WriteFile(path+".bak", []byte(bak), 0o644); err != nil {
		t.Fatal(err)
	}

	removingWiring = true
	createdByThisRun = nil
	snapshotsByThisRun = nil
	defer func() {
		removingWiring = false
		createdByThisRun = nil
		snapshotsByThisRun = nil
	}()

	if _, err := writeIfChanged(path, []byte(old), []byte("plugins:\n  - name: keep-me\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("user backup mentioning deja was deleted during non-empty uninstall write: %v", err)
	}
}

func TestInstallRecordWiringExcludesFailedTargets(t *testing.T) {
	hermeticEnv(t)
	claudeJSON := sources.ClaudeJSONPath()
	if err := os.MkdirAll(filepath.Dir(claudeJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeJSON, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	codexDir := sources.CodexHome()
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}

	err := runInstall(filepath.Join(t.TempDir(), "idx"), []string{"--no-index", "claude", "codex"}, false)
	if err == nil {
		t.Fatal("expected runInstall to fail for invalid claude JSON")
	}
	st := readWiringState()
	if slices.Contains(st.Targets, "claude") || slices.Contains(st.Targets, "claude-code") {
		t.Fatalf("failed target claude was recorded in wiringState: %v", st.Targets)
	}
	if !slices.Contains(st.Targets, "codex") {
		t.Fatalf("succeeded target codex missing from wiringState: %v", st.Targets)
	}
}

func TestOpencodeTUIUninstallHonorsDryRun(t *testing.T) {
	hermeticEnv(t)
	dir := filepath.Join(t.TempDir(), "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pluginPath := filepath.Join(dir, "tui.tsx")
	body := opencodeTUIMarker + "\nexport default {}\n"
	if err := os.WriteFile(pluginPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tuiJSON := filepath.Join(dir, "tui.json")
	entry := "./tui.tsx"
	if err := os.WriteFile(tuiJSON, []byte(`{"plugin":["./tui.tsx"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	createdByThisRun = append(createdByThisRun, tuiJSON)
	defer func() { createdByThisRun = nil }()

	done := beginInstallPreview(true)
	defer done()
	if _, err := writeGeneratedFile(pluginPath, "", true); err != nil {
		t.Fatalf("writeGeneratedFile dry-run: %v", err)
	}
	if _, err := os.Stat(pluginPath); err != nil {
		t.Fatalf("dry-run deleted generated TUI file: %v", err)
	}
	if _, err := installTUIPluginList(dir, "https://example.com/schema.json", entry, true); err != nil {
		t.Fatalf("installTUIPluginList dry-run: %v", err)
	}
	if _, err := os.Stat(tuiJSON); err != nil {
		t.Fatalf("dry-run deleted tui.json: %v", err)
	}
}

func TestPiAndHermesUninstallPreserveHandAuthoredPlugins(t *testing.T) {
	hermeticEnv(t)
	agentDir := sources.PiConfigDir()
	piExt := filepath.Join(agentDir, "extensions", "deja.ts")
	if err := os.MkdirAll(filepath.Dir(piExt), 0o755); err != nil {
		t.Fatal(err)
	}
	handPi := "export default function custom() { return 'mine'; }\n"
	if err := os.WriteFile(piExt, []byte(handPi), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := installPiShapedExtension(agentDir, "/bin/deja", true)
	if err != nil {
		t.Fatalf("pi uninstall hand-authored: %v", err)
	}
	if res.Action != "unchanged" {
		t.Fatalf("pi uninstall Action = %q, want unchanged", res.Action)
	}
	gotPi, err := os.ReadFile(piExt)
	if err != nil || string(gotPi) != handPi {
		t.Fatalf("hand-authored pi extension altered: %q err=%v", gotPi, err)
	}

	hermesDir := filepath.Join(sources.HermesHome(), "plugins", "deja")
	if mkErr := os.MkdirAll(hermesDir, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	hermesCfg := filepath.Join(sources.HermesHome(), "config.yaml")
	cfgBody := "plugins:\n  enabled:\n    - deja\n"
	if wErr := os.WriteFile(hermesCfg, []byte(cfgBody), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	handInit := "def register(ctx):\n    pass\n"
	handYAML := "name: custom-deja\n"
	noteText := "keep my notes\n"
	for name, content := range map[string]string{
		"__init__.py": handInit,
		"plugin.yaml": handYAML,
		"notes.txt":   noteText,
	} {
		if wErr := os.WriteFile(filepath.Join(hermesDir, name), []byte(content), 0o644); wErr != nil {
			t.Fatal(wErr)
		}
	}
	res, err = installHermesPlugin("/bin/deja", true)
	if err != nil {
		t.Fatalf("hermes uninstall hand-authored: %v", err)
	}
	if res.Action != "unchanged" {
		t.Fatalf("hermes uninstall Action = %q, want unchanged", res.Action)
	}
	gotCfg, _ := os.ReadFile(hermesCfg)
	if string(gotCfg) != cfgBody {
		t.Fatalf("hermes config.yaml changed when nothing owned was removed:\n%s", gotCfg)
	}

	// Now replace __init__.py and plugin.yaml with generated content; notes.txt must survive.
	if wErr := os.WriteFile(filepath.Join(hermesDir, "__init__.py"), []byte(hermesPluginPy("/bin/deja")), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	if wErr := os.WriteFile(filepath.Join(hermesDir, "plugin.yaml"), []byte(hermesPluginManifest), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	res, err = installHermesPlugin("/bin/deja", true)
	if err != nil {
		t.Fatalf("hermes uninstall mixed: %v", err)
	}
	if res.Action != "removed" {
		t.Fatalf("hermes uninstall mixed Action = %q, want removed", res.Action)
	}
	for _, gone := range []string{"__init__.py", "plugin.yaml"} {
		if _, stErr := os.Stat(filepath.Join(hermesDir, gone)); stErr == nil {
			t.Fatalf("generated hermes file %s was not removed", gone)
		}
	}
	gotNote, err := os.ReadFile(filepath.Join(hermesDir, "notes.txt"))
	if err != nil || string(gotNote) != noteText {
		t.Fatalf("extra user file notes.txt lost: %q err=%v", gotNote, err)
	}
}

func TestPluginScriptOutdatedHermesAndNonGenerated(t *testing.T) {
	hand := "const cmd = 'deja search --json';\n"
	if pluginScriptOutdated("pi", hand) {
		t.Fatal("non-generated script reported outdated for search --json")
	}
	hermesOld := `"""Generated by deja install — safe to delete"""` + "\n# missing prompt hook\n"
	if !pluginScriptOutdated("hermes", hermesOld) {
		t.Fatal("generated hermes script without hook-prompt reported up to date")
	}
	hermesNew := `"""Generated by deja install — safe to delete"""` + "\n# calls hook-prompt\n"
	if pluginScriptOutdated("hermes", hermesNew) {
		t.Fatal("generated hermes script with hook-prompt reported outdated")
	}
	if !strings.HasPrefix(hermesPluginPy("/bin/deja"), `"""Generated by deja install`) {
		t.Fatal("hermesPluginPy prefix changed unexpectedly")
	}
}

func TestUninstallFailedWritePreservesRecordedSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	orig := `{"mcpServers":{"deja":{"command":"/opt/bin/dj","args":["mcp"]}}}`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak", []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	readBytesMu.Lock()
	prevReadBytes := readBytes
	readBytes = map[string][]byte{}
	readBytesMu.Unlock()
	t.Cleanup(func() {
		readBytesMu.Lock()
		readBytes = prevReadBytes
		readBytesMu.Unlock()
	})
	old, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if wErr := os.WriteFile(path, []byte(`{"mcpServers":{"other":{"command":"x"}}}`), 0o600); wErr != nil {
		t.Fatal(wErr)
	}

	prevRemoving := removingWiring
	removingWiring = true
	snapshotsByThisRun = nil
	rememberSnapshot(path + ".bak")
	t.Cleanup(func() {
		removingWiring = prevRemoving
		snapshotsByThisRun = nil
	})

	if _, wErr := writeIfChanged(path, old, []byte("{}\n")); wErr == nil {
		t.Fatal("expected writeIfChanged to fail when config changed since read")
	}
	if _, stErr := os.Stat(path + ".bak"); stErr != nil {
		t.Fatalf("recorded snapshot was deleted after failed uninstall write: %v", stErr)
	}
}
