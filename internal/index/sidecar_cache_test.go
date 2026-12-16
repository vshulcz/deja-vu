package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestSidecarCacheSessionFactsHitIsolationAndInvalidation(t *testing.T) {
	_ = hermeticIndexEnv(t)
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

	if got := ReadSessionFacts(dir); got != nil {
		t.Fatalf("missing file: ReadSessionFacts = %v, want nil", got)
	}
	if got := ReadSessionFactsShared(dir); got != nil {
		t.Fatalf("missing file: ReadSessionFactsShared = %v, want nil", got)
	}

	s1 := model.Session{
		Harness: "claude",
		ID:      "sf-1",
		Project: "app",
		Started: t0,
		Updated: t0,
		Messages: []model.Message{
			{Role: "command", Text: "go test ./...\nexit 0", Time: t0},
		},
	}
	buildSessionFacts(dir, []model.Session{s1})

	// Cache hit + mutation isolation on exported ReadSessionFacts.
	facts := ReadSessionFacts(dir)
	if len(facts) != 1 || facts["claude:sf-1"].Commands[0].Text != "go test ./..." {
		t.Fatalf("unexpected initial facts: %+v", facts)
	}
	f := facts["claude:sf-1"]
	f.Commands[0].Text = "mutated"
	facts["injected"] = SessionFact{}

	again := ReadSessionFacts(dir)
	if _, leaked := again["injected"]; leaked {
		t.Fatalf("map mutation leaked into cached ReadSessionFacts")
	}
	if again["claude:sf-1"].Commands[0].Text != "go test ./..." {
		t.Fatalf("slice mutation leaked into cached SessionFact: %+v", again["claude:sf-1"])
	}
	shared := ReadSessionFactsShared(dir)
	if shared["claude:sf-1"].Commands[0].Text != "go test ./..." {
		t.Fatalf("ReadSessionFactsShared unexpected: %+v", shared)
	}
	if sf, ok := SessionFactOf(dir, "claude", "sf-1"); !ok || sf.Commands[0].Text != "go test ./..." {
		t.Fatalf("SessionFactOf unexpected: %+v ok=%v", sf, ok)
	}

	// Rewriting sessionfacts.gob with different content and bumped mtime must invalidate cache.
	s2 := model.Session{
		Harness: "codex",
		ID:      "sf-2",
		Project: "app",
		Started: t0.Add(time.Minute),
		Updated: t0.Add(time.Minute),
		Messages: []model.Message{
			{Role: "command", Text: "go vet ./...\nexit 0", Time: t0.Add(time.Minute)},
		},
	}
	buildSessionFacts(dir, []model.Session{s1, s2})
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(sessionFactsPath(dir), future, future)

	updated := ReadSessionFacts(dir)
	if len(updated) != 2 || updated["codex:sf-2"].Commands[0].Text != "go vet ./..." {
		t.Fatalf("cache failed to invalidate after sessionfacts.gob rewrite: %+v", updated)
	}

	ReleaseCaches()
	if _, ok := SessionFactOf(dir, "codex", "sf-2"); !ok {
		t.Fatal("SessionFactOf failed after ReleaseCaches")
	}
}

func TestSidecarCacheCommandsHitIsolationAndInvalidation(t *testing.T) {
	_ = hermeticIndexEnv(t)
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	if got := ReadCommands(dir); got != nil {
		t.Fatalf("missing file: ReadCommands = %v, want nil", got)
	}
	if got := ReadCommandsShared(dir); got != nil {
		t.Fatalf("missing file: ReadCommandsShared = %v, want nil", got)
	}

	initial := []CommandUse{
		{
			Command:  "go test ./...",
			Runs:     3,
			Outcomes: 3,
			Sessions: 2,
			Last:     now,
			ByProject: map[string]ProjectUse{
				"app": {Sessions: 2, Outcomes: 3, Last: now, LastSession: "claude:1"},
			},
		},
	}
	if _, err := writeGobAtomicStat(commandsPath(dir), initial); err != nil {
		t.Fatal(err)
	}

	cmds := ReadCommands(dir)
	if len(cmds) != 1 || cmds[0].Command != "go test ./..." {
		t.Fatalf("unexpected ReadCommands: %+v", cmds)
	}
	if cmds[0].Last.Location() != time.Local {
		t.Fatalf("ReadCommands.Last location = %v, want Local", cmds[0].Last.Location())
	}

	// Mutating returned slice and nested ByProject map must not affect cache.
	cmds[0].Command = "mutated"
	cmds[0].ByProject["app"] = ProjectUse{Sessions: 999}
	cmds[0].ByProject["evil"] = ProjectUse{Sessions: 1}

	shared := ReadCommandsShared(dir)
	if len(shared) != 1 || shared[0].Command != "go test ./..." {
		t.Fatalf("slice mutation leaked into ReadCommandsShared: %+v", shared)
	}
	if shared[0].ByProject["app"].Sessions != 2 || shared[0].ByProject["evil"].Sessions != 0 {
		t.Fatalf("ByProject map mutation leaked into cache: %+v", shared[0].ByProject)
	}

	// Atomic replacement on disk invalidates cache even without ReleaseCaches.
	replaced := []CommandUse{
		initial[0],
		{
			Command:  "golangci-lint run",
			Runs:     2,
			Sessions: 2,
			Last:     now.Add(time.Minute),
			ByProject: map[string]ProjectUse{
				"app": {Sessions: 2, Last: now.Add(time.Minute), LastSession: "codex:2"},
			},
		},
	}
	if _, err := writeGobAtomicStat(commandsPath(dir), replaced); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(dir, commandsFile), future, future)

	reloaded := ReadCommands(dir)
	if len(reloaded) != 2 || reloaded[1].Command != "golangci-lint run" {
		t.Fatalf("ReadCommands did not invalidate after commands.gob replacement: %+v", reloaded)
	}
}
