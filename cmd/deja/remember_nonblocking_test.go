package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/search"
)

func TestRememberCLIDoesNotBlockWhenIndexIsLocked(t *testing.T) {
	dir := seedRecallPage(t)
	t.Setenv("DEJA_WARMUP_SENTINEL", "")
	spawned := 0
	oldSpawn := spawnWarmup
	spawnWarmup = func(string, string) error {
		spawned++
		return nil
	}
	t.Cleanup(func() { spawnWarmup = oldSpawn })

	unlock := holdIndexLock(t, dir)
	unlocked := false
	release := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer release()

	var (
		resErr   error
		timedOut bool
	)
	out := captureStdout(t, func() {
		done := make(chan error, 1)
		go func() {
			done <- runRemember(dir, []string{"--project", "proj", "never block cli remember on busy lock"})
		}()
		select {
		case resErr = <-done:
		case <-time.After(30 * time.Second):
			timedOut = true
			release()
			resErr = <-done
		}
	})
	if timedOut {
		t.Fatal("deja remember waited on the index lock instead of returning")
	}
	if resErr != nil {
		t.Fatalf("runRemember returned error while index was locked: %v", resErr)
	}
	if spawned != 1 {
		t.Fatalf("spawnWarmup calls = %d, want 1", spawned)
	}
	if !strings.Contains(out, "remembered under proj") {
		t.Errorf("stdout = %q, want confirmation containing %q", out, "remembered under proj")
	}
	if !strings.Contains(out, "index busy") {
		t.Errorf("stdout = %q, want busy-index notice", out)
	}

	notes := os.Getenv("DEJA_NOTES_FILE")
	body, err := os.ReadFile(notes)
	if err != nil {
		t.Fatalf("the note was not written: %v", err)
	}
	if !strings.Contains(string(body), "never block cli remember on busy lock") {
		t.Errorf("the note is missing from %s:\n%s", notes, body)
	}
}

func TestRememberCLIIndexesImmediatelyWhenUnlocked(t *testing.T) {
	dir := seedRecallPage(t)

	var runErr error
	out := captureStdout(t, func() {
		runErr = runRemember(dir, []string{"--project", "proj", "unlocked immediate indexing check"})
	})
	if runErr != nil {
		t.Fatalf("runRemember failed: %v", runErr)
	}
	if !strings.Contains(out, "remembered under proj") {
		t.Errorf("stdout = %q, want confirmation containing %q", out, "remembered under proj")
	}
	if strings.Contains(out, "index busy") {
		t.Errorf("stdout = %q, unexpectedly reported index busy", out)
	}
	ss, err := indexSearch(dir, search.Options{Query: "unlocked immediate indexing check", All: true})
	if err != nil || len(ss) == 0 {
		t.Fatalf("remembered note was not indexed immediately: sessions=%d err=%v", len(ss), err)
	}
}
