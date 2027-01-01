package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func writeDeletableClaudeSession(t *testing.T, projDir, id, text, ts string) string {
	t.Helper()
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := fmt.Sprintf(`{"type":"user","message":{"role":"user","content":%q},"timestamp":%q,"sessionId":%q,"cwd":"/proj"}`+"\n",
		text, ts, id)
	p := filepath.Join(projDir, id+".jsonl")
	if err := os.WriteFile(p, []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDeleteJSONNotCorruptedByForgetNotices(t *testing.T) {
	hermeticEnv(t)
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj-json")
	writeDeletableClaudeSession(t, proj, "deljson11", "delete json needle", "2026-07-01T10:00:00Z")

	dir := indexDirForTest()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Export(dir, t.TempDir()); err != nil {
		t.Fatal(err)
	}

	outFile, err := os.CreateTemp(t.TempDir(), "stdout-*")
	if err != nil {
		t.Fatal(err)
	}
	origStdout := os.Stdout
	os.Stdout = outFile
	t.Cleanup(func() { os.Stdout = origStdout })

	runErr := runDelete(dir, []string{"deljson11", "--yes", "--json"}, outFile)
	os.Stdout = origStdout
	if closeErr := outFile.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if runErr != nil {
		t.Fatalf("runDelete: %v", runErr)
	}
	raw, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	var payload deleteJSONPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("delete --json output is not valid JSON: %v\noutput:\n%s", err, string(raw))
	}
	if payload.Sessions != 1 {
		t.Fatalf("payload.Sessions = %d, want 1", payload.Sessions)
	}
}

func TestDeleteBatchPrechecksLiveBeforeErasing(t *testing.T) {
	hermeticEnv(t)
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj-live")
	oldPath := writeDeletableClaudeSession(t, proj, "old11111", "erasable one", "2026-07-01T10:00:00Z")
	writeDeletableClaudeSession(t, proj, "live2222", "live two", "2026-07-01T11:00:00Z")

	dir := indexDirForTest()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	writeLiveSessions(dir, map[string]time.Time{"live2222": time.Now().UTC()})

	var buf bytes.Buffer
	err := runDeleteIn(dir, []string{"old11111", "live2222", "--yes"}, nil, &buf)
	if err == nil || !strings.Contains(err.Error(), "running right now") {
		t.Fatalf("err = %v, want running-right-now refusal", err)
	}
	if _, statErr := os.Stat(oldPath); statErr != nil {
		t.Fatalf("expected non-live session %s to stay untouched when live session is in batch: %v", oldPath, statErr)
	}
}

func TestDeleteBatchForgetsAlreadyErasedOnMidBatchError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("uses POSIX directory permissions")
	}
	hermeticEnv(t)
	proj1 := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj-ok")
	proj2 := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj-locked")
	firstPath := writeDeletableClaudeSession(t, proj1, "erasable1", "erasableneedleone", "2026-07-01T10:00:00Z")
	writeDeletableClaudeSession(t, proj2, "locked222", "lockedneedletwo", "2026-07-01T11:00:00Z")

	dir := indexDirForTest()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(proj2, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(proj2, 0o755) })

	var buf bytes.Buffer
	err := runDeleteIn(dir, []string{"erasable1", "locked222", "--yes"}, nil, &buf)
	if err == nil {
		t.Fatal("expected error erasing locked session")
	}
	if _, statErr := os.Stat(firstPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected first session file %s to be erased, stat err = %v", firstPath, statErr)
	}
	ss, searchErr := indexSearch(dir, search.Options{Query: "erasableneedleone", All: true})
	if searchErr != nil {
		t.Fatal(searchErr)
	}
	if len(ss) != 0 {
		t.Fatalf("expected already-erased session to be forgotten from index on mid-batch failure, still found: %+v", ss)
	}
}

func TestDeleteRetriesAfterPartialCompanionRemoval(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("uses POSIX directory permissions")
	}
	hermeticEnv(t)
	const id = "f017fad5-095f-47ee-abf7-c13b7ce6844a"
	root := os.Getenv("DEJA_ANTIGRAVITY_ROOT")
	brain := filepath.Join(root, "brain", id)
	transcript := filepath.Join(brain, ".system_generated", "logs", "overview.txt")
	db := filepath.Join(root, "conversations", id+".db")
	note := filepath.Join(root, "annotations", id+".pbtxt")
	for _, path := range []string{transcript, db, note} {
		writeFile(t, path, "x")
	}
	aged(t, root)
	s := model.Session{Harness: "antigravity", ID: id, Path: transcript}
	dir := t.TempDir()
	if err := os.Chmod(filepath.Dir(note), 0o555); err != nil {
		t.Fatal(err)
	}
	_, err := eraseSession(dir, s, []model.Session{s})
	if restoreErr := os.Chmod(filepath.Dir(note), 0o755); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "some files may already be gone") {
		t.Fatalf("missing partial removal error: %v", err)
	}
	if _, statErr := os.Lstat(db); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected the database to be gone before the annotation failed, got %v", statErr)
	}
	for _, path := range []string{transcript, note} {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Fatalf("missing file needed for retry: %v", statErr)
		}
	}
	if _, retryErr := eraseSession(dir, s, []model.Session{s}); retryErr != nil {
		t.Fatal(retryErr)
	}
	for _, path := range []string{brain, note} {
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("expected %s to be gone after retry, got %v", path, statErr)
		}
	}
}

func TestDeleteRetriesAfterCompanionFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("uses POSIX directory permissions")
	}
	hermeticEnv(t)
	const id = "retry1234"
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj-retry")
	transcript := writeDeletableClaudeSession(t, proj, id, "retry deletion", "2026-07-01T10:00:00Z")
	side := filepath.Join(proj, id)
	writeFile(t, filepath.Join(side, "artifact"), "tool result")
	aged(t, side)
	dir := indexDirForTest()
	indexed(t, dir)

	if err := os.Chmod(side, 0o555); err != nil {
		t.Fatal(err)
	}
	args := []string{id, "--yes"}
	var buf bytes.Buffer
	err := runDeleteIn(dir, args, nil, &buf)
	if restoreErr := os.Chmod(side, 0o755); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if err == nil || !strings.Contains(err.Error(), side) {
		t.Fatalf("expected an error removing %s, got %v", side, err)
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("need the transcript to retry: %v", err)
	}
	if _, ok, err := index.FindByPrefix(dir, id); err != nil || !ok {
		t.Fatalf("session missing after failed delete: %v", err)
	}
	if err := runDeleteIn(dir, args, nil, &buf); err != nil {
		t.Fatalf("retry: %v", err)
	}
	for _, p := range []string{transcript, side} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expected %s to be gone, got %v", p, err)
		}
	}
	if _, ok, err := index.FindByPrefix(dir, id); err != nil || ok {
		t.Fatalf("session lookup after retry: found=%t, err=%v", ok, err)
	}
}

func TestCLIStoreRunTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh")
	}
	old := cliStoreTimeout
	cliStoreTimeout = 100 * time.Millisecond
	t.Cleanup(func() { cliStoreTimeout = old })

	start := time.Now()
	err := (cliStore{bin: "sh"}).run("-c", "sleep 3")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error from cliStore.run, got nil in %s", elapsed)
	}
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("cliStore.run did not respect cliStoreTimeout (took %s, err=%v)", elapsed, err)
	}
}

// A session id goes into glob patterns and joined paths, so one that could
// widen a glob or leave the session's directory names no companions.
func TestDeleteCompanionsRefuseUnsafeIDs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(home, ".codex"))
	t.Setenv("DEJA_CURSOR_CLI_ROOT", filepath.Join(home, ".cursor"))
	// Companions that a widened glob or a parent reference would reach.
	writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "01", "02", "rollout-x-other.jsonl"), "{}\n")
	writeFile(t, filepath.Join(home, ".cursor", "chats", "h", "other", "store.db"), "db")
	writeFile(t, filepath.Join(home, "secret"), "x")
	for _, id := range []string{"", "*", "?", "ot[h]er", "other]", "../secret", `..\secret`, "a/b", `a\b`} {
		for _, harness := range []string{"codex", "qwen", "cursor", "antigravity"} {
			s := model.Session{Harness: harness, ID: id, Path: filepath.Join(home, ".cursor", "chats", "h", "x", "x.jsonl")}
			if got := companions(s); len(got) != 0 {
				t.Errorf("%s id %q: companions %v", harness, id, got)
			}
		}
	}
}

// A root containing [ or ] is not a glob: a valid id's companions under
// such a directory are still found.
func TestDeleteCompanionsFoundUnderBracketedRoot(t *testing.T) {
	home := filepath.Join(t.TempDir(), "[test]")
	t.Setenv("HOME", home)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(home, ".codex"))
	t.Setenv("DEJA_CURSOR_CLI_ROOT", filepath.Join(home, ".cursor"))
	id := "cf555555-f21f-4493-b8f8-7eaf2c0a80d4"
	rollout := filepath.Join(home, ".codex", "sessions", "2026", "01", "02", "rollout-2026-01-02T10-00-00-"+id+".jsonl")
	archived := filepath.Join(home, ".codex", "archived_sessions", "rollout-2026-01-02T10-00-00-"+id+".jsonl.gz")
	store := filepath.Join(home, ".cursor", "chats", "42802a0c", id, "store.db")
	for _, p := range []string{rollout, archived, store} {
		writeFile(t, p, "x")
	}
	got := companions(model.Session{Harness: "codex", ID: id, Path: rollout})
	if len(got) != 1 || got[0] != archived {
		t.Errorf("codex companions %v, want [%s]", got, archived)
	}
	got = companions(model.Session{Harness: "cursor", ID: id, Path: filepath.Join(home, ".cursor", "projects", "p", "agent-transcripts", id, id+".jsonl")})
	if len(got) != 1 || got[0] != filepath.Dir(store) {
		t.Errorf("cursor companions %v, want [%s]", got, filepath.Dir(store))
	}
}
