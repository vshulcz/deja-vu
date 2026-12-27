package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestKiroUppercaseExtensionsAndUTF8BOM(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	t.Setenv("DEJA_KIRO_ROOT", root)
	t.Setenv("DEJA_KIRO_DB", filepath.Join(root, "none.sqlite3"))

	bom := "\xef\xbb\xbf"

	// 1. CLI transcript with uppercase .JSONL and no header derives ID without the extension.
	cliDir := filepath.Join(root, "cli")
	if mkErr := os.MkdirAll(cliDir, 0o750); mkErr != nil {
		t.Fatal(mkErr)
	}
	bareID := "11111111-2222-4333-8444-555555555555"
	barePath := filepath.Join(cliDir, bareID+".JSONL")
	cliLine := `{"kind":"Prompt","data":{"content":[{"kind":"text","data":"check bare id"}],"meta":{"timestamp":1760000000}}}` + "\n"
	if wErr := os.WriteFile(barePath, []byte(cliLine), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	bareSS, bareErr := ParseKiroCLIFile(barePath)
	if bareErr != nil || len(bareSS) != 1 {
		t.Fatalf("ParseKiroCLIFile(bare .JSONL) = %#v, err=%v", bareSS, bareErr)
	}
	if bareSS[0].ID != bareID {
		t.Fatalf("bare .JSONL ID = %q, want %q", bareSS[0].ID, bareID)
	}

	// 2. CLI transcript with uppercase .JSONL + BOM-prefixed .json header resolves
	// cwd/project, model, parent, KiroSessionDir, and KiroSessionHead.
	cliID := "3b0e2c6a-1111-4222-8333-444455556666"
	parentID := "99999999-1111-4222-8333-444455556666"
	cliWork := filepath.Join(home, "work", "kiro-cli-app")
	cliPath := filepath.Join(cliDir, cliID+".JSONL")
	if wErr := os.WriteFile(cliPath, []byte(cliLine), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	hdrBytes, marshalErr := json.Marshal(map[string]any{
		"session_id":        cliID,
		"cwd":               cliWork,
		"model":             "claude-sonnet-4",
		"parent_session_id": parentID,
	})
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if wErr := os.WriteFile(filepath.Join(cliDir, cliID+".json"), append([]byte(bom), hdrBytes...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}

	cliSS, cliErr := ParseKiroCLIFile(cliPath)
	if cliErr != nil || len(cliSS) != 1 {
		t.Fatalf("ParseKiroCLIFile(.JSONL + BOM header) = %#v, err=%v", cliSS, cliErr)
	}
	if cliSS[0].ID != cliID || cliSS[0].Project != "work/kiro-cli-app" || cliSS[0].Parent != parentID {
		t.Fatalf("parsed CLI session = %+v", cliSS[0])
	}
	if gotDir := KiroSessionDir(cliPath); gotDir != cliWork {
		t.Fatalf("KiroSessionDir(.JSONL) = %q, want %q", gotDir, cliWork)
	}
	head, ok := KiroSessionHead(cliID)
	if !ok || head.Parent != parentID {
		t.Fatalf("KiroSessionHead(BOM header) = (%+v, %v), want parent %q", head, ok, parentID)
	}

	// 3. IDE session with uppercase MESSAGES.JSONL and BOM-prefixed session.json.
	ideWork := filepath.Join(home, "work", "kiro-ide-app")
	sessDir := filepath.Join(root, "ws-hash", "sess_abc123")
	if mkErr := os.MkdirAll(sessDir, 0o750); mkErr != nil {
		t.Fatal(mkErr)
	}
	ideBytes, ideMarshalErr := json.Marshal(map[string]any{
		"id":             "ide-bom-1",
		"workspacePaths": []string{ideWork},
		"createdAt":      "2026-10-01T10:00:00Z",
	})
	if ideMarshalErr != nil {
		t.Fatal(ideMarshalErr)
	}
	if wErr := os.WriteFile(filepath.Join(sessDir, "session.json"), append([]byte(bom), ideBytes...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	ideMsgPath := filepath.Join(sessDir, "MESSAGES.JSONL")
	ideLine := `{"timestamp":"2026-10-01T10:01:00Z","payload":{"type":"user","content":"check ide bom"}}` + "\n"
	if wErr := os.WriteFile(ideMsgPath, []byte(ideLine), 0o600); wErr != nil {
		t.Fatal(wErr)
	}

	if !KiroUnderIDE(ideMsgPath) {
		t.Fatalf("KiroUnderIDE(%q) = false, want true", ideMsgPath)
	}
	if files := KiroIDEFiles(); !slices.Contains(files, ideMsgPath) {
		t.Fatalf("KiroIDEFiles() = %v, want %q", files, ideMsgPath)
	}
	if gotDir := KiroSessionDir(ideMsgPath); gotDir != ideWork {
		t.Fatalf("KiroSessionDir(IDE BOM) = %q, want %q", gotDir, ideWork)
	}
	ideSS, ideErr := ParseKiroIDEFile(ideMsgPath)
	if ideErr != nil || len(ideSS) != 1 {
		t.Fatalf("ParseKiroIDEFile(uppercase + BOM) = %#v, err=%v", ideSS, ideErr)
	}
	if ideSS[0].ID != "ide-bom-1" || ideSS[0].Project != "work/kiro-ide-app" {
		t.Fatalf("parsed IDE session = %+v", ideSS[0])
	}
}
