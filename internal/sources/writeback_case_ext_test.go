package sources

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// The write-back targets checked .jsonl, .json and .zst with case-sensitive
// strings.HasSuffix and friends, so a transcript the index holds fine —
// .JSONL, .JSON, .JSONL.ZST — came back as a WriteBackRefusal. One test per
// target renders such a path, writes it where it says, and reads it back with
// the harness's own parser. Where a parser still derives the session id from
// the file name case-sensitively — codebuddy and kiro, whose readers are
// outside this fix — the turns are checked but the id is not.

func TestWriteBackCaseClaudeUppercaseJSONL(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	id := "5a1c0de0-1111-4222-8333-444455556666"
	s := writeBackSample("claude", id, filepath.Join(root, "-work-app", id+".JSONL"))
	assertTurns(t, writeAndRead(t, s, ParseClaudeFile))
}

func TestWriteBackCaseCodexUppercaseRollout(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_CODEX_ROOT", root)
	t.Setenv("CODEX_HOME", root)
	id := "01a0f6e6-8cd3-72c2-84ff-367e6191e458"
	path := filepath.Join(root, "sessions", "2026", "10", "01", "rollout-2026-10-01T12-00-00-"+id+".JSONL")
	assertTurns(t, writeAndRead(t, codexWriteBackSample(id, path), ParseCodexRollout))

	// A rollout codex compressed goes back as plain JSONL beside it, whatever
	// case the .zst carries.
	id2 := "01a0f6e6-8cd3-72c2-84ff-367e6191e459"
	zst := filepath.Join(root, "sessions", "2026", "10", "01", "rollout-2026-10-01T12-00-00-"+id2+".JSONL.ZST")
	f, err := RenderWriteBack(codexWriteBackSample(id2, zst))
	if err != nil || f.Path != zst[:len(zst)-len(".ZST")] {
		t.Fatalf("compressed rollout: %q, %v", f.Path, err)
	}
	assertTurns(t, writeAndRead(t, codexWriteBackSample(id2, zst), ParseCodexRollout))
}

func TestWriteBackCaseCodeWhaleUppercaseJSON(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_CODEWHALE_ROOT", root)
	t.Setenv("CODEWHALE_HOME", t.TempDir())
	id := "05a3ec91-f208-4981-a1c2-bc29c7878404"
	path := filepath.Join(root, id+".JSON")
	s := model.Session{Harness: "codewhale", ID: id, Path: path, Messages: writeBackSampleTurns()}
	f, err := RenderWriteBack(s)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != path || f.Turns != 3 {
		t.Fatalf("got %s with %d turns", f.Path, f.Turns)
	}
	if err = os.WriteFile(path, f.Data, 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseCodeWhaleFile(path)
	if err != nil || len(ss) != 1 || ss[0].ID != id {
		t.Fatalf("read back %#v, %v", ss, err)
	}
}

func TestWriteBackCaseCodeBuddyUppercaseJSONL(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CODEBUDDY_CONFIG_DIR", cfg)
	t.Setenv("DEJA_CODEBUDDY_ROOTS", "")
	cwd := t.TempDir()
	folder := filepath.Join(cfg, "projects", strings.TrimPrefix(claudeEncodePath(cwd), "-"))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	// A sibling transcript names the directory the folder is for.
	sibling := `{"type":"message","role":"user","content":[{"type":"input_text","text":"x"}],"cwd":` + cbJSONString(cwd) + `}` + "\n"
	if err := os.WriteFile(filepath.Join(folder, "other.jsonl"), []byte(sibling), 0o600); err != nil {
		t.Fatal(err)
	}
	id := "01a11b04-6287-726a-a9da-5ed51724ccbf"
	at := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)
	s := model.Session{Harness: "codebuddy", ID: id, Path: filepath.Join(folder, id+".JSONL"), Messages: []model.Message{
		{Role: "user", Text: "the cache evicts too early", Time: at},
		{Role: "assistant", Text: "raise the TTL", Time: at.Add(time.Second)},
	}}
	f, err := RenderWriteBack(s)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != s.Path || f.Turns != 2 {
		t.Fatalf("path %q turns %d", f.Path, f.Turns)
	}
	if err = os.WriteFile(f.Path, f.Data, 0o600); err != nil {
		t.Fatal(err)
	}
	back, err := ParseCodeBuddyFile(f.Path)
	if err != nil || len(back) != 1 {
		t.Fatalf("parse: %v, %d sessions", err, len(back))
	}
	got := make([]string, 0, len(back[0].Messages))
	for _, m := range back[0].Messages {
		got = append(got, m.Role+":"+m.Text)
	}
	want := "user:the cache evicts too early|assistant:raise the TTL"
	if strings.Join(got, "|") != want {
		t.Fatalf("read back %q, want %q", got, want)
	}
}

