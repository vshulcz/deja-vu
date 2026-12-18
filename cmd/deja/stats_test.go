package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/stats"
	"github.com/vshulcz/deja-vu/internal/usage"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The chart is a window, and a store that mostly predates it read as if the
// visible bar were the whole shape — while Range, two lines above, named
// months the chart never draws (#854).
func TestStatsSaysHowMuchIsOlderThanTheChart(t *testing.T) {
	months := make([]stats.MonthStats, 12)
	months[0] = stats.MonthStats{Month: "2025-09", Messages: 9}
	r := stats.Report{
		TotalSessions: 40, TotalMessages: 40,
		Monthly:   months,
		Sparkline: "█▁▁▁▁▁▁▁▁▁▁▁",
		DateRange: stats.DateRangeStats{Start: "2025-06-01", End: "2025-09-26"},
	}
	var out strings.Builder
	printStats(&out, r)
	got := out.String()
	if !strings.Contains(got, "31 of 40 messages are older than the chart") {
		t.Errorf("the chart does not say what it leaves out:\n%s", got)
	}

	// A store that fits inside the window says nothing: the chart is the whole
	// shape there, and a line about zero hidden messages is noise.
	inside := r
	inside.TotalMessages = 9
	inside.TotalSessions = 9
	var fits strings.Builder
	printStats(&fits, inside)
	if strings.Contains(fits.String(), "older than the chart") {
		t.Errorf("a store inside the window was told part of it is hidden:\n%s", fits.String())
	}

	// And a store where the window holds most of the work stays quiet too —
	// the line is for the case where the chart misleads, not for arithmetic.
	most := r
	most.TotalMessages = 12
	var mostOut strings.Builder
	printStats(&mostOut, most)
	if strings.Contains(mostOut.String(), "older than the chart") {
		t.Errorf("a mostly-visible store got the warning:\n%s", mostOut.String())
	}
}

func TestStatsRendersLocalCompactionRecoveryWithoutInventingABaseline(t *testing.T) {
	var out bytes.Buffer
	printStats(&out, stats.Report{
		TotalSessions: 1,
		Recall: usage.Summary{Compaction: &usage.CompactionSummary{
			Captures: 3, Measured: 2, Pending: 1, MedianActions: 3.5, P75Actions: 5,
		}},
	})
	got := out.String()
	for _, want := range []string{
		"After compaction 2 first edits · median 3.5 raw actions before edit · p75 5",
		"Compact samples   1 pending · 0 unmeasured",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stats missing %q:\n%s", want, got)
		}
	}
	for _, absent := range []string{"median 28", "p75 61"} {
		if strings.Contains(got, absent) {
			t.Errorf("stats invented maintainer baseline %q:\n%s", absent, got)
		}
	}
}

func TestStatsRendersUnmeasuredCompactionsWithoutSuccessMetric(t *testing.T) {
	var out bytes.Buffer
	printStats(&out, stats.Report{
		TotalSessions: 1,
		Recall: usage.Summary{Compaction: &usage.CompactionSummary{
			Captures: 2, Unmeasured: 2,
		}},
	})
	got := out.String()
	if !strings.Contains(got, "Compact samples   0 pending · 2 unmeasured") {
		t.Errorf("unmeasured state was not named:\n%s", got)
	}
	if strings.Contains(got, "After compaction") {
		t.Errorf("unmeasured state claimed a first-edit metric:\n%s", got)
	}
}

