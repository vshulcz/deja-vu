package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOrcaDomainAndLegacyPaths(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "orca")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_ORCA_ROOT", root)
	t.Setenv("DEJA_ORCA_DB", "")

	domain := filepath.Join(root, "agent-session-domain.db")
	legacy := filepath.Join(root, "agent-session-journal.db")

	if got := OrcaDomainDB(); got != domain {
		t.Fatalf("OrcaDomainDB() = %q, want %q", got, domain)
	}
	if got := OrcaLegacyDB(); got != legacy {
		t.Fatalf("OrcaLegacyDB() = %q, want %q", got, legacy)
	}
	if got := OrcaDB(); got != domain {
		t.Fatalf("OrcaDB() with neither present = %q, want %q", got, domain)
	}
	if got := OrcaDBPaths(); !slices.Equal(got, []string{domain, legacy}) {
		t.Fatalf("OrcaDBPaths() = %v, want [%q %q]", got, domain, legacy)
	}
	if got := OrcaFiles(); len(got) != 0 {
		t.Fatalf("OrcaFiles() with neither present = %v, want empty", got)
	}
	if !orcaDBMatch(domain) || !orcaDBMatch(legacy) {
		t.Fatalf("orcaDBMatch should accept both %q and %q", domain, legacy)
	}

	if err := os.WriteFile(legacy, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := OrcaDB(); got != legacy {
		t.Fatalf("OrcaDB() with legacy only = %q, want %q", got, legacy)
	}
	if got := OrcaFiles(); !slices.Equal(got, []string{legacy}) {
		t.Fatalf("OrcaFiles() with legacy only = %v, want [%q]", got, legacy)
	}

	if err := os.WriteFile(domain, []byte("domain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := OrcaDB(); got != domain {
		t.Fatalf("OrcaDB() with both present = %q, want %q", got, domain)
	}
	if got := OrcaFiles(); !slices.Equal(got, []string{domain, legacy}) {
		t.Fatalf("OrcaFiles() with both present = %v, want [%q %q]", got, domain, legacy)
	}

	custom := filepath.Join(t.TempDir(), "custom.db")
	t.Setenv("DEJA_ORCA_DB", custom)
	if got := OrcaDB(); got != custom {
		t.Fatalf("OrcaDB() override = %q, want %q", got, custom)
	}
	if got := OrcaDBPaths(); !slices.Equal(got, []string{custom}) {
		t.Fatalf("OrcaDBPaths() override = %v, want [%q]", got, custom)
	}
	if orcaDBMatch(legacy) {
		t.Fatalf("orcaDBMatch(%q) should be false when DEJA_ORCA_DB overrides", legacy)
	}
}

const orcaDomainSchemaSQL = `
CREATE TABLE agent_session_records (
  session_id TEXT PRIMARY KEY,
  record_json TEXT NOT NULL,
  adopted_native_id TEXT GENERATED ALWAYS AS (
    CASE WHEN json_valid(record_json) THEN COALESCE(
      json_extract(record_json,'$.providerHandleChain[#-1].handle.nativeId'),
      json_extract(record_json,'$.providerHandleChain[#-1].handle.sessionId'),
      json_extract(record_json,'$.providerHandleChain[#-1].handle.threadId')) END
  ) VIRTUAL
);
CREATE TABLE agent_session_store_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE journal_chat_state (
  session_id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  epoch TEXT,
  last_sequence INTEGER NOT NULL DEFAULT 0,
  last_activity_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE journal_items (
  session_id TEXT NOT NULL,
  epoch TEXT NOT NULL,
  item_id TEXT NOT NULL,
  ordinal INTEGER NOT NULL,
  revision INTEGER NOT NULL,
  sequence INTEGER NOT NULL,
  sequence_index INTEGER NOT NULL,
  hidden INTEGER NOT NULL DEFAULT 0,
  root INTEGER NOT NULL DEFAULT 1,
  kind TEXT,
  message_role TEXT,
  payload_json TEXT NOT NULL,
  PRIMARY KEY(session_id, epoch, item_id)
);
CREATE TABLE journal_item_tombstones (
  session_id TEXT NOT NULL,
  epoch TEXT NOT NULL,
  item_id TEXT NOT NULL,
  revision INTEGER NOT NULL,
  PRIMARY KEY(session_id, epoch, item_id)
);
CREATE TABLE journal_text_tail (
  session_id TEXT NOT NULL,
  epoch TEXT NOT NULL,
  item_id TEXT NOT NULL,
  seq INTEGER NOT NULL,
  text TEXT NOT NULL,
  PRIMARY KEY(session_id, epoch, item_id, seq)
) WITHOUT ROWID;
CREATE TABLE journal_events (
  session_id TEXT NOT NULL,
  epoch TEXT NOT NULL,
  sequence INTEGER NOT NULL,
  saved_at INTEGER NOT NULL,
  changes_json TEXT NOT NULL,
  PRIMARY KEY(session_id, epoch, sequence)
);
`

func execSQLiteFixture(t *testing.T, db, sql string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 %s: %v: %s", db, err, out)
	}
}

