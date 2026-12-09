package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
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
		got, err := rankRecall(dir, "alpha_recall_scope_canary_6491", "", "", 5)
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
		got, err := rankRecall(dir, "alpha_recall_scope_canary_6491", "", "", 5)
		if err != nil {
			t.Fatalf("rankRecall for beta client: %v", err)
		}
		if len(got.hits) != 0 {
			t.Errorf("beta client received unauthorized alpha recall hits: %d", len(got.hits))
		}

		// Explicit project: the disallowed server CWD must not influence resolution.
		explicit, err := rankRecall(dir, "alpha_recall_scope_canary_6491", "", alphaWork, 5)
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
		decorateRecallHits(dir, decoratedHits)
		for _, hit := range decoratedHits {
			if len(hit.Session.UserRules) != 0 {
				t.Errorf("beta client received alpha user rules through decorateRecallHits: %q", hit.Session.UserRules)
			}
		}
	})
}