func TestWriteBackCaseKiroUppercaseJSONL(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_KIRO_ROOT", root)
	t.Setenv("DEJA_KIRO_DB", filepath.Join(root, "none.sqlite3"))
	id := "3b0e2c6a-1111-4222-8333-444455556666"
	f, side := gkWrite(t, gkSession("kiro", id, filepath.Join(root, "cli", id+".JSONL")))
	// The header sidecar stays a lowercase .json beside the uppercase
	// transcript: that is the name kiro-cli reads.
	if len(side) != 1 || side[0].Path != filepath.Join(root, "cli", id+".json") {
		t.Fatalf("header sidecar: %#v", side)
	}
	ss, err := ParseKiroCLIFile(f.Path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("read back %#v, %v", ss, err)
	}
	want := "user:why does the pool exhaust|assistant:checking the pool\n\nraise MaxOpenConns to 50"
	if got := gkTurns(ss[0].Messages); got != want {
		t.Errorf("turns: %q, want %q", got, want)
	}
}

func TestWriteBackCaseCommandCodeUppercaseJSONL(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_COMMANDCODE_ROOT", root)
	id := "f3e3619b-9a5a-4ad3-8f2b-6dedf60d1d4b"
	path := filepath.Join(root, "private-tmp-work-app", id+".JSONL")
	s := model.Session{Harness: "commandcode", ID: id, Path: path, Messages: writeBackSampleTurns()}
	f, err := RenderWriteBack(s)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != path || f.Root != root || f.Turns != 3 {
		t.Fatalf("got %s under %s with %d turns", f.Path, f.Root, f.Turns)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, f.Data, 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseCommandCodeFile(path)
	if err != nil || len(ss) != 1 || ss[0].ID != id {
		t.Fatalf("read back %#v, %v", ss, err)
	}
}

func TestWriteBackCaseQwenUppercaseJSONL(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_QWEN_ROOT", root)
	id := "4c7a32fa-6dad-4b2e-b23f-0adcfdadd364"
	s := model.Session{Harness: "qwen", ID: id,
		Path: filepath.Join(root, "projects", "-work-app", "chats", id+".JSONL"), Messages: writeBackTestTurns()}
	f := writeBackToDisk(t, s)
	if f.Turns != 3 {
		t.Errorf("turns %d", f.Turns)
	}
	ss, err := ParseQwenFile(f.Path)
	if err != nil || len(ss) != 1 || ss[0].ID != id {
		t.Fatalf("read back %#v, %v", ss, err)
	}
	checkWriteBackTurns(t, ss[0].Messages)
}

func TestWriteBackCasePiUppercaseJSONL(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_PI_ROOT", root)
	project := filepath.Join(root, "--work-app--")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "01a11b01-5c09-747e-ae33-289cbad33c6c"
	at := time.Date(2026, 10, 8, 10, 13, 56, 0, time.UTC)
	s := model.Session{ID: id, Harness: "pi", Project: "app", Started: at,
		Path: filepath.Join(project, "2026-10-08T10-13-56-362Z_"+id+".JSONL"), Messages: writeBackSampleTurns()}
	f, err := RenderWriteBack(s)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != s.Path || f.Root != root || f.Turns != 3 {
		t.Fatalf("file = %q in %q with %d turns", f.Path, f.Root, f.Turns)
	}
	if err = os.WriteFile(f.Path, f.Data, 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParsePiFile(f.Path)
	if err != nil || len(ss) != 1 || ss[0].ID != id {
		t.Fatalf("read back %#v, %v", ss, err)
	}
}

func TestWriteBackCaseGeminiUppercaseChats(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_GEMINI_ROOT", root)
	work := t.TempDir()
	project := filepath.Join(root, "tmp", "app")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".project_root"), []byte(work), 0o600); err != nil {
		t.Fatal(err)
	}
	id := "0b1c2d3e-1111-4222-8333-444455556666"

	// An older store's .json session goes back as the document it was.
	s := model.Session{Harness: "gemini", ID: id,
		Path: filepath.Join(project, "chats", "session-2026-10-01T10-00-0b1c2d3e.JSON"), Messages: writeBackTestTurns()}
	f := writeBackToDisk(t, s)
	ss, err := ParseGeminiFile(f.Path)
	if err != nil || len(ss) != 1 || ss[0].ID != id {
		t.Fatalf(".JSON: read back %#v, %v", ss, err)
	}
	checkWriteBackTurns(t, ss[0].Messages)

	// The .jsonl transcript goes back as JSONL lines; the header line carries
	// the session and the project hash Gemini CLI lists the chat under.
	s2 := model.Session{Harness: "gemini", ID: id,
		Path: filepath.Join(project, "chats", "session-2026-10-01T10-00-0b1c2d3e.JSONL"), Messages: writeBackTestTurns()}
	f2, err := RenderWriteBack(s2)
	if err != nil {
		t.Fatal(err)
	}
	if f2.Path != s2.Path || f2.Turns != 3 {
		t.Fatalf(".JSONL: file = %q with %d turns", f2.Path, f2.Turns)
	}
	var head struct {
		SessionID   string `json:"sessionId"`
		ProjectHash string `json:"projectHash"`
		Kind        string `json:"kind"`
	}
	line, _, _ := strings.Cut(string(f2.Data), "\n")
	if err := json.Unmarshal([]byte(line), &head); err != nil {
		t.Fatalf(".JSONL header: %v", err)
	}
	if head.SessionID != id || head.Kind != "main" || head.ProjectHash == "" {
		t.Fatalf(".JSONL header: %#v", head)
	}
}

