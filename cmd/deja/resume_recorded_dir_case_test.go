package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestResumeRecordedDirMatchesExtensionInAnyCase(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "summary.json"), []byte(`{"info":{"cwd":"/work/app"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		harness, name, want string
	}{
		{"zcode", "session.jsonl", ""},
		{"zcode", "session.JSONL", ""},
		{"grok", "updates.jsonl", "/work/app"},
		{"grok", "UPDATES.JSONL", "/work/app"},
	} {
		s := model.Session{Harness: tc.harness, Path: filepath.Join(dir, tc.name)}
		if got := resumeRecordedDir(s); got != tc.want {
			t.Errorf("resumeRecordedDir(%s, %s) = %q, want %q", tc.harness, tc.name, got, tc.want)
		}
	}
}
