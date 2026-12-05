package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func writeSurfacePolicy(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", p)
}

func seedPolicyClaudeSession(t *testing.T, dirName, cwd, sid string, at time.Time, userText, assistantText string) {
	t.Helper()
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), dirName)
	ts := at.UTC().Format(time.RFC3339)
	ts2 := at.Add(time.Minute).UTC().Format(time.RFC3339)
	writeClaudeFixture(t, filepath.Join(store, sid+".jsonl"), sid, []string{
		`{"type":"user","sessionId":` + jsonQuoted(sid) + `,"cwd":` + jsonQuoted(cwd) + `,"timestamp":` + jsonQuoted(ts) + `,"message":{"role":"user","content":` + jsonQuoted(userText) + `}}`,
		`{"type":"assistant","sessionId":` + jsonQuoted(sid) + `,"cwd":` + jsonQuoted(cwd) + `,"timestamp":` + jsonQuoted(ts2) + `,"message":{"role":"assistant","content":` + jsonQuoted(assistantText) + `}}`,
	})
}

func seedPolicyClaudeTestSession(t *testing.T, dirName, cwd, sid, day string, cmd, out string) {
	t.Helper()
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), dirName)
	ts := day + "T10:00:00Z"
	writeClaudeFixture(t, filepath.Join(store, sid+".jsonl"), sid, []string{
		`{"type":"assistant","sessionId":` + jsonQuoted(sid) + `,"cwd":` + jsonQuoted(cwd) + `,"timestamp":` + jsonQuoted(ts) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"call-` + sid + `","name":"Bash","input":{"command":` + jsonQuoted(cmd) + `}}]}}`,
		`{"type":"user","sessionId":` + jsonQuoted(sid) + `,"cwd":` + jsonQuoted(cwd) + `,"timestamp":` + jsonQuoted(ts) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-` + sid + `","content":` + jsonQuoted(out) + `}]}}`,
	})
}

