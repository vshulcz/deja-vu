package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestQoderWorkDesktopStoreIsRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_QODER_ROOT", "")

	unique := encodedFixtureSuffix(t)
	proj := filepath.Join(home, ".qoderwork", "projects", "-tmp-qoderwork-"+unique)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, "184b4595-216f-4525-b648-6b888ce9ee3a.jsonl")
	data := `{"type":"workspace-directories","sessionId":"qw-1","directories":["/tmp/qoderwork-app"]}
{"type":"user","sessionId":"qw-1","cwd":"/tmp/qoderwork-app","timestamp":"2026-12-01T08:00:00Z","uuid":"u1","isSidechain":false,"message":{"role":"user","content":"check qoderwork transcript"}}
{"type":"assistant","sessionId":"qw-1","cwd":"/tmp/qoderwork-app","timestamp":"2026-12-01T08:00:05Z","uuid":"a1","parentUuid":"u1","message":{"role":"assistant","model":"qwork-auto","content":[{"type":"text","text":"qoderwork reply"}],"usage":{"input_tokens":120,"output_tokens":30,"cache_read_input_tokens":20}}}
{"type":"last-prompt","sessionId":"qw-1","lastPrompt":"check qoderwork transcript"}
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(proj, "184b4595-216f-4525-b648-6b888ce9ee3a", "state.json")
	compState := filepath.Join(proj, "184b4595-216f-4525-b648-6b888ce9ee3a", "compression-v2", "state.json")
	for _, sf := range []string{stateFile, compState} {
		if err := os.MkdirAll(filepath.Dir(sf), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sf, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	roots := QoderProjectRoots()
	wantWork := filepath.Join(home, ".qoderwork", "projects")
	if !slices.Contains(roots, wantWork) {
		t.Fatalf("QoderProjectRoots() = %v, want %q included", roots, wantWork)
	}
	sidecars := QoderSidecarFiles()
	if !slices.Contains(sidecars, stateFile) || !slices.Contains(sidecars, compState) {
		t.Fatalf("QoderSidecarFiles() = %v, want both state.json sidecars", sidecars)
	}
	if !QoderUnderRoot(path) {
		t.Fatalf("QoderUnderRoot(%q) = false, want true", path)
	}
	files := QoderSessionFiles()
	if !slices.Contains(files, path) {
		t.Fatalf("QoderSessionFiles() = %v, want %q included", files, path)
	}
	ss := LoadQoder()
	if len(ss) != 1 || ss[0].Harness != "qoder" || ss[0].ID != "qw-1" {
		t.Fatalf("LoadQoder() = %+v, want 1 qoder session qw-1", ss)
	}
	if ss[0].Model == nil || ss[0].Model.ID != "qwork-auto" {
		t.Errorf("Model = %+v, want qwork-auto", ss[0].Model)
	}
	if ss[0].Tokens == nil || ss[0].Tokens.Output != 30 {
		t.Errorf("Tokens = %+v, want output 30", ss[0].Tokens)
	}

	// Explicit DEJA_QODER_ROOT overrides both default stores.
	pinned := filepath.Join(t.TempDir(), "pinned-qoder")
	t.Setenv("DEJA_QODER_ROOT", pinned)
	if got := QoderProjectRoots(); len(got) != 1 || got[0] != filepath.Join(pinned, "projects") {
		t.Fatalf("pinned QoderProjectRoots() = %v, want only %s", got, filepath.Join(pinned, "projects"))
	}
	if QoderUnderRoot(path) {
		t.Fatalf("pinned QoderUnderRoot(%q) = true, want false", path)
	}
}

func TestIsQoderWorkTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_QODER_ROOT", "")

	qwLower := filepath.Join(home, ".qoderwork", "projects", "-tmp-app", "s1.jsonl")
	qwUpper := filepath.Join(home, ".qoderwork", "projects", "-tmp-app", "s2.JSONL")
	cliPath := filepath.Join(home, ".qoder", "projects", "-tmp-app", "s1.jsonl")
	sibling := filepath.Join(home, ".qoderwork", "projects-backup", "-tmp-app", "s1.jsonl")
	rootDir := filepath.Join(home, ".qoderwork", "projects")
	sidecar := filepath.Join(home, ".qoderwork", "projects", "-tmp-app", "s1", "state.json")

	for _, wantTrue := range []string{qwLower, qwUpper} {
		if !IsQoderWorkTranscript(wantTrue) {
			t.Errorf("IsQoderWorkTranscript(%q) = false, want true", wantTrue)
		}
	}
	for _, wantFalse := range []string{"", cliPath, sibling, rootDir, sidecar} {
		if IsQoderWorkTranscript(wantFalse) {
			t.Errorf("IsQoderWorkTranscript(%q) = true, want false", wantFalse)
		}
	}

	t.Setenv("DEJA_QODER_ROOT", filepath.Join(t.TempDir(), "custom-qoder"))
	if !IsQoderWorkTranscript(qwLower) {
		t.Errorf("IsQoderWorkTranscript(%q) with DEJA_QODER_ROOT set = false, want true", qwLower)
	}
}
