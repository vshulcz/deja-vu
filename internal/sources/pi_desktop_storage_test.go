package sources

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/ospaths"
)

func TestPiDesktopPreferencePathAcrossOS(t *testing.T) {
	for _, tc := range []struct {
		env  ospaths.Env
		want string
	}{
		{ospaths.Env{GOOS: "windows", Home: `C:\Users\example`, Getenv: func(k string) string {
			if k == "APPDATA" {
				return `D:\Roaming`
			}
			return ""
		}}, `D:\Roaming\PI-Desktop\storage-location.json`},
		{ospaths.Env{GOOS: "darwin", Home: "/Users/example"}, "/Users/example/Library/Application Support/PI-Desktop/storage-location.json"},
		{ospaths.Env{GOOS: "linux", Home: "/home/example", Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return "/custom/config"
			}
			return ""
		}}, "/custom/config/PI-Desktop/storage-location.json"},
		{ospaths.Env{GOOS: "linux", Home: "/home/example", Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return "relative"
			}
			return ""
		}}, "/home/example/.config/PI-Desktop/storage-location.json"},
	} {
		if got := piDesktopPreferencePath(tc.env); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.env.GOOS, got, tc.want)
		}
	}
}

func piDesktopWritePreference(t *testing.T, path, data, browser, backup string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"version": 1, "roots": map[string]string{"data": data, "browser": browser}, "backups": []map[string]string{{"data": backup, "browser": browser}}, "pending": map[string]string{"target": backup}})
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, path, b)
}

func TestPiDesktopActiveStorage(t *testing.T) {
	diag := DiagSave()
	t.Cleanup(func() { DiagRestore(diag) })
	tmp := isolateIngestioConformanceEnv(t)
	legacy := filepath.Join(Home(), ".pi-desktop", "sessions")
	active := filepath.Join(tmp, "active")
	browser := filepath.Join(tmp, "browser")
	backup := filepath.Join(tmp, "backup")
	preference := piDesktopPreferencePath(ospaths.Host())
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(legacy, "session.jsonl")
	newFile := filepath.Join(active, "sessions", "session.jsonl")
	mustWriteFile(t, oldFile, data)
	mustWriteFile(t, newFile, data)
	mustWriteFile(t, filepath.Join(active, "sessions", "archive", "old.jsonl"), data)
	mustWriteFile(t, filepath.Join(browser, "sessions", "session.jsonl"), data)
	mustWriteFile(t, filepath.Join(backup, "sessions", "session.jsonl"), data)
	check := func(want []string) {
		t.Helper()
		if got := PiDesktopSessionFiles(); !reflect.DeepEqual(got, want) {
			t.Fatalf("discovery=%v want=%v", got, want)
		}
	}
	check([]string{oldFile})
	piDesktopWritePreference(t, preference, active, browser, backup)
	check([]string{newFile})
	if !isPiDesktopFile(newFile) || isPiDesktopFile(oldFile) || isPiDesktopFile(filepath.Join(backup, "sessions", "session.jsonl")) {
		t.Fatal("registry did not follow only the active root")
	}
	// Explicit overrides outrank the pointer, with the sessions override first.
	t.Setenv("PI_DESKTOP_DATA_DIR", backup)
	check([]string{filepath.Join(backup, "sessions", "session.jsonl")})
	t.Setenv("DEJA_PI_DESKTOP_ROOT", legacy)
	check([]string{oldFile})
	t.Setenv("PI_DESKTOP_DATA_DIR", "")
	t.Setenv("DEJA_PI_DESKTOP_ROOT", "")
	check([]string{newFile})
	// A valid but unavailable active directory must never read stale default data.
	missing := filepath.Join(tmp, "offline")
	piDesktopWritePreference(t, preference, missing, browser, backup)
	check(nil)
	if PiDesktopRoot() != filepath.Join(missing, "sessions") {
		t.Fatal("fallback to stale default")
	}
	// Malformed/relative/future pointer formats fall back to the documented default.
	for _, bad := range []string{`{"version":1,"roots":{"data":"../relative"}}`, `{"version":999,"roots":{"data":"/unknown"}}`, `{"version":1`} {
		mustWriteFile(t, preference, []byte(bad))
		check([]string{oldFile})
	}
	piDesktopWritePreference(t, preference, active, browser, backup)
	check([]string{newFile})
	if err = os.Remove(preference); err != nil {
		t.Fatal(err)
	}
	check([]string{oldFile})
}

func TestPiDesktopRelocatedProjectScope(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	tmp := isolateIngestioConformanceEnv(t)
	data := filepath.Join(tmp, "relocated")
	piDesktopWritePreference(t, piDesktopPreferencePath(ospaths.Host()), data, filepath.Join(tmp, "browser"), filepath.Join(tmp, "backup"))
	base := filepath.Join(data, "sessions")
	fixture, err := os.ReadFile("../../fixtures/registry/pi-desktop/legacy.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// A handoff marker must not assign an unrelated project when the active
	// catalog has no project association for this transcript.
	marker := strings.ReplaceAll(string(fixture), "Synthetic legacy question", "handed off from a Codex session (project unrelated/repo, id demo)")
	mustWriteFile(t, filepath.Join(base, "legacy.jsonl"), []byte(marker))
	mustWriteFile(t, filepath.Join(base, "unknown.jsonl"), []byte(strings.ReplaceAll(marker, `"sessionId":"legacy"`, `"sessionId":"unknown"`)))
	mustWriteFile(t, filepath.Join(base, "empty.jsonl"), []byte(strings.ReplaceAll(marker, `"sessionId":"legacy"`, `"sessionId":"empty"`)))
	db := filepath.Join(data, "pi.sqlite")
	sql := "CREATE TABLE projects(id INTEGER PRIMARY KEY,path TEXT); CREATE TABLE sessions(id TEXT PRIMARY KEY,title TEXT,project_id INTEGER,deleted_at INTEGER); INSERT INTO projects VALUES(1,'/work/current'); INSERT INTO sessions VALUES('legacy','Demo',1,NULL),('empty','Unscoped',NULL,NULL);"
	if output, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite setup: %v %s", err, output)
	}
	sessions := applyReadSwitches(LoadPiDesktop())
	got := map[string]string{}
	for _, s := range sessions {
		got[s.ID] = s.Project
	}
	want := map[string]string{"legacy": "work/current", "unknown": "-", "empty": "-"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("project scope %v want %v", got, want)
	}
}