// The refusal arms of the same lines keep refusing on a mismatched index
// path, whatever case the extension carries.
func TestWriteBackCaseRefusalsOnMismatchedPaths(t *testing.T) {
	const id = "0f1e2d3c-4b5a-6978-8798-a9b8c7d6e5f4"
	var r *WriteBackRefusal

	// claude: the .jsonl name no longer matches the session id.
	_, err := RenderWriteBack(writeBackSample("claude", id, filepath.Join(t.TempDir(), "-work-api", "other-"+id+".JSONL")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "<id>.jsonl") {
		t.Fatalf("claude id mismatch: %v", err)
	}

	// claude: the index lost the .jsonl suffix entirely.
	_, err = RenderWriteBack(writeBackSample("claude", id, filepath.Join(t.TempDir(), "-work-api", id+".txt")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "<id>.jsonl") {
		t.Fatalf("claude wrong ext: %v", err)
	}

	// codex: the rollout file lost its .jsonl suffix.
	_, err = RenderWriteBack(codexWriteBackSample(id, filepath.Join(t.TempDir(), "sessions", "2026", "10", "01", "rollout-2026-10-01T12-00-00-"+id+".txt")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "rollout-") {
		t.Fatalf("codex wrong ext: %v", err)
	}

	// codewhale: the .json name no longer matches the session id.
	_, err = RenderWriteBack(writeBackSample("codewhale", id, filepath.Join(t.TempDir(), "sessions", "other.JSON")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "sessions/<id>.json") {
		t.Fatalf("codewhale id mismatch: %v", err)
	}

	// gemini: the chats file carries neither transcript suffix.
	_, err = RenderWriteBack(writeBackSample("gemini", id, filepath.Join(t.TempDir(), "tmp", "app", "chats", "session-2026-10-01T10-00-0b1c2d3e.TXT")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "chats/session-") {
		t.Fatalf("gemini wrong ext: %v", err)
	}

	// kiro: the cli transcript lost the .jsonl suffix, so the store refusal stands.
	_, err = RenderWriteBack(writeBackSample("kiro", id, filepath.Join(t.TempDir(), "cli", id+".JSON")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "SQLite store") {
		t.Fatalf("kiro wrong ext: %v", err)
	}

	// pi: same.
	_, err = RenderWriteBack(writeBackSample("pi", id, filepath.Join(t.TempDir(), "2026-10-08T10-13-56-362Z_"+id+".txt")))
	if !errors.As(err, &r) || !strings.Contains(r.Reason, ".jsonl path") {
		t.Fatalf("pi wrong ext: %v", err)
	}
}
