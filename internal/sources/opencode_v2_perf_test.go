package sources

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpencodeV2QueryPlanAvoidsBlobMaterializationAndEmptySessionPart(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "opencode_v2_empty_sp.db")
	execSQLite(t, db, `
create table session_v2 (
	id text primary key,
	project_id text,
	parent_id text,
	directory text,
	title text,
	time_created integer,
	time_updated integer
);
create table session_message (
	id text primary key,
	session_id text not null,
	type text not null,
	seq integer,
	time_created integer,
	time_updated integer,
	data text not null
);
create index session_message_session_type_seq_idx on session_message(session_id, type, seq);
create table session_part (
	id text primary key,
	session_id text not null,
	message_id text not null,
	ordinal integer not null,
	time_created integer,
	time_updated integer,
	data text not null
);
create index session_part_session_idx on session_part(session_id);
insert into session_v2 values ('ses_1', 'p1', null, '/Users/alex/work/app', 'Main One', 1780000000000, 1780000010000);
insert into session_v2 values ('ses_2', 'p1', null, '/Users/alex/work/app', 'Main Two', 1780000020000, 1780000030000);
insert into session_message values ('m1', 'ses_1', 'user', 1, 1780000001000, 1780000001000, '{"time":{"created":1780000001000},"text":"check retry logic"}');
insert into session_message values ('m2', 'ses_1', 'assistant', 2, 1780000002000, 1780000003000,
	'{"agent":"build","providerID":"acme","modelID":"m-1","tokens":{"input":10,"output":20,"reasoning":3,"cache":{"read":4}},"time":{"created":1780000002000},"content":[`+
		`{"type":"text","text":"inspecting retry","time":{"start":1780000002100}},`+
		`{"type":"tool","name":"read","state":{"status":"completed","input":{"filePath":"retry.go"}},"time":{"start":1780000002200}},`+
		`{"type":"tool","name":"edit","state":{"status":"completed","input":{"filePath":"retry.go","oldString":"a := 1","newString":"a := 2"}},"time":{"start":1780000002300}},`+
		`{"type":"tool","name":"write","state":{"status":"completed","input":{"filePath":"new.go","content":"package p\n"}},"time":{"start":1780000002400}},`+
		`{"type":"tool","name":"apply_patch","state":{"status":"completed","input":{"patchText":"*** Begin Patch\n*** Update File: retry.go\n@@ -1 +1 @@\n-old\n+new\n*** End Patch"}},"time":{"start":1780000002500}},`+
		`{"type":"tool","name":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"content":[{"type":"text","text":"line one"},{"type":"image","data":"ignored"},{"type":"text","text":"line two"}],"metadata":{"exit":1}},"time":{"start":1780000002600}},`+
		`{"type":"tool","name":"bash","state":{"status":"error","input":{"command":"false"},"content":[{"type":"text","text":"boom"}]},"time":{"start":1780000002700}}`+
		`]}');
insert into session_message values ('m3', 'ses_1', 'compaction', 3, 1780000004000, 1780000004000, '{"time":{"created":1780000004000},"summary":"compacted summary"}');
insert into session_message values ('m4', 'ses_2', 'user', 1, 1780000021000, 1780000021000, '{"time":{"created":1780000021000},"text":"second session"}');
`)

	sc := readOpencodeSchema(db)
	if !sc.v2 || !sc.hasSessionPart || sc.sessionPartPopulated {
		t.Fatalf("schema = %+v, want v2=true hasSessionPart=true sessionPartPopulated=false", sc)
	}

	only := "in ('ses_1','ses_2')"
	q := opencodeV2Query(sc.sessionTable, " and s.id "+only, 0, only, sc)
	if strings.Contains(q, "j.value") {
		t.Errorf("opencodeV2Query still references j.value:\n%s", q)
	}
	if strings.Contains(q, "as mdata") {
		t.Errorf("opencodeV2Query still materializes sm.data as mdata:\n%s", q)
	}
	plan := explainPlan(t, db, q)
	if !strings.Contains(plan, "SEARCH sm USING INDEX") {
		t.Errorf("plan missing index search on sm:\n%s", plan)
	}
	if strings.Contains(plan, "SCAN sm") {
		t.Errorf("plan scans sm:\n%s", plan)
	}
	if strings.Contains(plan, "AUTOMATIC") {
		t.Errorf("plan builds AUTOMATIC index:\n%s", plan)
	}
	if strings.Contains(plan, "session_part") {
		t.Errorf("plan touches empty session_part:\n%s", plan)
	}

	ss, err := ParseOpencodeDB(db)
	if err != nil {
		t.Fatalf("ParseOpencodeDB: %v", err)
	}
	byID := sessionByID(ss)
	s1 := byID["ses_1"]
	if s1.Agent != "build" || s1.Model == nil || s1.Model.Provider != "acme" || s1.Model.ID != "m-1" {
		t.Fatalf("ses_1 metadata mismatch: %+v", s1)
	}
	if s1.Tokens.Input != 10 || s1.Tokens.Output != 20 || s1.Tokens.Reasoning != 3 || s1.Tokens.CacheRead != 4 {
		t.Fatalf("ses_1 tokens mismatch: %+v", s1.Tokens)
	}
	gotRoles := make([]string, 0, len(s1.Messages))
	var sawOut, sawSummary bool
	for _, m := range s1.Messages {
		gotRoles = append(gotRoles, m.Role)
		if m.Role == RoleToolOutput && m.Text == "line one\nline two" {
			sawOut = true
		}
		if m.Role == RoleSummary && m.Text == "compacted summary" {
			sawSummary = true
		}
	}
	if s1.ToolErrors != 2 {
		t.Errorf("ses_1 ToolErrors = %d, want 2", s1.ToolErrors)
	}
	if s1.ToolCalls["bash"] != 2 || s1.ToolCalls["read"] != 1 || s1.ToolCalls["edit"] != 1 || s1.ToolCalls["write"] != 1 || s1.ToolCalls["apply_patch"] != 1 {
		t.Errorf("ses_1 ToolCalls = %v", s1.ToolCalls)
	}
	if !sawOut || !sawSummary {
		t.Fatalf("ses_1 missing fields: sawOut=%v sawSummary=%v roles=%v msgs=%+v", sawOut, sawSummary, gotRoles, s1.Messages)
	}

	// Populated session_part variant: verify sessionPartPopulated=true and assistant parts parse cleanly.
	spDB := filepath.Join(dir, "opencode_v2_populated_sp.db")
	execSQLite(t, spDB, `
create table session_v2 (id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer);
create table session_message (id text primary key, session_id text not null, type text not null, seq integer, time_created integer, time_updated integer, data text not null);
create index session_message_session_type_seq_idx on session_message(session_id, type, seq);
create table session_part (id text primary key, session_id text not null, message_id text not null, ordinal integer not null, time_created integer, time_updated integer, data text not null);
create index session_part_session_idx on session_part(session_id);
insert into session_v2 values ('ses_sp', 'p1', null, '/Users/alex/work/sp', 'SP Session', 1780000000000, 1780000010000);
insert into session_message values ('m1', 'ses_sp', 'user', 1, 1780000001000, 1780000001000, '{"time":{"created":1780000001000},"text":"from sp"}');
insert into session_message values ('m2', 'ses_sp', 'assistant', 2, 1780000002000, 1780000003000, '{"agent":"build","time":{"created":1780000002000},"content":[{"type":"text","text":"stale inline"}]}');
insert into session_part values ('p1', 'ses_sp', 'm2', 0, 1780000002100, 1780000002100, '{"type":"text","text":"part table reply","time":{"start":1780000002100}}');
insert into session_part values ('p2', 'ses_sp', 'm2', 1, 1780000002200, 1780000002200, '{"type":"tool","name":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"content":[{"type":"text","text":"hi"}],"metadata":{"exit":0}},"time":{"start":1780000002200}}');
insert into session_part values ('p3', 'ses_sp', 'm2', 2, 1780000002300, 1780000002300, '{"type":"tool","name":"edit","state":{"status":"completed","input":{"filePath":"f.go","oldString":"x","newString":"y"}},"time":{"start":1780000002300}}');
`)
	spSchema := readOpencodeSchema(spDB)
	if !spSchema.v2 || !spSchema.hasSessionPart || !spSchema.sessionPartPopulated {
		t.Fatalf("populated sp schema = %+v, want all true", spSchema)
	}
	spSessions, err := ParseOpencodeDB(spDB)
	if err != nil || len(spSessions) != 1 {
		t.Fatalf("populated sp parse: len=%d err=%v", len(spSessions), err)
	}
	var sawPartText, sawPartCmd, sawPartEdit bool
	for _, m := range spSessions[0].Messages {
		if m.Text == "stale inline" {
			t.Errorf("inline content leaked when session_part populated: %+v", spSessions[0].Messages)
		}
		if m.Text == "part table reply" {
			sawPartText = true
		}
		if m.Role == RoleCommand && strings.Contains(m.Text, "go test") {
			sawPartCmd = true
		}
		if m.Role == RoleEdit && strings.Contains(m.Text, "f.go") {
			sawPartEdit = true
		}
	}
	if !sawPartText || !sawPartCmd || !sawPartEdit {
		t.Fatalf("session_part fields missing: text=%v cmd=%v edit=%v msgs=%+v", sawPartText, sawPartCmd, sawPartEdit, spSessions[0].Messages)
	}
}

