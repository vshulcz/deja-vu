package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

// handoffEdgeStore indexes the Claude transcripts of one project and runs from
// that project's checkout: busy01, the newest conversation, finished and about
// something else; mid01, which stops on a user request nobody answered; and two
// transcripts with no messages, empty01 (a zero-byte file) and empty02 (only a
// system record). The tests call runHandoff without --exec, so Codex is never
// launched and the package is read as printed (#6788).
func handoffEdgeStore(t *testing.T) string {
	t.Helper()
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.ToSlash(work)
	base := time.Now().Add(-3 * time.Hour).UTC()
	at := func(minutes int) string { return base.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339) }
	rec := func(id, role, text, ts string) string {
		return `{"type":"` + role + `","message":{"role":"` + role + `","content":"` + text + `"},"timestamp":"` + ts +
			`","sessionId":"` + id + `","cwd":"` + cwd + `"}` + "\n"
	}
	files := map[string]string{
		"mid01.jsonl": rec("mid01", "user", "set up the nightly backup job", at(0)) +
			rec("mid01", "assistant", "Added the cron entry and verified the backup ran.", at(1)) +
			rec("mid01", "user", "now also prune backups older than 30 days", at(2)),
		"busy01.jsonl": rec("busy01", "user", "rotate the staging TLS cert", at(60)) +
			rec("busy01", "assistant", "Rotated the staging TLS cert and every health check passes.", at(61)),
		"empty01.jsonl": "",
		"empty02.jsonl": `{"type":"system","subtype":"init","timestamp":"` + at(120) + `","sessionId":"empty02","cwd":"` + cwd + `"}` + "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(store, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(work)
	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A session with nothing in it has nothing to hand off, and its id must not
// turn into "the newest session here": handing busy01 over under the id that
// was asked for would give Codex work nobody chose (#6788).
func TestHandoffOfAnEmptySessionPicksNothingElse(t *testing.T) {
	dir := handoffEdgeStore(t)

	// The premise: from this checkout an unrelated conversation is on offer.
	// With no id, handoff picks busy01, the newest session of the project.
	var out bytes.Buffer
	if err := runHandoff(dir, []string{"--to", "codex"}, &out); err != nil || !strings.Contains(out.String(), "session busy01") {
		t.Fatalf("handoff --to codex with no id: error %v, output %q; want busy01's package", err, out.String())
	}

	for _, id := range []string{"empty01", "empty02"} {
		out.Reset()
		err := runHandoff(dir, []string{"--to", "codex", id}, &out)
		if err == nil || !strings.Contains(err.Error(), `no session matches "`+id+`"`) {
			t.Errorf("handoff --to codex %s: error %v; want a refusal naming %s", id, err, id)
		}
		if out.Len() != 0 {
			t.Errorf("handoff --to codex %s printed a package anyway:\n%s", id, out.String())
		}
	}
}

// A session that ends on a request the assistant never answered hands that
// request on as the open one: named as the latest request, last in "Where it
// stopped" with nothing after it, and never reported as done (#6788).
func TestHandoffOfASessionEndingMidTaskKeepsTheRequestOpen(t *testing.T) {
	dir := handoffEdgeStore(t)
	var out bytes.Buffer
	if err := runHandoff(dir, []string{"--to", "codex", "mid01"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	_, quoted, ok := strings.Cut(got, "--- begin quoted session")
	if !ok {
		t.Fatalf("no quoted session:\n%s", got)
	}
	quoted, _, _ = strings.Cut(quoted, "--- end quoted session ---")

	const ask = "now also prune backups older than 30 days"
	objective := regexp.MustCompile(`(?m)^Objective\n- Session started with: set up the nightly backup job \[[^\]]+\]\n` +
		`- Latest request: ` + regexp.QuoteMeta(ask) + ` \[[^\]]+\]\n\n`)
	if !objective.MatchString(quoted) {
		t.Errorf("the objective is not the first request plus the open one as the latest request:\n%s", quoted)
	}
	_, tail, ok := strings.Cut(quoted, "## Where it stopped")
	if !ok {
		t.Fatalf("no \"Where it stopped\" section:\n%s", quoted)
	}
	if !strings.HasSuffix(strings.TrimSpace(tail), "**user:** "+ask) {
		t.Errorf("\"Where it stopped\" does not end on the open request:\n%s", tail)
	}

	// Nothing in the package reports the open request, or the session, as
	// finished: the request only appears as the user's, and the one claim of
	// success is the assistant's own line about the step it did finish.
	for line := range strings.SplitSeq(quoted, "\n") {
		if strings.Contains(line, "prune") && !strings.HasPrefix(line, "- Latest request: ") && !strings.HasPrefix(line, "**user:** ") {
			t.Errorf("the open request shows up as something other than the user's ask: %q", line)
		}
		if strings.Contains(line, "backup ran") && line != "**assistant:** Added the cron entry and verified the backup ran." {
			t.Errorf("the earlier step's success is restated outside the assistant's own words: %q", line)
		}
	}
	if done := regexp.MustCompile(`(?i)\b(done|completed?|succeeded|finished|resolved)\b`).FindString(quoted); done != "" {
		t.Errorf("the package says %q about a session that stopped on an open request:\n%s", done, quoted)
	}
	if strings.Contains(got, "TLS") {
		t.Errorf("the package carries another session's work:\n%s", got)
	}
}
