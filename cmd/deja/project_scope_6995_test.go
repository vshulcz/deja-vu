package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestProjectScopeAndHandoffParity6995(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	writeSession := func(folder, id, cwd, t0, t1, userText, assistantText, filePath, cmdText string) {
		t.Helper()
		dir := filepath.Join(claudeRoot, folder)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		lines := []map[string]any{
			{
				"type":      "user",
				"sessionId": id,
				"cwd":       cwd,
				"timestamp": t0,
				"message":   map[string]any{"role": "user", "content": userText},
			},
			{
				"type":      "assistant",
				"sessionId": id,
				"cwd":       cwd,
				"timestamp": t1,
				"message": map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "text", "text": assistantText},
						map[string]any{"type": "tool_use", "id": "tu-edit-" + id, "name": "Edit", "input": map[string]any{"file_path": filePath, "old_string": "a", "new_string": "b"}},
						map[string]any{"type": "tool_use", "id": "tu-bash-" + id, "name": "Bash", "input": map[string]any{"command": cmdText}},
					},
				},
			},
		}
		var buf strings.Builder
		for _, ln := range lines {
			b, err := json.Marshal(ln)
			if err != nil {
				t.Fatal(err)
			}
			buf.Write(b)
			buf.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(buf.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeSession(
		"C--work-team-a-atlas",
		"sess-atlas-a",
		`C:\work\team-a\atlas`,
		"2026-12-10T10:00:00Z",
		"2026-12-10T10:01:00Z",
		"Should we stay on SQLite or migrate?",
		"Decision: migrate the production store from SQLite to PostgreSQL.",
		`C:\work\team-a\atlas\db\postgres.go`,
		"go test ./...",
	)
	writeSession(
		"C--work-team-a-atlas-demo",
		"sess-atlas-demo",
		`C:\work\team-a\atlas-demo`,
		"2026-12-11T10:00:00Z",
		"2026-12-11T10:01:00Z",
		"Set up the SQLite demo database.",
		"Decision: keep SQLite for the standalone demo.",
		`C:\work\team-a\atlas-demo\demo\sqlite.go`,
		"go test ./demo",
	)
	writeSession(
		"C--work-team-b-atlas",
		"sess-atlas-b",
		`C:\work\team-b\atlas`,
		"2026-12-12T10:00:00Z",
		"2026-12-12T10:01:00Z",
		"Compare SQLite and DuckDB for analytics.",
		"Decision: use DuckDB for analytics queries.",
		`C:\work\team-b\atlas\analytics\duckdb.go`,
		"go test ./analytics",
	)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	mustRun := func(args ...string) string {
		t.Helper()
		out, err := captureRun(t, args...)
		if err != nil {
			t.Fatalf("deja %s failed: %v\nstdout: %s", strings.Join(args, " "), err, out)
		}
		return out
	}

	// 1. Qualified name and Windows path select ONLY sess-atlas-a across search, recall, and last.
	for _, project := range []string{"team-a/atlas", `C:\work\team-a\atlas`} {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"search", []string{"search", "SQLite", "--project", project, "--json"}},
			{"recall", []string{"recall", "SQLite", "--project", project}},
			{"last", []string{"last", "10", "--project", project, "--json"}},
		} {
			out := mustRun(tc.args...)
			if !strings.Contains(out, "sess-atlas-a") {
				t.Errorf("%s --project %q missed sess-atlas-a:\n%s", tc.name, project, out)
			}
			if strings.Contains(out, "sess-atlas-demo") || strings.Contains(out, "sess-atlas-b") {
				t.Errorf("%s --project %q leaked sibling or other owner:\n%s", tc.name, project, out)
			}
		}
	}

	// 2. Bare --project atlas matches team-a/atlas and team-b/atlas, never team-a/atlas-demo.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"search", []string{"search", "SQLite", "--project", "atlas", "--json"}},
		{"recall", []string{"recall", "SQLite", "--project", "atlas"}},
		{"last", []string{"last", "10", "--project", "atlas", "--json"}},
	} {
		out := mustRun(tc.args...)
		if !strings.Contains(out, "sess-atlas-a") || !strings.Contains(out, "sess-atlas-b") {
			t.Errorf("%s --project atlas missed matching owner:\n%s", tc.name, out)
		}
		if strings.Contains(out, "sess-atlas-demo") {
			t.Errorf("%s --project atlas leaked team-a/atlas-demo:\n%s", tc.name, out)
		}
	}

	// 3. handoff --json and --to codex agree on qualified name and Windows path, and JSON includes project.
	type wipWire struct {
		Session string `json:"session"`
		Project string `json:"project"`
	}
	for _, project := range []string{"team-a/atlas", `C:\work\team-a\atlas`} {
		jout := mustRun("handoff", "--project", project, "--json")
		var env wipWire
		if err := json.Unmarshal([]byte(jout), &env); err != nil {
			t.Fatalf("handoff --project %q --json invalid JSON: %v\n%s", project, err, jout)
		}
		if env.Session != "sess-atlas-a" || env.Project != "team-a/atlas" {
			t.Errorf("handoff --project %q --json got session=%q project=%q, want sess-atlas-a / team-a/atlas", project, env.Session, env.Project)
		}
		tout := mustRun("handoff", "--to", "codex", "--project", project)
		if !strings.Contains(tout, "PostgreSQL") || strings.Contains(tout, "standalone demo") || strings.Contains(tout, "DuckDB") {
			t.Errorf("handoff --to codex --project %q picked wrong session:\n%s", project, tout)
		}
	}

	// 4. Bare --project atlas: handoff --json and --to codex both pick sess-atlas-b (newest matching segment).
	jout := mustRun("handoff", "--project", "atlas", "--json")
	var env wipWire
	if err := json.Unmarshal([]byte(jout), &env); err != nil {
		t.Fatalf("handoff --project atlas --json invalid JSON: %v\n%s", err, jout)
	}
	if env.Session != "sess-atlas-b" || env.Project != "team-b/atlas" {
		t.Errorf("handoff --project atlas --json got session=%q project=%q, want sess-atlas-b / team-b/atlas", env.Session, env.Project)
	}
	tout := mustRun("handoff", "--to", "codex", "--project", "atlas")
	if !strings.Contains(tout, "DuckDB") || strings.Contains(tout, "standalone demo") || strings.Contains(tout, "PostgreSQL") {
		t.Errorf("handoff --to codex --project atlas picked wrong session:\n%s", tout)
	}

	// 5. A newer deja remember note under team-a/atlas must not displace sess-atlas-a in handoff --to codex.
	mustRun("remember", "--project", "team-a/atlas", "note text that should not win handoff")
	toutAfterNote := mustRun("handoff", "--to", "codex", "--project", "team-a/atlas")
	if !strings.Contains(toutAfterNote, "PostgreSQL") || strings.Contains(toutAfterNote, "note text that should not win handoff") {
		t.Errorf("handoff --to codex --project team-a/atlas picked remember note instead of sess-atlas-a:\n%s", toutAfterNote)
	}

	// 6. MCP handoff matches CLI handoff project scoping for qualified names, Windows paths, and bare names.
	for _, project := range []string{"team-a/atlas", `C:\work\team-a\atlas`} {
		raw, err := json.Marshal(map[string]string{"project": project})
		if err != nil {
			t.Fatal(err)
		}
		mout, _, err := mcpHandoff(dir, "deja", raw)
		if err != nil {
			t.Fatalf("mcpHandoff project=%q failed: %v", project, err)
		}
		if !strings.Contains(mout, "PostgreSQL") ||
			strings.Contains(mout, "standalone demo") ||
			strings.Contains(mout, "DuckDB") ||
			strings.Contains(mout, "note text that should not win handoff") {
			t.Errorf("mcpHandoff project=%q picked wrong session:\n%s", project, mout)
		}
	}
	rawBare, err := json.Marshal(map[string]string{"project": "atlas"})
	if err != nil {
		t.Fatal(err)
	}
	moutBare, _, err := mcpHandoff(dir, "deja", rawBare)
	if err != nil {
		t.Fatalf("mcpHandoff project=atlas failed: %v", err)
	}
	if !strings.Contains(moutBare, "DuckDB") ||
		strings.Contains(moutBare, "standalone demo") ||
		strings.Contains(moutBare, "PostgreSQL") {
		t.Errorf("mcpHandoff project=atlas picked wrong session:\n%s", moutBare)
	}

	// 7. stats and forget --dry-run share the same segment matching and path resolution.
	type statsWire struct {
		TotalSessions int `json:"total_sessions"`
		TopProjects   []struct {
			Project string `json:"project"`
		} `json:"top_projects"`
	}
	type forgetWire struct {
		Sessions int `json:"sessions"`
		Results  []struct {
			Key string `json:"key"`
		} `json:"results"`
	}
	for _, tc := range []struct {
		project    string
		wantCount  int
		wantKeys   []string
		forbidKeys []string
		forbidProj []string
	}{
		{
			project:    `C:\work\team-a\atlas`,
			wantCount:  2,
			wantKeys:   []string{"sess-atlas-a"},
			forbidKeys: []string{"sess-atlas-demo", "sess-atlas-b"},
			forbidProj: []string{"team-a/atlas-demo", "team-b/atlas"},
		},
		{
			project:    "atlas",
			wantCount:  3,
			wantKeys:   []string{"sess-atlas-a", "sess-atlas-b"},
			forbidKeys: []string{"sess-atlas-demo"},
			forbidProj: []string{"team-a/atlas-demo"},
		},
	} {
		sout := mustRun("stats", "--project", tc.project, "--json")
		var sw statsWire
		if err := json.Unmarshal([]byte(sout), &sw); err != nil {
			t.Fatalf("stats --project %q --json invalid JSON: %v\n%s", tc.project, err, sout)
		}
		if sw.TotalSessions != tc.wantCount {
			t.Errorf("stats --project %q total_sessions=%d, want %d\n%s", tc.project, sw.TotalSessions, tc.wantCount, sout)
		}
		for _, p := range sw.TopProjects {
			for _, bad := range tc.forbidProj {
				if p.Project == bad {
					t.Errorf("stats --project %q leaked project %q", tc.project, bad)
				}
			}
		}

		fout := mustRun("forget", "--project", tc.project, "--dry-run", "--json")
		var fw forgetWire
		if err := json.Unmarshal([]byte(fout), &fw); err != nil {
			t.Fatalf("forget --project %q --dry-run --json invalid JSON: %v\n%s", tc.project, err, fout)
		}
		if fw.Sessions != tc.wantCount {
			t.Errorf("forget --project %q sessions=%d, want %d\n%s", tc.project, fw.Sessions, tc.wantCount, fout)
		}
		for _, want := range tc.wantKeys {
			if !strings.Contains(fout, want) {
				t.Errorf("forget --project %q missed %q:\n%s", tc.project, want, fout)
			}
		}
		for _, bad := range tc.forbidKeys {
			if strings.Contains(fout, bad) {
				t.Errorf("forget --project %q leaked %q:\n%s", tc.project, bad, fout)
			}
		}
	}
}