func TestStatsCreditLineSingular(t *testing.T) {
	withStatsStores(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-tmp-alpha", "credit.jsonl"), "credit", []string{
		`{"type":"assistant","sessionId":"credit","timestamp":"2026-05-04T10:01:00Z","message":{"role":"assistant","content":"deja-vu recalled: the webhook retry cap — reusing it."}}`,
	})
	out, err := captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"déjà vu" 1 time (`) {
		for line := range strings.SplitSeq(out, "\n") {
			if strings.Contains(line, "Credited aloud") {
				t.Fatalf("credit line: %q", line)
			}
		}
		t.Fatalf("no credit line in:\n%s", out)
	}
}

// A filter that matches nothing is not an unbuilt index. `deja stats --since
// 30d` over a store whose sessions are all older answered "nothing indexed yet
// — run `deja index`", which is advice for a state deja is not in: indexing
// changes nothing and doctor reports the stores as found. `last` learned to say
// what emptied the result in #637; stats was the screen still guessing.
func TestStatsNamesTheFilterThatEmptiedIt(t *testing.T) {
	tmp := hermeticEnv(t)
	writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "work", "one.jsonl"), "narrow", []string{
		`{"type":"user","sessionId":"narrow","timestamp":"2026-01-05T10:00:00Z",` +
			`"message":{"role":"user","content":"the migration ran twice"}}`,
	})
	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"stats", "--since", "30d"}, "since 30d"},
		{[]string{"stats", "--harness", "codex"}, `harness "codex"`},
		{[]string{"stats", "--project", "nowhere"}, `project "nowhere"`},
	} {
		out, err := captureRun(t, c.args...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "run `deja index`") {
			t.Errorf("%v sent the reader after a build that changes nothing:\n%s", c.args, out)
		}
		if !strings.Contains(out, "no sessions match "+c.want) {
			t.Errorf("%v does not name what emptied it:\n%s", c.args, out)
		}
	}

	// --since earns the extra line `last` prints: every session is older, and
	// the newest one dates the window the reader would have to widen to.
	out, err := captureRun(t, "stats", "--since", "30d")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2026-01-05") {
		t.Errorf("the window note does not date the newest session:\n%s", out)
	}

	// And an index with nothing in it keeps the advice that fits it, filter or
	// no filter — there the build is exactly what is missing.
	hermeticEnv(t)
	if err = index.Ensure(filepath.Join(t.TempDir(), "index.db"), "", false, nil); err != nil {
		t.Fatal(err)
	}
	out, err = captureRun(t, "stats", "--since", "30d")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nothing indexed yet") {
		t.Errorf("an empty index lost the advice that fits it:\n%s", out)
	}
}

func setupNoIndexClaudeStore(t *testing.T, withSession bool) string {
	t.Helper()
	_ = hermeticEnv(t)
	nonexistentDir := filepath.Join(t.TempDir(), "never-created", "deja")
	t.Setenv("DEJA_DIR", nonexistentDir)
	t.Setenv("DEJA_INDEX_DIR", nonexistentDir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), "xdg-cache"))
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	home := os.Getenv("HOME")
	claudeCfg := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeCfg)
	if !withSession {
		return nonexistentDir
	}
	projDir := filepath.Join(claudeCfg, "projects", "-Users-alex-demo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"fix jwt key rotation"},"timestamp":"2026-10-01T10:00:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","content":"rotated keys in auth middleware"},"timestamp":"2026-10-01T10:01:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "session-1.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	return nonexistentDir
}

func captureStatsCall(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	var callErr error
	out := captureStdoutCall(t, func() {
		callErr = runStats(dir, args)
	})
	return out, callErr
}

func TestStatsNoIndexTextDoesNotCreateDir(t *testing.T) {
	nonexistentDir := setupNoIndexClaudeStore(t, true)

	textOut, err := captureStatsCall(t, nonexistentDir, "--no-index")
	if err != nil {
		t.Fatalf("runStats --no-index: %v", err)
	}
	if _, serr := os.Stat(nonexistentDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expected index dir not to be created, got stat err: %v", serr)
	}
	if !strings.Contains(textOut, "local agent stores") {
		t.Fatalf("expected local agent stores subtitle, got:\n%s", textOut)
	}
	if strings.Contains(textOut, "Recall") {
		t.Fatalf("expected --no-index text report to omit Recall section, got:\n%s", textOut)
	}
	if !strings.Contains(textOut, "npx @vshulcz/deja-vu install --auto") {
		t.Fatalf("expected unwired install hint in text output, got:\n%s", textOut)
	}
	if !strings.Contains(textOut, "Sessions") || !strings.Contains(textOut, "1") || !strings.Contains(textOut, "2") {
		t.Fatalf("expected session and message counts in text output, got:\n%s", textOut)
	}
}

