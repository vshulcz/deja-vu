package sources

import (
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// Claude Code on Windows runs commands through the PowerShell tool, where a
// backslash is a path separator rather than an escape.
func TestClaudePowerShellRevertAndTestFailure(t *testing.T) {
	line := func(role string, content map[string]any) map[string]any {
		return map[string]any{
			"type": role, "sessionId": "ps", "cwd": `C:\work\app`,
			"message": map[string]any{"role": role, "content": []any{content}},
		}
	}
	use := func(id, name string, input map[string]any) map[string]any {
		return line("assistant", map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
	}
	result := func(id string, isErr bool, text string) map[string]any {
		return line("user", map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": isErr, "content": text})
	}
	edit := func(id, file string) map[string]any {
		return use(id, "Edit", map[string]any{"file_path": file, "old_string": "a", "new_string": "b"})
	}
	shell := func(id, cmd string) map[string]any {
		return use(id, "PowerShell", map[string]any{"command": cmd})
	}
	p := writeTempJSONL(t, []any{
		edit("e1", `C:\work\app\src\reverted.go`), result("e1", false, "ok"),
		edit("e2", `C:\work\app\src\kept.go`), result("e2", false, "ok"),
		shell("r1", `git restore src\reverted.go`), result("r1", false, ""),
		shell("t1", "go test ./..."), result("t1", true, "--- FAIL: TestX"),
	})

	cs := FinalChanges(Changes(model.Session{Harness: "claude", ID: "ps", Path: p}))
	if len(cs) != 1 || cs[0].Path != "src/kept.go" {
		t.Fatalf("want only src/kept.go after the restore, got %#v", cs)
	}
	if !cs[0].TestFailed {
		t.Fatalf("want TestFailed after a failing go test, got %#v", cs[0])
	}
}
