package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func captureStderrText(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() {
		os.Stderr = old
	}()
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		_ = r.Close()
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	return <-done
}

func TestInstallIndexWarmupRespectsRolePolicy(t *testing.T) {
	t.Run("manual mode skips auto build during install warmup", func(t *testing.T) {
		hermeticEnv(t)
		dir := os.Getenv("DEJA_INDEX_DIR")
		claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
		writeClaudeFixture(t, filepath.Join(claudeRoot, "proj", "s1.jsonl"), "s1", []string{
			`{"type":"user","sessionId":"s1","timestamp":"2026-09-01T10:00:00Z","cwd":"/work/app","message":{"role":"user","content":"manual index session"}}`,
		})
		t.Setenv("DEJA_NO_AUTO_INDEX", "1")

		stderr := captureStderrText(t, func() {
			installIndexWarmup(dir, 1, 0, 0, true)
		})
		if index.HasManifest(dir) {
			t.Fatalf("installIndexWarmup built index despite DEJA_NO_AUTO_INDEX=1")
		}
		if strings.Contains(stderr, "indexing") {
			t.Fatalf("installIndexWarmup attempted indexing under DEJA_NO_AUTO_INDEX=1:\n%s", stderr)
		}
	})

	t.Run("shared-index client skips auto build, suppresses denied store warning, and checks ok state", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("setgid and non-root EACCES checks are Unix-specific")
		}
		tmp := hermeticEnv(t)
		dir := os.Getenv("DEJA_INDEX_DIR")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// On BSD/macOS under /tmp, new directories inherit wheel so chmod strips
		// S_ISGID unless the directory group matches the effective gid first.
		_ = os.Chown(dir, -1, os.Getegid())
		if err := os.Chmod(dir, 0o775|os.ModeSetgid); err != nil {
			t.Fatal(err)
		}
		if !index.SharedGroup(dir) {
			t.Skip("filesystem did not preserve setgid bit")
		}

		rootOnly := filepath.Join(tmp, "root-only")
		lockedDir := filepath.Join(rootOnly, "opencode")
		if err := os.MkdirAll(lockedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(lockedDir, "opencode.db")
		if err := os.WriteFile(dbPath, []byte("sqlite"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(rootOnly, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(rootOnly, 0o755) })
		t.Setenv("DEJA_OPENCODE_DB", dbPath)
		t.Setenv("DEJA_NO_AUTO_INDEX", "1")

		stderr := captureStderrText(t, func() {
			installIndexWarmup(dir, 1, 0, 0, true)
		})
		if index.HasManifest(dir) {
			t.Fatalf("installIndexWarmup built index in shared-client role")
		}
		if strings.Contains(stderr, "permission denied") {
			t.Fatalf("shared-index client emitted denied store warning:\n%s", stderr)
		}
		if sharedIndexClientReady(dir, doctorIndexReport{State: "missing"}) {
			t.Fatalf("sharedIndexClientReady returned true for missing index")
		}

		claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
		writeClaudeFixture(t, filepath.Join(claudeRoot, "proj", "s2.jsonl"), "s2", []string{
			`{"type":"user","sessionId":"s2","timestamp":"2026-09-01T10:00:00Z","cwd":"/work/app","message":{"role":"user","content":"shared group session"}}`,
		})
		t.Setenv("DEJA_NO_AUTO_INDEX", "")
		if err := index.Ensure(dir, "", true, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_NO_AUTO_INDEX", "1")
		if !sharedIndexClientReady(dir, doctorIndexReport{State: "ok"}) {
			t.Fatalf("sharedIndexClientReady returned false for shared-group ok index")
		}
	})
}