func TestStatsNoIndexJSONDoesNotWriteIndexOrHint(t *testing.T) {
	nonexistentDir := setupNoIndexClaudeStore(t, true)

	jsonOut, err := captureStatsCall(t, nonexistentDir, "--no-index", "--json")
	if err != nil {
		t.Fatalf("runStats --no-index --json: %v", err)
	}
	if _, serr := os.Stat(nonexistentDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expected index dir not to be created after --json, got stat err: %v", serr)
	}
	if strings.Contains(jsonOut, "install --auto") {
		t.Fatalf("expected --json output not to contain install hint, got:\n%s", jsonOut)
	}
	var rep stats.Report
	if jerr := json.Unmarshal([]byte(jsonOut), &rep); jerr != nil {
		t.Fatalf("invalid json output: %v\n%s", jerr, jsonOut)
	}
	if rep.TotalSessions != 1 || rep.TotalMessages != 2 {
		t.Fatalf("unexpected report counts: sessions=%d messages=%d", rep.TotalSessions, rep.TotalMessages)
	}
}

func TestStatsNoIndexOmitsInstallHintOnceWired(t *testing.T) {
	nonexistentDir := setupNoIndexClaudeStore(t, true)

	if _, err := captureRun(t, "install", "claude-auto", "--no-index"); err != nil {
		t.Fatalf("install claude-auto --no-index: %v", err)
	}

	textOut, err := captureStatsCall(t, nonexistentDir, "--no-index")
	if err != nil {
		t.Fatalf("runStats --no-index after install: %v", err)
	}
	if _, serr := os.Stat(nonexistentDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expected index dir not to exist when install used --no-index, got stat err: %v", serr)
	}
	if strings.Contains(textOut, "npx @vshulcz/deja-vu install --auto") {
		t.Fatalf("expected wired setup to omit install hint in text output, got:\n%s", textOut)
	}
}

func TestStatsNoIndexRejectsIncompatibleFlags(t *testing.T) {
	nonexistentDir := setupNoIndexClaudeStore(t, false)
	for _, flag := range []string{"--redaction"} {
		if _, err := captureStatsCall(t, nonexistentDir, "--no-index", flag); err == nil {
			t.Fatalf("expected error for --no-index %s, got nil", flag)
		}
	}
}

func TestStatsNoIndexEmptyStoresMessage(t *testing.T) {
	nonexistentDir := setupNoIndexClaudeStore(t, false)

	out, err := captureStatsCall(t, nonexistentDir, "--no-index")
	if err != nil {
		t.Fatalf("runStats --no-index on empty stores: %v", err)
	}
	if _, serr := os.Stat(nonexistentDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expected index dir not to be created on empty stores, got stat err: %v", serr)
	}
	if !strings.Contains(out, "no agent sessions found in local stores") {
		t.Fatalf("expected empty-store message, got:\n%s", out)
	}
}

func TestStatsNoIndexHarnessAndNarrowedFilter(t *testing.T) {
	nonexistentDir := setupNoIndexClaudeStore(t, true)

	claudeJSON, err := captureStatsCall(t, nonexistentDir, "--no-index", "--harness", "claude", "--json")
	if err != nil {
		t.Fatalf("runStats --no-index --harness claude --json: %v", err)
	}
	var rep stats.Report
	if jerr := json.Unmarshal([]byte(claudeJSON), &rep); jerr != nil {
		t.Fatalf("invalid json output: %v\n%s", jerr, claudeJSON)
	}
	if rep.TotalSessions != 1 || rep.TotalMessages != 2 {
		t.Fatalf("unexpected counts for --harness claude: sessions=%d messages=%d", rep.TotalSessions, rep.TotalMessages)
	}

	narrowOut, err := captureStatsCall(t, nonexistentDir, "--no-index", "--project", "nonexistent")
	if err != nil {
		t.Fatalf("runStats --no-index --project nonexistent: %v", err)
	}
	if !strings.Contains(narrowOut, "no sessions match") {
		t.Fatalf("expected narrowed filter message, got:\n%s", narrowOut)
	}
	if _, serr := os.Stat(nonexistentDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expected index dir not to be created after filtered runs, got stat err: %v", serr)
	}
}

