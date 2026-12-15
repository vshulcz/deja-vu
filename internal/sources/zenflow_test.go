package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestZenflowDataDirAndOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("DEJA_ZENFLOW_ROOT", "")
	t.Setenv("DEJA_ZENFLOW_DB", "")

	if got, want := zenflowDataDir("linux"), filepath.Join(home, ".local", "share", "zenflow"); got != want {
		t.Fatalf("zenflowDataDir(linux) = %q, want %q", got, want)
	}
	if got, want := zenflowDataDir("darwin"), filepath.Join(home, "Library", "Application Support", "zenflow"); got != want {
		t.Fatalf("zenflowDataDir(darwin) = %q, want %q", got, want)
	}
	if got, want := zenflowDataDir("windows"), filepath.Join(home, "AppData", "Local", "zenflow"); got != want {
		t.Fatalf("zenflowDataDir(windows) = %q, want %q", got, want)
	}

	xdg := filepath.Join(home, "xdg-data")
	t.Setenv("XDG_DATA_HOME", xdg)
	if got, want := zenflowDataDir("linux"), filepath.Join(xdg, "zenflow"); got != want {
		t.Fatalf("zenflowDataDir(linux XDG_DATA_HOME) = %q, want %q", got, want)
	}

	localAppData := filepath.Join(home, "local-appdata")
	t.Setenv("LOCALAPPDATA", localAppData)
	if got, want := zenflowDataDir("windows"), filepath.Join(localAppData, "zenflow"); got != want {
		t.Fatalf("zenflowDataDir(windows LOCALAPPDATA) = %q, want %q", got, want)
	}

	t.Setenv("DEJA_ZENFLOW_ROOT", "~/custom-zenflow")
	if got, want := ZenflowRoot(), filepath.Join(home, "custom-zenflow"); got != want {
		t.Fatalf("ZenflowRoot() = %q, want %q", got, want)
	}
	if got, want := ZenflowDB(), filepath.Join(home, "custom-zenflow", "db.sqlite"); got != want {
		t.Fatalf("ZenflowDB() = %q, want %q", got, want)
	}

	customDB := filepath.Join(home, "override.sqlite")
	t.Setenv("DEJA_ZENFLOW_DB", customDB)
	if got := ZenflowDB(); got != customDB {
		t.Fatalf("ZenflowDB() override = %q, want %q", got, customDB)
	}
}

func TestZenflowParseFixtureAndReviewerOptIn(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "db.sqlite")
	buildSQLiteFixture(t, filepath.Join("..", "..", "fixtures", "registry", "zenflow", "zenflow.sql"), db)

	t.Setenv("DEJA_ZENFLOW_DB", db)
	t.Setenv("DEJA_ZENFLOW_INCLUDE_REVIEWER", "")

	sessions, err := ParseZenflowDB(db)
	if err != nil {
		t.Fatalf("ParseZenflowDB: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1 (reviewer skipped by default): %#v", len(sessions), sessions)
	}
	s := sessions[0]
	if s.Harness != "zenflow" || s.ID != "chat-main-01" {
		t.Fatalf("session identity = (%q, %q), want (zenflow, chat-main-01)", s.Harness, s.ID)
	}
	if s.Title != "Fix WAL checkpoint stall" {
		t.Fatalf("Title = %q", s.Title)
	}
	if s.Project != "work/zenflow-demo" {
		t.Fatalf("Project = %q, want work/zenflow-demo", s.Project)
	}

	var hasPrompt1, hasFinalAssistant1, hasThinking, hasFiles, hasCmd bool
	for _, m := range s.Messages {
		if m.Role == "user" && strings.Contains(m.Text, "WAL checkpoint stalls") {
			hasPrompt1 = true
		}
		if m.Role == "assistant" && strings.Contains(m.Text, "PRAGMA busy_timeout") && !strings.Contains(m.Text, "Checking db.go...") {
			hasFinalAssistant1 = true
		}
		if strings.Contains(m.Text, "Longer thinking delta") || strings.Contains(m.Text, "Drafting thought") {
			hasThinking = true
		}
		if m.Role == RoleFiles && strings.Contains(m.Text, "db.go") {
			hasFiles = true
		}
		if m.Role == RoleCommand && strings.Contains(m.Text, "go test ./...") {
			hasCmd = true
		}
	}
	if !hasPrompt1 || !hasFinalAssistant1 || !hasFiles || !hasCmd {
		t.Fatalf("missing expected messages: prompt=%v assistant=%v files=%v cmd=%v; msgs=%#v",
			hasPrompt1, hasFinalAssistant1, hasFiles, hasCmd, s.Messages)
	}
	if hasThinking {
		t.Fatalf("thinking delta leaked into messages: %#v", s.Messages)
	}

	if got := ZenflowSessionDir(db, "chat-main-01"); got != "/Users/alex/work/zenflow-demo" {
		t.Fatalf("ZenflowSessionDir = %q", got)
	}

	t.Setenv("DEJA_ZENFLOW_INCLUDE_REVIEWER", "1")
	withRev, err := ParseZenflowDB(db)
	if err != nil {
		t.Fatalf("ParseZenflowDB with reviewer: %v", err)
	}
	if len(withRev) != 2 {
		t.Fatalf("sessions with reviewer = %d, want 2", len(withRev))
	}
}

