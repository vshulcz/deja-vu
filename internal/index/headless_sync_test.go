package index

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestHeadlessSyncExportAndImport(t *testing.T) {
	srcHome := hermeticIndexEnv(t)
	t.Setenv("DEJA_STORES", "codex")
	t.Setenv("CODEX_HOME", filepath.Join(srcHome, "codex"))
	t.Setenv("DEJA_XCODE_CODEX_ROOT", filepath.Join(srcHome, "xcode-codex"))

	codexRoot := filepath.Join(srcHome, "codex")
	sessDir := filepath.Join(codexRoot, "sessions", "2026", "12", "20")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inter := `{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"cli-1","cwd":"/work/app","source":"cli"}}` + "\n" +
		`{"timestamp":"2026-12-20T10:00:01Z","type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"interactive question"}]}}` + "\n"
	headless := `{"timestamp":"2026-12-20T10:01:00Z","type":"session_meta","payload":{"id":"exec-1","cwd":"/work/app","source":"exec"}}` + "\n" +
		`{"timestamp":"2026-12-20T10:01:01Z","type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"headless script prompt"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "rollout-2026-12-20-cli-1.jsonl"), []byte(inter), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "rollout-2026-12-20-exec-1.jsonl"), []byte(headless), 0o600); err != nil {
		t.Fatal(err)
	}

	srcIdx := filepath.Join(srcHome, "src-index.db")
	if err := Ensure(srcIdx, "", false, nil); err != nil {
		t.Fatalf("Ensure(src): %v", err)
	}
	mSrc, err := readManifest(srcIdx)
	if err != nil {
		t.Fatal(err)
	}
	if meta := mSrc.Sessions[model.SessionKey("codex", "exec-1")]; !meta.IsHeadless() {
		t.Fatalf("src exec-1 IsHeadless() = false (Kind=%q), want true", meta.Kind)
	}

	batchDir := filepath.Join(srcHome, "batch")
	exported, err := Export(srcIdx, batchDir)
	if err != nil || exported < 2 {
		t.Fatalf("Export = (%d, %v), want >= 2", exported, err)
	}

	dstHome := hermeticIndexEnv(t)
	t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
	dstIdx := filepath.Join(dstHome, "dst-index.db")
	n, err := Import(dstIdx, batchDir)
	if err != nil || n != 1 || ImportSkippedSwitched() != 1 {
		t.Fatalf("Import(off) = (%d, skipped=%d, err=%v), want (1, 1, nil)", n, ImportSkippedSwitched(), err)
	}

	t.Setenv("DEJA_INCLUDE_HEADLESS", "")
	n2, err := Import(dstIdx, batchDir)
	if err != nil || n2 != 1 {
		t.Fatalf("Import(on) = (%d, %v), want (1, nil)", n2, err)
	}
	mDst, err := readManifest(dstIdx)
	if err != nil {
		t.Fatal(err)
	}
	var foundHeadless bool
	for _, meta := range mDst.Sessions {
		if meta.OrigID == "exec-1" {
			foundHeadless = meta.IsHeadless()
		}
	}
	if !foundHeadless {
		t.Fatal("imported exec-1 session did not preserve KindHeadless")
	}
}

func TestOpencodeRebuildWithHeadlessOffDropsPreviouslyIndexedHeadless(t *testing.T) {
	home := hermeticIndexEnv(t)
	t.Setenv("DEJA_STORES", "opencode")
	db := filepath.Join(home, "opencode.db")
	t.Setenv("DEJA_OPENCODE_DB", db)
	paritySQL(t, db, `
create table session_v2(
  id text primary key, project_id text, parent_id text, directory text, title text,
  time_created integer, time_updated integer, time_viewed integer
);
create table session_message(
  id text primary key, session_id text, type text, seq integer,
  time_created integer, time_updated integer, data text
);
insert into session_v2 values('tui-1','p1',null,'/w/app','Interactive chat',1797800000000,1797800010000,1797800005000);
insert into session_v2 values('gone-1','p1',null,'/w/app','Deleted chat',1797800012000,1797800015000,1797800014000);
insert into session_v2 values('run-1','p1',null,'/w/app','Headless run',1797800020000,1797800030000,null);
insert into session_message values('m1','tui-1','user',1,1797800000000,1797800000000,'{"text":"hello interactive"}');
insert into session_message values('m3','gone-1','user',1,1797800012000,1797800012000,'{"text":"deleted interactive"}');
insert into session_message values('m2','run-1','user',1,1797800020000,1797800020000,'{"text":"run automated check"}');
`)

	idxDir := filepath.Join(home, "index.db")
	if err := Ensure(idxDir, "", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}

	// Normal v120 rebuild under DEJA_INCLUDE_HEADLESS=0 drops tagged KindHeadless rows
	// in carryFromStores without treating them as vanished.
	t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
	var v120Log bytes.Buffer
	if rErr := Ensure(idxDir, "", true, &v120Log); rErr != nil {
		t.Fatalf("v120 rebuild Ensure: %v", rErr)
	}
	mV120, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mV120.Sessions[model.SessionKey("opencode", "run-1")]; ok {
		t.Fatal("opencode:run-1 was resurrected during v120 rebuild under DEJA_INCLUDE_HEADLESS=0")
	}
	if strings.Contains(v120Log.String(), "no longer in") {
		t.Fatalf("unexpected vanished-store warning on v120 rebuild:\n%s", v120Log.String())
	}

	// Re-index with headless on, then simulate a pre-v120 manifest where run-1 lacked
	// KindHeadless while gone-1 was genuinely deleted from opencode.db.
	t.Setenv("DEJA_INCLUDE_HEADLESS", "")
	if rErr := Ensure(idxDir, "", true, nil); rErr != nil {
		t.Fatalf("re-index with headless on: %v", rErr)
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	meta := m.Sessions[model.SessionKey("opencode", "run-1")]
	meta.Kind = ""
	m.Sessions[model.SessionKey("opencode", "run-1")] = meta
	m.Version = version - 1
	if wErr := writeManifest(idxDir, m); wErr != nil {
		t.Fatal(wErr)
	}
	paritySQL(t, db, "delete from session_message where session_id='gone-1'; delete from session_v2 where id='gone-1';\n")
	bumpMtime(t, db)

	t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
	var logBuf bytes.Buffer
	if rErr := Ensure(idxDir, "", true, &logBuf); rErr != nil {
		t.Fatalf("pre-v120 rebuild Ensure: %v", rErr)
	}
	mAfter, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mAfter.Sessions[model.SessionKey("opencode", "run-1")]; ok {
		t.Fatal("opencode:run-1 was resurrected during pre-v120 rebuild under DEJA_INCLUDE_HEADLESS=0")
	}
	if _, ok := mAfter.Sessions[model.SessionKey("opencode", "tui-1")]; !ok {
		t.Fatal("opencode:tui-1 was unexpectedly dropped")
	}
	if _, ok := mAfter.Sessions[model.SessionKey("opencode", "gone-1")]; !ok {
		t.Fatal("genuinely deleted opencode:gone-1 was unexpectedly dropped")
	}
	if !strings.Contains(logBuf.String(), "1 session no longer in") {
		t.Fatalf("expected vanished-store warning for gone-1 only, got:\n%s", logBuf.String())
	}
}

func TestHeadlessKindUpgradesToSpawnedOrFork(t *testing.T) {
	meta := SessionMeta{ID: "s1", Harness: "antigravity", Kind: model.KindHeadless}
	extendOwnedRow(&meta, model.Session{
		ID:       "s1",
		Harness:  "antigravity",
		Kind:     model.KindSubagent,
		Parent:   "parent-1",
		Messages: []model.Message{{Role: "user", Text: "child", Time: time.Now()}},
	}, "/tmp/s1", true, false)
	if meta.Kind != model.KindSubagent || meta.Parent != "parent-1" {
		t.Fatalf("extendOwnedRow(headless->subagent) = (%q, %q), want (subagent, parent-1)", meta.Kind, meta.Parent)
	}
	if got := withKeptRow(SessionMeta{Kind: model.KindHeadless}, SessionMeta{Kind: model.KindFork}, true); got.Kind != model.KindFork {
		t.Fatalf("withKeptRow(headless, fork) = %q, want fork", got.Kind)
	}

	home := hermeticIndexEnv(t)
	lines := `{"harness":"claude","session_id":"mix-1","project":"app","role":"user","text":"first","time":"2026-12-20T10:00:00Z","origin":"peer","kind":"subagent"}` + "\n" +
		`{"harness":"claude","session_id":"mix-1","project":"app","role":"assistant","text":"second","time":"2026-12-20T10:00:01Z","origin":"peer","kind":"headless"}` + "\n"
	batch := writeBatchFile(t, filepath.Join(home, "batch"), "b.jsonl", lines)
	idxDir := filepath.Join(home, "idx.db")
	if _, err := Import(idxDir, batch); err != nil {
		t.Fatalf("Import: %v", err)
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, sm := range m.Sessions {
		if sm.OrigID == "mix-1" && sm.Kind != model.KindSubagent {
			t.Fatalf("sync import downgraded subagent to %q", sm.Kind)
		}
	}
}

func TestClaudeHeadlessResumedInteractivelyClearsKindOnIncrementalEnsure(t *testing.T) {
	home := hermeticIndexEnv(t)
	t.Setenv("DEJA_STORES", "claude")
	cfgDir := filepath.Join(home, "claude")
	projDir := filepath.Join(cfgDir, "projects", "-work-app")
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(cfgDir, "projects"))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	resumedPath := filepath.Join(projDir, "s-resumed.jsonl")
	var resumedBuf strings.Builder
	for range 18 {
		resumedBuf.WriteString(`{"type":"user","sessionId":"s-resumed","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"headless prompt"}}` + "\n")
	}
	if err := os.WriteFile(resumedPath, []byte(resumedBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	headlessPath := filepath.Join(projDir, "s-headless.jsonl")
	headlessInit := `{"type":"user","sessionId":"s-headless","entrypoint":"sdk-cli","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"headless prompt"}}` + "\n"
	if err := os.WriteFile(headlessPath, []byte(headlessInit), 0o600); err != nil {
		t.Fatal(err)
	}

	idxDir := filepath.Join(home, "index.db")
	if err := Ensure(idxDir, "", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	resumedKey := model.SessionKey("claude", "s-resumed")
	headlessKey := model.SessionKey("claude", "s-headless")
	if got := m.Sessions[resumedKey].Kind; got != model.KindHeadless {
		t.Fatalf("initial s-resumed Kind = %q, want %q", got, model.KindHeadless)
	}
	if got := m.Sessions[headlessKey].Kind; got != model.KindHeadless {
		t.Fatalf("initial s-headless Kind = %q, want %q", got, model.KindHeadless)
	}

	// Resuming s-resumed interactively (entrypoint: "cli") must clear KindHeadless
	// on incremental Ensure, while appending an entrypoint-less assistant turn to
	// s-headless must preserve KindHeadless.
	appendFile(t, resumedPath, `{"type":"user","sessionId":"s-resumed","entrypoint":"cli","timestamp":"2026-12-20T10:01:00Z","message":{"role":"user","content":"interactive follow-up"}}`+"\n")
	appendFile(t, headlessPath, `{"type":"assistant","sessionId":"s-headless","timestamp":"2026-12-20T10:01:00Z","message":{"role":"assistant","content":"headless reply"}}`+"\n")

	if err = Ensure(idxDir, "", false, nil); err != nil {
		t.Fatalf("incremental Ensure after resume: %v", err)
	}
	mInc, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := mInc.Sessions[resumedKey].Kind; got != "" {
		t.Fatalf("incremental s-resumed Kind = %q, want empty", got)
	}
	if got := mInc.Sessions[headlessKey].Kind; got != model.KindHeadless {
		t.Fatalf("incremental s-headless Kind = %q, want %q", got, model.KindHeadless)
	}

	// A subsequent entrypoint-less turn on the resumed session must not revert Kind
	// back to KindHeadless even when the cli turn sits past the first 16 lines.
	appendFile(t, resumedPath, `{"type":"assistant","sessionId":"s-resumed","timestamp":"2026-12-20T10:01:05Z","message":{"role":"assistant","content":"interactive reply"}}`+"\n")
	if err = Ensure(idxDir, "", false, nil); err != nil {
		t.Fatalf("second incremental Ensure: %v", err)
	}
	mInc2, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := mInc2.Sessions[resumedKey].Kind; got != "" {
		t.Fatalf("second incremental s-resumed Kind = %q, want empty", got)
	}

	// Full rebuild must match incremental state for both sessions.
	if err = Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("rebuild Ensure: %v", err)
	}
	mReb, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := mReb.Sessions[resumedKey].Kind; got != "" {
		t.Fatalf("rebuild s-resumed Kind = %q, want empty", got)
	}
	if got := mReb.Sessions[headlessKey].Kind; got != model.KindHeadless {
		t.Fatalf("rebuild s-headless Kind = %q, want %q", got, model.KindHeadless)
	}
}

func TestOpencodeTimeViewedFlipClearsHeadlessOnIncrementalEnsure(t *testing.T) {
	base := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	tRunCreated := base.UnixMilli()
	tRunUpdated := base.Add(10 * time.Second).UnixMilli()
	tTuiCreated := base.Add(20 * time.Second).UnixMilli()
	tTuiUpdated := base.Add(30 * time.Second).UnixMilli()
	tViewed := base.Add(2 * time.Minute).UnixMilli()

	setupDB := func(t *testing.T, db string) {
		t.Helper()
		itoa := func(n int64) string { return strconv.FormatInt(n, 10) }
		paritySQL(t, db, "create table session_v2("+
			"id text primary key, project_id text, parent_id text, directory text, title text, "+
			"time_created integer, time_updated integer, time_viewed integer);\n"+
			"create table session_message("+
			"id text primary key, session_id text, type text, seq integer, "+
			"time_created integer, time_updated integer, data text);\n"+
			"insert into session_v2 values('tui-1','p1',null,'/w/app','Interactive',"+itoa(tTuiCreated)+","+itoa(tTuiUpdated)+","+itoa(tTuiUpdated)+");\n"+
			"insert into session_v2 values('run-1','p1',null,'/w/app','Headless',"+itoa(tRunCreated)+","+itoa(tRunUpdated)+",null);\n"+
			"insert into session_message values('m1','tui-1','user',1,"+itoa(tTuiCreated)+","+itoa(tTuiUpdated)+",'{\"text\":\"hello interactive\"}');\n"+
			"insert into session_message values('m2','run-1','user',1,"+itoa(tRunCreated)+","+itoa(tRunUpdated)+",'{\"text\":\"run automated check\"}');\n")
	}

	flipViewed := func(t *testing.T, db string) {
		t.Helper()
		paritySQL(t, db, "update session_v2 set time_viewed = "+strconv.FormatInt(tViewed, 10)+" where id = 'run-1';\n")
		bumpMtime(t, db)
	}

	t.Run("DEJA_INCLUDE_HEADLESS on clears KindHeadless", func(t *testing.T) {
		home := hermeticIndexEnv(t)
		t.Setenv("DEJA_STORES", "opencode")
		db := filepath.Join(home, "opencode.db")
		t.Setenv("DEJA_OPENCODE_DB", db)
		setupDB(t, db)

		idxDir := filepath.Join(home, "index.db")
		if err := Ensure(idxDir, "", false, nil); err != nil {
			t.Fatalf("initial Ensure: %v", err)
		}
		m1, err := readManifest(idxDir)
		if err != nil {
			t.Fatal(err)
		}
		key := model.SessionKey("opencode", "run-1")
		if got := m1.Sessions[key].Kind; got != model.KindHeadless {
			t.Fatalf("initial run-1 Kind = %q, want %q", got, model.KindHeadless)
		}

		flipViewed(t, db)
		if err = Ensure(idxDir, "", false, nil); err != nil {
			t.Fatalf("incremental Ensure: %v", err)
		}
		m2, err := readManifest(idxDir)
		if err != nil {
			t.Fatal(err)
		}
		if got := m2.Sessions[key].Kind; got != "" {
			t.Fatalf("incremental run-1 Kind after time_viewed flip = %q, want empty", got)
		}
	})

	t.Run("DEJA_INCLUDE_HEADLESS=0 indexes newly viewed session", func(t *testing.T) {
		home := hermeticIndexEnv(t)
		t.Setenv("DEJA_STORES", "opencode")
		t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
		db := filepath.Join(home, "opencode.db")
		t.Setenv("DEJA_OPENCODE_DB", db)
		setupDB(t, db)

		idxDir := filepath.Join(home, "index.db")
		if err := Ensure(idxDir, "", false, nil); err != nil {
			t.Fatalf("initial Ensure: %v", err)
		}
		m1, err := readManifest(idxDir)
		if err != nil {
			t.Fatal(err)
		}
		key := model.SessionKey("opencode", "run-1")
		if _, ok := m1.Sessions[key]; ok {
			t.Fatalf("initial run-1 should be skipped under DEJA_INCLUDE_HEADLESS=0")
		}

		flipViewed(t, db)
		if err = Ensure(idxDir, "", false, nil); err != nil {
			t.Fatalf("incremental Ensure: %v", err)
		}
		m2, err := readManifest(idxDir)
		if err != nil {
			t.Fatal(err)
		}
		meta, ok := m2.Sessions[key]
		if !ok || meta.Kind != "" {
			t.Fatalf("incremental run-1 after time_viewed flip = (%+v, ok=%v), want present with empty Kind", meta, ok)
		}
	})
}

func TestHeadlessSyncImportPreservesKindAcrossOlderPeers(t *testing.T) {
	findByOrig := func(t *testing.T, idxDir, origID string) SessionMeta {
		t.Helper()
		m, err := readManifest(idxDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, sm := range m.Sessions {
			if sm.OrigID == origID {
				return sm
			}
		}
		t.Fatalf("session OrigID=%q not found in manifest", origID)
		return SessionMeta{}
	}

	t.Run("two-batch import from older peer without kind preserves headless", func(t *testing.T) {
		home := hermeticIndexEnv(t)
		idxDir := filepath.Join(home, "idx.db")
		rec1 := `{"harness":"claude","session_id":"older-2b","project":"app","role":"user","text":"headless step","time":"2026-12-20T10:00:00Z","origin":"peer","kind":"headless"}` + "\n"
		rec2 := `{"harness":"claude","session_id":"older-2b","project":"app","role":"assistant","text":"follow-up from older peer","time":"2026-12-20T10:05:00Z","origin":"peer"}` + "\n"
		b1 := writeBatchFile(t, filepath.Join(home, "b1"), "batch1.jsonl", rec1)
		b2 := writeBatchFile(t, filepath.Join(home, "b2"), "batch2.jsonl", rec2)
		if _, err := Import(idxDir, b1); err != nil {
			t.Fatalf("Import(b1): %v", err)
		}
		if got := findByOrig(t, idxDir, "older-2b").Kind; got != model.KindHeadless {
			t.Fatalf("after b1 Kind = %q, want %q", got, model.KindHeadless)
		}
		if _, err := Import(idxDir, b2); err != nil {
			t.Fatalf("Import(b2): %v", err)
		}
		if got := findByOrig(t, idxDir, "older-2b").Kind; got != model.KindHeadless {
			t.Fatalf("after b2 from older peer Kind = %q, want %q", got, model.KindHeadless)
		}
	})

	t.Run("single-batch import preserves headless regardless of empty-kind record order", func(t *testing.T) {
		home := hermeticIndexEnv(t)
		idxDir := filepath.Join(home, "idx.db")
		lines := `{"harness":"claude","session_id":"older-1b","project":"app","role":"user","text":"headless step","time":"2026-12-20T10:00:00Z","origin":"peer","kind":"headless"}` + "\n" +
			`{"harness":"claude","session_id":"older-1b","project":"app","role":"assistant","text":"older-peer record","time":"2026-12-20T10:05:00Z","origin":"peer"}` + "\n" +
			`{"harness":"claude","session_id":"older-rev","project":"app","role":"assistant","text":"older-peer record","time":"2026-12-20T10:05:00Z","origin":"peer"}` + "\n" +
			`{"harness":"claude","session_id":"older-rev","project":"app","role":"user","text":"headless step","time":"2026-12-20T10:00:00Z","origin":"peer","kind":"headless"}` + "\n"
		batch := writeBatchFile(t, filepath.Join(home, "batch"), "b.jsonl", lines)
		if _, err := Import(idxDir, batch); err != nil {
			t.Fatalf("Import: %v", err)
		}
		if got := findByOrig(t, idxDir, "older-1b").Kind; got != model.KindHeadless {
			t.Fatalf("older-1b Kind = %q, want %q", got, model.KindHeadless)
		}
		if got := findByOrig(t, idxDir, "older-rev").Kind; got != model.KindHeadless {
			t.Fatalf("older-rev Kind = %q, want %q", got, model.KindHeadless)
		}
	})

	t.Run("spawned kind stays sticky across headless and empty-kind imports", func(t *testing.T) {
		home := hermeticIndexEnv(t)
		idxDir := filepath.Join(home, "idx.db")
		for i, line := range []string{
			`{"harness":"claude","session_id":"sticky-sub","project":"app","role":"user","text":"step 1","time":"2026-12-20T10:00:00Z","origin":"peer","kind":"headless"}` + "\n",
			`{"harness":"claude","session_id":"sticky-sub","project":"app","role":"assistant","text":"step 2","time":"2026-12-20T10:01:00Z","origin":"peer","kind":"subagent"}` + "\n",
			`{"harness":"claude","session_id":"sticky-sub","project":"app","role":"user","text":"step 3","time":"2026-12-20T10:02:00Z","origin":"peer"}` + "\n",
		} {
			dir := writeBatchFile(t, filepath.Join(home, "s"+strconv.Itoa(i)), "b.jsonl", line)
			if _, err := Import(idxDir, dir); err != nil {
				t.Fatalf("Import(%d): %v", i, err)
			}
		}
		if got := findByOrig(t, idxDir, "sticky-sub").Kind; got != model.KindSubagent {
			t.Fatalf("sticky-sub Kind = %q, want %q", got, model.KindSubagent)
		}
	})

	t.Run("parent takes precedence over headless on crafted record", func(t *testing.T) {
		home := hermeticIndexEnv(t)
		idxDir := filepath.Join(home, "idx.db")
		rec := `{"harness":"copilot","session_id":"crafted-1","project":"app","role":"user","text":"child task","time":"2026-12-20T10:00:00Z","origin":"peer","parent":"p1","kind":"headless"}` + "\n"
		batch := writeBatchFile(t, filepath.Join(home, "batch"), "b.jsonl", rec)
		if _, err := Import(idxDir, batch); err != nil {
			t.Fatalf("Import: %v", err)
		}
		if got := findByOrig(t, idxDir, "crafted-1").Kind; got != model.KindSidechain {
			t.Fatalf("crafted-1 Kind = %q, want %q", got, model.KindSidechain)
		}
	})
}

func TestRebuildDropsOrphanedHeadlessTranscriptWhenHeadlessOff(t *testing.T) {
	home := hermeticIndexEnv(t)
	t.Setenv("DEJA_STORES", "claude")
	cfgDir := filepath.Join(home, "claude")
	projDir := filepath.Join(cfgDir, "projects", "-work-app")
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(cfgDir, "projects"))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	interPath := filepath.Join(projDir, "s-inter.jsonl")
	headlessPath := filepath.Join(projDir, "s-headless.jsonl")
	if err := os.WriteFile(interPath, []byte(`{"type":"user","sessionId":"s-inter","entrypoint":"cli","cwd":"/work/app","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"interactive work"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(headlessPath, []byte(`{"type":"user","sessionId":"s-headless","entrypoint":"sdk-cli","cwd":"/work/app","timestamp":"2026-12-20T10:01:00Z","message":{"role":"user","content":"headless script"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	idxDir := filepath.Join(home, "index.db")
	if err := Ensure(idxDir, "", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	mBefore, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mBefore.Sessions[model.SessionKey("claude", "s-inter")]; !ok {
		t.Fatal("initial Ensure missed s-inter")
	}
	if sm := mBefore.Sessions[model.SessionKey("claude", "s-headless")]; sm.Kind != model.KindHeadless {
		t.Fatalf("initial Ensure s-headless Kind = %q, want %q", sm.Kind, model.KindHeadless)
	}
	// Delete both transcripts while leaving the store directory intact so
	// orphanedSessions carries them across a full rebuild.
	if err = os.Remove(interPath); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(headlessPath); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DEJA_INCLUDE_HEADLESS", "0")
	if err = Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("rebuild Ensure: %v", err)
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Sessions[model.SessionKey("claude", "s-inter")]; !ok {
		t.Fatal("orphaned interactive session s-inter was unexpectedly dropped")
	}
	if _, ok := m.Sessions[model.SessionKey("claude", "s-headless")]; ok {
		t.Fatal("orphaned headless session s-headless was kept under DEJA_INCLUDE_HEADLESS=0")
	}
}