func seedPolicyImportedRecords(t *testing.T, dir string, recs []index.SyncRecord) {
	t.Helper()
	batch := t.TempDir()
	f, err := os.Create(filepath.Join(batch, "deja-sync-peera-1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, rec := range recs {
		if jerr := enc.Encode(rec); jerr != nil {
			_ = f.Close()
			t.Fatal(jerr)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := index.Import(dir, batch); err != nil || n == 0 {
		t.Fatalf("index.Import n=%d err=%v", n, err)
	}
}

func TestPolicySurfacesLogLast(t *testing.T) {
	assertAllWithheld := func(t *testing.T, dir, secret string) {
		t.Helper()
		var out bytes.Buffer
		if err := runLogTo(&out, dir, []string{"--last"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), secret) {
			t.Fatalf("text output leaked withheld digest:\n%s", out.String())
		}
		if !strings.Contains(strings.ToLower(out.String()), "withheld") {
			t.Fatalf("expected withheld message in text output, got:\n%s", out.String())
		}

		out.Reset()
		if err := runLogTo(&out, dir, []string{"--last", "--json"}); err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(out.Bytes(), &v); err != nil || v != nil {
			t.Fatalf("json output = %q (decoded=%#v, err=%v), want null", out.String(), v, err)
		}

		out.Reset()
		if err := runLogTo(&out, dir, []string{"--last", "--jsonl"}); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out.String()) != "" {
			t.Fatalf("jsonl output = %q, want empty", out.String())
		}
	}

	assertAllowedReturned := func(t *testing.T, dir, want, forbidden string) {
		t.Helper()
		var out bytes.Buffer
		if err := runLogTo(&out, dir, []string{"--last"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want) || strings.Contains(out.String(), forbidden) {
			t.Fatalf("text output want %q without %q, got:\n%s", want, forbidden, out.String())
		}

		out.Reset()
		if err := runLogTo(&out, dir, []string{"--last", "--json"}); err != nil {
			t.Fatal(err)
		}
		var sn usage.Snapshot
		if err := json.Unmarshal(out.Bytes(), &sn); err != nil {
			t.Fatalf("json decode: %v\n%s", err, out.String())
		}
		if !strings.Contains(sn.Digest, want) || strings.Contains(sn.Digest, forbidden) {
			t.Fatalf("json digest = %q, want %q without %q", sn.Digest, want, forbidden)
		}

		out.Reset()
		if err := runLogTo(&out, dir, []string{"--last", "--jsonl"}); err != nil {
			t.Fatal(err)
		}
		sn = usage.Snapshot{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &sn); err != nil {
			t.Fatalf("jsonl decode: %v\n%s", err, out.String())
		}
		if !strings.Contains(sn.Digest, want) || strings.Contains(sn.Digest, forbidden) {
			t.Fatalf("jsonl digest = %q, want %q without %q", sn.Digest, want, forbidden)
		}
	}

	t.Run("trust_policy_imported_fallback_and_withhold", func(t *testing.T) {
		hermeticEnv(t)
		writeSurfacePolicy(t, `{"activations":{"search":{"imported":false}}}`)

		dir := index.DefaultDir()
		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "allowed-digest-body", "", 1, 50, "", nil, []string{"work/allowed"})
		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "imported-secret-body", "", 1, 50, "", nil, []string{"imported:peer-a/secret"})
		assertAllowedReturned(t, dir, "allowed-digest-body", "imported-secret-body")

		hermeticEnv(t)
		writeSurfacePolicy(t, `{"activations":{"search":{"imported":false}}}`)
		dirOnly := index.DefaultDir()
		usage.RecordDigestPolicySessionsFrom(dirOnly, usage.KindHook, "only-imported-secret", "", 1, 50, "", nil, []string{"imported:peer-a/secret"})
		assertAllWithheld(t, dirOnly, "only-imported-secret")
	})

	t.Run("ignore_tagged_and_untagged_legacy_fallback_and_withhold", func(t *testing.T) {
		hermeticEnv(t)
		now := time.Now().UTC()
		seedPolicyClaudeSession(t, "-work-allowed", "/work/allowed", "a1", now, "allowed work", "Decision: allowed work ready.")
		seedPolicyClaudeSession(t, "-work-ignoredproj", "/work/ignoredproj", "i1", now, "ignored work", "Decision: ignoredproj key.")
		dir := index.DefaultDir()
		if err := index.Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
		writeSurfacePolicy(t, `{"ignore":["*ignoredproj*"]}`)

		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "allowed-after-ignore", "", 1, 50, "", nil, []string{"work/allowed"})
		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "tagged-ignored-secret", "", 1, 50, "", nil, []string{"work/ignoredproj"})
		assertAllowedReturned(t, dir, "allowed-after-ignore", "tagged-ignored-secret")

		hermeticEnv(t)
		seedPolicyClaudeSession(t, "-work-allowed", "/work/allowed", "a2", now, "allowed work", "Decision: allowed work ready.")
		seedPolicyClaudeSession(t, "-work-ignoredproj", "/work/ignoredproj", "i2", now, "ignored work", "Decision: ignoredproj key.")
		dirLegacy := index.DefaultDir()
		if err := index.Ensure(dirLegacy, "", true, nil); err != nil {
			t.Fatal(err)
		}
		writeSurfacePolicy(t, `{"ignore":["*ignoredproj*"]}`)
		usage.RecordDigestPolicySessionsFrom(dirLegacy, usage.KindHook, "allowed-over-legacy-ignored", "", 1, 50, "", nil, []string{"work/allowed"})
		usage.RecordDigest(dirLegacy, usage.KindHook, "legacy untagged digest referencing work/ignoredproj secret", 1, 50)
		assertAllowedReturned(t, dirLegacy, "allowed-over-legacy-ignored", "work/ignoredproj secret")

		hermeticEnv(t)
		seedPolicyClaudeSession(t, "-work-ignoredproj", "/work/ignoredproj", "i3", now, "ignored work", "Decision: ignoredproj key.")
		dirOnlyLegacy := index.DefaultDir()
		if err := index.Ensure(dirOnlyLegacy, "", true, nil); err != nil {
			t.Fatal(err)
		}
		writeSurfacePolicy(t, `{"ignore":["*ignoredproj*"]}`)
		usage.RecordDigest(dirOnlyLegacy, usage.KindHook, "only legacy digest for work/ignoredproj", 1, 50)
		assertAllWithheld(t, dirOnlyLegacy, "only legacy digest for work/ignoredproj")
	})

	t.Run("client_scope_tagged_and_untagged_legacy_fallback_and_withhold", func(t *testing.T) {
		hermeticEnv(t)
		writeSurfacePolicy(t, `{"clients":{"agent-a":{"projects":["work/allowed"]}}}`)
		t.Setenv("DEJA_CLIENT", "agent-a")

		dirTagged := index.DefaultDir()
		usage.RecordDigestPolicySessionsFrom(dirTagged, usage.KindHook, "client-allowed-digest", "", 1, 50, "", nil, []string{"work/allowed"})
		usage.RecordDigestPolicySessionsFrom(dirTagged, usage.KindHook, "client-other-secret", "", 1, 50, "", nil, []string{"work/other"})
		assertAllowedReturned(t, dirTagged, "client-allowed-digest", "client-other-secret")

		hermeticEnv(t)
		writeSurfacePolicy(t, `{"clients":{"agent-a":{"projects":["work/allowed"]}}}`)
		t.Setenv("DEJA_CLIENT", "agent-a")
		dirLegacyFallback := index.DefaultDir()
		usage.RecordDigestPolicySessionsFrom(dirLegacyFallback, usage.KindHook, "client-allowed-over-untagged", "", 1, 50, "", nil, []string{"work/allowed"})
		usage.RecordDigest(dirLegacyFallback, usage.KindHook, "legacy-untagged-secret", 1, 50)
		assertAllowedReturned(t, dirLegacyFallback, "client-allowed-over-untagged", "legacy-untagged-secret")

		hermeticEnv(t)
		writeSurfacePolicy(t, `{"clients":{"agent-a":{"projects":["work/allowed"]}}}`)
		t.Setenv("DEJA_CLIENT", "agent-a")
		dirOnlyUntagged := index.DefaultDir()
		usage.RecordDigest(dirOnlyUntagged, usage.KindHook, "only-untagged-secret", 1, 50)
		assertAllWithheld(t, dirOnlyUntagged, "only-untagged-secret")
	})
}

