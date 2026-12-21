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

func TestHookToolAfterFailingTestTargetDeclarations(t *testing.T) {
	const install = "package demo\n\nfunc InstallThing(target string, uninstall bool) (int, error) { return 0, nil }"
	const wantGo = "demo/demo.go:3: func InstallThing(target string, uninstall bool) (int, error)"
	const ts = "export function installThing() {}"
	const wantTS = "web/demo.ts:1: export function installThing()"
	for _, tc := range []struct{ name, test, src, file, decl, want string }{
		{"crate", "tests/demo_test.rs", "crate::install_thing()", "src/lib.rs", "pub fn install_thing() {}", "src/lib.rs:1: pub fn install_thing()"},
		{"super", "tests.rs", "#[cfg(test)]\nmod tests {\n    fn test_install() {\n        super::install_thing();\n    }\n}", "src/lib.rs", "pub fn install_thing() {}", "src/lib.rs:1: pub fn install_thing()"},
		{"py_alias", "test_demo.py", "import demo as api\napi.install_thing()", "demo.py", "def install_thing(): pass", "demo.py:1: def install_thing(): pass"},
		{"nested_go", "backend/demo_test.go", "package demo_test\nimport \"example.org/api\"\ndemo.InstallThing()", "backend/demo.go", install, "backend/" + strings.TrimPrefix(wantGo, "demo/")},
		{"combined_ts", "web/demo.test.ts", "import api, { other } from './demo'\napi.installThing()", "web/demo.ts", ts, wantTS},
		{"raw_impl", "tests.rs", "read()", "reader.rs", "impl Reader {\n    fn helper() { let _ = r#\"a \"}\" b\"#; }\n    pub fn read() {}\n}", ""},
		{"raw_free", "tests.rs", "install_thing()", "src/lib.rs", "fn helper() { let _ = r#\"a \"{\" b\"#; }\npub fn install_thing() {}", "src/lib.rs:2: pub fn install_thing()"},
		{"root_go", "demo_test.go", "package demo_test\nimport \"example.org/demo\"\ndemo.InstallThing()", "demo.go", install, strings.TrimPrefix(wantGo, "demo/")},
		{"v2", "demo_test.go", "package demo_test\nimport \"example.org/demo/v2\"\ndemo.InstallThing()", "demo.go", install, strings.TrimPrefix(wantGo, "demo/")},
		{"if_method", "test_reader.py", "read()", "reader.py", "class Reader:\n    if True:\n        def read(self, n: int): pass", ""},
		{"docstring", "test_reader.py", "read()", "reader.py", "class Reader:\n    \"\"\"\nReader docs.\n    \"\"\"\n    def read(self, n: int): pass", ""},
		{"py_self", "test_reader.py", "read()", "reader.py", "def read(self, n: int): pass", ""},
		{"py_cls", "test_reader.py", "read()", "reader.py", "async def read(cls): pass", ""},
		{"nested_js", "demo.test.js", "read()", "demo.js", "export function outer() {\n  function read() {}\n}", ""},
		{"where_impl", "tests.rs", "read()", "reader.rs", "impl<T> Reader<T>\nwhere\n    T: Copy,\n{\n    pub fn read() {}\n}", ""},
		{"where_trait", "tests.rs", "read()", "reader.rs", "pub trait Reader\nwhere\n    Self: Sized,\n{\n    fn read();\n}", ""},
		{"py_member", "demo_test.go", "package demo\nout.String()", "out.py", "class out:\n    def String(self): pass", ""},
		{"ts_field", "demo_test.go", "package demo\nout.String()", "out.ts", "export interface out {\n    String: string;\n}", ""},
		{"go_field", "demo_test.go", "package demo\nReader.Read()", "demo.go", "package demo\ntype Reader struct {\n    Read int\n}", ""},
		{"rust_field", "tests.rs", "Reader::read()", "reader.rs", "pub struct Reader {\n    pub read: usize,\n}", ""},
		{"local_mod", "tests.rs", "read()", "reader.rs", "fn outer() {\n    mod inner {\n        pub fn read() {}\n    }\n}", ""},
		{"nested_mods", "tests.rs", "read()", "reader.rs", "mod outer {\n    mod inner {\n        pub fn read() {}\n    }\n}", "reader.rs:3: pub fn read()"},
		{"brace_char", "tests.rs", "read()", "reader.rs", "impl Reader {\n    fn open(&self) -> char { '}' }\n    pub fn read() {}\n}", ""},
		{"brace_string", "tests.rs", "read()", "reader.rs", "impl Reader {\n    fn open() { println!(\"}\"); }\n    pub fn read() {}\n}", ""},
		{"nested_rs", "tests.rs", "read()", "reader.rs", "fn outer() {\n    fn read() {}\n}", ""},
		{"rust_module", "tests/demo_test.rs", "demo::install_thing()", "src/demo.rs", "pub fn install_thing() {}", "src/demo.rs:1: pub fn install_thing()"},
		{"rust_mod_rs", "tests/demo_test.rs", "demo::install_thing()", "src/demo/mod.rs", "pub fn install_thing() {}", "src/demo/mod.rs:1: pub fn install_thing()"},
		{"require_const", "demo.test.js", "const demo = require('./demo')\ndemo.installThing()", "demo.js", "function installThing() {}", "demo.js:1: function installThing()"},
		{"require_let", "demo.test.js", "let demo = require(\"./demo\"); // sut\ndemo.installThing()", "demo.js", "function installThing() {}", "demo.js:1: function installThing()"},
		{"require_var", "demo.test.js", "var demo=require('./demo') // sut\ndemo.installThing()", "demo.js", "function installThing() {}", "demo.js:1: function installThing()"},
		{"ts_comment", "web/demo.test.ts", "import * as api from './demo'; // sut\napi.installThing()", "web/demo.ts", ts, wantTS},
		{"go", "demo/demo_test.go", "package demo_test\nimport \"example.org/demo\"\nfunc TestX(){ demo.InstallThing(\"codex\", false) }", "demo/demo.go", install, wantGo},
		{"alias", "demo/demo_test.go", "package demo_test\nimport (\n d \"example.org/demo\"\n)\nfunc TestX(){ d.InstallThing(\"codex\", false) }", "demo/demo.go", install, wantGo},
		{"namespace", "web/demo.test.ts", "import * as api from './demo';\napi.installThing()", "web/demo.ts", ts, wantTS},
		{"default", "web/demo.test.ts", "import api from './demo';\napi.installThing()", "web/demo.ts", ts, wantTS},
		{"instance", "test_reader.py", "read()", "reader.py", "class Reader:\n    def read(self, n: int): pass", ""},
		{"classmethod", "test_reader.py", "read()", "reader.py", "class Reader:\n    @classmethod\n    def read(cls): pass", ""},
		{"static", "test_reader.py", "read()", "reader.py", "class Reader:\n    @staticmethod\n    def read(): pass", ""},
		{"nested", "test_reader.py", "read()", "reader.py", "def outer():\n    def read(): pass", ""},
		{"receiver", "tests.rs", "read()", "reader.rs", "struct Reader;\nimpl Reader {\n    pub fn read(&self) {}\n}", ""},
		{"associated", "tests.rs", "read()", "reader.rs", "impl Reader {\n    pub fn read() {}\n}", ""},
		{"trait_fn", "tests.rs", "read()", "reader.rs", "trait Reader {\n    fn read();\n}", ""},
		{"module", "tests.rs", "read()", "reader.rs", "mod reader {\n    pub fn read() {}\n}", "reader.rs:2: pub fn read()"},
		{"type", "demo_test.go", "read()", "demo.go", "package demo\ntype read struct{}", ""},
		{"trait", "tests.rs", "read()", "reader.rs", "trait read {}", ""},
		{"struct", "tests.rs", "read()", "reader.rs", "struct read {}", ""},
		{"enum", "tests.rs", "read()", "reader.rs", "enum read {}", ""},
		{"class", "test_reader.py", "read()", "reader.py", "class read: pass", ""},
		{"interface", "demo.test.ts", "read()", "demo.ts", "export interface read {}", ""},
		{"buffer", "demo_test.go", "package demo\nout.String()", "out.py", "def String(): pass", ""},
		{"wildcard", "demo.test.ts", "local.installThing()", "demo.ts", "class Other {\n  installThing() {}\n}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			t.Setenv("CODEX_HOME", filepath.Join(tmp, "codex"))
			t.Setenv("DEJA_NO_SOURCE_HINTS", "")
			t.Setenv("DEJA_RECALL", "")
			t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "cold"))
			repo := filepath.Join(tmp, "repo")
			t.Cleanup(func() { repoSymbolMapCache.Delete(repo); orientTreeCache.Delete(repo) })
			files := map[string]string{".git/HEAD": "ref: refs/heads/main\n", tc.test: tc.src, tc.file: tc.decl}
			if tc.name == "nested_go" {
				files["backend/go.mod"] = "module example.org/api\n"
			}
			if tc.file == "demo.go" && tc.decl == install {
				files["go.mod"] = "module example.org/demo\n"
				if tc.name == "v2" {
					files["go.mod"] = "module example.org/demo/v2\n"
				}
			}
			for rel, src := range files {
				p := filepath.Join(repo, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(src), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got := resolveFailingTargetSnippet(repo, hookRepoTree("", repo), failingTestTarget{filePart: tc.test, lineNo: strings.Count(tc.src, "\n") + 1})
			_, target, _ := strings.Cut(got, " | target: ")
			if got == "" || target != tc.want {
				t.Errorf("got %q, want target %q", got, tc.want)
			}
		})
	}
}
