package sources

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCherryStudioMovedDirBOM(t *testing.T) {
	home := cherryHome(t)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(home, ".claude", "projects"))
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	moved := filepath.Join(home, "moved")
	cfg := "\ufeff" + `{"app.user_data_path":{"app":` + strconvQuote(moved) + `}}`
	readerWrite(t, filepath.Join(home, ".cherrystudio", "boot-config.json"), cfg)
	if got := cherryStudioMovedDirs(); !slices.Equal(got, []string{moved}) {
		t.Errorf("moved dirs = %q, want [%q]", got, moved)
	}
}

func TestCherryStudioRootBoundary(t *testing.T) {
	root := filepath.Join(cherryHome(t), "CherryStudioData")
	t.Setenv("DEJA_CHERRYSTUDIO_ROOTS", root)
	if !CherryStudioUnderRoot(filepath.Join(root, "s.jsonl")) {
		t.Error("missed a transcript under the configured root")
	}
	if CherryStudioUnderRoot(filepath.Join(root+"2", "s.jsonl")) {
		t.Error("claimed a sibling of the configured root")
	}
}

func TestCherryStudioAgentRootsAndExtensions(t *testing.T) {
	cherryHome(t)
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	agents := filepath.Join(cherryStudioDefaultDir(), "Data", "Agents")
	claude := filepath.Join(agents, ".claude", "projects", "s.JSONL")
	pi := filepath.Join(agents, ".pi", "sessions", "s.JsOnL")
	dsh := filepath.Join(agents, ".dsh", "sessions", "session.jsonl")
	for _, p := range []string{claude, pi, dsh} {
		readerWrite(t, p, "{}\n")
		if !CherryStudioUnderRoot(p) {
			t.Errorf("missed %q under its agent root", p)
		}
	}
	if got := CherryStudioSessionFiles(); !slices.Equal(got, []string{claude, pi, dsh}) {
		t.Errorf("session files = %q, want Claude, pi and dsh", got)
	}
	if !cherryStudioPiFile(pi) {
		t.Error("mixed-case pi transcript not recognized")
	}
	if CherryStudioResumes(dsh, 1) {
		t.Error("dsh logs require a full read")
	}
}

func TestCherryStudioPiFromOffset(t *testing.T) {
	cherryHome(t)
	p := filepath.Join(cherryStudioDefaultDir(), "Data", "Agents", ".pi", "sessions", "s.jsonl")
	const head = `{"type":"message","message":{"role":"user","content":"first"}}` + "\n"
	readerWrite(t, p, head+`{"type":"message","message":{"role":"user","content":"next"}}`)
	ss, err := ParseCherryStudioFileFromOffset(p, int64(len(head)))
	if err != nil {
		t.Fatal(err)
	}
	if got := readerTexts(ss); !slices.Equal(got, []string{"user:next"}) {
		t.Errorf("pi tail = %q, want only user:next", got)
	}
}

func TestCherryStudioLastLineBefore(t *testing.T) {
	p := filepath.Join(cherryHome(t), "s.jsonl")
	for _, tc := range []struct{ head, want string }{
		{"x", "x"},
		{"first\nlast", "last"},
		{"first\nlast\n", "last"},
		{"first\r\nlast\r\n", "last"},
		{"first\n\n", ""},
	} {
		readerWrite(t, p, tc.head+"tail")
		if got := string(lastLineBefore(p, int64(len(tc.head)))); got != tc.want {
			t.Errorf("last line of %q = %q, want %q", tc.head, got, tc.want)
		}
	}
}

func FuzzCherryStudioResumes(f *testing.F) {
	const snapshot = `{"requestId":"r"}`
	f.Add(snapshot)
	f.Add("{}\n" + snapshot + "\r\n")
	f.Add(`{"requestId":"next"}` + "\n")
	f.Add(`{"requestId":`)
	f.Fuzz(func(t *testing.T, head string) {
		if len(head) > 128<<10 {
			return
		}
		p := filepath.Join(cherryHome(t), "s.jsonl")
		readerWrite(t, p, head+"\n"+snapshot)
		line := strings.TrimSuffix(head, "\n")
		line = line[strings.LastIndexByte(line, '\n')+1:]
		want := cherrySnapshotKey(trimJSONSpace([]byte(line))) != "req:r"
		if got := CherryStudioResumes(p, int64(len(head))); got != want {
			t.Errorf("resumes = %v after %q, want %v", got, line, want)
		}
	})
}
