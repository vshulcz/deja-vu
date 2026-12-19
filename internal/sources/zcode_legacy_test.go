package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const zcodeLegacySnapshot = `{"meta":{"taskId":"task-1","acpSessionId":"acp-1","workspacePath":"/work/proj","title":"Fix it"},` +
	`"messages":[{"role":"user","content":"fix the bug"},{"role":"assistant","content":"done"}]}`

// A snapshot saved with a UTF-8 BOM is read like one without: the full
// decode and the meta-only read both skip the three bytes (#6734).
func TestZCodeLegacyReadsBOMSnapshots(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "task-1.json")
	if err := os.WriteFile(p, append([]byte("\xef\xbb\xbf"), zcodeLegacySnapshot...), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := parseZCodeLegacy(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parseZCodeLegacy: %d sessions, err %v; want 1", len(ss), err)
	}
	if ss[0].ID != "acp-1" || len(ss[0].Messages) != 2 {
		t.Errorf("session %q with %d messages, want acp-1 with 2", ss[0].ID, len(ss[0].Messages))
	}

	meta, ok := zcodeSnapshotMeta(strings.NewReader("\xef\xbb\xbf" + zcodeLegacySnapshot))
	if !ok || meta.TaskID != "task-1" || meta.ACPSessionID != "acp-1" {
		t.Errorf("zcodeSnapshotMeta with BOM = %+v, %v; want task-1/acp-1, true", meta, ok)
	}
	if got := zcodeLegacyID(p); got != "acp-1" {
		t.Errorf("zcodeLegacyID with BOM = %q, want acp-1", got)
	}

	// Without a BOM nothing is skipped, and a short input is still read.
	if meta, ok := zcodeSnapshotMeta(strings.NewReader(zcodeLegacySnapshot)); !ok || meta.TaskID != "task-1" {
		t.Errorf("zcodeSnapshotMeta without BOM = %+v, %v", meta, ok)
	}
	if _, ok := zcodeSnapshotMeta(strings.NewReader("\xef\xbb")); ok {
		t.Error("zcodeSnapshotMeta read a value from two BOM bytes")
	}
}

// .JSON is a snapshot, .DELETED.JSON in any case is not, and a snapshot
// with no id in its meta is read under its name less the extension in any
// case.
func TestZCodeLegacyMatchesTheExtensionInAnyCase(t *testing.T) {
	for p, want := range map[string]bool{
		"/r/h/a.json":         true,
		"/r/h/a.JSON":         true,
		"/r/h/a.Json":         true,
		"/r/h/a.deleted.json": false,
		"/r/h/a.DELETED.JSON": false,
		"/r/h/a.Deleted.Json": false,
		"/r/h/a.jsonl":        false,
		"/r/h/a.txt":          false,
	} {
		if got := zcodeLegacyFile(p); got != want {
			t.Errorf("zcodeLegacyFile(%q) = %v, want %v", p, got, want)
		}
	}

	dir := t.TempDir()
	body := `{"meta":{"workspacePath":"/work/proj"},"messages":[{"role":"user","content":"fix the bug"}]}`
	for name, want := range map[string]string{"task-9.JSON": "task-9", "task-8.Json": "task-8", "task-7.json": "task-7"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		ss, err := parseZCodeLegacy(p)
		if err != nil || len(ss) != 1 || ss[0].ID != want {
			t.Errorf("parseZCodeLegacy(%s) = %+v, %v; want id %q", name, ss, err, want)
		}
		if got := zcodeLegacyID(p); got != want {
			t.Errorf("zcodeLegacyID(%s) = %q, want %q", name, got, want)
		}
	}
}

// DEJA_ZCODE_LEGACY_ROOT is expanded and cleaned, and the root claims only
// paths below it, not a sibling that shares its prefix.
func TestZCodeLegacyRootIsCleanedAndBounded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, "zcode", "sessions")

	t.Setenv("DEJA_ZCODE_LEGACY_ROOT", "~/zcode/sessions/")
	if got := ZCodeLegacyRoot(); got != want {
		t.Errorf("tilde root: %q, want %q", got, want)
	}
	t.Setenv("DEJA_ZCODE_LEGACY_ROOT", filepath.Join(home, "zcode", "x", "..", "sessions")+string(filepath.Separator))
	if got := ZCodeLegacyRoot(); got != want {
		t.Errorf("dirty root: %q, want %q", got, want)
	}

	for p, ok := range map[string]bool{
		filepath.Join(want, "h", "a.json"):                                 true,
		filepath.Join(want, "h", "a.JSON"):                                 true,
		filepath.Join(want, "h", "a.deleted.json"):                         false,
		filepath.Join(want, "h", "a.DELETED.JSON"):                         false,
		filepath.Join(want+"-backup", "h", "a.json"):                       false,
		filepath.Join(home, "zcode", "sessionsX", "a.json"):                false,
		filepath.Join(want, "..", "other", "a.json"):                       false,
		filepath.Join(home, "zcode", "x", "..", "sessions", "h", "a.json"): true,
	} {
		if got := ZCodeLegacyUnderRoot(p); got != ok {
			t.Errorf("ZCodeLegacyUnderRoot(%q) = %v, want %v", p, got, ok)
		}
	}

	snap := filepath.Join(want, "h", "a.JSON")
	if err := os.MkdirAll(filepath.Dir(snap), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snap, []byte(zcodeLegacySnapshot), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(want, "h", "b.DELETED.JSON"), []byte(zcodeLegacySnapshot), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_ZCODE_LEGACY_ROOT", "~/zcode/sessions")
	if files := ZCodeLegacyFiles(); len(files) != 1 || filepath.Base(files[0]) != "a.JSON" {
		t.Errorf("ZCodeLegacyFiles = %v, want only a.JSON", files)
	}
}