func TestZenflowDedupsClaudeCodeSessionsAndSinceWatermark(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	claudeSessID := "11111111-2222-3333-4444-555555555555"
	claudeProj := filepath.Join(home, ".claude", "projects", "-tmp-demo")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeProj, claudeSessID+".jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	db := filepath.Join(dir, "db.sqlite")
	buildSQLiteFixture(t, filepath.Join("..", "..", "fixtures", "registry", "zenflow", "zenflow.sql"), db)

	// Add a chat whose executor_sessions.session_id matches the native Claude transcript,
	// plus a chat without a project (falls back to container_ref).
	extraSQL := `
INSERT INTO chats (id, task_id, chat_role, container_ref, created_at) VALUES
	('chat-claude-dup', NULL, 'main', '/tmp/demo', '2026-09-16T08:00:00Z'),
	('chat-no-proj', NULL, 'main', '/Users/alex/work/standalone-wt', '2026-09-16T09:00:00Z');
INSERT INTO execution_processes (id, chat_id, run_reason, executor_action, created_at, completed_at, status) VALUES
	('exec-claude-1', 'chat-claude-dup', 'codingagent', '{"typ":{"type":"CodingAgentInitialRequest","prompt":"Should be deduped"}}', '2026-09-16T08:00:01Z', '2026-09-16T08:00:10Z', 'completed'),
	('exec-noproj-1', 'chat-no-proj', 'codingagent', '{"typ":{"type":"CodingAgentInitialRequest","prompt":"Fallback cwd check"}}', '2026-09-16T09:00:01Z', '2026-09-16T09:00:15Z', 'completed');
INSERT INTO execution_process_normalized_logs (execution_id, logs) VALUES
	('exec-claude-1', '[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-16T08:00:09Z","entry_type":{"type":"assistant_message"},"content":"Duplicate answer"}}}]'),
	('exec-noproj-1', '[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-16T09:00:14Z","entry_type":{"type":"assistant_message"},"content":"Standalone answer"}}}]');
INSERT INTO executor_sessions (id, execution_process_id, session_id) VALUES
	('es-dup', 'exec-claude-1', '` + claudeSessID + `');
`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, extraSQL).CombinedOutput(); err != nil {
		t.Fatalf("insert extra rows: %v: %s", err, out)
	}

	all, err := ParseZenflowDB(db)
	if err != nil {
		t.Fatalf("ParseZenflowDB: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("all sessions = %d, want 2 (chat-main-01 and chat-no-proj): %#v", len(all), all)
	}
	if all[1].ID != "chat-no-proj" || all[1].Project != "work/standalone-wt" {
		t.Fatalf("fallback session = (%q, %q), want (chat-no-proj, work/standalone-wt)", all[1].ID, all[1].Project)
	}

	// Incremental ParseZenflowDBSince after chat-main-01's max(completed_at) returns only chat-no-proj.
	since := time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC)
	inc, err := ParseZenflowDBSince(db, since)
	if err != nil {
		t.Fatalf("ParseZenflowDBSince: %v", err)
	}
	if len(inc) != 1 || inc[0].ID != "chat-no-proj" {
		t.Fatalf("incremental sessions = %#v, want [chat-no-proj]", inc)
	}
}

