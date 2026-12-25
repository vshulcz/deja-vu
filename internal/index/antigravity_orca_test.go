package index

import (
	"path/filepath"
	"testing"
)

func TestAntigravityOrcaAgySessionIndexedEndToEnd(t *testing.T) {
	tmp := parityEnv(t, nil)
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", "")
	orcaRoot := filepath.Join(tmp, "orca")
	t.Setenv("DEJA_ORCA_ROOT", orcaRoot)
	const id = "orca-agy-e2e"
	path := filepath.Join(orcaRoot, "agy-sessions", "hash", "brain", id,
		".system_generated", "logs", "transcript.jsonl")
	body := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-25T10:00:00Z","content":"<USER_REQUEST>\nwhere is unicornneedle\n</USER_REQUEST>"}` + "\n" +
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-12-25T10:00:05Z","content":"unicornneedle is here."}` + "\n"
	parityWrite(t, path, body, false)
	indexDir := filepath.Join(tmp, "orch-orca-index")
	parityPass(t, indexDir, false)
	meta, ok := metaByKey(t, indexDir)["antigravity:"+id]
	if !ok {
		t.Fatalf("indexed metadata missing antigravity:%s: %v", id, metaByKey(t, indexDir))
	}
	if meta.Path != path {
		t.Fatalf("indexed path = %q, want %q", meta.Path, path)
	}
}
