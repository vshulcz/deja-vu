package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func assertHeadlessSkipped(t *testing.T, parse func(string, int64) ([]model.Session, error), path string, off int64) {
	t.Helper()
	t.Run("skipped when headless off", func(t *testing.T) {
		t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
		wrapped := switchedParseFrom(func(p string, o, _ int64) ([]model.Session, error) {
			return parse(p, o)
		})
		got, err := wrapped(path, off, 0)
		if err != nil || len(got) != 0 {
			t.Fatalf("DEJA_INCLUDE_HEADLESS=0 got (%d, %v), want 0 sessions", len(got), err)
		}
	})
}

func TestHeadlessSwitch(t *testing.T) {
	sessions := []model.Session{
		{ID: "normal", Harness: "codex", Project: "app", Messages: []model.Message{{Role: "user", Text: "hi"}}},
		{ID: "headless", Harness: "codex", Project: "app", Kind: model.KindHeadless, Messages: []model.Message{{Role: "user", Text: "run"}}},
		{ID: "fork", Harness: "codex", Project: "app", Kind: model.KindFork, Messages: []model.Message{{Role: "user", Text: "branch"}}},
		{ID: "child", Harness: "codex", Project: "app", Kind: model.KindSubagent, Parent: "normal", Messages: []model.Message{{Role: "user", Text: "task"}}},
	}

	t.Run("default and 1 keep headless", func(t *testing.T) {
		for _, v := range []string{"", "1"} {
			t.Setenv("DEJA_INCLUDE_HEADLESS", v)
			if HeadlessOff() {
				t.Fatalf("HeadlessOff() = true for %q, want false", v)
			}
			if got := ApplyHeadlessSwitch(sessions); len(got) != 4 {
				t.Fatalf("value %q: got %d sessions, want 4", v, len(got))
			}
		}
	})

	t.Run("0 drops only headless and preserves subagent and fork", func(t *testing.T) {
		t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
		t.Setenv("DEJA_INCLUDE_SUBAGENTS", "")
		if !HeadlessOff() {
			t.Fatal("HeadlessOff() = false when 0, want true")
		}
		got := applyReadSwitches(sessions)
		if len(got) != 3 {
			t.Fatalf("got %d sessions, want 3 (normal, fork, child)", len(got))
		}
		for _, s := range got {
			if s.ID == "headless" {
				t.Fatal("headless session survived DEJA_INCLUDE_HEADLESS=0")
			}
		}
	})
}

func TestCodexHeadlessDetection(t *testing.T) {
	hermeticEnv(t)

	turn1 := `{"timestamp":"2026-12-20T10:00:01Z","type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"run check"}]}}`
	turn2 := `{"timestamp":"2026-12-20T10:00:02Z","type":"response_item","payload":{"role":"assistant","content":[{"type":"output_text","text":"done"}]}}`
	cases := []struct {
		name, meta, wantKind string
	}{
		{"exec source is headless", `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"exec-1","cwd":"/work/app","source":"exec","originator":"codex_exec"}}`, model.KindHeadless},
		{"cli source is interactive", `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"cli-1","cwd":"/work/app","source":"cli"}}`, ""},
		{"vscode source is interactive", `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"vsc-1","cwd":"/work/app","source":"vscode"}}`, ""},
		{"fork takes precedence over exec", `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"fork-1","cwd":"/work/app","source":"exec","forked_from_id":"parent-1"}}`, model.KindFork},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "rollout-2026-12-20-test.jsonl")
			if err := os.WriteFile(p, []byte(tc.meta+"\n"+turn1+"\n"+turn2+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ss, err := ParseCodexRollout(p)
			if err != nil || len(ss) != 1 || ss[0].Kind != tc.wantKind {
				t.Fatalf("ParseCodexRollout = (%v, %v), want Kind=%q", ss, err, tc.wantKind)
			}
		})
	}

	t.Run("trae sharing codex rollout parser is not marked headless", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "rollout-2026-12-20-trae.jsonl")
		body := `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"trae-1","cwd":"/work/app","source":"exec"}}` + "\n" +
			`{"timestamp":"2026-12-20T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"hello"}}` + "\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := parseRolloutFile(p, 0, "trae")
		if err != nil || len(ss) != 1 || ss[0].Kind != "" {
			t.Fatalf("parseRolloutFile(trae) = (%v, %v), want empty Kind", ss, err)
		}
	})

	t.Run("incremental append preserves headless and skips when off", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "rollout-2026-12-20-exec-inc.jsonl")
		head := `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"exec-inc","cwd":"/work/app","source":"exec"}}` + "\n" + turn1 + "\n"
		if err := os.WriteFile(p, []byte(head+turn2+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseCodexRolloutFromOffset(p, int64(len(head)))
		if err != nil || len(ss) != 1 || ss[0].Kind != model.KindHeadless {
			t.Fatalf("incremental = (%v, %v), want KindHeadless", ss, err)
		}
		assertHeadlessSkipped(t, ParseCodexRolloutFromOffset, p, int64(len(head)))
	})

	t.Run("incremental append preserves headless when session_meta omits id", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "rollout-2026-12-20-exec-noid.jsonl")
		head := `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"cwd":"/work/app","source":"exec"}}` + "\n" + turn1 + "\n"
		if err := os.WriteFile(p, []byte(head+turn2+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		full, err := ParseCodexRollout(p)
		if err != nil || len(full) != 1 || full[0].Kind != model.KindHeadless {
			t.Fatalf("full = (%v, %v), want KindHeadless", full, err)
		}
		ss, err := ParseCodexRolloutFromOffset(p, int64(len(head)))
		if err != nil || len(ss) != 1 || ss[0].Kind != model.KindHeadless || ss[0].ID != full[0].ID || ss[0].Project != full[0].Project {
			t.Fatalf("incremental no-id = (%+v, %v), want KindHeadless ID=%q Project=%q", ss, err, full[0].ID, full[0].Project)
		}
	})
}

