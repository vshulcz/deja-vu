package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/ospaths"
)

func TestPiDesktopStorageMoveKeepsStableSession(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("DEJA_PI_DESKTOP_ROOT", "")
	t.Setenv("PI_DESKTOP_DATA_DIR", "")
	t.Setenv("DEJA_STORES", "pi-desktop")
	t.Setenv("APPDATA", filepath.Join(tmp, "roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	env := ospaths.Host()
	old := filepath.Join(env.Home, ".pi-desktop", "sessions", "session.jsonl")
	active := filepath.Join(tmp, "active-data")
	moved := filepath.Join(active, "sessions", "session.jsonl")
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	write(t, old, string(data))
	dir := filepath.Join(tmp, "index")
	if ensureErr := Ensure(dir, "", true, nil); ensureErr != nil {
		t.Fatal(ensureErr)
	}
	// A migrated profile has the same identity and previous records, plus a new turn.
	write(t, moved, string(data)+`{"type":"message","id":"new","role":"assistant","createdAt":"2026-12-01T10:00:00Z","blocks":[{"type":"text","text":"Moved profile unique answer"}]}`+"\n")
	pointer, err := json.Marshal(map[string]any{"version": 1, "roots": map[string]string{"data": active, "browser": filepath.Join(tmp, "browser")}, "backups": []map[string]string{{"data": filepath.Dir(filepath.Dir(old))}}})
	if err != nil {
		t.Fatal(err)
	}
	pref := env.Join(env.AppConfigDir("PI-Desktop"), "storage-location.json")
	write(t, pref, string(pointer))
	if ensureErr := Ensure(dir, "", false, nil); ensureErr != nil {
		t.Fatal(ensureErr)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := m.Sessions["pi-desktop:session"]
	if !ok || meta.Path != moved {
		t.Fatalf("active session path=%q want=%q", meta.Path, moved)
	}
	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	previous, latest := 0, 0
	for _, r := range recs {
		if r.Record.Key != "pi-desktop:session" {
			continue
		}
		switch r.Record.Text {
		case "Synthetic fix complete":
			previous++
		case "Moved profile unique answer":
			latest++
		}
	}
	if previous != 1 || latest != 1 {
		t.Fatalf("migration duplicated or lost rows: old %d new %d", previous, latest)
	}
}
