package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInstallScriptHardening(t *testing.T) {
	t.Parallel()

	scriptPath := filepath.Join("..", "..", "install.sh")
	data, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	src := string(data)

	cmd := exec.CommandContext(context.Background(), "sh", "-n", scriptPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sh -n install.sh failed: %v\n%s", err, out)
	}

	// Tag discovery must try the unauthenticated HTTPS redirect first before hitting the rate-limited API.
	redirectIdx := strings.Index(src, "url_effective")
	apiIdx := strings.Index(src, "api.github.com/repos/$repo/releases/latest")
	if redirectIdx < 0 {
		t.Fatalf("install.sh must resolve latest release tag via redirect url_effective before API fallback")
	}
	if apiIdx < 0 {
		t.Fatalf("install.sh must keep API fallback when redirect resolution does not yield a tag")
	}
	if redirectIdx > apiIdx {
		t.Fatalf("install.sh checks GitHub API (offset %d) before redirect url_effective (offset %d)", apiIdx, redirectIdx)
	}

	if strings.Contains(src, `$PWD/.deja-vu-install.$$`) {
		t.Fatalf("install.sh must not stage temp files under $PWD")
	}
	if !strings.Contains(src, "mktemp -d") {
		t.Fatalf("install.sh must create staging directory with mktemp -d")
	}
	hasQuotedPathExport := strings.Contains(src, `export PATH=\"$escaped_dest:\$PATH\"`) ||
		strings.Contains(src, `export PATH=\"$dest_dir:\$PATH\"`) ||
		strings.Contains(src, `'export PATH="'"$dest_dir"':$PATH"'`)
	if strings.Contains(src, "export PATH=$dest_dir:") || strings.Contains(src, "export PATH=$escaped_dest:") || !hasQuotedPathExport {
		t.Fatalf(`install.sh must double-quote "$dest_dir:$PATH" when writing shell profile PATH export`)
	}
}

func extractActionStepRunScript(t *testing.T, actionSrc, stepID string) string {
	t.Helper()

	marker := "id: " + stepID
	idx := strings.Index(actionSrc, marker)
	if idx < 0 {
		t.Fatalf("action.yml missing %q step", marker)
	}
	rest := actionSrc[idx:]
	lines := strings.Split(rest, "\n")

	runLineIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "run: |" {
			runLineIdx = i
			break
		}
	}
	if runLineIdx < 0 {
		t.Fatalf("step %q has no multiline run: | block", stepID)
	}

	var scriptLines []string
	bodyIndent := ""
	for _, line := range lines[runLineIdx+1:] {
		if strings.TrimSpace(line) == "" {
			if bodyIndent != "" {
				scriptLines = append(scriptLines, "")
			}
			continue
		}
		trimmed := strings.TrimLeft(line, " ")
		indent := line[:len(line)-len(trimmed)]
		if bodyIndent == "" {
			bodyIndent = indent
		} else if len(indent) < len(bodyIndent) {
			break
		}
		scriptLines = append(scriptLines, strings.TrimPrefix(line, bodyIndent))
	}
	if len(scriptLines) == 0 {
		t.Fatalf("step %q run block is empty", stepID)
	}
	return strings.Join(scriptLines, "\n")
}

