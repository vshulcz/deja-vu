package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func initStage1GitRepo(t *testing.T, work string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = work
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.com")
	for rel, body := range files {
		p := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
}

func TestStage1RepoAndPromoteRemoval(t *testing.T) {
	hermeticEnv(t)
	dir := index.DefaultDir()
	work := filepath.Join(t.TempDir(), "alpha")
	initStage1GitRepo(t, work, map[string]string{
		"main.go": "package main\nfunc main() {}\n",
	})
	t.Chdir(work)

	// 1. CLI --repo flags fail non-zero, mention deja team, and create nothing in .deja/.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"remember --repo", []string{"remember", "--repo", "avoid force push"}},
		{"rules candidates --repo", []string{"rules", "candidates", "--repo"}},
	} {
		out, errOut, err := captureRunBoth(t, tc.args...)
		if err == nil {
			t.Fatalf("%s unexpectedly succeeded (stdout=%q stderr=%q)", tc.name, out, errOut)
		}
		combined := out + "\n" + errOut + "\n" + err.Error()
		if !strings.Contains(combined, "deja team") {
			t.Fatalf("%s error = %q, want migration hint naming deja team", tc.name, combined)
		}
	}
	if _, err := os.Stat(filepath.Join(work, ".deja")); !os.IsNotExist(err) {
		t.Fatalf(".deja created unexpectedly after rejected --repo commands: err=%v", err)
	}

	// 2. MCP remember repo: targets fail with tool error naming deja team and create nothing in .deja/.
	for _, tc := range []struct {
		name string
		tool string
		raw  string
	}{
		{"remember repo:fact", "remember", `{"project":"repo:fact","text":"avoid force push"}`},
		{"remember repo", "remember", `{"project":"repo","text":"avoid force push"}`},
		{"deja mode=remember project=repo:gotcha", "deja", `{"mode":"remember","project":"repo:gotcha","q":"avoid force push"}`},
		{"deja mode=remember q=repo:fact", "deja", `{"mode":"remember","q":"repo:fact avoid force push"}`},
	} {
		res, err := callMCPTool(dir, tc.tool, json.RawMessage(tc.raw))
		if err == nil {
			t.Fatalf("%s unexpectedly succeeded: %q", tc.name, res)
		}
		if !strings.Contains(err.Error(), "deja team") {
			t.Fatalf("%s err = %v, want migration hint naming deja team", tc.name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(work, ".deja")); !os.IsNotExist(err) {
		t.Fatalf(".deja created unexpectedly after rejected MCP repo remember: err=%v", err)
	}

	// 3. Pre-existing .deja/{memory,notes,live_rules}.jsonl are ignored by index, review, and live hooks,
	// while personal notes and personal cache live_rules.jsonl still work.
	dejaDir := filepath.Join(work, ".deja")
	if err := os.MkdirAll(dejaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dejaDir, "memory.jsonl"), []byte(`{"id":"r1","kind":"decision","text":"sentinel-repo-mem decision for main.go","files":["main.go"],"date":"2026-04-01","from":"tester"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dejaDir, "notes.jsonl"), []byte(`{"ts":"2026-04-01T00:00:00Z","project":"alpha","text":"sentinel-repo-note remember me"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dejaDir, "live_rules.jsonl"), []byte(`{"id":"lr1","kind":"rule","text":"Do not suggest sentinel-repo-live on main.go","files":["main.go"],"date":"2026-04-01","from":"s-repo"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Record a personal note and confirm it indexes and searches while repo files do not.
	out, errOut, err := captureRunBoth(t, "remember", "--project", "alpha", "personal-sentinel-note works here")
	if err != nil {
		t.Fatalf("personal remember failed: %v (stdout=%q stderr=%q)", err, out, errOut)
	}
	if ensureErr := index.Ensure(dir, "", true, io.Discard); ensureErr != nil {
		t.Fatalf("index.Ensure: %v", ensureErr)
	}
	if got, _, rErr := captureRunBoth(t, "personal-sentinel-note", "--json"); rErr != nil || !strings.Contains(got, "personal-sentinel-note") {
		t.Fatalf("expected personal note searchable, got %q (err=%v)", got, rErr)
	}
	for _, sentinel := range []string{"sentinel-repo-mem", "sentinel-repo-note"} {
		if got, _, _ := captureRunBoth(t, sentinel, "--json"); strings.Contains(got, sentinel) {
			t.Fatalf("search unexpectedly indexed %s from .deja/: %s", sentinel, got)
		}
	}

	// Make main.go modified so deja review inspects it.
	if wErr := os.WriteFile(filepath.Join(work, "main.go"), []byte("package main\nfunc main() { println(1) }\n"), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	revOut, revErr, err := captureRunBoth(t, "review", "--json")
	if err != nil {
		t.Fatalf("review --json failed: %v (stderr=%q)", err, revErr)
	}
	for _, sentinel := range []string{"sentinel-repo-mem", "sentinel-repo-note", "sentinel-repo-live"} {
		if strings.Contains(revOut, sentinel) {
			t.Fatalf("deja review leaked %s from .deja/: %s", sentinel, revOut)
		}
	}

	// Personal cache live_rules.jsonl still pins & surfaces rules; .deja/live_rules.jsonl is ignored.
	pinExtractedLiveRule(dir, work, "s-personal", "Never edit main.go without sentinel-personal-live", "main")
	if _, err := os.Stat(filepath.Join(dir, "live_rules.jsonl")); err != nil {
		t.Fatalf("expected personal live_rules.jsonl in %s: %v", dir, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dejaDir, "live_rules.jsonl")); err != nil || strings.Contains(string(raw), "sentinel-personal-live") {
		t.Fatalf("pinExtractedLiveRule touched .deja/live_rules.jsonl: raw=%q err=%v", string(raw), err)
	}

	var hookOut bytes.Buffer
	payload, _ := json.Marshal(map[string]any{
		"session_id": "s-personal",
		"cwd":        work,
		"prompt":     "Update main.go sentinel-repo-live sentinel-personal-live behavior",
	})
	if err := runHookPromptMode(dir, bytes.NewReader(payload), &hookOut, true); err != nil {
		t.Fatalf("runHookPromptMode: %v", err)
	}
	if strings.Contains(hookOut.String(), "sentinel-repo-live") {
		t.Fatalf("hook-prompt surfaced rule from .deja/live_rules.jsonl: %s", hookOut.String())
	}
	if !strings.Contains(hookOut.String(), "sentinel-personal-live") {
		t.Fatalf("hook-prompt missed personal cache live rule: %s", hookOut.String())
	}
}

func seedPromotedNote(t *testing.T, dir, prefix, state, noteText string) {
	t.Helper()
	if dir == "" {
		dir = index.DefaultDir()
	}
	if state == "" {
		state = model.LifecycleAccepted
	}
	if err := index.Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	sess, ok, err := index.FindByPrefix(dir, prefix)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("seedPromotedNote: session %q not found in %s", prefix, dir)
	}
	if noteText == "" {
		for _, m := range sess.Messages {
			if m.Text != "" {
				noteText = m.Text
				break
			}
		}
		if noteText == "" {
			noteText = sess.Title
		}
	}
	if err := sources.AppendPromotedSourced(sess.Project, sess.Title, noteText, sess.Key(), state, nil, sess.Updated, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := index.Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func searchHits(t *testing.T, dir, q string) []search.Hit {
	t.Helper()
	o := search.Options{Query: q, All: true}
	result, err := index.SearchWithRecoveryDetailed(dir, o, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	o.Tier = result.Tier
	hits, err := search.Run(result.Sessions, o)
	if err != nil {
		t.Fatal(err)
	}
	return hits
}
