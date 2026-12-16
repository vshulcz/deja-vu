package index

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestEachRecordInRolesWhereAndForKeysInRoles(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))

	proj := filepath.Join(claudeRoot, "-tmp-keys-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		sid := fmt.Sprintf("sess-%02d", i)
		body := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-08-01T10:0%d:00Z","message":{"role":"user","content":"question-%02d"}}`+"\n"+
			`{"type":"assistant","sessionId":%q,"timestamp":"2026-08-01T10:0%d:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"/tmp/keys-proj/f.go","old_string":"old","new_string":"new"}},{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"go test ./..."}},{"type":"text","text":"answer-%02d"}]}}`+"\n",
			sid, i, i, sid, i, i)
		if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	roles := []string{"user", "assistant", RoleEdit}
	type gotRec struct {
		key  string
		role string
		text string
	}
	collectAll := func() map[string][]gotRec {
		t.Helper()
		m := map[string][]gotRec{}
		err := EachRecordInRoles(dir, roles, func(meta SessionMeta, r Record) {
			m[meta.Key()] = append(m[meta.Key()], gotRec{key: meta.Key(), role: r.Role, text: r.Text})
		})
		if err != nil {
			t.Fatalf("EachRecordInRoles: %v", err)
		}
		return m
	}
	baseline := collectAll()
	if len(baseline) != 10 {
		t.Fatalf("baseline sessions = %d, want 10", len(baseline))
	}

	// Empty keys and empty roles must return nil without scanning records.bin.
	scansBefore := RecordLogScans()
	var called int
	if err := EachRecordForKeysInRoles(dir, map[string]bool{}, roles, func(SessionMeta, Record) { called++ }); err != nil {
		t.Fatalf("empty keys: %v", err)
	}
	if err := EachRecordForKeysInRoles(dir, map[string]bool{"claude:sess-00": true}, nil, func(SessionMeta, Record) { called++ }); err != nil {
		t.Fatalf("empty roles: %v", err)
	}
	if called != 0 || RecordLogScans() != scansBefore {
		t.Fatalf("empty fast-path ran callbacks=%d scansDelta=%d", called, RecordLogScans()-scansBefore)
	}

	// Selective key path: 1 of 10 sessions uses recoffsets.bin (1*offsetsWalkShare <= 10).
	offBefore := atomic.LoadInt64(&recordOffsetReads)
	var oneGot []gotRec
	oneKey := "claude:sess-03"
	err := EachRecordForKeysInRoles(dir, map[string]bool{oneKey: true}, roles, func(meta SessionMeta, r Record) {
		oneGot = append(oneGot, gotRec{key: meta.Key(), role: r.Role, text: r.Text})
	})
	if err != nil {
		t.Fatalf("EachRecordForKeysInRoles(1): %v", err)
	}
	if atomic.LoadInt64(&recordOffsetReads) == offBefore {
		t.Fatalf("EachRecordForKeysInRoles(1/10) did not use recoffsets.bin")
	}
	if fmt.Sprint(oneGot) != fmt.Sprint(baseline[oneKey]) || len(oneGot) == 0 {
		t.Fatalf("selective records = %#v, want %#v", oneGot, baseline[oneKey])
	}

	// Linear walk fallback: 8 of 10 sessions (8*offsetsWalkShare > 10) filters before decode.
	manyKeys := map[string]bool{}
	for i := range 8 {
		manyKeys[fmt.Sprintf("claude:sess-%02d", i)] = true
	}
	manyGot := map[string][]gotRec{}
	err = EachRecordInRolesWhere(dir, roles, func(m SessionMeta) bool { return manyKeys[m.Key()] }, func(meta SessionMeta, r Record) {
		if !manyKeys[meta.Key()] {
			t.Fatalf("unexpected unfiltered key %q", meta.Key())
		}
		if r.Role == roleCommand {
			t.Fatalf("unexpected command role record for %q", meta.Key())
		}
		manyGot[meta.Key()] = append(manyGot[meta.Key()], gotRec{key: meta.Key(), role: r.Role, text: r.Text})
	})
	if err != nil {
		t.Fatalf("EachRecordInRolesWhere(8/10): %v", err)
	}
	if len(manyGot) != 8 {
		t.Fatalf("filtered sessions = %d, want 8", len(manyGot))
	}
	for k := range manyKeys {
		if fmt.Sprint(manyGot[k]) != fmt.Sprint(baseline[k]) {
			t.Fatalf("key %q records = %#v, want %#v", k, manyGot[k], baseline[k])
		}
	}
}