func TestParseOrcaDomainDB(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "agent-session-domain.db")
	sql := orcaDomainSchemaSQL + `
INSERT INTO agent_session_records(session_id, record_json) VALUES (
  's-domain',
  '{"id":"s-domain","launchDirectory":"","location":{"workspaceId":"repo-1::/Users/alex/work/orca-domain::workspace:11111111-2222-3333-4444-555555555555","workspaceKind":"worktree"},"conversationName":"Domain schema fix","createdAt":1752915000000,"updatedAt":1752915005000}'
);
INSERT INTO journal_chat_state VALUES ('s-domain', 'repo-1::/Users/alex/work/orca-domain::workspace:11111111-2222-3333-4444-555555555555', 'ep-live', 5, 1752915099000);
INSERT INTO journal_items VALUES ('s-domain', 'ep-old', 'old-1', 0, 1, 1, 0, 0, 1, 'message', 'user', '{"itemId":"old-1","revision":1,"observedAt":1752914000000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Retired epoch text"}]}}');
INSERT INTO journal_items VALUES ('s-domain', 'ep-live', 'hid-1', 0, 1, 1, 0, 1, 1, 'message', 'user', '{"itemId":"hid-1","revision":1,"observedAt":1752915001000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Hidden text"}]}}');
INSERT INTO journal_items VALUES ('s-domain', 'ep-live', 'tomb-1', 1, 2, 2, 0, 0, 1, 'message', 'assistant', '{"itemId":"tomb-1","revision":2,"observedAt":1752915002000,"sequence":2,"body":{"kind":"message","role":"assistant","blocks":[{"type":"text","text":"Tombstoned text"}]}}');
INSERT INTO journal_item_tombstones VALUES ('s-domain', 'ep-live', 'tomb-1', 2);
INSERT INTO journal_items VALUES ('s-domain', 'ep-live', 'u-1', 2, 1, 3, 0, 0, 1, 'message', 'user', '{"itemId":"u-1","revision":1,"observedAt":1752915003000,"sequence":3,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Fix domain db indexing"}]}}');
INSERT INTO journal_items VALUES ('s-domain', 'ep-live', 'a-1', 3, 1, 4, 0, 0, 1, 'message', 'assistant', '{"itemId":"a-1","revision":1,"observedAt":1752915004000,"sequence":4,"body":{"kind":"message","role":"assistant","blocks":[{"type":"text","text":"Reading journal_items"},{"type":"tool-call","callId":"call-1","name":"Read","input":{"file_path":"/Users/alex/work/orca-domain/store.ts"}},{"type":"tool-result","output":"export const SCHEMA = 1"}]}}');
INSERT INTO journal_text_tail VALUES ('s-domain', 'ep-live', 'a-1', 1, ' STALE');
INSERT INTO journal_text_tail VALUES ('s-domain', 'ep-live', 'a-1', 2, ' and tail');
INSERT INTO journal_text_tail VALUES ('s-domain', 'ep-live', 'a-1', 3, ' chunks');
INSERT INTO journal_items VALUES ('s-domain', 'ep-live', 'd-1', 4, 1, 5, 0, 0, 1, 'diff', NULL, '{"itemId":"d-1","revision":1,"observedAt":1752915005000,"sequence":5,"body":{"kind":"diff","paths":["/Users/alex/work/orca-domain/store.ts","/Users/alex/work/orca-domain/read.ts"],"patch":{"head":"@@ -1 +1 @@\n-old\n+new"}}}');
INSERT INTO journal_events VALUES ('s-domain', 'ep-live', 5, 1752915080000, '{}');

INSERT INTO agent_session_records(session_id, record_json) VALUES (
  's-folder',
  '{"id":"s-folder","launchDirectory":"/Users/alex/work/folder-app","location":{"workspaceId":"99999999-aaaa-bbbb-cccc-dddddddddddd","workspaceKind":"folder"},"conversationName":"Folder chat","createdAt":1752915000000,"updatedAt":1752915010000}'
);
INSERT INTO journal_chat_state VALUES ('s-folder', '99999999-aaaa-bbbb-cccc-dddddddddddd', 'ep-f', 1, 1752915010000);
INSERT INTO journal_items VALUES ('s-folder', 'ep-f', 'fu-1', 0, 1, 1, 0, 0, 1, 'message', 'user', '{"itemId":"fu-1","revision":1,"observedAt":1752915010000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Check folder workspace"}]}}');

INSERT INTO agent_session_records(session_id, record_json) VALUES (
  's-folder-uuid-only',
  '{"id":"s-folder-uuid-only","launchDirectory":"","location":{"workspaceId":"88888888-aaaa-bbbb-cccc-dddddddddddd","workspaceKind":"folder"},"createdAt":1752915000000,"updatedAt":1752915012000}'
);
INSERT INTO journal_chat_state VALUES ('s-folder-uuid-only', '88888888-aaaa-bbbb-cccc-dddddddddddd', 'ep-fu', 1, 1752915012000);
INSERT INTO journal_items VALUES ('s-folder-uuid-only', 'ep-fu', 'fu-2', 0, 1, 1, 0, 0, 1, 'message', 'user', '{"itemId":"fu-2","revision":1,"observedAt":1752915012000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Opaque folder id"}]}}');

INSERT INTO agent_session_records(session_id, record_json) VALUES (
  's-forgotten',
  '{"id":"s-forgotten","launchDirectory":"/Users/alex/work/gone","createdAt":1752915000000,"updatedAt":1752915020000}'
);
INSERT INTO journal_chat_state VALUES ('s-forgotten', 'ws-gone', 'ep-g', 1, 1752915020000);
INSERT INTO journal_items VALUES ('s-forgotten', 'ep-g', 'fg-1', 0, 1, 1, 0, 0, 1, 'message', 'user', '{"itemId":"fg-1","revision":1,"observedAt":1752915020000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Should stay excluded"}]}}');
INSERT INTO agent_session_store_meta VALUES ('journal.forgotten-chat:s-forgotten', '1');

INSERT INTO agent_session_records(session_id, record_json) VALUES (
  's-unready',
  '{"id":"s-unready","launchDirectory":"/Users/alex/work/unready","createdAt":1752915000000,"updatedAt":1752915030000}'
);
INSERT INTO journal_chat_state VALUES ('s-unready', 'ws-u', NULL, 0, 1752915030000);
INSERT INTO journal_items VALUES ('s-unready', '', 'ur-1', 0, 1, 1, 0, 0, 1, 'message', 'user', '{"itemId":"ur-1","revision":1,"observedAt":1752915030000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Unready chat"}]}}');
`
	execSQLiteFixture(t, db, sql)

	ss, err := ParseOrcaDB(db)
	if err != nil {
		t.Fatalf("ParseOrcaDB(domain): %v", err)
	}
	if len(ss) != 3 {
		t.Fatalf("ParseOrcaDB(domain) got %d sessions, want 3", len(ss))
	}
	byID := map[string]int{}
	for i, s := range ss {
		byID[s.ID] = i
	}
	for _, excluded := range []string{"s-forgotten", "s-unready"} {
		if _, ok := byID[excluded]; ok {
			t.Fatalf("expected %s to be excluded", excluded)
		}
	}

	dom := ss[byID["s-domain"]]
	if dom.Project != "work/orca-domain" {
		t.Fatalf("s-domain Project = %q, want work/orca-domain", dom.Project)
	}
	if dom.Title != "Domain schema fix" {
		t.Fatalf("s-domain Title = %q, want Domain schema fix", dom.Title)
	}
	if want := time.UnixMilli(1752915099000).UTC(); !dom.Updated.Equal(want) {
		t.Fatalf("s-domain Updated = %v, want %v", dom.Updated, want)
	}
	var allBuf strings.Builder
	var assistantText string
	for _, m := range dom.Messages {
		allBuf.WriteString(m.Text)
		allBuf.WriteByte('\n')
		if m.Role == "assistant" {
			assistantText = m.Text
		}
	}
	allText := allBuf.String()
	if assistantText != "Reading journal_items and tail chunks" {
		t.Fatalf("assistantText = %q, want %q", assistantText, "Reading journal_items and tail chunks")
	}
	for _, forbidden := range []string{"Retired epoch text", "Hidden text", "Tombstoned text", "STALE"} {
		if strings.Contains(allText, forbidden) {
			t.Fatalf("s-domain unexpectedly included %q in %q", forbidden, allText)
		}
	}
	if !strings.Contains(allText, "/Users/alex/work/orca-domain/read.ts") {
		t.Fatalf("s-domain missing diff paths entry in %q", allText)
	}

	if got := ss[byID["s-folder"]].Project; got != "work/folder-app" {
		t.Fatalf("s-folder Project = %q, want work/folder-app", got)
	}
	if got := ss[byID["s-folder-uuid-only"]].Project; got != "orca" {
		t.Fatalf("s-folder-uuid-only Project = %q, want orca", got)
	}

	if got := OrcaSessionDir(db, "s-domain"); got != "/Users/alex/work/orca-domain" {
		t.Fatalf("OrcaSessionDir(s-domain) = %q", got)
	}
	if got := OrcaSessionDir(db, "s-folder"); got != "/Users/alex/work/folder-app" {
		t.Fatalf("OrcaSessionDir(s-folder) = %q", got)
	}
	if got := OrcaSessionDir(db, "s-folder-uuid-only"); got != "" {
		t.Fatalf("OrcaSessionDir(s-folder-uuid-only) = %q, want empty", got)
	}

	since, err := ParseOrcaDBSince(db, time.UnixMilli(1752915050000).UTC())
	if err != nil {
		t.Fatalf("ParseOrcaDBSince(domain): %v", err)
	}
	if len(since) != 1 || since[0].ID != "s-domain" {
		t.Fatalf("ParseOrcaDBSince(domain) = %+v, want only s-domain", since)
	}
	empty, err := ParseOrcaDBSince(db, time.UnixMilli(1752915200000).UTC())
	if err != nil || len(empty) != 0 {
		t.Fatalf("ParseOrcaDBSince future = (%d, %v), want (0, nil)", len(empty), err)
	}
}