func TestActionManifestRunArgsParsing(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "action.yml"))
	if err != nil {
		t.Fatalf("read action.yml: %v", err)
	}
	src := string(raw)
	runScript := extractActionStepRunScript(t, src, "run")

	if strings.Contains(runScript, "eval ") || strings.Contains(runScript, "\neval") {
		t.Fatalf("action.yml run script must not use eval")
	}

	tmpDir := t.TempDir()
	stubBin := filepath.Join(tmpDir, "deja")
	stubSrc := "#!/usr/bin/env bash\nif [ \"$#\" -gt 0 ]; then\n  printf '%s\\0' \"$@\" > \"$STUB_ARGV_OUT\"\nelse\n  : > \"$STUB_ARGV_OUT\"\nfi\n"
	if err := os.WriteFile(stubBin, []byte(stubSrc), 0o755); err != nil {
		t.Fatalf("write stub binary: %v", err)
	}
	for _, bait := range []string{"a.go", "b.go", "xfoo"} {
		if err := os.WriteFile(filepath.Join(tmpDir, bait), []byte("bait\n"), 0o644); err != nil {
			t.Fatalf("write glob bait %s: %v", bait, err)
		}
	}

	runCase := func(t *testing.T, inputArgs string, wantErr bool, wantArgv []string) {
		t.Helper()
		outFile := filepath.Join(t.TempDir(), "argv.bin")
		cmd := exec.CommandContext(context.Background(), "bash", "-c", runScript)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(),
			"BIN_PATH="+stubBin,
			"INPUT_ARGS="+inputArgs,
			"STUB_ARGV_OUT="+outFile,
		)
		out, err := cmd.CombinedOutput()
		if wantErr {
			if err == nil {
				t.Fatalf("expected non-zero exit for %q, got success", inputArgs)
			}
			if _, statErr := os.Stat(outFile); statErr == nil {
				t.Fatalf("stub binary must not execute on invalid args %q", inputArgs)
			}
			return
		}
		if err != nil {
			t.Fatalf("bash failed for %q: %v\n%s", inputArgs, err, out)
		}
		rawOut, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read stub argv output for %q: %v", inputArgs, err)
		}
		var got []string
		if len(rawOut) > 0 {
			parts := bytes.Split(bytes.TrimSuffix(rawOut, []byte{0}), []byte{0})
			got = make([]string, len(parts))
			for i, p := range parts {
				got[i] = string(p)
			}
		} else {
			got = []string{}
		}
		if !reflect.DeepEqual(got, wantArgv) {
			t.Fatalf("args %q: got %#v, want %#v", inputArgs, got, wantArgv)
		}
	}

	cases := []struct {
		name      string
		inputArgs string
		wantErr   bool
		wantArgv  []string
	}{
		{name: "empty", inputArgs: "", wantArgv: []string{}},
		{name: "whitespace_only", inputArgs: "   \t  ", wantArgv: []string{}},
		{name: "plain_tokens", inputArgs: "recall   foo bar\tbaz", wantArgv: []string{"recall", "foo", "bar", "baz"}},
		{name: "double_quotes_and_apostrophe", inputArgs: `recall --q "hello world" --note "it's ok"`, wantArgv: []string{"recall", "--q", "hello world", "--note", "it's ok"}},
		{name: "single_quotes_literal", inputArgs: `recall 'a b \n $(uname)'`, wantArgv: []string{"recall", `a b \n $(uname)`}},
		{name: "empty_quoted_tokens", inputArgs: `"" '' ok`, wantArgv: []string{"", "", "ok"}},
		{name: "escapes", inputArgs: `foo\ bar "a\"b\\c" 'raw\'`, wantArgv: []string{"foo bar", `a"b\c`, `raw\`}},
		{name: "globs_unexpanded", inputArgs: `*.go ?foo [ab]`, wantArgv: []string{"*.go", "?foo", "[ab]"}},
		{name: "command_subst_literal", inputArgs: `"$(uname)" $(id) ` + "`id`", wantArgv: []string{"$(uname)", "$(id)", "`id`"}},
		{name: "adjacent_segments", inputArgs: `pre"mid space"'end'`, wantArgv: []string{"premid spaceend"}},
		{name: "unclosed_double_quote", inputArgs: `recall "unclosed`, wantErr: true},
		{name: "unclosed_single_quote", inputArgs: `recall 'unclosed`, wantErr: true},
		{name: "dangling_backslash", inputArgs: `recall trailing\`, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, tc.inputArgs, tc.wantErr, tc.wantArgv)
		})
	}
}