// stats is the one screen deja calls "wrapped for sharing", and it named the
// other machine's project while every other surface withheld it (#966).
func TestStatsObeysTheTrustPolicy(t *testing.T) {
	tmp := hermeticEnv(t)
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := `{"type":"user","message":{"role":"user","content":"local work on the ticker"},"timestamp":"2026-07-11T10:00:00Z","sessionId":"loc","cwd":"/proj"}` + "\n"
	if err := os.WriteFile(filepath.Join(store, "loc.jsonl"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	exp := filepath.Join(tmp, "transfer")
	if err := os.MkdirAll(exp, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(index.SyncRecord{Harness: "claude", SessionID: "p1", Project: "secret/api", Role: "user", Text: "peer text"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(exp, "deja-sync-x.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	if err = index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = captureRun(t, "sync", "import", exp); err != nil {
		t.Fatal(err)
	}

	out, err := captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "imported:secret") {
		t.Fatalf("the imported project is not in stats at all:\n%s", out)
	}

	policyFile := filepath.Join(tmp, "policy.json")
	if err = os.WriteFile(policyFile, []byte(`{"activations":{"search":{"local":true,"imported":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", policyFile)

	out, err = captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "imported:secret") {
		t.Errorf("stats named a project the policy hides:\n%s", out)
	}
	note, err := captureRunStderr(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "trust policy hides") {
		t.Errorf("stats dropped sessions without saying why: %q", note)
	}
}

// The rule that emptied the report is named a line above, so "nothing indexed
// yet — run `deja index`" is advice for a state deja is not in: the backside
// `last` grew in #949 and stats kept (#983).
func TestStatsEmptiedByPolicyDoesNotAdviseAnIndexRun(t *testing.T) {
	tmp := hermeticEnv(t)
	exp := filepath.Join(tmp, "transfer")
	if err := os.MkdirAll(exp, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(index.SyncRecord{Harness: "claude", SessionID: "peer", Project: "work/api", Role: "user", Text: "peer work on the vault"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(exp, "deja-sync-x.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	if err = index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = captureRun(t, "sync", "import", exp); err != nil {
		t.Fatal(err)
	}
	policyFile := filepath.Join(tmp, "policy.json")
	if err = os.WriteFile(policyFile, []byte(`{"activations":{"search":{"local":true,"imported":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", policyFile)

	out, err := captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "nothing indexed yet") {
		t.Errorf("an index full of withheld sessions was called unbuilt:\n%s", out)
	}
	if !strings.Contains(out, "trust policy") {
		t.Errorf("stats does not name the rule that emptied it:\n%s", out)
	}

	// A machine with nothing indexed keeps the advice that fits it.
	tmp2 := hermeticEnv(t)
	dir2 := filepath.Join(tmp2, "index.db")
	if err = index.Ensure(dir2, "", false, nil); err != nil {
		t.Fatal(err)
	}
	out, err = captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nothing indexed yet") {
		t.Errorf("an empty index lost its advice:\n%s", out)
	}
}

// `deja stats --project payments` narrowed the sessions and printed the
// machine's spans and recall figures beside them. The spans follow the filter;
// the recall figures cannot, and the screen says so.
func TestStatsProjectFilterNarrowsSpansAndLabelsRecall(t *testing.T) {
	tmp := hermeticEnv(t)
	root := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "none.db"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	edit := func(id, cwd, file string) {
		dir := filepath.Join(root, strings.ReplaceAll(cwd, "/", "-"))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		lines := []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":"shorten the pool lifetime"}}`, id, cwd, at),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":%q,"old_string":"cfg.MaxConnLifetime = 30 * time.Minute","new_string":"cfg.MaxConnLifetime = 4 * time.Minute"}}]}}`, id, cwd, at, file),
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit("pay1", "/work/payments", "/work/payments/pool.go")
	edit("bill1", "/work/billing", "/work/billing/pool.go")
	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	all, _, err := index.SpanInventoryWhere(dir, nil)
	if err != nil || all != 2 {
		t.Fatalf("premise: the store holds %d spans (%v), want 2", all, err)
	}
	some, _, err := index.SpanInventoryWhere(dir, func(m index.SessionMeta) bool { return m.ID == "pay1" })
	if err != nil || some != 1 {
		t.Fatalf("narrowed to one session: %d spans (%v), want 1", some, err)
	}

	var out bytes.Buffer
	printStats(&out, stats.Report{TotalSessions: 1, TotalMessages: 1, RecallMachineWide: true})
	if !strings.Contains(out.String(), "whole machine") {
		t.Fatalf("filtered stats printed machine-wide recall unlabelled:\n%s", out.String())
	}
}

// Three of the six spellings `deja help` documents came back empty on a store
// that holds those records. `--role tool` because stats compared the stored
// name to the documented alias; `--role command`, `--role files` and `--role
// edit` because the index withholds work records from a caller that did not ask
// for them and stats asked for everything, then narrowed afterwards (#3592).
func TestStatsReachesEveryRoleItDocuments(t *testing.T) {
	tmp := hermeticEnv(t)
	at := "2026-08-20T10:00:0%dZ"
	writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "work", "one.jsonl"), "roles", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"roles","timestamp":%q,"cwd":"/work/app",`+
			`"message":{"role":"user","content":"the api will not start"}}`, fmt.Sprintf(at, 0)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"roles","timestamp":%q,"cwd":"/work/app",`+
			`"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"docker compose up -d db"}}]}}`, fmt.Sprintf(at, 1)),
		fmt.Sprintf(`{"type":"user","sessionId":"roles","timestamp":%q,"cwd":"/work/app",`+
			`"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"Container db Started"}]}}`, fmt.Sprintf(at, 2)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"roles","timestamp":%q,"cwd":"/work/app",`+
			`"message":{"role":"assistant","content":[{"type":"text","text":"the database was down"}]}}`, fmt.Sprintf(at, 3)),
	})
	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	messages := regexp.MustCompile(`(?m)^Messages\s+(\d+)`)
	for _, role := range []string{"user", "assistant", "tool", "tool-output", "command"} {
		out, err := captureRun(t, "stats", "--role", role)
		if err != nil {
			t.Fatal(err)
		}
		m := messages.FindStringSubmatch(out)
		if m == nil {
			t.Errorf("stats --role %s found nothing on a store that holds those records:\n%s", role, out)
			continue
		}
		if m[1] == "0" {
			t.Errorf("stats --role %s counted zero:\n%s", role, out)
		}
	}

	// A role the store genuinely holds none of says so, rather than reporting
	// an unbuilt index — the whole point of letting the role reach the query is
	// that it empties the retrieval when it matches nothing.
	out, err := captureRun(t, "stats", "--role", "edit")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "run `deja index`") {
		t.Errorf("a role with no records was reported as an unbuilt index:\n%s", out)
	}
	if !strings.Contains(out, "holds no edit records") {
		t.Errorf("stats does not say the store records no edits:\n%s", out)
	}
}

var sgrRe = regexp.MustCompile("\x1b\\[([0-9;]*)m")

// sgrOpenAtEnd reports whether the line leaves a colour or attribute switched
// on. Anything still open bleeds into the lines that follow it.
func sgrOpenAtEnd(line string) bool {
	open := false
	for _, m := range sgrRe.FindAllStringSubmatch(line, -1) {
		open = m[1] != "0" && m[1] != ""
	}
	return open
}

func TestStatHarnessTagClosesItsEscapes(t *testing.T) {
	for _, h := range []string{"claude", "codex", "opencode", "cursor", "gemini", "aider", "antigravity", "other"} {
		tag := statHarnessTag(h, true)
		if !strings.Contains(tag, "["+h+"]") {
			t.Fatalf("%s: tag lost its name: %q", h, tag)
		}
		if sgrOpenAtEnd(tag) {
			t.Fatalf("%s: tag ends with an attribute still open: %q", h, tag)
		}
	}
}

// The two stats lines that embed a harness tag: the counts after it and the
// line under it used to render bold because the tag re-armed bold with no
// closer.
func TestStatsHarnessLinesLeaveNothingOpen(t *testing.T) {
	byHarness := fmt.Sprintf("  %s%s %4d sessions  %5d messages", statHarnessTag("claude", true), strings.Repeat(" ", 7), 1, 24)
	longest := fmt.Sprintf("  Longest session  %d messages · %s · %s", 24, statHarnessTag("claude", true), "retry budget reset")
	for _, line := range []string{byHarness, longest} {
		if sgrOpenAtEnd(line) {
			t.Fatalf("line ends with an attribute still open: %q", line)
		}
	}
}

// "Recalls served" fell from 8100 to 101 when the log rotated, with nothing
// saying why (#763).
func TestStatsSaysSinceWhenTheLogHasAStart(t *testing.T) {
	var buf bytes.Buffer
	since := time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC)
	printStats(&buf, stats.Report{TotalSessions: 1, Recall: usage.Summary{Recalls: 101, Since: since}})
	if !strings.Contains(buf.String(), "Memory served    101 since "+search.DisplayDate(since)+" · 101 asked for by agents, 0 injected by hooks") {
		t.Errorf("output: %q", recallLine(buf.String()))
	}

	// No events, no period: an invented date would be worse than none. The
	// report needs a session for stats to print its body at all.
	buf.Reset()
	printStats(&buf, stats.Report{TotalSessions: 1, Recall: usage.Summary{}})
	if !strings.Contains(buf.String(), "Memory served    0\n") {
		t.Errorf("empty log: %q", recallLine(buf.String()))
	}
}

func recallLine(out string) string {
	for l := range strings.SplitSeq(out, "\n") {
		if strings.Contains(l, "Memory served") {
			return l
		}
	}
	return out
}

func TestMonthlyTotal(t *testing.T) {
	if got := monthlyTotal(nil); got != 0 {
		t.Errorf("nil = %d", got)
	}
	empty := make([]stats.MonthStats, 12)
	if got := monthlyTotal(empty); got != 0 {
		t.Errorf("twelve empty months = %d", got)
	}
	empty[3].Messages = 5
	empty[9].Messages = 2
	if got := monthlyTotal(empty); got != 7 {
		t.Errorf("total = %d, want 7", got)
	}
}

// Twelve empty bars is what a broken index looks like, and a store whose work
// is simply older than a year drew exactly that (#703).
func TestStatsSparklineSaysWhatItCoversWhenTheYearIsEmpty(t *testing.T) {
	var buf bytes.Buffer
	r := stats.Report{
		TotalSessions: 4,
		Monthly:       make([]stats.MonthStats, 12),
		Sparkline:     "▁▁▁▁▁▁▁▁▁▁▁▁",
		DateRange:     stats.DateRangeStats{Start: "2025-06-24", End: "2025-06-27"},
	}
	printStats(&buf, r)
	out := buf.String()
	if !strings.Contains(out, "none — this store covers Jun 24 2025 → Jun 27 2025") {
		t.Errorf("empty year: %q", sparklineSection(out))
	}
	if strings.Contains(out, "▁▁▁▁▁▁▁▁▁▁▁▁") {
		t.Errorf("still drew the empty sparkline: %q", sparklineSection(out))
	}

	// A store with work inside the window keeps its chart.
	buf.Reset()
	r.Monthly[10].Messages = 8
	r.Sparkline = "▁▁▁▁▁▁▁▁▁▁█▁"
	printStats(&buf, r)
	if !strings.Contains(sparklineSection(buf.String()), "###") {
		t.Errorf("chart lost: %q", sparklineSection(buf.String()))
	}
}

func sparklineSection(out string) string {
	i := strings.Index(out, "Last 12 months")
	if i < 0 {
		return out
	}
	rest := out[i:]
	if j := strings.Index(rest, "\n\n"); j > 0 {
		return rest[:j]
	}
	return rest
}

// Each month's name sits under its own bar: the chart used to be twelve
// one-cell bars followed by twelve labels, so no label was under its bar.
func TestMonthChartPutsEachLabelUnderItsBar(t *testing.T) {
	months := make([]stats.MonthStats, 12)
	for i := range months {
		months[i].Month = fmt.Sprintf("2026-%02d", i+1)
	}
	months[2].Messages = 10
	lines := monthChart(months, false)
	bottom, labels := lines[len(lines)-2], lines[len(lines)-1]
	at := strings.Index(bottom, "#")
	if at < 0 || labels[at:at+3] != "Mar" || bottom[at:at+3] != "###" {
		t.Errorf("bar and label disagree:\n%s\n%s", bottom, labels)
	}
}

// `deja restore` matters at one panicked moment, and nobody reads a command
// list then. The number is stated where someone reads calmly, and it is their
// own data (#577).
func TestStatsNamesWhatRestoreCanRecover(t *testing.T) {
	tmp := hermeticEnv(t)
	root := filepath.Join(tmp, "claude", "proj-s")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	body := `{"type":"user","sessionId":"sp1","cwd":"/w","timestamp":"2026-07-20T10:00:00Z","message":{"role":"user","content":"fix the pool"}}` + "\n" +
		`{"type":"assistant","sessionId":"sp1","cwd":"/w","timestamp":"2026-07-20T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Edit","input":{"file_path":"/w/pool.go","old_string":"the bytes that stopped existing","new_string":"new"}}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(root, "sp1.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Recover") || !strings.Contains(out, "1 span your agents replaced") {
		t.Fatalf("stats does not say what can be recovered:\n%s", out)
	}
	if !strings.Contains(out, "deja restore") {
		t.Fatalf("the command is not named:\n%s", out)
	}
	// Singular reads right: "1 spans across 1 files" is the kind of thing that
	// makes a page look unfinished.
	if strings.Contains(out, "1 spans") || strings.Contains(out, "1 files") {
		t.Fatalf("plural disagreement:\n%s", out)
	}
}

// A store with nothing to recover says nothing: a zero here is an invitation
// to a command that would answer nothing.
func TestStatsSilentWithNoSpans(t *testing.T) {
	tmp := hermeticEnv(t)
	root := filepath.Join(tmp, "claude", "proj-n")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	body := `{"type":"user","sessionId":"n1","cwd":"/w","timestamp":"2026-07-20T10:00:00Z","message":{"role":"user","content":"just talking"}}` + "\n"
	if err := os.WriteFile(filepath.Join(root, "n1.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := captureRun(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Recover") || strings.Contains(out, "deja restore") {
		t.Fatalf("offered recovery on a store with nothing to recover:\n%s", out)
	}
}

// The note says a rule hides matching sessions, and stats counted every hidden
// session in the store — so `deja stats --project alpha` reported the sessions
// hidden in beta as matching ones (#2816, the class #2766 and #2794 fixed for
// how and friction).
func TestStatsCountsTheWithheldSessionsItsFiltersWouldShow(t *testing.T) {
	tmp := hermeticEnv(t)
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	for _, p := range []struct{ project, id string }{{"alpha", "aaaa0001"}, {"beta", "bbbb0001"}} {
		dir := filepath.Join(root, "-"+p.project)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := `{"type":"user","timestamp":"2026-07-10T10:00:00Z","sessionId":"` + p.id +
			`-1111-4000-8000-d6e7f8a9b0c1","cwd":"/` + p.project +
			`","message":{"role":"user","content":"the pool is too small"}}`
		if err := os.WriteFile(filepath.Join(dir, p.id+".jsonl"), []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.Ensure(filepath.Join(tmp, "index.db"), "", false, nil); err != nil {
		t.Fatal(err)
	}
	pol := filepath.Join(tmp, "policy.json")
	if err := os.WriteFile(pol, []byte(`{"activations":{"search":{"local":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", pol)

	note, err := captureRunStderr(t, "stats", "--project", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "hides 1 matching session") {
		t.Errorf("one hidden session is in alpha; the note counts the store:\n%s", note)
	}

	// And without a filter the number is the store's again.
	note, err = captureRunStderr(t, "stats")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "hides 2 matching sessions") {
		t.Errorf("with no filter both hidden sessions match:\n%s", note)
	}
}

// A bare word is not a flag: `stats extra` used to be refused as `unknown
// flag "extra"` (#6428), and the reader's scope word now gets pointed at the
// flag that takes it.
func TestStatsNamesAPositionalArgumentAnArgument(t *testing.T) {
	for _, tc := range []struct{ arg, want string }{
		{"extra", `stats: unexpected argument "extra" — a scope goes in --harness, --project, or --since`},
		{"--bogus", `stats: unknown flag "--bogus" — ` + "`deja stats --help` lists its flags"},
	} {
		if _, err := parseStatsArgs([]string{tc.arg}); err == nil || err.Error() != tc.want {
			t.Errorf("parseStatsArgs(%q) = %v, want %q", tc.arg, err, tc.want)
		}
	}
}
