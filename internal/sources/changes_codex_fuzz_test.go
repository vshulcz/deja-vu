package sources

import (
	"reflect"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func codexPatchCall(id, patch string) map[string]any {
	return map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "custom_tool_call", "call_id": id, "input": patch,
	}}
}

func codexShellArgvCall(id string, argv ...string) map[string]any {
	cmd := make([]any, len(argv))
	for i, a := range argv {
		cmd[i] = a
	}
	return map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "local_shell_call", "call_id": id,
		"action": map[string]any{"command": cmd},
	}}
}

func codexOutput(id, out string) map[string]any {
	return map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "custom_tool_call_output", "call_id": id, "output": out,
	}}
}

func codexMeta() map[string]any {
	return map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": "/testbed"}}
}

func TestCodexChangesUnwrapsShellWrappers(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want string
		ok   bool
	}{
		{"bash", []string{"bash", "-lc", "git checkout -- app.go"}, "git checkout -- app.go", true},
		{"zsh path", []string{"/bin/zsh", "-lc", "git checkout -- app.go"}, "git checkout -- app.go", true},
		{"zsh -c", []string{"zsh", "-c", "go test ./..."}, "go test ./...", true},
		{"pwsh Command", []string{"pwsh", "-Command", "go test ./..."}, "go test ./...", true},
		{"pwsh path -c", []string{"/usr/bin/pwsh", "-c", "go test ./..."}, "go test ./...", true},
		{"powershell exe flags", []string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-Command", "go test ./..."}, "go test ./...", true},
		{"pwsh upper", []string{"PowerShell.EXE", "-NoProfile", "-COMMAND", "git restore a.go"}, "git restore a.go", true},
		{"pwsh no command flag", []string{"pwsh", "-NoProfile", "x"}, "", false},
		{"not a shell", []string{"python", "-c", "print(1)"}, "", false},
		{"no flag", []string{"zsh", "script.sh", "x"}, "", false},
		{"end of options", []string{"bash", "--", "-c", "x"}, "", false},
		{"pwsh File", []string{"pwsh", "-File", "deploy.ps1", "-Command", "migrate"}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := unwrapShellArgv(c.argv)
			if got != c.want || ok != c.ok {
				t.Fatalf("unwrapShellArgv(%q) = %q, %v; want %q, %v", c.argv, got, ok, c.want, c.ok)
			}
		})
	}
}

func TestCodexChangesZshRevert(t *testing.T) {
	p := writeTempJSONL(t, []any{
		codexMeta(),
		codexPatchCall("c1", "*** Begin Patch\n*** Update File: app.go\n@@\n-x := 1\n+x := 2\n*** End Patch"),
		codexPatchCall("c2", "*** Begin Patch\n*** Update File: keep.go\n@@\n-y := 1\n+y := 2\n*** End Patch"),
		codexShellArgvCall("r1", "/bin/zsh", "-lc", "git checkout -- app.go"),
		codexOutput("r1", "Exit code: 0"),
	})
	cs := FinalChanges(Changes(model.Session{Harness: "codex", ID: "z1", Path: p}))
	if len(cs) != 1 || cs[0].Path != "keep.go" {
		t.Fatalf("expected only keep.go after a zsh revert of app.go, got: %#v", cs)
	}
}

func TestCodexChangesPwshTestFailure(t *testing.T) {
	p := writeTempJSONL(t, []any{
		codexMeta(),
		codexPatchCall("c1", "*** Begin Patch\n*** Update File: app.go\n@@\n-x := 1\n+x := 2\n*** End Patch"),
		codexShellArgvCall("t1", "pwsh", "-Command", "go test ./..."),
		codexOutput("t1", "Exit code: 1\n--- FAIL: TestX"),
	})
	cs := FinalChanges(Changes(model.Session{Harness: "codex", ID: "z2", Path: p}))
	if len(cs) != 1 || !cs[0].TestFailed {
		t.Fatalf("expected TestFailed after a failing pwsh go test, got: %#v", cs)
	}
}

func TestCodexChangesKeepsBlankPatchLines(t *testing.T) {
	cs := parseApplyPatch("*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n-\n+two\n+\n+\n*** Add File: b.txt\n+top\n+\n*** End Patch\n")
	want := []Change{
		{Path: "a.txt", Old: "one\n", New: "two\n\n"},
		{Path: "b.txt", New: "top\n", Created: true},
	}
	if !reflect.DeepEqual(cs, want) {
		t.Fatalf("got %#v, want %#v", cs, want)
	}
}

