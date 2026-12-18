package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression test for failing-test SUT target resolution in the post-tool hook:
// a bare call to a local closure (read()) or a method call on a local value
// (out.String()) must not resolve to unrelated repo methods (stampReader.Read,
// boundedBuffer.String) via case-insensitive bare-name matching, while a direct
// call to a repo function (PlainHelper()) must still resolve to that function.
func TestHookToolAfterFailingTestTargetIgnoresUnrelatedMethods(t *testing.T) {
	const demoSrc = `package demo

type stampReader struct{}

func (r *stampReader) Read(p []byte) (int, error) {
	return 0, nil
}

type boundedBuffer struct{}

func (b *boundedBuffer) String() string {
	return ""
}

func InstallThing(target string, dryRun bool) (string, error) {
	return target, nil
}

func PlainHelper() string {
	return "ok"
}
`

	cases := []struct {
		name      string
		testSrc   string
		goTestOut string
		want      []string
		forbid    []string
	}{
		{
			name: "local_closure_below_sut_targets_sut",
			testSrc: `package demo

import "testing"

func TestInstallClosure(t *testing.T) {
	read := func() string { return "actual" }
	res, err := InstallThing("codex", false)
	got := read()
	if err != nil || got != res {
		t.Fatalf("got %q (err=%v), want %q", got, err, res)
	}
}
`,
			goTestOut: "--- FAIL: TestInstallClosure (0.00s)\n    demo_test.go:10: got \"actual\" (err=<nil>), want \"codex\"\nFAIL\n",
			want: []string{
				"failing test line — demo/demo_test.go:10 (TestInstallClosure):",
				"| target: demo/demo.go:15:",
				"func InstallThing(",
			},
			forbid: []string{
				"stampReader",
				") Read(",
			},
		},
		{
			name: "local_buffer_string_does_not_target_unrelated_method",
			testSrc: `package demo

import (
	"bytes"
	"testing"
)

func TestBufferString(t *testing.T) {
	var out bytes.Buffer
	out.WriteString("actual")
	got := out.String()
	if got != "want" {
		t.Fatalf("got %q, want %q", got, "want")
	}
}
`,
			goTestOut: "--- FAIL: TestBufferString (0.00s)\n    demo_test.go:13: got \"actual\", want \"want\"\nFAIL\n",
			want: []string{
				"failing test line — demo/demo_test.go:13 (TestBufferString):",
			},
			forbid: []string{
				"boundedBuffer",
				") String(",
			},
		},
		{
			name: "direct_repo_function_call_targets_function",
			testSrc: `package demo

import "testing"

func TestPlainHelper(t *testing.T) {
	_ = PlainHelper()
	t.Fatalf("unexpected result")
}
`,
			goTestOut: "--- FAIL: TestPlainHelper (0.00s)\n    demo_test.go:7: unexpected result\nFAIL\n",
			want: []string{
				"failing test line — demo/demo_test.go:7 (TestPlainHelper):",
				"| target: demo/demo.go:19:",
				"func PlainHelper()",
			},
			forbid: []string{
				"stampReader",
				"boundedBuffer",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			t.Setenv("DEJA_RECALL", "")
			t.Setenv("DEJA_NO_SOURCE_HINTS", "")

			coldDir := filepath.Join(tmp, "cold-index")
			t.Setenv("DEJA_INDEX_DIR", coldDir)
			prevDir := getActiveDejaDir()
			setActiveDejaDir(coldDir)
			t.Cleanup(func() { setActiveDejaDir(prevDir) })

			repo := filepath.Join(tmp, "repo")
			t.Cleanup(func() {
				repoSymbolMapCache.Delete(repo)
				orientTreeCache.Delete(repo)
			})

			files := map[string]string{
				filepath.Join(repo, ".git", "HEAD"):         "ref: refs/heads/main\n",
				filepath.Join(repo, "go.mod"):               "module example.com/demo\n\ngo 1.22\n",
				filepath.Join(repo, "demo", "demo.go"):      demoSrc,
				filepath.Join(repo, "demo", "demo_test.go"): tc.testSrc,
			}
			for p, content := range files {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			raw, err := json.Marshal(map[string]any{
				"hook_event_name": "PostToolUse",
				"tool_name":       "Bash",
				"cwd":             repo,
				"session_id":      "sess-" + tc.name,
				"tool_input":      map[string]any{"command": "go test ./demo"},
				"tool_response":   map[string]any{"stdout": tc.goTestOut, "stderr": "", "interrupted": false},
			})
			if err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			if err := runHookToolAfter(coldDir, bytes.NewReader(raw), &out); err != nil {
				t.Fatal(err)
			}
			if out.Len() == 0 {
				t.Fatalf("expected hook output for failing go test, got empty output")
			}

			var resp sessionStartHookResponse
			if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
				t.Fatalf("undecodable hook response %q: %v", out.String(), err)
			}
			got := resp.HookSpecificOutput.AdditionalContext

			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("hook context missing %q\ngot: %s", want, got)
				}
			}
			for _, forbid := range tc.forbid {
				if strings.Contains(got, forbid) {
					t.Errorf("hook context must not contain %q\ngot: %s", forbid, got)
				}
			}
		})
	}
}
