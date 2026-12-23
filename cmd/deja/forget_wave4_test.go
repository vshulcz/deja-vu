package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestForgetRefusesEmptySessionsFromWithOtherSelectors(t *testing.T) {
	hermeticEnv(t)
	dir := indexDirForTest()
	empty := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(empty, []byte("# comment only\n   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--sessions-from", empty},
		{"--sessions-from", empty, "--project", "demo"},
		{"--sessions-from", empty, "--before", "30d"},
		{"--sessions-from", empty, "--session", "abc"},
	} {
		var out strings.Builder
		err := runForgetIn(dir, args, nil, &out)
		if err == nil {
			t.Errorf("runForgetIn(%v) succeeded, want empty-file error", args)
			continue
		}
		if !strings.Contains(err.Error(), "listed no session ids") {
			t.Errorf("runForgetIn(%v) err = %q, want 'listed no session ids'", args, err.Error())
		}
	}
}

func TestForgetAmbiguousValidationLeavesTombstonesAndCacheAlone(t *testing.T) {
	hermeticEnv(t)
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"amb-1", "amb-2"} {
		rec := `{"type":"user","sessionId":"` + id + `","timestamp":"2026-07-11T10:00:00Z","cwd":"/proj","message":{"role":"user","content":"text ` + id + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := indexDirForTest()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	cacheFile := dir + ".hookcache"
	if err := os.WriteFile(cacheFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err := runForgetIn(dir, []string{"--session", "amb-"}, nil, &out)
	if err == nil {
		t.Fatal("ambiguous forget succeeded, want refusal")
	}
	if !strings.Contains(err.Error(), "matches 2 sessions") {
		t.Fatalf("err = %q, want 'matches 2 sessions'", err.Error())
	}
	if strings.Contains(err.Error(), "still in the index") {
		t.Fatalf("err = %q unexpectedly wrapped as partial tombstone failure", err.Error())
	}
	if len(index.Tombstones()) != 0 {
		t.Fatalf("Tombstones = %v, want empty", index.Tombstones())
	}
	if _, statErr := os.Stat(cacheFile); statErr != nil {
		t.Fatalf("hook cache file was dropped on validation refusal: %v", statErr)
	}
}