func TestPolicySurfacesRecap(t *testing.T) {
	hermeticEnv(t)
	now := time.Now().Add(-time.Hour).UTC()
	seedPolicyClaudeSession(t, "-work-allowed", "/work/allowed", "r-allow", now,
		"connection pool size?", "Decision: keep allowed-pool bounded at eight.")
	seedPolicyClaudeSession(t, "-work-other", "/work/other", "r-other", now,
		"other service queue?", "Decision: secret-other-queue uses partition-9.")
	seedPolicyClaudeSession(t, "-work-ignoredproj", "/work/ignoredproj", "r-ign", now,
		"ignored project question?", "Decision: secret-ignored-proj rotates salt.")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	seedPolicyImportedRecords(t, dir, []index.SyncRecord{
		{Harness: "claude", SessionID: "r-imp", Project: "peer-a/secret", Role: "user", Text: "imported question?", Time: now},
		{Harness: "claude", SessionID: "r-imp", Project: "peer-a/secret", Role: "assistant", Text: "Decision: secret-imported-token lives in vault-z.", Time: now.Add(time.Minute)},
	})

	writeSurfacePolicy(t, `{
		"ignore": ["*ignoredproj*"],
		"activations": {"search": {"imported": false}},
		"clients": {"agent-a": {"projects": ["work/allowed"]}}
	}`)
	t.Setenv("DEJA_CLIENT", "agent-a")

	var out bytes.Buffer
	if err := runRecap(dir, []string{"--since", "24h"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "allowed-pool") {
		t.Fatalf("recap text lost allowed session:\n%s", text)
	}
	for _, secret := range []string{"secret-other-queue", "secret-ignored-proj", "secret-imported-token"} {
		if strings.Contains(text, secret) {
			t.Fatalf("recap text leaked %q:\n%s", secret, text)
		}
	}

	out.Reset()
	if err := runRecap(dir, []string{"--since", "24h", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got recapJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("recap json decode: %v\n%s", err, out.String())
	}
	if len(got.Sessions) != 1 || got.Withheld != 3 {
		t.Fatalf("recap json sessions=%d withheld=%d, want 1 and 3 (%+v)", len(got.Sessions), got.Withheld, got)
	}
	rawJSON := out.String()
	for _, secret := range []string{"secret-other-queue", "secret-ignored-proj", "secret-imported-token"} {
		if strings.Contains(rawJSON, secret) {
			t.Fatalf("recap json leaked %q:\n%s", secret, rawJSON)
		}
	}
}

func TestPolicySurfacesTests(t *testing.T) {
	hermeticEnv(t)
	seedPolicyClaudeTestSession(t, "-work-allowed", "/work/allowed", "t-allow-1", "2026-04-01",
		"go test ./...", "--- FAIL: TestAllowedOnly (0.01s)\nFAIL\twork/allowed\t0.02s\nFAIL")
	seedPolicyClaudeTestSession(t, "-work-other", "/work/other", "t-other-1", "2026-04-02",
		"go test ./...", "--- FAIL: TestOtherClientFlaky (0.01s)\nFAIL\twork/other\t0.02s\nFAIL")
	seedPolicyClaudeTestSession(t, "-work-other", "/work/other", "t-other-2", "2026-04-03",
		"go test ./...", "--- FAIL: TestOtherClientFlaky (0.01s)\nFAIL\twork/other\t0.02s\nFAIL")
	seedPolicyClaudeTestSession(t, "-work-ignoredproj", "/work/ignoredproj", "t-ign-1", "2026-04-04",
		"go test ./...", "--- FAIL: TestIgnoredFlaky (0.01s)\nFAIL\twork/ignoredproj\t0.02s\nFAIL")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 4, 6, 10, 0, 0, 0, time.UTC)
	seedPolicyImportedRecords(t, dir, []index.SyncRecord{
		{Harness: "claude", SessionID: "t-imp-1", Project: "peer-a/secret", Role: "command", Text: "go test ./...", Time: t1},
		{Harness: "claude", SessionID: "t-imp-1", Project: "peer-a/secret", Role: "tool-output", Text: "--- FAIL: TestImportedFlaky (0.01s)\nFAIL\tpeer-a/secret\t0.02s\nFAIL", Time: t1.Add(time.Second)},
		{Harness: "claude", SessionID: "t-imp-2", Project: "peer-a/secret", Role: "command", Text: "go test ./...", Time: t2},
		{Harness: "claude", SessionID: "t-imp-2", Project: "peer-a/secret", Role: "tool-output", Text: "--- FAIL: TestImportedFlaky (0.01s)\nFAIL\tpeer-a/secret\t0.02s\nFAIL", Time: t2.Add(time.Second)},
	})

	writeSurfacePolicy(t, `{
		"ignore": ["*ignoredproj*"],
		"activations": {"search": {"imported": false}},
		"clients": {"agent-a": {"projects": ["work/allowed"]}}
	}`)
	t.Setenv("DEJA_CLIENT", "agent-a")

	var out bytes.Buffer
	if err := runTests(dir, nil, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, secret := range []string{"TestOtherClientFlaky", "TestIgnoredFlaky", "TestImportedFlaky"} {
		if strings.Contains(text, secret) {
			t.Fatalf("tests text leaked %q:\n%s", secret, text)
		}
	}

	out.Reset()
	if err := runTests(dir, []string{"--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got testsJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("tests json decode: %v\n%s", err, out.String())
	}
	if got.Runs != 1 || got.Withheld != 5 {
		t.Fatalf("tests json runs=%d withheld=%d, want runs=1 withheld=5 (%+v)", got.Runs, got.Withheld, got)
	}
	for _, r := range got.Repeats {
		if r.Name == "TestOtherClientFlaky" || r.Name == "TestIgnoredFlaky" || r.Name == "TestImportedFlaky" {
			t.Fatalf("tests json leaked repeat %q", r.Name)
		}
	}
}

func TestPolicySurfacesView(t *testing.T) {
	extractViewArrays := func(t *testing.T, page string) (sessionsJSON, recallsJSON, notesJSON string) {
		t.Helper()
		m := regexp.MustCompile(`(?s)const S=(.*?),R=(.*?),N=(.*?);\n`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("missing view page S/R/N script block")
		}
		return m[1], m[2], m[3]
	}

	t.Run("scoped_client_and_ignore_filter_notes_and_recalls", func(t *testing.T) {
		hermeticEnv(t)
		t.Chdir(t.TempDir())
		now := time.Now().UTC()
		seedPolicyClaudeSession(t, "-work-allowed", "/work/allowed", "v-allow", now, "allowed ui", "Decision: view-allowed-session.")
		seedPolicyClaudeSession(t, "-work-ignoredproj", "/work/ignoredproj", "v-ign", now, "ignored ui", "Decision: view-ignored-session.")
		seedPolicyClaudeSession(t, "-work-other", "/work/other", "v-other", now, "other ui", "Decision: view-other-session.")

		dir := index.DefaultDir()
		if err := index.Ensure(dir, "", false, nil); err != nil {
			t.Fatal(err)
		}

		notesFile := os.Getenv("DEJA_NOTES_FILE")
		ts := now.Format(time.RFC3339Nano)
		noteLines := strings.Join([]string{
			`{"ts":` + jsonQuoted(ts) + `,"project":"work/allowed","kind":"promoted","session":"claude:n1","state":"accepted","title":"allowed","text":"note-allowed-visible"}`,
			`{"ts":` + jsonQuoted(ts) + `,"project":"work/ignoredproj","kind":"promoted","session":"claude:n2","state":"accepted","title":"ignored","text":"note-ignored-secret"}`,
			`{"ts":` + jsonQuoted(ts) + `,"project":"work/other","kind":"promoted","session":"claude:n3","state":"accepted","title":"other","text":"note-other-secret"}`,
			`{"ts":` + jsonQuoted(ts) + `,"project":"","kind":"promoted","session":"claude:n4","state":"accepted","title":"unscoped","text":"note-unscoped-secret"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(notesFile, []byte(noteLines), 0o600); err != nil {
			t.Fatal(err)
		}

		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "recall-allowed-visible", "", 1, 40, "", nil, []string{"work/allowed"})
		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "recall-tagged-ignored-secret", "", 1, 40, "", nil, []string{"work/ignoredproj"})
		usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, "recall-other-client-secret", "", 1, 40, "", nil, []string{"work/other"})
		usage.RecordDigest(dir, usage.KindHook, "recall legacy mentioning work/ignoredproj secret", 1, 40)
		usage.RecordDigest(dir, usage.KindHook, "recall legacy untagged under scoped client", 1, 40)

		writeSurfacePolicy(t, `{
			"ignore": ["*ignoredproj*"],
			"clients": {"agent-a": {"projects": ["work/allowed"]}}
		}`)
		t.Setenv("DEJA_CLIENT", "agent-a")

		out := filepath.Join(t.TempDir(), "view.html")
		if _, _, err := writeViewHTML(dir, out); err != nil {
			t.Fatal(err)
		}
		page := readFileString(t, out)
		_, recallsRaw, notesRaw := extractViewArrays(t, page)

		if !strings.Contains(notesRaw, "note-allowed-visible") {
			t.Fatalf("allowed note missing from N: %s", notesRaw)
		}
		for _, secret := range []string{"note-ignored-secret", "note-other-secret", "note-unscoped-secret"} {
			if strings.Contains(notesRaw, secret) {
				t.Fatalf("view N leaked %q:\n%s", secret, notesRaw)
			}
		}
		if !strings.Contains(page, "Held back by the trust policy (search: local&#43;imported): 3.") {
			i := strings.Index(page, `id="tab-notes"`)
			snippet := page
			if i >= 0 {
				snippet = page[i:min(i+500, len(page))]
			}
			t.Fatalf("expected withheld note count 3 in view page, got:\n%s", snippet)
		}
		if !strings.Contains(page, "Held back by the trust policy (search: local&#43;imported): 4.") {
			t.Fatalf("expected withheld recall count 4 in view page")
		}

		if !strings.Contains(recallsRaw, "recall-allowed-visible") {
			t.Fatalf("allowed recall missing from R: %s", recallsRaw)
		}
		for _, secret := range []string{
			"recall-tagged-ignored-secret",
			"recall-other-client-secret",
			"recall legacy mentioning work/ignoredproj secret",
			"recall legacy untagged under scoped client",
		} {
			if strings.Contains(recallsRaw, secret) {
				t.Fatalf("view R leaked %q:\n%s", secret, recallsRaw)
			}
		}
	})

	t.Run("unscoped_ignore_withholds_legacy_recall_referencing_ignored_project", func(t *testing.T) {
		hermeticEnv(t)
		t.Chdir(t.TempDir())
		now := time.Now().UTC()
		seedPolicyClaudeSession(t, "-work-allowed", "/work/allowed", "u-allow", now, "allowed ui", "Decision: allowed ui.")
		seedPolicyClaudeSession(t, "-work-ignoredproj", "/work/ignoredproj", "u-ign", now, "ignored ui", "Decision: ignored ui.")

		dir := index.DefaultDir()
		if err := index.Ensure(dir, "", false, nil); err != nil {
			t.Fatal(err)
		}
		usage.RecordDigest(dir, usage.KindHook, "general untagged digest", 1, 20)
		usage.RecordDigest(dir, usage.KindHook, "legacy recall referencing work/ignoredproj details", 1, 20)

		writeSurfacePolicy(t, `{"ignore": ["*ignoredproj*"]}`)
		out := filepath.Join(t.TempDir(), "view.html")
		if _, _, err := writeViewHTML(dir, out); err != nil {
			t.Fatal(err)
		}
		page := readFileString(t, out)
		_, recallsRaw, _ := extractViewArrays(t, page)
		if !strings.Contains(recallsRaw, "general untagged digest") {
			t.Fatalf("expected general untagged digest to stay visible: %s", recallsRaw)
		}
		if strings.Contains(recallsRaw, "work/ignoredproj") {
			t.Fatalf("view R leaked legacy recall referencing ignored project: %s", recallsRaw)
		}
	})
}
