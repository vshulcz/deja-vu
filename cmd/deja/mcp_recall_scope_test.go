package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestMCPRecallClientCWDScope(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	alphaWork := filepath.Join(tmp, "work", "alpha")
	if err := os.MkdirAll(filepath.Join(alphaWork, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	ruleSession := "alpha-rule-scope"
	alphaStore := filepath.Join(claudeRoot, "-work-alpha")
	writeClaudeFixture(t, filepath.Join(alphaStore, ruleSession+".jsonl"), ruleSession, []string{
		`{"type":"user","sessionId":"alpha-rule-scope","entrypoint":"cli","cwd":"` + filepath.ToSlash(alphaWork) + `","timestamp":"2026-11-17T10:00:00Z","message":{"role":"user","content":"always run ./scripts/check-alpha.sh before you call it done"}}`,
		`{"type":"assistant","sessionId":"alpha-rule-scope","entrypoint":"cli","cwd":"` + filepath.ToSlash(alphaWork) + `","timestamp":"2026-11-17T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"alpha_recall_scope_canary_6491"}]}}`,
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	t.Chdir(alphaWork)
	setMCPClient("")
	t.Cleanup(func() { setMCPClient("") })

	polPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)

	polJSON := `{
		"require_clients": true,
		"clients": {
			"cli": {"read": true, "write": true, "projects": ["*"]},
			"client-alpha": {"read": true, "write": false, "projects": ["work/alpha"]},
			"client-beta": {"read": true, "write": false, "projects": ["work/beta"]}
		},
		"client_tokens": {
			"client-alpha": "` + sha256HexToken("token-alpha") + `",
			"client-beta": "` + sha256HexToken("token-beta") + `"
		}
	}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	withClient := func(name, token string, fn func()) {
		sess := newMCPClientSession("scope-test-" + name)
		sess.setClientName(name)
		sess.setClientToken(token)
		withMCPClientSession(sess, fn)
	}

	var alphaHits []search.Hit

	// The authorized alpha client can use its working directory scope.
	withClient("client-alpha", "token-alpha", func() {
		got, err := rankRecall(dir, "alpha_recall_scope_canary_6491", "")
		if err != nil {
			t.Fatalf("rankRecall for alpha client: %v", err)
		}
		if len(got.hits) == 0 {
			t.Fatal("alpha client received no recall hits")
		}

		alphaHits = append([]search.Hit(nil), got.hits...)
		markRecallHits(dir, alphaHits)

		found := false
		for _, hit := range alphaHits {
			if strings.Contains(strings.Join(hit.Session.UserRules, "\n"), "check-alpha.sh") {
				found = true
			}
		}
		if !found {
			t.Error("authorized alpha client did not receive alpha user rule")
		}
	})

	// The beta client must not inherit alpha's server working directory.
	withClient("client-beta", "token-beta", func() {
		// Empty project: the server CWD must not scope recall to alpha.
		got, err := rankRecall(dir, "alpha_recall_scope_canary_6491", "")
		if err != nil {
			t.Fatalf("rankRecall for beta client: %v", err)
		}
		if len(got.hits) != 0 {
			t.Errorf("beta client received unauthorized alpha recall hits: %d", len(got.hits))
		}

		// Explicit project: the disallowed server CWD must not influence resolution.
		explicit, err := rankRecall(dir, "alpha_recall_scope_canary_6491", alphaWork)
		if err != nil {
			t.Fatalf("rankRecall with explicit project for beta client: %v", err)
		}
		if len(explicit.hits) != 0 {
			t.Errorf("beta client received unauthorized explicit-project hits: %d", len(explicit.hits))
		}

		// markRecallHits must not attach alpha's user rules to beta's hits.
		betaHits := append([]search.Hit(nil), alphaHits...)
		markRecallHits(dir, betaHits)
		for _, hit := range betaHits {
			if len(hit.Session.UserRules) != 0 {
				t.Errorf("beta client received alpha user rules through markRecallHits: %q", hit.Session.UserRules)
			}
		}

		// Exercise the actual decorateRecallHits entry point too.
		decoratedHits := append([]search.Hit(nil), alphaHits...)
		decorateRecallHits(dir, decoratedHits, search.Options{})
		for _, hit := range decoratedHits {
			if len(hit.Session.UserRules) != 0 {
				t.Errorf("beta client received alpha user rules through decorateRecallHits: %q", hit.Session.UserRules)
			}
		}
	})
}

func TestAttachAnswersRespectsExcludeFrom(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	work := filepath.Join(tmp, "work", "alpha")
	if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	const sessID = "compact-answer-cut"
	store := filepath.Join(claudeRoot, "-work-alpha")
	writeClaudeFixture(t, filepath.Join(store, sessID+".jsonl"), sessID, []string{
		`{"type":"user","sessionId":"compact-answer-cut","entrypoint":"cli","cwd":"` + filepath.ToSlash(work) + `","timestamp":"2026-11-17T10:00:00Z","message":{"role":"user","content":"how did we configure retry backoff"}}`,
		`{"type":"assistant","sessionId":"compact-answer-cut","entrypoint":"cli","cwd":"` + filepath.ToSlash(work) + `","timestamp":"2026-11-17T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"pre_cutoff_reply_marker_111"}]}}`,
		`{"type":"user","sessionId":"compact-answer-cut","entrypoint":"cli","cwd":"` + filepath.ToSlash(work) + `","timestamp":"2026-11-17T10:09:00Z","message":{"role":"user","content":"follow up live question"}}`,
		`{"type":"assistant","sessionId":"compact-answer-cut","entrypoint":"cli","cwd":"` + filepath.ToSlash(work) + `","timestamp":"2026-11-17T10:10:00Z","message":{"role":"assistant","content":[{"type":"text","text":"post_cutoff_live_secret_999"}]}}`,
	})
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	cutoff := time.Date(2026, 11, 17, 10, 5, 0, 0, time.UTC)

	// Matched live turn after cutoff must not receive its live assistant answer.
	liveHits := []search.Hit{{
		Session: model.Session{
			Harness: "claude",
			ID:      sessID,
			Messages: []model.Message{
				{Role: "user", Text: "follow up live question", Time: time.Date(2026, 11, 17, 10, 9, 0, 0, time.UTC)},
			},
		},
		Snippets: []string{"follow up live question"},
	}}
	attachAnswers(dir, liveHits, search.Options{ExcludeFrom: map[string]time.Time{sessID: cutoff}})
	if strings.Contains(strings.Join(liveHits[0].Snippets, "\n"), "post_cutoff_live_secret_999") {
		t.Fatalf("attachAnswers leaked post-ExcludeFrom live answer: %v", liveHits[0].Snippets)
	}

	// Pre-cutoff turn still receives its pre-cutoff answer.
	preHits := []search.Hit{{
		Session: model.Session{
			Harness: "claude",
			ID:      sessID,
			Messages: []model.Message{
				{Role: "user", Text: "how did we configure retry backoff", Time: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)},
			},
		},
		Snippets: []string{"how did we configure retry backoff"},
	}}
	attachAnswers(dir, preHits, search.Options{ExcludeFrom: map[string]time.Time{sessID: cutoff}})
	if !strings.Contains(strings.Join(preHits[0].Snippets, "\n"), "pre_cutoff_reply_marker_111") {
		t.Fatalf("attachAnswers dropped pre-cutoff answer: %v", preHits[0].Snippets)
	}
}

func TestMCPRecallAndContextEnforceProjectScope(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	alphaWork := filepath.Join(tmp, "work", "alpha")
	betaWork := filepath.Join(tmp, "work", "beta")
	for _, p := range []string{alphaWork, betaWork} {
		if err := os.MkdirAll(filepath.Join(p, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const betaErrLine = "FAIL example.com/pkg/beta [build failed]"
	betaStore := filepath.Join(claudeRoot, "-work-beta")
	writeClaudeFixture(t, filepath.Join(betaStore, "beta-sess-42.jsonl"), "beta-sess-42", []string{
		`{"type":"user","sessionId":"beta-sess-42","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T10:00:00Z","message":{"role":"user","content":"debug beta build failure beta_only_marker_77"}}`,
		`{"type":"assistant","sessionId":"beta-sess-42","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"go build ./pkg/beta"}}]}}`,
		`{"type":"user","sessionId":"beta-sess-42","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T10:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"` + betaErrLine + `","is_error":true}]}}`,
		`{"type":"assistant","sessionId":"beta-sess-42","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T10:03:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"go mod tidy && go build ./pkg/beta"}}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(betaStore, "beta-sess-43.jsonl"), "beta-sess-43", []string{
		`{"type":"user","sessionId":"beta-sess-43","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T11:00:00Z","message":{"role":"user","content":"repeat beta build failure"}}`,
		`{"type":"assistant","sessionId":"beta-sess-43","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T11:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"go build ./pkg/beta"}}]}}`,
		`{"type":"user","sessionId":"beta-sess-43","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T11:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"` + betaErrLine + `","is_error":true}]}}`,
		`{"type":"assistant","sessionId":"beta-sess-43","entrypoint":"cli","cwd":"` + filepath.ToSlash(betaWork) + `","timestamp":"2026-11-17T11:03:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"go mod tidy && go build ./pkg/beta"}}]}}`,
	})
	alphaStore := filepath.Join(claudeRoot, "-work-alpha")
	writeClaudeFixture(t, filepath.Join(alphaStore, "alpha-sess-10.jsonl"), "alpha-sess-10", []string{
		`{"type":"user","sessionId":"alpha-sess-10","entrypoint":"cli","cwd":"` + filepath.ToSlash(alphaWork) + `","timestamp":"2026-11-17T10:00:00Z","message":{"role":"user","content":"alpha unrelated work"}}`,
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	rawArgs, _ := json.Marshal(map[string]any{"mode": "context", "q": "beta-sess-42", "project": alphaWork})
	var served int
	ctxText, err := callMCPToolRaw(dir, "deja", rawArgs, &served)
	if err != nil {
		t.Fatalf("mcpRecallContextTool(alpha): %v", err)
	}
	if strings.Contains(ctxText, "beta_only_marker_77") || !strings.Contains(ctxText, "No prior deja sessions matched") {
		t.Fatalf("mcpRecallContextTool leaked beta session under alpha project scope:\n%s", ctxText)
	}

	recText, _, _, ids, _, err := recallTextResultIn(dir, "beta-sess-42", "", alphaWork, 5, 0, recallMCPBudget)
	if err != nil {
		t.Fatalf("recallTextResultIn(alpha): %v", err)
	}
	if strings.Contains(recText, "beta_only_marker_77") || strings.Contains(strings.Join(ids, ","), "beta-sess-42") {
		t.Fatalf("recallTextResultIn direct session-ID path leaked beta session under alpha scope:\n%s", recText)
	}

	if got, _ := recallErrorFixesBlockIn(dir, betaErrLine, []string{"work/beta"}); !strings.Contains(got, "go mod tidy") {
		t.Fatalf("expected beta remedy under beta scope, got %q", got)
	}
	if got, _ := recallErrorFixesBlockIn(dir, betaErrLine, []string{"work/alpha"}); got != "" {
		t.Fatalf("recallErrorFixesBlockIn leaked beta remedy under alpha scope: %q", got)
	}
}
