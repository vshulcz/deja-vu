package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func isolateKiloEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("DEJA_KILO_ROOTS", "")
	t.Setenv("DEJA_KILO_DB", "")
	return home
}

func TestKiloEnvNormalizationAndXDG(t *testing.T) {
	home := isolateKiloEnv(t)

	if got, want := KiloDB(), filepath.Join(home, ".local", "share", "kilo", "kilo.db"); got != want {
		t.Fatalf("default KiloDB() = %q, want %q", got, want)
	}

	xdgData := filepath.Join(home, "xdg-data")
	t.Setenv("XDG_DATA_HOME", xdgData)
	if got, want := KiloDB(), filepath.Join(xdgData, "kilo", "kilo.db"); got != want {
		t.Fatalf("XDG KiloDB() = %q, want %q", got, want)
	}

	t.Setenv("DEJA_KILO_DB", "   \t  ")
	if got, want := KiloDB(), filepath.Join(xdgData, "kilo", "kilo.db"); got != want {
		t.Fatalf("whitespace DEJA_KILO_DB KiloDB() = %q, want %q", got, want)
	}

	t.Setenv("DEJA_KILO_DB", "  ~/kilo//custom/../store.db  ")
	if got, want := KiloDB(), filepath.Join(home, "kilo", "store.db"); got != want {
		t.Fatalf("tilde DEJA_KILO_DB KiloDB() = %q, want %q", got, want)
	}

	rootA := "~/kilo-a/"
	rootB := filepath.Join(home, "kilo-b", "sub", "..")
	t.Setenv("DEJA_KILO_ROOTS", rootA+string(os.PathListSeparator)+rootB)
	roots := KiloRoots()
	wantA := filepath.Join(home, "kilo-a")
	wantB := filepath.Join(home, "kilo-b")
	if len(roots) != 2 || roots[0] != wantA || roots[1] != wantB {
		t.Fatalf("KiloRoots() = %v, want [%q %q]", roots, wantA, wantB)
	}
}

func TestKiloTaskPathBoundaries(t *testing.T) {
	home := isolateKiloEnv(t)
	root := filepath.Join(home, "kilo-ext")
	t.Setenv("DEJA_KILO_ROOTS", root+string(filepath.Separator))

	inside := filepath.Join(root, "tasks", "task-1", "api_conversation_history.json")
	insideUnclean := filepath.Join(root, "tasks", "task-1", ".", "api_conversation_history.json")
	tasksDirItself := filepath.Join(root, "tasks")
	sibling := filepath.Join(root, "tasks-backup", "task-1", "api_conversation_history.json")
	outside := filepath.Join(home, "other", "tasks", "task-1", "api_conversation_history.json")

	if !KiloTaskPath(inside) {
		t.Fatalf("KiloTaskPath(%q) = false, want true", inside)
	}
	if !KiloTaskPath(insideUnclean) {
		t.Fatalf("KiloTaskPath(%q) = false, want true", insideUnclean)
	}
	if KiloTaskPath(tasksDirItself) {
		t.Fatalf("KiloTaskPath(%q) = true, want false (tasks dir itself)", tasksDirItself)
	}
	if KiloTaskPath(sibling) {
		t.Fatalf("KiloTaskPath(%q) = true, want false (sibling tasks-backup)", sibling)
	}
	if KiloTaskPath(outside) {
		t.Fatalf("KiloTaskPath(%q) = true, want false (outside root)", outside)
	}
}

func TestKiloSessionFilesAndLoadKilo(t *testing.T) {
	home := isolateKiloEnv(t)
	root := filepath.Join(home, "kilo-ext")
	taskDir := filepath.Join(root, "tasks", "task-42")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatalf("mkdir task dir: %v", err)
	}

	histPath := filepath.Join(taskDir, "api_conversation_history.json")
	histJSON := `[{"role":"user","content":"fix kilo paths"},{"role":"assistant","content":"done"}]`
	if err := os.WriteFile(histPath, []byte(histJSON), 0o600); err != nil {
		t.Fatalf("write history: %v", err)
	}
	metaPath := filepath.Join(taskDir, "history_item.json")
	metaJSON := `{"id":"task-42","ts":1765792800000,"task":"fix kilo paths","workspace":"/tmp/demo"}`
	if err := os.WriteFile(metaPath, []byte(metaJSON), 0o600); err != nil {
		t.Fatalf("write meta: %v", err)
	}

	dbPath, ids := opencodeV2Many(t, 1)
	t.Setenv("DEJA_KILO_ROOTS", root)
	t.Setenv("DEJA_KILO_DB", dbPath)

	files := KiloSessionFiles()
	if len(files) != 2 || files[0] != histPath || files[1] != dbPath {
		t.Fatalf("KiloSessionFiles() = %v, want [%q %q]", files, histPath, dbPath)
	}

	sessions := LoadKilo()
	wantCount := 1 + len(ids)
	if len(sessions) != wantCount {
		t.Fatalf("LoadKilo() returned %d sessions, want %d (1 task + %d db)", len(sessions), wantCount, len(ids))
	}
	for _, s := range sessions {
		if s.Harness != "kilocode" {
			t.Errorf("session %q Harness = %q, want %q", s.ID, s.Harness, "kilocode")
		}
	}
}