func TestLoadOrcaDeduplicatesDomainAndLegacyStores(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	root := t.TempDir()
	t.Setenv("DEJA_ORCA_ROOT", root)
	t.Setenv("DEJA_ORCA_DB", "")

	domain := filepath.Join(root, "agent-session-domain.db")
	legacy := filepath.Join(root, "agent-session-journal.db")

	execSQLiteFixture(t, domain, orcaDomainSchemaSQL+`
INSERT INTO agent_session_records(session_id, record_json) VALUES (
  's-migrated',
  '{"id":"s-migrated","launchDirectory":"/Users/alex/work/app","conversationName":"From domain","createdAt":1752915000000,"updatedAt":1752915020000}'
);
INSERT INTO journal_chat_state VALUES ('s-migrated', 'ws', 'ep-d', 1, 1752915020000);
INSERT INTO journal_items VALUES ('s-migrated', 'ep-d', 'm1', 0, 1, 1, 0, 0, 1, 'message', 'user', '{"itemId":"m1","revision":1,"observedAt":1752915020000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"type":"text","text":"Domain version"}]}}');
INSERT INTO agent_session_store_meta VALUES ('journal.forgotten-chat:s-forgotten', '1');
`)
	execSQLiteFixture(t, legacy, `
CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY, record_json TEXT NOT NULL);
CREATE TABLE journal_sessions(session_id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL, epoch TEXT NOT NULL);
CREATE TABLE journal_rows(session_id TEXT NOT NULL, epoch TEXT NOT NULL, seq INTEGER NOT NULL, ts INTEGER NOT NULL, row_json TEXT NOT NULL, PRIMARY KEY (session_id, epoch, seq));
INSERT INTO agent_session_records VALUES ('s-migrated', '{"id":"s-migrated","cwd":"/Users/alex/work/app","title":"From legacy","createdAt":1752915000000,"updatedAt":1752915001000}');
INSERT INTO agent_session_records VALUES ('s-forgotten', '{"id":"s-forgotten","cwd":"/Users/alex/work/app","title":"Forgotten legacy","createdAt":1752915000000,"updatedAt":1752915001000}');
INSERT INTO agent_session_records VALUES ('s-legacy-only', '{"id":"s-legacy-only","cwd":"/Users/alex/work/legacy-app","title":"Legacy only","createdAt":1752915000000,"updatedAt":1752915005000}');
INSERT INTO journal_sessions VALUES ('s-migrated', 'ws', 'ep-l');
INSERT INTO journal_sessions VALUES ('s-forgotten', 'ws', 'ep-f');
INSERT INTO journal_sessions VALUES ('s-legacy-only', 'ws', 'ep-o');
INSERT INTO journal_rows VALUES ('s-migrated', 'ep-l', 1, 1752915001000, '{"itemId":"m1","revision":1,"observedAt":1752915001000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"kind":"text","text":"Legacy version"}]}}');
INSERT INTO journal_rows VALUES ('s-forgotten', 'ep-f', 1, 1752915001000, '{"itemId":"m1","revision":1,"observedAt":1752915001000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"kind":"text","text":"Forgotten version"}]}}');
INSERT INTO journal_rows VALUES ('s-legacy-only', 'ep-o', 1, 1752915005000, '{"itemId":"m1","revision":1,"observedAt":1752915005000,"sequence":1,"body":{"kind":"message","role":"user","blocks":[{"kind":"text","text":"Only in legacy"}]}}');
`)

	got := LoadOrca()
	if len(got) != 2 {
		t.Fatalf("LoadOrca() returned %d sessions, want 2: %+v", len(got), got)
	}
	byID := map[string]string{}
	for _, s := range got {
		if _, dup := byID[s.ID]; dup {
			t.Fatalf("duplicate session %s returned by LoadOrca", s.ID)
		}
		byID[s.ID] = s.Title
	}
	if byID["s-migrated"] != "From domain" {
		t.Fatalf("s-migrated Title = %q, want From domain", byID["s-migrated"])
	}
	if byID["s-legacy-only"] != "Legacy only" {
		t.Fatalf("s-legacy-only Title = %q, want Legacy only", byID["s-legacy-only"])
	}
	if _, resurrected := byID["s-forgotten"]; resurrected {
		t.Fatal("s-forgotten from legacy store must not be resurrected when forgotten in domain store")
	}
}
