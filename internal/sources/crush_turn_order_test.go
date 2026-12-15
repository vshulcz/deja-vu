package sources

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeCrushTurnTestDB(t *testing.T, projectRoot, sqlBody string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	crushDir := filepath.Join(projectRoot, ".crush")
	if err := os.MkdirAll(crushDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(crushDir, "crush.db")
	schema := `
create table sessions (
	id text primary key,
	parent_session_id text,
	title text,
	message_count integer,
	prompt_tokens integer,
	completion_tokens integer,
	cost real,
	updated_at integer,
	created_at integer,
	summary_message_id text,
	provider text
);
create table messages (
	id text primary key,
	session_id text,
	role text,
	parts text,
	model text,
	created_at integer,
	updated_at integer,
	finished_at integer,
	provider text,
	is_summary_message integer
);
`
	cmd := exec.CommandContext(t.Context(), "sqlite3", db, schema+"\n"+sqlBody)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 seed failed: %v %s", err, out)
	}
}

func setupHermeticCrushEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	crushRoot := filepath.Join(home, "crush-data")
	if err := os.MkdirAll(crushRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CRUSH_ROOT", crushRoot)
	return crushRoot
}

func TestCrushTurnBatchToolResultOrder(t *testing.T) {
	tests := []struct {
		name       string
		parts      []any
		wantFail   string
		wantID     string
		wantPrompt string
	}{
		{
			name: "later tool_result in batch fails after earlier tool_result succeeded",
			parts: []any{
				map[string]any{
					"type": "tool_result",
					"data": map[string]any{
						"tool_call_id": "call_1",
						"name":         "bash",
						"content":      "ok\n\n<cwd>/tmp/proj</cwd>",
						"is_error":     false,
					},
				},
				map[string]any{
					"type": "tool_result",
					"data": map[string]any{
						"tool_call_id": "call_2",
						"name":         "bash",
						"content":      "build failed\nExit code 2\n\n<cwd>/tmp/proj</cwd>",
						"is_error":     true,
					},
				},
			},
			wantFail:   "build failed\nExit code 2",
			wantID:     "call_2",
			wantPrompt: "run checks",
		},
		{
			name: "later tool_result in batch succeeds after earlier tool_result failed",
			parts: []any{
				map[string]any{
					"type": "tool_result",
					"data": map[string]any{
						"tool_call_id": "call_1",
						"name":         "bash",
						"content":      "first failed\nExit code 1\n\n<cwd>/tmp/proj</cwd>",
						"is_error":     true,
					},
				},
				map[string]any{
					"type": "tool_result",
					"data": map[string]any{
						"tool_call_id": "call_2",
						"name":         "bash",
						"content":      "recovered\n\n<cwd>/tmp/proj</cwd>",
						"is_error":     false,
					},
				},
			},
			wantFail:   "",
			wantID:     "",
			wantPrompt: "run checks",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupHermeticCrushEnv(t)
			proj := filepath.Join(t.TempDir(), "proj")
			var sb strings.Builder
			sb.WriteString("insert into sessions values ('s1',null,'t',2,0,0,0.0,1784282410,1784282400,null,null);\n")
			sb.WriteString(crushInsert(t, "m1", "s1", "user", 1784282400, []any{
				map[string]any{"type": "text", "data": map[string]any{"text": "run checks"}},
			}))
			sb.WriteString(crushInsert(t, "m2", "s1", "tool", 1784282405, tc.parts))
			writeCrushTurnTestDB(t, proj, sb.String())

			got := CrushTurn(proj, "s1")
			if got.Prompt != tc.wantPrompt {
				t.Errorf("Prompt = %q, want %q", got.Prompt, tc.wantPrompt)
			}
			if got.Failure != tc.wantFail {
				t.Errorf("Failure = %q, want %q", got.Failure, tc.wantFail)
			}
			if got.FailureID != tc.wantID {
				t.Errorf("FailureID = %q, want %q", got.FailureID, tc.wantID)
			}
		})
	}
}