func TestOpencodeV2BatchedReadsAndMultiSessionWhere(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "opencode.db")
	diffDir := filepath.Join(dir, "storage", "session_diff")
	if err := os.MkdirAll(diffDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("DEJA_OPENCODE_DB", db)
	t.Setenv("DEJA_OPENCODE_DIFFS", diffDir)

	var b strings.Builder
	b.WriteString(`create table session_v2(id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer);
create table session_message(id text primary key, session_id text not null, type text not null, seq integer, time_created integer, time_updated integer, data text not null);
create index session_message_session_type_seq_idx on session_message(session_id,type,seq);
begin;
`)
	base := int64(1780000000000)
	for i := range 140 {
		id := fmt.Sprintf("ses_%04d", i)
		parent := "null"
		dirPath := fmt.Sprintf("/Users/alex/work/p%d", i)
		if i == 135 {
			parent = "'ses_0005'"
			dirPath = ""
		}
		at := base + int64(i)*60000
		fmt.Fprintf(&b, "insert into session_v2 values('%s','p1',%s,'%s','Subagent audit session %04d',%d,%d);\n", id, parent, dirPath, i, at, at+2000)
		fmt.Fprintf(&b, "insert into session_message values('%s-1','%s','user',1,%d,%d,'{\"time\":{\"created\":%d},\"text\":\"question %04d\"}');\n", id, id, at, at, at, i)
		fmt.Fprintf(&b, "insert into session_message values('%s-2','%s','assistant',2,%d,%d,'{\"time\":{\"created\":%d},\"content\":[{\"type\":\"text\",\"text\":\"answer %04d\"}]}');\n", id, id, at+1000, at+1000, at+1000, i)
	}
	b.WriteString("commit;\n")
	execSQLite(t, db, b.String())

	all, err := ParseOpencodeDB(db)
	if err != nil {
		t.Fatalf("ParseOpencodeDB: %v", err)
	}
	if len(all) != 140 {
		t.Fatalf("ParseOpencodeDB len = %d, want 140", len(all))
	}
	byID := sessionByID(all)
	if s := byID["ses_0135"]; s.Parent != "ses_0005" || s.Path != "/Users/alex/work/p5" || s.Title != "Subagent audit session 0135" {
		t.Fatalf("subagent metadata across batch mismatch: %+v", s)
	}

	diffA := filepath.Join(diffDir, "ses_0010.json")
	diffB := filepath.Join(diffDir, "ses_0138.json")
	patchJSON := `[{"file":"main.go","status":"modified","additions":1,"deletions":1,"patch":"@@ -1,1 +1,1 @@\n-old\n+new\n"}]`
	if err = os.WriteFile(diffA, []byte(patchJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(diffB, []byte(patchJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	diffSessions, err := ParseOpencodeDiffSessions([]string{diffA, diffB})
	if err != nil || len(diffSessions) != 2 {
		t.Fatalf("ParseOpencodeDiffSessions: len=%d err=%v", len(diffSessions), err)
	}
	diffByID := sessionByID(diffSessions)
	for _, id := range []string{"ses_0010", "ses_0138"} {
		s, ok := diffByID[id]
		if !ok {
			t.Fatalf("missing diff session %s", id)
		}
		var sawEdit bool
		for _, m := range s.Messages {
			if m.Role == RoleEdit && strings.Contains(m.Text, "main.go") {
				sawEdit = true
			}
		}
		if !sawEdit {
			t.Errorf("diff session %s missing diff edit message: %+v", id, s.Messages)
		}
	}

	pref := LoadOpencodePrefix("ses_013")
	if len(pref) != 10 {
		t.Fatalf("LoadOpencodePrefix(ses_013) = %d, want 10", len(pref))
	}
	newest, err := ParseOpencodeNewest(db)
	if err != nil || len(newest) != 1 || newest[0].ID != "ses_0139" {
		t.Fatalf("ParseOpencodeNewest = %+v err=%v, want ses_0139", newest, err)
	}
	recent := LoadOpencodeRecent(2)
	if len(recent) == 0 {
		t.Fatal("LoadOpencodeRecent(2) returned empty")
	}
}

func TestOpencodeV2DeltaSkipsColdThirtyDaySessionsAndCatchesInPlaceTailUpdate(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "opencode.db")
	now := time.Unix(1785000000, 0).UTC()
	coldTS := now.Add(-5 * 24 * time.Hour).UnixMilli()
	activeTS := now.Add(-2 * time.Hour).UnixMilli()
	tailTS := now.Add(-30 * time.Second).UnixMilli()

	var b strings.Builder
	b.WriteString(`create table session_v2(id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer);
create table session_message(id text primary key, session_id text not null, type text not null, seq integer, time_created integer, time_updated integer, data text not null);
create index session_message_session_type_seq_idx on session_message(session_id,type,seq);
begin;
`)
	// Active session placed first so its message rowid is well below maxRowID-512.
	fmt.Fprintf(&b, "insert into session_v2 values('ses_active','p1',null,'/Users/alex/work/a','Active',%d,%d);\n", activeTS-1000, activeTS)
	fmt.Fprintf(&b, "insert into session_message values('m_active_1','ses_active','user',1,%d,%d,'{\"time\":{\"created\":%d},\"text\":\"old active\"}');\n", activeTS-1000, activeTS-1000, activeTS-1000)

	// 10 cold sessions updated 5 days ago (inside 30d, outside 24h) + 600 messages to push tail window past m_active_1.
	for i := range 10 {
		sid := fmt.Sprintf("ses_cold_%02d", i)
		fmt.Fprintf(&b, "insert into session_v2 values('%s','p1',null,'/Users/alex/work/c','Cold %d',%d,%d);\n", sid, i, coldTS-1000, coldTS)
		for m := range 60 {
			fmt.Fprintf(&b, "insert into session_message values('%s-%02d','%s','user',%d,%d,%d,'{\"time\":{\"created\":%d},\"text\":\"cold %d-%d\"}');\n",
				sid, m, sid, m+1, coldTS-1000, coldTS-1000, coldTS-1000, i, m)
		}
	}

	// Tail session whose session_v2.time_updated stays before (now - opencodeSinceSlack).
	fmt.Fprintf(&b, "insert into session_v2 values('ses_tail','p1',null,'/Users/alex/work/t','Tail',%d,%d);\n", tailTS-1000, tailTS)
	fmt.Fprintf(&b, "insert into session_message values('m_tail_1','ses_tail','user',1,%d,%d,'{\"time\":{\"created\":%d},\"text\":\"old tail\"}');\n", tailTS-1000, tailTS-1000, tailTS-1000)
	b.WriteString("commit;\n")
	execSQLite(t, db, b.String())

	cur0 := CaptureOpencodeDBCursor(db)
	if cur0 == "" {
		t.Fatal("CaptureOpencodeDBCursor empty")
	}

	cands, ok := sqliteBoundedIDs(db, opencodeDeltaCandidateSessions("session_v2", now), 100)
	if !ok {
		t.Fatal("opencodeDeltaCandidateSessions query failed")
	}
	if !slices.Contains(cands, "ses_active") {
		t.Fatalf("candidates %v missing ses_active", cands)
	}
	for _, id := range cands {
		if strings.HasPrefix(id, "ses_cold_") {
			t.Fatalf("cold 5-day-old session %s included in delta candidates: %v", id, cands)
		}
	}

	bumpedTS := now.Add(2 * time.Second).UnixMilli()
	execSQLite(t, db, fmt.Sprintf(`
update session_message set time_updated = %d, data = '{"time":{"created":%d},"text":"updated tail"}' where id = 'm_tail_1';
update session_message set time_updated = %d, data = '{"time":{"created":%d},"text":"updated active"}' where id = 'm_active_1';
`, bumpedTS, tailTS-1000, bumpedTS, activeTS-1000))

	ss, _, err := ParseOpencodeDBDelta(db, now, cur0)
	if err != nil {
		t.Fatalf("ParseOpencodeDBDelta: %v", err)
	}
	got := sessionByID(ss)
	if len(got) != 2 {
		t.Fatalf("ParseOpencodeDBDelta returned %d sessions (%v), want ses_active and ses_tail", len(got), ss)
	}
	if !strings.Contains(got["ses_tail"].Messages[0].Text, "updated tail") {
		t.Errorf("ses_tail missing updated text: %+v", got["ses_tail"].Messages)
	}
	if !strings.Contains(got["ses_active"].Messages[0].Text, "updated active") {
		t.Errorf("ses_active missing updated text: %+v", got["ses_active"].Messages)
	}
}
