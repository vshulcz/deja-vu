package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeCodeBuddyBOMJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 0, 3+len(b))
	out = append(out, 0xEF, 0xBB, 0xBF)
	out = append(out, b...)
	cb4Write(t, path, out)
}

func TestCodeBuddyUppercaseJSONLAndMetaSidecar(t *testing.T) {
	home := cb4Env(t)
	cli := filepath.Join(home, "cli")
	t.Setenv("DEJA_CODEBUDDY_ROOTS", cli)

	const id = "01a11b04-6287-726a-a9da-5ed51724ccbf"
	proj := filepath.Join(cli, "proj-case")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}

	transcript := filepath.Join(proj, id+".JSONL")
	body := `{"type":"message","role":"user","content":[{"type":"input_text","text":"check ttl"}],"timestamp":1772615400000}` + "\n" +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"bumped ttl"}],"timestamp":1772615401000}` + "\n"
	if err := os.WriteFile(transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	meta := filepath.Join(proj, id+".META.JSON")
	if err := os.WriteFile(meta, []byte(`{"id":"`+id+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ss, parseErr := ParseCodeBuddyFile(transcript)
	if parseErr != nil {
		t.Fatalf("ParseCodeBuddyFile(%s): %v", transcript, parseErr)
	}
	if len(ss) != 1 {
		t.Fatalf("ParseCodeBuddyFile(%s) = %d sessions, want 1", transcript, len(ss))
	}
	if ss[0].ID != id {
		t.Errorf("session ID = %q, want %q", ss[0].ID, id)
	}
	if len(ss[0].Messages) != 2 {
		t.Errorf("messages = %d, want 2", len(ss[0].Messages))
	}

	sidecars := CodeBuddySidecarFiles()
	if !slices.Contains(sidecars, meta) {
		t.Errorf("CodeBuddySidecarFiles() = %v, want %q included", sidecars, meta)
	}
}

func TestCodeBuddyIDE4ConversionTranscriptUppercaseAndBOM(t *testing.T) {
	home := cb4Env(t)
	cli := filepath.Join(home, "cli")
	t.Setenv("DEJA_CODEBUDDY_ROOTS", cli)

	const id = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	marker := filepath.Join(cli, "converted", id, codeBuddyIDE4Marker)
	writeCodeBuddyBOMJSON(t, marker, map[string]string{"conversationId": id})

	for _, name := range []string{id + ".jsonl", id + ".JSONL"} {
		p := filepath.Join(cli, "converted", name)
		if !CodeBuddyIDE4ConversionTranscript(p) {
			t.Errorf("CodeBuddyIDE4ConversionTranscript(%s) = false, want true", p)
		}
	}

	upperMain := filepath.Join(cli, "converted", id+".JSONL")
	cb4Write(t, upperMain, []byte("{}\n"))
	const memberID = "c3d4e5f60718293a4b5c6d7e8f901234"
	upperMember := filepath.Join(cli, "converted", id, "subagents", "agent-"+memberID+".JSONL")
	cb4Write(t, upperMember, []byte("{}\n"))
	walkGeneration.Add(1)
	converted := codeBuddyIDE4ConvertedIDs()
	if converted[id] != upperMain {
		t.Errorf("codeBuddyIDE4ConvertedIDs()[%s] = %q, want %q", id, converted[id], upperMain)
	}
	if converted[memberID] != upperMember {
		t.Errorf("codeBuddyIDE4ConvertedIDs()[%s] = %q, want %q", memberID, converted[memberID], upperMember)
	}
}

func TestCodeBuddyIDE4ReadFilesWithUTF8BOM(t *testing.T) {
	home := cb4Env(t)
	dataRoot := filepath.Join(home, "cb4")
	t.Setenv("DEJA_CODEBUDDY_LEGACY_ROOTS", dataRoot)

	const id = "b2c3d4e5f60718293a4b5c6d7e8f9012"
	conv := cb4New(t, dataRoot, "u1/CodeBuddyIDE/u1/history", "ws-bom", id)

	writeCodeBuddyBOMJSON(t, conv.WS, map[string]any{
		"conversations": []map[string]any{cb4Entry(id, "agent", "BOM title")},
		"current":       id,
	})
	writeCodeBuddyBOMJSON(t, conv.Index, map[string]any{
		"messages": []any{map[string]any{"id": "m1"}, map[string]any{"id": "m2"}},
		"requests": []any{cb4Request([]string{"m1", "m2"}, cb4StartMS, nil)},
	})
	writeCodeBuddyBOMJSON(t, filepath.Join(conv.Dir, "messages", "m1.json"), map[string]any{
		"id":        "m1",
		"role":      "user",
		"message":   cb4Field(map[string]any{"role": "user", "content": []any{cb4Text("hello bom")}}),
		"createdAt": cb4StartMS,
	})
	writeCodeBuddyBOMJSON(t, filepath.Join(conv.Dir, "messages", "m2.json"), map[string]any{
		"id":        "m2",
		"role":      "assistant",
		"message":   cb4Field(map[string]any{"role": "assistant", "content": []any{cb4Text("parsed cleanly")}}),
		"createdAt": cb4MiddleMS,
	})

	s := cb4ParseOne(t, conv.Index)
	if s.ID != id {
		t.Errorf("session ID = %q, want %q", s.ID, id)
	}
	if s.Title != "BOM title" {
		t.Errorf("session Title = %q, want %q", s.Title, "BOM title")
	}
	if len(s.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(s.Messages))
	}
	if s.Messages[0].Text != "hello bom" || s.Messages[1].Text != "parsed cleanly" {
		t.Errorf("messages = %q / %q", s.Messages[0].Text, s.Messages[1].Text)
	}
}
