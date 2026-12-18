package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
