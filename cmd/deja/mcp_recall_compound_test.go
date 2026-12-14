package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestRecallCompoundFallbackRecoversZeroHitQueries(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	alphaWork := filepath.Join(tmp, "work", "alpha")
	if err := os.MkdirAll(filepath.Join(alphaWork, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	alphaStore := filepath.Join(claudeRoot, "-work-alpha")

	writeSess := func(id, ts, userMsg, assistantMsg string) {
		t.Helper()
		cwd := filepath.ToSlash(alphaWork)
		lines := []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"entrypoint":"cli","cwd":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`, id, cwd, ts, userMsg),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"entrypoint":"cli","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, id, cwd, ts, assistantMsg),
		}
		writeClaudeFixture(t, filepath.Join(alphaStore, id+".jsonl"), id, lines)
	}

	writeSess("s-snake", "2026-10-01T10:00:00Z", "staging worker stalls", "we configured retry backoff with jitter after staging overload")
	writeSess("s-kebab", "2026-10-02T10:00:00Z", "breaker trips too late", "lowered the circuit breaker timeout to avoid cascading stalls")
	writeSess("s-path", "2026-10-03T10:00:00Z", "where do outbox events flush", "the outbox relay inside ledger drains batches before shutdown")
	writeSess("s-camel", "2026-10-04T10:00:00Z", "connection waiter starvation", "acquire pool conn blocks when waiters exceed queue depth")
	writeSess("s-single", "2026-10-05T10:00:00Z", "orphan cleanup check", "orphan canary note without any matching second token")
	writeSess("s-direct", "2026-10-06T10:00:00Z", "direct hit check", "primary_exact_match_token resolved directly without splitting")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	t.Chdir(alphaWork)

	hasSession := func(q, wantID string) {
		t.Helper()
		got, err := rankRecall(dir, q, "", "", 5)
		if err != nil {
			t.Fatalf("rankRecall(%q): %v", q, err)
		}
		for _, h := range got.hits {
			if h.Session.ID == wantID {
				return
			}
		}
		t.Fatalf("rankRecall(%q) missing expected session %q; got %d hits", q, wantID, len(got.hits))
	}

	hasSession("retry_backoff_jitter", "s-snake")
	hasSession("circuit-breaker-timeout", "s-kebab")
	hasSession("internal/ledger/outbox_relay.go", "s-path")
	hasSession("AcquirePoolConn", "s-camel")
	hasSession("pool.AcquireConn", "s-camel")
	hasSession("primary_exact_match_token", "s-direct")

	wantZero := []string{
		`"retry_backoff_jitter"`,
		"11111111-2222-4333-8444-555555555555",
		"orphan_zzzzuniquetoken99",
	}
	for _, q := range wantZero {
		got, err := rankRecall(dir, q, "", "", 5)
		if err != nil {
			t.Fatalf("rankRecall(%q): %v", q, err)
		}
		if len(got.hits) != 0 {
			t.Errorf("rankRecall(%q) = %d hits (top %q), want 0 hits", q, len(got.hits), got.hits[0].Session.ID)
		}
	}
}

func TestRecallCompoundDoesNotBypassPolicyHidden(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	alphaWork := filepath.Join(tmp, "work", "alpha")
	betaWork := filepath.Join(tmp, "work", "beta")
	for _, d := range []string{alphaWork, betaWork} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "alpha-secret.jsonl"), "alpha-secret", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"alpha-secret","entrypoint":"cli","cwd":%q,"timestamp":"2026-10-10T10:00:00Z","message":{"role":"user","content":"secret_alpha_canary note"}}`, filepath.ToSlash(alphaWork)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"alpha-secret","entrypoint":"cli","cwd":%q,"timestamp":"2026-10-10T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"stored secret_alpha_canary only for alpha"}]}}`, filepath.ToSlash(alphaWork)),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-beta", "beta-decoy.jsonl"), "beta-decoy", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"beta-decoy","entrypoint":"cli","cwd":%q,"timestamp":"2026-10-10T09:00:00Z","message":{"role":"user","content":"secret alpha canary prose"}}`, filepath.ToSlash(betaWork)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"beta-decoy","entrypoint":"cli","cwd":%q,"timestamp":"2026-10-10T09:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"beta prose mentioning secret alpha canary"}]}}`, filepath.ToSlash(betaWork)),
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	polPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)
	polJSON := `{
		"require_clients": true,
		"clients": {
			"client-beta": {"read": true, "write": false, "projects": ["work/beta"]}
		},
		"client_tokens": {
			"client-beta": "` + sha256HexToken("token-beta") + `"
		}
	}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(betaWork)
	setMCPClient("")
	t.Cleanup(func() { setMCPClient("") })
	sess := newMCPClientSession("scope-beta-compound")
	sess.setClientName("client-beta")
	sess.setClientToken("token-beta")
	withMCPClientSession(sess, func() {
		got, err := rankRecall(dir, "secret_alpha_canary", "", "", 5)
		if err != nil {
			t.Fatalf("rankRecall: %v", err)
		}
		if got.policyHidden == 0 {
			t.Fatalf("expected policyHidden > 0 for hidden alpha match, got %d", got.policyHidden)
		}
		if len(got.hits) != 0 {
			t.Fatalf("expected 0 hits when primary hits were policy-hidden (must not fall back), got %d (%q)", len(got.hits), got.hits[0].Session.ID)
		}
	})
}
