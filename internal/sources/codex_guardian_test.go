package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCodexGuardianTranscriptExcludedWithSubagentsOff(t *testing.T) {
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "0")
	head := `{"timestamp":"2026-12-10T10:00:00Z","type":"session_meta","payload":{"id":"guardian-child","session_id":"parent","parent_thread_id":"parent","cwd":"/work/project","source":{"subagent":{"other":"guardian"}}}}` + "\n"
	turn := `{"timestamp":"2026-12-10T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Copied conversation for approval review"}]}}` + "\n"
	p := filepath.Join(t.TempDir(), "rollout-2026-12-10T10-00-00-guardian-child.jsonl")
	if err := os.WriteFile(p, []byte(head+turn), 0o600); err != nil {
		t.Fatal(err)
	}
	full, err := ParseCodexRollout(p)
	if err != nil || len(full) != 1 {
		t.Fatalf("full parse: %v, %#v", err, full)
	}
	if full[0].ID != "guardian-child" || full[0].Kind != "subagent" || full[0].Parent != "parent" {
		t.Fatalf("Guardian identity and lineage: %#v", full[0])
	}
	if got := applyReadSwitches(full); len(got) != 0 {
		t.Fatalf("Guardian transcript survived disabled subagents: %#v", got)
	}
	appended, err := ParseCodexRolloutFromOffset(p, int64(len(head)))
	if err != nil || len(appended) != 1 {
		t.Fatalf("incremental parse: %v, %#v", err, appended)
	}
	if appended[0].Kind != "subagent" || appended[0].Parent != "parent" {
		t.Fatalf("incremental Guardian lineage: %#v", appended[0])
	}
	if got := applyReadSwitches(appended); len(got) != 0 {
		t.Fatalf("incremental Guardian survived disabled subagents: %#v", got)
	}
}

func TestCodexConversationRetainedWithSubagentsOff(t *testing.T) {
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "0")
	body := `{"timestamp":"2026-12-10T10:00:00Z","type":"session_meta","payload":{"id":"parent","session_id":"parent","cwd":"/work/project","source":"vscode"}}` + "\n" +
		`{"timestamp":"2026-12-10T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Find the spreadsheet I worked on"}]}}` + "\n" +
		`{"timestamp":"2026-12-10T10:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"We worked on quarterly.xlsx"}]}}` + "\n"
	p := filepath.Join(t.TempDir(), "rollout-2026-12-10T10-00-00-parent.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseCodexRollout(p)
	if err != nil {
		t.Fatal(err)
	}
	ss = applyReadSwitches(ss)
	if len(ss) != 1 || ss[0].Kind != "" || len(ss[0].Messages) != 2 {
		t.Fatalf("normal conversation changed: %#v", ss)
	}
}
