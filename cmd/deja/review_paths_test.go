package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// git quotes and escapes a name like café.go unless it is asked for -z, and
// review then looked for sessions on "caf\303\251.go".
func TestReviewFindsSessionsOnNonASCIIFile(t *testing.T) {
	hermeticEnv(t)
	repo := initReviewRepo(t)
	t.Setenv("DEJA_REPO_DIR", repo)
	t.Chdir(repo)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(repo, "café.go")
	write(file, "package main\n")
	git("add", "-A")
	git("commit", "-m", "add café.go")

	at := `"sessionId":"sess-cafe-1234","cwd":"` + filepath.ToSlash(repo) + `"`
	write(filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), encodeClaudeDirForTest(repo), "sess-cafe-1234.jsonl"),
		`{"type":"user",`+at+`,"timestamp":"2026-03-14T10:00:00Z","message":{"role":"user","content":"fix the café.go connection leak"}}`+"\n"+
			`{"type":"assistant",`+at+`,"timestamp":"2026-03-14T10:01:00Z","message":{"role":"assistant","content":"closed idle connections in café.go before retry"}}`+"\n")

	check := func(name, target string, args ...string) {
		t.Helper()
		out, err := captureRun(t, append([]string{"review", "--json"}, args...)...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		var env reviewEnvelopeJSON
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if target != "" && env.Target != target {
			t.Errorf("%s: target = %q, want %q", name, env.Target, target)
		}
		if !slices.Equal(env.ChangedFiles, []string{"café.go"}) {
			t.Errorf("%s: changed_files = %q, want café.go", name, env.ChangedFiles)
		}
		if len(env.Files) != 1 || len(env.Files[0].Sessions) != 1 {
			t.Errorf("%s: files = %+v, want the session on café.go", name, env.Files)
		}
	}
	check("commit", "", "HEAD")
	check("range", "HEAD~1..HEAD", "HEAD~1..HEAD")
	write(file, "package main\n\nfunc cafe() {}\n")
	check("working tree", "working-tree")
}

func TestParsePorcelainPaths(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      []string
	}{
		{"clean", "", nil},
		{"spaces and non-ASCII", " M b c.go\x00M  café.go\x00", []string{"b c.go", "café.go"}},
		{"an arrow in the name", " M a -> b.go\x00", []string{"a -> b.go"}},
		{"a rename lists the new name", "R  new.go\x00old.go\x00 M z.go\x00", []string{"new.go", "z.go"}},
		{"a copy lists the new name", "C  copy.go\x00from.go\x00", []string{"copy.go"}},
	} {
		if got := parsePorcelainPaths(tc.out); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
