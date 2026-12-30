package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Two successful edits in one session, alpha to beta and then beta to gamma,
// leave two spans to recover, and an edit with no old_string leaves none: it
// must not show up as a blank entry or shift the span numbers (#6787).
func TestRestoreRepeatedEditsInOneSession(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(work, "main.go")
	if err := os.WriteFile(file, []byte("package main\n\nconst greek = \"gamma\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	edit := func(minute int, id, input string) string {
		return fmt.Sprintf(`{"type":"assistant","sessionId":"claude-greek","cwd":%s,"timestamp":"2026-03-04T05:%02d:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Edit","input":%s}]}}`,
			quote(work), minute, id, input)
	}
	result := func(minute int, id string) string {
		return fmt.Sprintf(`{"type":"user","sessionId":"claude-greek","cwd":%s,"timestamp":"2026-03-04T05:%02d:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"The file has been updated."}]}}`,
			quote(work), minute, id)
	}
	lines := []string{
		fmt.Sprintf(`{"type":"user","sessionId":"claude-greek","cwd":%s,"timestamp":"2026-03-04T05:00:00Z","message":{"role":"user","content":"walk the constant through the alphabet"}}`, quote(work)),
		edit(1, "toolu_alpha", fmt.Sprintf(`{"file_path":%s,"old_string":"const greek = \"alpha\"","new_string":"const greek = \"beta\""}`, quote(file))),
		result(1, "toolu_alpha"),
		edit(2, "toolu_beta", fmt.Sprintf(`{"file_path":%s,"old_string":"const greek = \"beta\"","new_string":"const greek = \"gamma\""}`, quote(file))),
		result(2, "toolu_beta"),
		edit(3, "toolu_empty", fmt.Sprintf(`{"file_path":%s,"new_string":"// no old_string"}`, quote(file))),
		result(3, "toolu_empty"),
	}
	writeClaudeFixture(t, filepath.Join(tmp, "claude", "project", "claude-greek.jsonl"), "claude-greek", lines)

	out, err := captureRun(t, "restore", "main.go", "--all")
	if err != nil {
		t.Fatalf("restore --all: %v\n%s", err, out)
	}
	if !strings.Contains(out, "2 replaced spans recorded for main.go") {
		t.Fatalf("want two spans listed:\n%s", out)
	}
	var rows []string
	for l := range strings.SplitSeq(out, "\n") {
		// A span row starts with its number, the one --span takes.
		if f := strings.Fields(l); strings.HasPrefix(l, "  ") && len(f) > 0 && f[0] == strconv.Itoa(len(rows)+1) {
			rows = append(rows, l)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 span rows, got %d:\n%s", len(rows), out)
	}
	// Newest first: span 1 is what the second edit replaced.
	for i, want := range []string{`const greek = "beta"`, `const greek = "alpha"`} {
		if !strings.Contains(rows[i], want) {
			t.Errorf("row %d = %q, want the span %q", i+1, rows[i], want)
		}
		if strings.Contains(rows[i], " 0 B") {
			t.Errorf("row %d is a blank span: %q", i+1, rows[i])
		}
	}

	for _, tc := range []struct {
		span string
		want string
	}{
		{"1", `const greek = "beta"`},
		{"2", `const greek = "alpha"`},
	} {
		dest := filepath.Join(tmp, "span-"+tc.span+".txt")
		if msg, runErr := captureRun(t, "restore", "main.go", "--span", tc.span, "-o", dest); runErr != nil {
			t.Fatalf("restore --span %s: %v\n%s", tc.span, runErr, msg)
		}
		got, readErr := os.ReadFile(dest)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(got) != tc.want {
			t.Errorf("span %s exported %q, want %q", tc.span, got, tc.want)
		}
	}
	if _, err = captureRun(t, "restore", "main.go", "--span", "3"); err == nil || !strings.Contains(err.Error(), "span 3 of 2") {
		t.Errorf("--span 3 with two spans: %v", err)
	}

	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "package main\n\nconst greek = \"gamma\"\n" {
		t.Errorf("restore changed the working file: %q", got)
	}
}

// A path typed with "." or ".." in it names the same file as the plain one. The
// listing used to say that nothing was recorded for it.
func TestRestoreResolvesDotsInThePath(t *testing.T) {
	tmp := hermeticEnv(t)
	pkg := filepath.Join(tmp, "work", "api", "pkg")
	other := filepath.Join(tmp, "work", "web", "pkg")
	for _, d := range []string{pkg, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	lines := make([]string, 0, 4)
	for i, file := range []string{filepath.Join(pkg, "pool.go"), filepath.Join(other, "pool.go")} {
		input, err := json.Marshal(map[string]string{
			"file_path": file, "old_string": fmt.Sprintf("const size = %d", i+1), "new_string": "const size = 9",
		})
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("toolu_%d", i)
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","sessionId":"claude-dots","timestamp":"2026-03-04T05:0%d:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Edit","input":%s}]}}`, i, id, input),
			fmt.Sprintf(`{"type":"user","sessionId":"claude-dots","timestamp":"2026-03-04T05:0%d:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"The file has been updated."}]}}`, i, id))
	}
	writeClaudeFixture(t, filepath.Join(tmp, "claude", "project", "claude-dots.jsonl"), "claude-dots", lines)

	const api, web = "const size = 1", "const size = 2"
	for _, c := range []struct {
		dir, path string
		want      []string
	}{
		{filepath.Dir(pkg), "./pkg/pool.go", []string{api, web}},
		{filepath.Dir(pkg), "pkg/../pkg/pool.go", []string{api, web}},
		// These climb out of the working directory, so they name one file.
		{pkg, "../pkg/pool.go", []string{api}},
		{pkg, "../../web/pkg/pool.go", []string{web}},
		{pkg, "../pool.go", nil},
	} {
		t.Run(c.path, func(t *testing.T) {
			t.Chdir(c.dir)
			out, err := captureRun(t, "restore", filepath.FromSlash(c.path))
			if err != nil {
				t.Fatalf("restore: %v\n%s", err, out)
			}
			for _, span := range []string{api, web} {
				if got, want := strings.Contains(out, span), slices.Contains(c.want, span); got != want {
					t.Errorf("lists %q = %v, want %v:\n%s", span, got, want, out)
				}
			}
		})
	}
}