func TestCodexChangesNoSpuriousBlankLines(t *testing.T) {
	base := "*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+two\n*** End Patch"
	want := []Change{{Path: "a.txt", Old: "one", New: "two"}}
	for _, patch := range []string{base, base + "\n", base + "\n\n", "*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+two\n\n*** End Patch\n"} {
		if got := parseApplyPatch(patch); !reflect.DeepEqual(got, want) {
			t.Fatalf("patch %q: got %#v, want %#v", patch, got, want)
		}
	}
	// A context line that is a single space is a real blank line.
	got := parseApplyPatch("*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n \n+two\n*** End Patch\n")
	if len(got) != 1 || got[0].Old != "one\n" || got[0].New != "\ntwo" {
		t.Fatalf("blank context line lost: %#v", got)
	}
}

func TestCodexChangesPureRename(t *testing.T) {
	got := parseApplyPatch("*** Begin Patch\n*** Update File: old.go\n*** Move to: new/name.go\n*** End Patch\n")
	want := []Change{{Path: "new/name.go"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	// A rename with hunks keeps one change per hunk, no extra rename entry.
	got = parseApplyPatch("*** Begin Patch\n*** Update File: old.go\n*** Move to: new.go\n@@\n-a\n+b\n*** End Patch\n")
	want = []Change{{Path: "new.go", Old: "a", New: "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	// An update with no move and no hunks stays nothing.
	if got = parseApplyPatch("*** Begin Patch\n*** Update File: old.go\n*** End Patch\n"); len(got) != 0 {
		t.Fatalf("got %#v, want none", got)
	}
}

func TestCodexChangesStrayPatchLines(t *testing.T) {
	for name, patch := range map[string]string{
		"blank and junk only":  "*** Begin Patch\n*** Update File: a.txt\n\n\njunk\n\n*** End Patch\n",
		"context only":         "*** Begin Patch\n*** Update File: a.txt\n@@\n keep\n*** End Patch\n",
		"empty move":           "*** Begin Patch\n*** Update File: a.txt\n*** Move to: \n*** End Patch\n",
		"text after end patch": "*** Begin Patch\n*** Update File: a.txt\n*** End Patch\n-x\n+y\n",
	} {
		if got := parseApplyPatch(patch); len(got) != 0 {
			t.Errorf("%s: got %#v, want none", name, got)
		}
	}
	// Junk and blanks between a hunk's lines do not leak into the text.
	got := parseApplyPatch("*** Begin Patch\n*** Update File: a.txt\n@@\n-one\njunk\n\n+two\n*** End Patch\ntrailing\n-z\n")
	want := []Change{{Path: "a.txt", Old: "one\n", New: "\ntwo"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	// A blank line before the first hunk line is not part of the hunk.
	got = parseApplyPatch("*** Begin Patch\n*** Update File: a.txt\n\n-one\n+two\n*** End Patch\n")
	want = []Change{{Path: "a.txt", Old: "one", New: "two"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func FuzzCodexChanges(f *testing.F) {
	for _, s := range []string{
		"*** Begin Patch\n*** Update File: a\n@@\n-x\n+y\n*** End Patch\n",
		"*** Begin Patch\n*** Update File: a\n*** Move to: b\n*** End Patch",
		"*** Begin Patch\n*** Add File: a\n+x\n+\n*** End Patch\n",
		"*** Begin Patch\n*** Update File: a\n@@\n \n-\n+\n\n*** End Patch\r\n",
	} {
		f.Add(s, "/bin/zsh", "-lc", "git checkout -- a")
	}
	f.Add("", "pwsh", "-Command", "go test ./...")
	f.Fuzz(func(t *testing.T, patch, bin, flag, script string) {
		got := parseApplyPatch(patch)
		if !reflect.DeepEqual(got, parseApplyPatch(patch)) {
			t.Fatal("parseApplyPatch is not deterministic")
		}
		// The newline that ends a patch is a split artifact, not a line.
		if !reflect.DeepEqual(got, parseApplyPatch(patch+"\n")) && patch != "" && patch[len(patch)-1] != '\n' && patch[len(patch)-1] != '\r' {
			t.Fatalf("a final newline changed the result for %q", patch)
		}
		for _, c := range got {
			if c.Created && c.Old != "" {
				t.Fatalf("created file with old text: %#v", c)
			}
		}
		for _, v := range []map[string]any{
			{"type": "local_shell_call", "action": map[string]any{"command": []any{bin, flag, script}}},
			{"type": "function_call", "name": "shell", "arguments": `{"command":["` + bin + `"]}`},
		} {
			_ = codexShellCommand(v)
		}
	})
}