func TestCrushTurnUnregisteredParentDBWalk(t *testing.T) {
	setupHermeticCrushEnv(t)

	repoRoot := filepath.Join(t.TempDir(), "repo")
	nestedCWD := filepath.Join(repoRoot, "internal", "pkg", "sub")
	if err := os.MkdirAll(nestedCWD, 0o755); err != nil {
		t.Fatal(err)
	}

	var sb strings.Builder
	sb.WriteString("insert into sessions values ('s-walk',null,'t',2,0,0,0.0,1784282410,1784282400,null,null);\n")
	sb.WriteString(crushInsert(t, "m1", "s-walk", "user", 1784282400, []any{
		map[string]any{"type": "text", "data": map[string]any{"text": "fix nested lookup"}},
	}))
	sb.WriteString(crushInsert(t, "m2", "s-walk", "tool", 1784282405, []any{
		map[string]any{
			"type": "tool_result",
			"data": map[string]any{
				"tool_call_id": "call_walk",
				"name":         "bash",
				"content":      "test err\nExit code 1\n\n<cwd>" + repoRoot + "</cwd>",
				"is_error":     true,
			},
		},
	}))
	writeCrushTurnTestDB(t, repoRoot, sb.String())

	got := CrushTurn(nestedCWD, "s-walk")
	if got.Prompt != "fix nested lookup" {
		t.Errorf("Prompt = %q, want %q", got.Prompt, "fix nested lookup")
	}
	if got.Failure != "test err\nExit code 1" || got.FailureID != "call_walk" {
		t.Errorf("Failure/ID = (%q, %q), want (%q, %q)", got.Failure, got.FailureID, "test err\nExit code 1", "call_walk")
	}

	// Non-existent path exercises canonicalCrushPath fallback and root walk termination.
	missing := filepath.Join(t.TempDir(), "does-not-exist", "nested")
	if empty := CrushTurn(missing, "s-walk"); empty != (CrushTurnState{}) {
		t.Errorf("expected empty CrushTurnState for missing dir, got %+v", empty)
	}
}

func TestCrushTurnSymlinkAndUncleanedProjectRoots(t *testing.T) {
	t.Run("uncleaned project paths compare cleaned lengths", func(t *testing.T) {
		crushRoot := setupHermeticCrushEnv(t)

		base := t.TempDir()
		outerProj := filepath.Join(base, "workspace")
		innerProj := filepath.Join(outerProj, "app")
		unrelatedProj := filepath.Join(base, "other")
		nestedCWD := filepath.Join(innerProj, "pkg")
		if err := os.MkdirAll(nestedCWD, 0o755); err != nil {
			t.Fatal(err)
		}

		var sb strings.Builder
		sb.WriteString("insert into sessions values ('s-clean',null,'t',1,0,0,0.0,1784282410,1784282400,null,null);\n")
		sb.WriteString(crushInsert(t, "m1", "s-clean", "user", 1784282400, []any{
			map[string]any{"type": "text", "data": map[string]any{"text": "inner cleaned match"}},
		}))
		writeCrushTurnTestDB(t, outerProj, "insert into sessions values ('s-clean',null,'t',0,0,0,0.0,1,1,null,null);")
		writeCrushTurnTestDB(t, innerProj, sb.String())

		sep := string(filepath.Separator)
		uncleanedOuter := outerProj + sep + "." + sep + "." + sep + "." + sep + "." + sep
		doc := map[string]any{
			"projects": []any{
				map[string]any{"path": ""},
				map[string]any{"path": unrelatedProj},
				map[string]any{"path": uncleanedOuter},
				map[string]any{"path": innerProj + sep},
			},
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(crushRoot, "projects.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}

		got := CrushTurn(nestedCWD, "s-clean")
		if got.Prompt != "inner cleaned match" {
			t.Errorf("Prompt = %q, want %q", got.Prompt, "inner cleaned match")
		}
	})

	t.Run("symlinked project roots resolve before comparison", func(t *testing.T) {
		crushRoot := setupHermeticCrushEnv(t)

		base := t.TempDir()
		realRoot := filepath.Join(base, "very-long-real-root-directory")
		linkRoot := filepath.Join(base, "l")
		if err := os.MkdirAll(realRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realRoot, linkRoot); err != nil {
			t.Skipf("symlinks unavailable on this platform: %v", err)
		}

		outerProj := filepath.Join(realRoot, "workspace")
		innerProj := filepath.Join(outerProj, "app")
		nestedCWD := filepath.Join(linkRoot, "workspace", "app", "pkg")
		if err := os.MkdirAll(nestedCWD, 0o755); err != nil {
			t.Fatal(err)
		}

		var sb strings.Builder
		sb.WriteString("insert into sessions values ('s-sym',null,'t',1,0,0,0.0,1784282410,1784282400,null,null);\n")
		sb.WriteString(crushInsert(t, "m1", "s-sym", "user", 1784282400, []any{
			map[string]any{"type": "text", "data": map[string]any{"text": "inner symlink match"}},
		}))
		writeCrushTurnTestDB(t, outerProj, "insert into sessions values ('s-sym',null,'t',0,0,0,0.0,1,1,null,null);")
		writeCrushTurnTestDB(t, innerProj, sb.String())

		sep := string(filepath.Separator)
		uncleanedOuter := outerProj + sep + "." + sep + "." + sep
		symlinkInner := filepath.Join(linkRoot, "workspace", "app") + sep
		doc := map[string]any{
			"projects": []any{
				map[string]any{"path": uncleanedOuter},
				map[string]any{"path": symlinkInner},
			},
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(crushRoot, "projects.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}

		got := CrushTurn(nestedCWD, "s-sym")
		if got.Prompt != "inner symlink match" {
			t.Errorf("Prompt = %q, want %q", got.Prompt, "inner symlink match")
		}
	})
}