func TestClaudeHeadlessDetection(t *testing.T) {
	tmp := hermeticEnv(t)
	cfgDir := filepath.Join(tmp, "home", ".claude")
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	projDir := filepath.Join(cfgDir, "projects", "-work-app")
	transDir := filepath.Join(cfgDir, "transcripts")

	cases := []struct {
		name, path, lines, wantKind string
	}{
		{"sdk-cli entrypoint", filepath.Join(projDir, "sdk-cli.jsonl"), `{"type":"user","sessionId":"s1","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"run"}}` + "\n", model.KindHeadless},
		{"sdk-ts entrypoint", filepath.Join(projDir, "sdk-ts.jsonl"), `{"type":"user","sessionId":"s2","entrypoint":"sdk-ts","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"run"}}` + "\n", model.KindHeadless},
		{"cli entrypoint", filepath.Join(projDir, "cli.jsonl"), `{"type":"user","sessionId":"s3","entrypoint":"cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"hi"}}` + "\n", ""},
		{"claude-desktop entrypoint", filepath.Join(projDir, "desktop.jsonl"), `{"type":"user","sessionId":"s4","entrypoint":"claude-desktop","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"hi"}}` + "\n", ""},
		{"bare transcripts dir", filepath.Join(transDir, "bare.jsonl"), `{"type":"user","sessionId":"s5","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"bare"}}` + "\n", model.KindHeadless},
		{"nested transcripts dir", filepath.Join(transDir, "nested", "sub.jsonl"), `{"type":"user","sessionId":"s6","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"nested"}}` + "\n", model.KindHeadless},
		{"explicit cli overrides transcripts path", filepath.Join(transDir, "cli.jsonl"), `{"type":"user","sessionId":"s7","entrypoint":"cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"hi"}}` + "\n", ""},
		{"non-claude transcripts ancestor ignored", filepath.Join(t.TempDir(), "transcripts", "other.jsonl"), `{"type":"user","sessionId":"s8","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"hi"}}` + "\n", ""},
		{"system preamble entrypoint", filepath.Join(projDir, "sys.jsonl"), `{"type":"system","sessionId":"s9","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z"}` + "\n" + `{"type":"user","sessionId":"s9","timestamp":"2026-12-20T10:00:01Z","message":{"role":"user","content":"after"}}` + "\n", model.KindHeadless},
		{"subagents path never headless", filepath.Join(projDir, "p1", "subagents", "agent-1.jsonl"), `{"type":"user","sessionId":"agent-1","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"child"}}` + "\n", ""},
		{"sidechain precedence", filepath.Join(projDir, "sc.jsonl"), `{"type":"user","sessionId":"p1","agentId":"a1","isSidechain":true,"entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"child"}}` + "\n", model.KindSidechain},
		{"fork precedence", filepath.Join(projDir, "fk.jsonl"), `{"type":"user","sessionId":"f1","forkedFrom":{"sessionId":"p1"},"entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"branch"}}` + "\n", model.KindFork},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(tc.path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tc.path, []byte(tc.lines), 0o600); err != nil {
				t.Fatal(err)
			}
			ss, err := ParseClaudeFile(tc.path)
			if err != nil || len(ss) != 1 || ss[0].Kind != tc.wantKind {
				t.Fatalf("ParseClaudeFile = (%v, %v), want Kind=%q", ss, err, tc.wantKind)
			}
		})
	}

	t.Run("incremental append seeds head entrypoint and fork precedence", func(t *testing.T) {
		pHead := filepath.Join(projDir, "sdk-inc.jsonl")
		l1 := `{"type":"user","sessionId":"s-inc","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"step 1"}}` + "\n"
		l2 := `{"type":"assistant","sessionId":"s-inc","timestamp":"2026-12-20T10:00:01Z","message":{"role":"assistant","content":"step 2"}}` + "\n"
		if err := os.WriteFile(pHead, []byte(l1+l2), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseClaudeFileFromOffset(pHead, int64(len(l1)))
		if err != nil || len(ss) != 1 || ss[0].Kind != model.KindHeadless {
			t.Fatalf("incremental headless = (%v, %v), want KindHeadless", ss, err)
		}
		assertHeadlessSkipped(t, ParseClaudeFileFromOffset, pHead, int64(len(l1)))

		pFork := filepath.Join(projDir, "fork-inc.jsonl")
		f1 := `{"type":"user","sessionId":"f-inc","forkedFrom":{"sessionId":"p-1"},"timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"step 1"}}` + "\n"
		f2 := `{"type":"user","sessionId":"f-inc","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:01Z","message":{"role":"user","content":"step 2"}}` + "\n"
		if wErr := os.WriteFile(pFork, []byte(f1+f2), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		ssF, err := ParseClaudeFileFromOffset(pFork, int64(len(f1)))
		if err != nil || len(ssF) != 1 || ssF[0].Kind != model.KindFork {
			t.Fatalf("incremental fork = (%v, %v), want KindFork", ssF, err)
		}

		pResumed := filepath.Join(projDir, "resumed-after-head.jsonl")
		var prefix strings.Builder
		for range 18 {
			prefix.WriteString(`{"type":"user","sessionId":"s-res","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"step"}}` + "\n")
		}
		prefix.WriteString(`{"type":"user","sessionId":"s-res","entrypoint":"cli","timestamp":"2026-12-20T10:01:00Z","message":{"role":"user","content":"resumed interactively"}}` + "\n")
		tail := `{"type":"assistant","sessionId":"s-res","timestamp":"2026-12-20T10:01:05Z","message":{"role":"assistant","content":"interactive reply"}}` + "\n"
		if wErr := os.WriteFile(pResumed, []byte(prefix.String()+tail), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		ssR, err := ParseClaudeFileFromOffset(pResumed, int64(prefix.Len()))
		if err != nil || len(ssR) != 1 || ssR[0].Kind != "" {
			t.Fatalf("incremental after >16 lines + cli = (%v, %v), want empty Kind", ssR, err)
		}

		// forkedFrom past line 16 on an sdk-cli transcript must stay KindFork on incremental append.
		pLateFork := filepath.Join(projDir, "late-fork-inc.jsonl")
		var lateFork strings.Builder
		for range 16 {
			lateFork.WriteString(`{"type":"system","sessionId":"f-late","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z"}` + "\n")
		}
		lateFork.WriteString(`{"type":"user","sessionId":"f-late","forkedFrom":{"sessionId":"p-late"},"entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:01Z","message":{"role":"user","content":"branch"}}` + "\n")
		lateTail := `{"type":"assistant","sessionId":"f-late","timestamp":"2026-12-20T10:00:02Z","message":{"role":"assistant","content":"reply"}}` + "\n"
		if wErr := os.WriteFile(pLateFork, []byte(lateFork.String()+lateTail), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
		ssLF, err := ParseClaudeFileFromOffset(pLateFork, int64(lateFork.Len()))
		if err != nil || len(ssLF) != 1 || ssLF[0].Kind != model.KindFork || len(applyReadSwitches(ssLF)) != 1 {
			t.Fatalf("incremental late forkedFrom = (%v, %v), want kept KindFork", ssLF, err)
		}
	})

	t.Run("incremental append beyond callWindow seeds opening entrypoint", func(t *testing.T) {
		pBig := filepath.Join(projDir, "sdk-beyond-window.jsonl")
		padLine := `{"type":"assistant","sessionId":"s-big","timestamp":"2026-12-20T10:00:10Z","message":{"role":"assistant","content":"` + strings.Repeat("a", 16*1024) + `"}}` + "\n"
		var b strings.Builder
		b.WriteString(`{"type":"user","sessionId":"s-big","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"start"}}` + "\n")
		for b.Len() <= callWindow {
			b.WriteString(padLine)
		}
		off := int64(b.Len())
		b.WriteString(`{"type":"assistant","sessionId":"s-big","timestamp":"2026-12-20T10:01:00Z","message":{"role":"assistant","content":"tail"}}` + "\n")
		if err := os.WriteFile(pBig, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseClaudeFileFromOffset(pBig, off)
		if err != nil || len(ss) != 1 || ss[0].Kind != model.KindHeadless {
			t.Fatalf("offset>callWindow headless = (%v, %v), want KindHeadless", ss, err)
		}
		assertHeadlessSkipped(t, ParseClaudeFileFromOffset, pBig, off)

		// Missing file, malformed entrypoint/usage lines, keyless usage, and <16 lines >callWindow.
		if u, ep, ff := seedClaudeBefore(filepath.Join(projDir, "missing.jsonl"), 10); u != nil || ep != 0 || ff != "" {
			t.Fatalf("missing seedClaudeBefore = (%v, %d, %q), want zero", u, ep, ff)
		}
		pShortBig := filepath.Join(projDir, "short-big.jsonl")
		shortHead := "{bad \"entrypoint\" json\n" +
			`{"type":"user","sessionId":"s-sb","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"` + strings.Repeat("b", callWindow+64) + `"}}` + "\n" +
			"{bad \"usage\" json\n" +
			`{"type":"assistant","sessionId":"s-sb","message":{"role":"assistant","content":"hi","usage":{"input_tokens":5}}}` + "\n"
		if wErr := os.WriteFile(pShortBig, []byte(shortHead), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		if _, ep, _ := seedClaudeBefore(pShortBig, int64(len(shortHead))); ep != 1 {
			t.Fatalf("short-big seedClaudeBefore explicit = %d, want 1", ep)
		}
	})

	t.Run("DEJA_HOME_ROOTS claude transcripts path is headless", func(t *testing.T) {
		extraHome := t.TempDir()
		t.Setenv("DEJA_HOME_ROOTS", extraHome)
		p := filepath.Join(extraHome, ".claude", "transcripts", "extra-headless.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		body := `{"type":"user","sessionId":"s-extra","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"from extra home"}}` + "\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseClaudeFile(p)
		if err != nil || len(ss) != 1 || ss[0].Kind != model.KindHeadless {
			t.Fatalf("DEJA_HOME_ROOTS transcripts = (%v, %v), want KindHeadless", ss, err)
		}
	})

	t.Run("sibling Claude-shaped harness ignores sdk-cli", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "qoder.jsonl")
		body := `{"type":"user","sessionId":"q1","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"hi"}}` + "\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := parseClaudeTypedWithOptions(p, func(fn func([]byte)) error { return scanJSONLBytes(p, 0, fn) }, claudeParseOptions{Harness: "qoder"})
		if err != nil || len(ss) != 1 || ss[0].Kind != "" {
			t.Fatalf("qoder = (%v, %v), want empty Kind", ss, err)
		}
	})
}

func TestOpencodeHeadlessDetection(t *testing.T) {
	hermeticEnv(t)

	db := filepath.Join(t.TempDir(), "opencode.db")
	execSQLite(t, db, `
create table session_v2(id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer, time_viewed integer);
create table session_message(id text primary key, session_id text, type text, seq integer, time_created integer, time_updated integer, data text);
insert into session_v2 values('tui-1','p1',null,'/w/app','Interactive',1797800000000,1797800010000,1797800005000);
insert into session_v2 values('run-1','p1',null,'/w/app','Headless',1797800020000,1797800030000,null);
insert into session_v2 values('sub-1','p1','tui-1','/w/app','Child',1797800040000,1797800050000,null);
insert into session_message values('m1','tui-1','user',1,1797800000000,1797800000000,'{"text":"hello"}');
insert into session_message values('m2','run-1','user',1,1797800020000,1797800020000,'{"text":"run"}');
insert into session_message values('m3','sub-1','user',1,1797800040000,1797800040000,'{"text":"child"}');
`)

	t.Run("v2 unviewed, subagent precedence, since/delta, and sibling harness", func(t *testing.T) {
		ss, err := ParseOpencodeDB(db)
		if err != nil {
			t.Fatal(err)
		}
		byID := sessionByID(ss)
		if byID["tui-1"].Kind != "" || byID["run-1"].Kind != model.KindHeadless || byID["sub-1"].Kind != model.KindSubagent {
			t.Fatalf("kinds: tui=%q run=%q sub=%q", byID["tui-1"].Kind, byID["run-1"].Kind, byID["sub-1"].Kind)
		}
		t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
		if got := applyReadSwitches(ss); len(got) != 2 || sessionByID(got)["run-1"].ID != "" {
			t.Fatalf("DEJA_INCLUDE_HEADLESS=0 got %v, want only tui-1 and sub-1", got)
		}
		t.Setenv("DEJA_INCLUDE_HEADLESS", "")

		since := time.UnixMilli(1797799999000)
		ssSince, err := ParseOpencodeDBSince(db, since)
		if err != nil || sessionByID(ssSince)["run-1"].Kind != model.KindHeadless {
			t.Fatalf("Since = (%v, %v), want run-1 KindHeadless", ssSince, err)
		}
		ssDelta, _, err := ParseOpencodeDBDelta(db, since, "")
		if err != nil || sessionByID(ssDelta)["run-1"].Kind != model.KindHeadless {
			t.Fatalf("Delta = (%v, %v), want run-1 KindHeadless", ssDelta, err)
		}
		ssKilo, err := parseOpencodeSchemaDB("kilocode", db, "", 0)
		if err != nil || sessionByID(ssKilo)["run-1"].Kind != "" {
			t.Fatalf("kilocode run-1 Kind = %q (%v), want empty", sessionByID(ssKilo)["run-1"].Kind, err)
		}
	})

	t.Run("no time_viewed column, v1 store, and frozen legacy session table", func(t *testing.T) {
		noColDB := filepath.Join(t.TempDir(), "nocol.db")
		execSQLite(t, noColDB, `
create table session_v2(id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer);
create table session_message(id text primary key, session_id text, type text, seq integer, time_created integer, time_updated integer, data text);
insert into session_v2 values('s1','p1',null,'/w/app','No col',1797800000000,1797800010000);
insert into session_message values('m1','s1','user',1,1797800000000,1797800000000,'{"text":"hello"}');
`)
		if ss, err := ParseOpencodeDB(noColDB); err != nil || len(ss) != 1 || ss[0].Kind != "" {
			t.Fatalf("noCol = (%v, %v), want empty Kind", ss, err)
		}

		v1DB := filepath.Join(t.TempDir(), "v1.db")
		execSQLite(t, v1DB, `
create table session(id text primary key, directory text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, data text);
insert into session values('v1-1','/w/app',1797800000000,1797800010000);
insert into message values('m1','v1-1',1797800000000,'{"role":"user","time":{"created":1797800000000}}');
insert into part values('p1','m1','{"type":"text","text":"legacy","time":{"start":1797800000000}}');
`)
		if ss, err := ParseOpencodeDB(v1DB); err != nil || len(ss) != 1 || ss[0].Kind != "" {
			t.Fatalf("v1 = (%v, %v), want empty Kind", ss, err)
		}

		// Frozen legacy `session` table without `message`/`part` still protects migrated 1.x ids.
		frozenDB := filepath.Join(t.TempDir(), "frozen.db")
		execSQLite(t, frozenDB, `
create table session(id text primary key, directory text, time_created integer, time_updated integer);
create table session_v2(id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer, time_viewed integer);
create table session_message(id text primary key, session_id text, type text, seq integer, time_created integer, time_updated integer, data text);
insert into session values('migrated-1','/w/app',1797700000000,1797700010000);
insert into session_v2 values('migrated-1','p1',null,'/w/app','Migrated',1797700000000,1797700010000,null);
insert into session_v2 values('fresh-run','p1',null,'/w/app','Fresh',1797800000000,1797800010000,null);
insert into session_message values('m1','migrated-1','user',1,1797700000000,1797700000000,'{"text":"old"}');
insert into session_message values('m2','fresh-run','user',1,1797800000000,1797800000000,'{"text":"new"}');
`)
		ss, err := ParseOpencodeDB(frozenDB)
		if err != nil {
			t.Fatal(err)
		}
		byID := sessionByID(ss)
		if byID["migrated-1"].Kind != "" || byID["fresh-run"].Kind != model.KindHeadless {
			t.Fatalf("frozen legacy kinds: migrated=%q fresh=%q", byID["migrated-1"].Kind, byID["fresh-run"].Kind)
		}
	})

	t.Run("time_viewed flip without time_updated change is picked up by Since and Delta", func(t *testing.T) {
		incDB := filepath.Join(t.TempDir(), "opencode-inc.db")
		execSQLite(t, incDB, `
create table session_v2(id text primary key, project_id text, parent_id text, directory text, title text, time_created integer, time_updated integer, time_viewed integer);
create table session_message(id text primary key, session_id text, type text, seq integer, time_created integer, time_updated integer, data text);
insert into session_v2 values('tui-1','p1',null,'/w/app','Interactive',1797800000000,1797800040000,1797800040000);
insert into session_v2 values('run-1','p1',null,'/w/app','Headless',1797800010000,1797800020000,null);
insert into session_v2 values('run-null','p1',null,'/w/app','Still headless',1797800005000,1797800015000,null);
insert into session_message values('m1','tui-1','user',1,1797800000000,1797800040000,'{"text":"hello"}');
insert into session_message values('m2','run-1','user',1,1797800010000,1797800020000,'{"text":"run"}');
insert into session_message values('m3','run-null','user',1,1797800005000,1797800015000,'{"text":"still headless"}');
`)
		initial, cur, err := ParseOpencodeDBDelta(incDB, time.Time{}, "")
		if err != nil || cur == "" {
			t.Fatalf("cold Delta = (%d, %q, %v)", len(initial), cur, err)
		}
		if got := sessionByID(initial)["run-1"].Kind; got != model.KindHeadless {
			t.Fatalf("initial run-1 Kind = %q, want KindHeadless", got)
		}

		// Flip ONLY time_viewed on run-1 past watermark without changing time_updated.
		wm := time.UnixMilli(1797800040000)
		execSQLite(t, incDB, `update session_v2 set time_viewed = 1797800100000 where id = 'run-1';`)

		ssSince, err := ParseOpencodeDBSince(incDB, wm)
		if err != nil {
			t.Fatalf("ParseOpencodeDBSince: %v", err)
		}
		sinceByID := sessionByID(ssSince)
		if s, ok := sinceByID["run-1"]; !ok || s.Kind != "" {
			t.Fatalf("Since after time_viewed flip: run-1 = (%+v, ok=%v), want present with empty Kind", s, ok)
		}
		if _, ok := sinceByID["run-null"]; ok {
			t.Fatalf("Since unexpectedly returned untouched unviewed run-null")
		}

		ssDelta, _, err := ParseOpencodeDBDelta(incDB, wm, cur)
		if err != nil {
			t.Fatalf("ParseOpencodeDBDelta: %v", err)
		}
		deltaByID := sessionByID(ssDelta)
		if s, ok := deltaByID["run-1"]; !ok || s.Kind != "" {
			t.Fatalf("Delta after time_viewed flip: run-1 = (%+v, ok=%v), want present with empty Kind", s, ok)
		}
		if _, ok := deltaByID["run-null"]; ok {
			t.Fatalf("Delta unexpectedly returned untouched unviewed run-null")
		}
		if where := opencodeSessionTouched("session", wm, "select 'x'"); !strings.Contains(where, "time_updated") || strings.Contains(where, "time_viewed") {
			t.Fatalf("opencodeSessionTouched = %q, want time_updated only", where)
		}
	})
}

func TestAntigravityHeadlessDetection(t *testing.T) {
	tmp := hermeticEnv(t)
	writeTranscript := func(root, id, lines string) string {
		t.Helper()
		p := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl")
		mustWriteFile(t, p, []byte(lines))
		return p
	}
	check := func(p, want string) {
		t.Helper()
		ss, err := ParseAntigravityFile(p)
		if err != nil || len(ss) != 1 || ss[0].Kind != want {
			t.Fatalf("ParseAntigravityFile(%s) = (%v, %v), want Kind=%q", filepath.Base(p), ss, err, want)
		}
	}

	t.Run("CLI root window, precedence, and incremental append", func(t *testing.T) {
		root := filepath.Join(tmp, "antigravity-cli")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		// BOM + tracked id at 2026-11-13 + older id-less entry + >1 MiB line.
		huge := `{"display":"` + strings.Repeat("x", 1100*1024) + `","timestamp":1794554400000,"conversationId":"huge-ok"}` + "\n"
		hist := "\xef\xbb\xbf" +
			`{"display":"hi","timestamp":1794554391000,"conversationId":"interactive-1"}` + "\n" +
			`{"display":"no-id","timestamp":1767225600000}` + "\n" + huge
		if err := os.WriteFile(filepath.Join(root, "history.jsonl"), []byte(hist), 0o600); err != nil {
			t.Fatal(err)
		}
		pInter := writeTranscript(root, "interactive-1", `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"hi","created_at":"2026-12-20T10:00:00Z"}`+"\n")
		pHuge := writeTranscript(root, "huge-ok", `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"big","created_at":"2026-12-20T10:00:00Z"}`+"\n")
		pMid := writeTranscript(root, "mid-1", `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"mid","created_at":"2026-06-01T10:00:00Z"}`+"\n")
		pPrint := writeTranscript(root, "print-1",
			`{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"extract","created_at":"2026-12-20T10:00:00Z"}`+"\n"+
				`{"source":"MODEL","type":"PLANNER_RESPONSE","content":"done","created_at":"2026-12-20T10:00:05Z"}`+"\n")
		pChild := writeTranscript(root, "child-1", `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"child","created_at":"2026-12-20T10:01:00Z"}`+"\n")
		subDesc := filepath.Join(root, "brain", "interactive-1", ".system_generated", "subagents", "child-1.json")
		if err := os.MkdirAll(filepath.Dir(subDesc), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(subDesc, []byte(`{"subagentDescriptor":{"role":"research"}}`), 0o600); err != nil {
			t.Fatal(err)
		}

		check(pInter, "")
		check(pHuge, "")
		check(pMid, "")
		check(pPrint, model.KindHeadless)
		check(pChild, model.KindSubagent)

		l1 := `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"extract","created_at":"2026-12-20T10:00:00Z"}` + "\n"
		if ss, err := ParseAntigravityFileFromOffset(pPrint, int64(len(l1))); err != nil || len(ss) != 1 || ss[0].Kind != model.KindHeadless {
			t.Fatalf("incremental print-1 = (%v, %v), want KindHeadless", ss, err)
		}
		assertHeadlessSkipped(t, ParseAntigravityFileFromOffset, pPrint, int64(len(l1)))
	})

	t.Run("missing, empty, malformed history.jsonl and non-brain paths stay interactive", func(t *testing.T) {
		for _, hist := range []*string{nil, new(string), func() *string { s := "{bad\n"; return &s }()} {
			root := filepath.Join(t.TempDir(), "antigravity")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if hist != nil {
				if err := os.WriteFile(filepath.Join(root, "history.jsonl"), []byte(*hist), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			check(writeTranscript(root, "ide-1", `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"hi","created_at":"2026-12-20T10:00:00Z"}`+"\n"), "")
		}
		base := t.TempDir()
		if err := os.WriteFile(filepath.Join(base, "history.jsonl"), []byte(`{"timestamp":1767225600000,"conversationId":"other"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		flat := filepath.Join(base, "not-brain", "s1", "a", "b", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(flat), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(flat, []byte(`{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"hi","created_at":"2026-12-20T10:00:00Z"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		check(flat, "")
	})
}