func TestZenflowEmptyAndUnrelatedDB(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "unrelated.sqlite")
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, "CREATE TABLE other (id TEXT);").CombinedOutput(); err != nil {
		t.Fatalf("create unrelated db: %v: %s", err, out)
	}
	if zenflowDBHasTable(db) {
		t.Fatal("zenflowDBHasTable = true on unrelated db")
	}
	ss, err := ParseZenflowDB(db)
	if err != nil {
		t.Fatalf("ParseZenflowDB on unrelated db = %v", err)
	}
	if len(ss) != 0 {
		t.Fatalf("sessions = %d, want 0", len(ss))
	}
}

func TestZenflowJsonPatchRFC6902ArrayShift(t *testing.T) {
	logs := strings.Join([]string{
		`[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"entry_type":{"type":"assistant_message"},"content":"entry-A"}}}]`,
		`[{"op":"add","path":"/entries/1","value":{"type":"NORMALIZED_ENTRY","content":{"entry_type":{"type":"assistant_message"},"content":"entry-B"}}}]`,
		`[{"op":"remove","path":"/entries/0"}]`,
		`[{"op":"replace","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"entry_type":{"type":"assistant_message"},"content":"entry-B-replaced"}}}]`,
		`[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"entry_type":{"type":"assistant_message"},"content":"entry-C-inserted"}}}]`,
	}, "\n")

	var st zenflowPatchState
	st.FoldLogs(logs)
	if len(st.entries) != 2 {
		t.Fatalf("entries len = %d, want 2: %#v", len(st.entries), st.entries)
	}
	if st.entries[0].text != "entry-C-inserted" || st.entries[1].text != "entry-B-replaced" {
		t.Fatalf("entries = [%q, %q], want [\"entry-C-inserted\", \"entry-B-replaced\"]", st.entries[0].text, st.entries[1].text)
	}
}

func TestZenflowSkippedClaudeSessionDoesNotMaterializeLogs(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	claudeSessID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	claudeProj := filepath.Join(home, ".claude", "projects", "-tmp-big")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeProj, claudeSessID+".jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	db := filepath.Join(dir, "db.sqlite")
	bigPadding := strings.Repeat("x", 2<<20)
	sql := `
CREATE TABLE chats (id TEXT PRIMARY KEY, task_id TEXT, chat_role TEXT, container_ref TEXT, created_at TEXT);
CREATE TABLE execution_processes (id TEXT PRIMARY KEY, chat_id TEXT, run_reason TEXT, executor_action TEXT, created_at TEXT, completed_at TEXT, status TEXT);
CREATE TABLE execution_process_normalized_logs (execution_id TEXT, logs TEXT);
CREATE TABLE executor_sessions (id TEXT PRIMARY KEY, execution_process_id TEXT, session_id TEXT);
INSERT INTO chats VALUES ('c-dup', NULL, 'main', '/tmp/big', '2026-09-16T08:00:00Z');
INSERT INTO execution_processes VALUES ('e-dup', 'c-dup', 'codingagent', '{"typ":{"type":"CodingAgentInitialRequest","prompt":"Skipped"}}', '2026-09-16T08:00:01Z', '2026-09-16T08:00:10Z', 'completed');
INSERT INTO execution_process_normalized_logs VALUES ('e-dup', '` + bigPadding + `');
INSERT INTO executor_sessions VALUES ('es-dup', 'e-dup', '` + claudeSessID + `');
`
	seed := exec.CommandContext(t.Context(), "sqlite3", db)
	seed.Stdin = strings.NewReader(sql)
	if out, err := seed.CombinedOutput(); err != nil {
		t.Fatalf("seed db: %v: %s", err, out)
	}

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ss, err := ParseZenflowDB(db)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("ParseZenflowDB: %v", err)
	}
	if len(ss) != 0 {
		t.Fatalf("sessions = %d, want 0", len(ss))
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc >= 2<<20 {
		t.Fatalf("TotalAlloc = %d bytes (>= 2 MiB), skipped logs blob was materialized", alloc)
	}
}
