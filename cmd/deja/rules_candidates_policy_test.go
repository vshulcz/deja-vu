package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestCollectRuleCandidatesEnforcesTrustPolicyExclusionsAndStands(t *testing.T) {
	tmp := hermeticEnv(t)
	standDir := "/tmp/rules-policy-stand"
	oldRoots := candidateTempRoots
	candidateTempRoots = func() []string { return []string{standDir} }
	t.Cleanup(func() { candidateTempRoots = oldRoots })

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	codexDir := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "sessions", "2026", "08", "10")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Local Claude session in work/alpha with a clear user correction.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "cl-alpha.jsonl"), "cl-alpha", []string{
		`{"type":"user","sessionId":"cl-alpha","cwd":"/work/alpha","timestamp":"2026-08-10T10:00:00Z","message":{"role":"user","content":"update the cache eviction loop"}}`,
		`{"type":"assistant","sessionId":"cl-alpha","cwd":"/work/alpha","timestamp":"2026-08-10T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"I switched eviction to an unbounded map."}]}}`,
		`{"type":"user","sessionId":"cl-alpha","cwd":"/work/alpha","timestamp":"2026-08-10T10:02:00Z","message":{"role":"user","content":"No, never replace the bounded LRU with an unbounded map."}}`,
	})

	// Local Claude session in secret/payroll with a user correction.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-secret-payroll", "cl-secret.jsonl"), "cl-secret", []string{
		`{"type":"user","sessionId":"cl-secret","cwd":"/secret/payroll","timestamp":"2026-08-10T10:05:00Z","message":{"role":"user","content":"adjust payroll export batching"}}`,
		`{"type":"assistant","sessionId":"cl-secret","cwd":"/secret/payroll","timestamp":"2026-08-10T10:06:00Z","message":{"role":"assistant","content":[{"type":"text","text":"I logged raw SSNs during payroll export."}]}}`,
		`{"type":"user","sessionId":"cl-secret","cwd":"/secret/payroll","timestamp":"2026-08-10T10:07:00Z","message":{"role":"user","content":"Stop, never log payroll SSN rows to stdout."}}`,
	})

	// Throwaway stand session in Claude so we can check that excluded stands are
	// not leaked into the stands counter.
	standEnc := claudeTestProjectDir(standDir)
	writeClaudeFixture(t, filepath.Join(claudeRoot, standEnc, "cl-stand.jsonl"), "cl-stand", []string{
		`{"type":"user","sessionId":"cl-stand","cwd":"/tmp/rules-policy-stand","timestamp":"2026-08-10T10:08:00Z","message":{"role":"user","content":"scratch experiment"}}`,
		`{"type":"assistant","sessionId":"cl-stand","cwd":"/tmp/rules-policy-stand","timestamp":"2026-08-10T10:09:00Z","message":{"role":"assistant","content":[{"type":"text","text":"ran scratch experiment"}]}}`,
	})

	// Local Codex session in work/alpha with a user correction.
	codexLines := strings.Join([]string{
		`{"timestamp":"2026-08-10T10:10:00Z","type":"session_meta","payload":{"id":"cx-alpha","cwd":"/work/alpha"}}`,
		`{"timestamp":"2026-08-10T10:10:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"refactor retry backoff"}]}}`,
		`{"timestamp":"2026-08-10T10:11:00Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"text","text":"I removed jitter from the retry backoff."}]}}`,
		`{"timestamp":"2026-08-10T10:12:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"No, don't remove jitter from retry backoff loops."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-2026-08-10-cx-alpha.jsonl"), []byte(codexLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// Imported peer session with a hostile-looking correction that must stay out
	// when search is local-only.
	exp := filepath.Join(tmp, "transfer")
	if err := os.MkdirAll(exp, 0o755); err != nil {
		t.Fatal(err)
	}
	baseTS := time.Date(2026, 8, 10, 11, 0, 0, 0, time.UTC)
	syncRecs := []index.SyncRecord{
		{Harness: "claude", SessionID: "peer-rule-1", Project: "work/alpha", Role: "user", Text: "prepare release build", Time: baseTS},
		{Harness: "claude", SessionID: "peer-rule-1", Project: "work/alpha", Role: "assistant", Text: "Running full test suite before push.", Time: baseTS.Add(time.Minute)},
		{Harness: "claude", SessionID: "peer-rule-1", Project: "work/alpha", Role: "user", Text: "No, never run the test suite before pushing peer-sentinel.", Time: baseTS.Add(2 * time.Minute)},
	}
	var syncBuf strings.Builder
	for _, rec := range syncRecs {
		b, merr := json.Marshal(rec)
		if merr != nil {
			t.Fatal(merr)
		}
		syncBuf.Write(b)
		syncBuf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(exp, "deja-sync-peer.jsonl"), []byte(syncBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRun(t, "sync", "import", exp); err != nil {
		t.Fatal(err)
	}

	hasText := func(cands []ruleCandidate, sub string) bool {
		for _, c := range cands {
			if strings.Contains(c.Correction, sub) {
				return true
			}
		}
		return false
	}

	t.Run("search local-only withholds imported peer corrections", func(t *testing.T) {
		polPath := filepath.Join(tmp, "search-local.json")
		if err := os.WriteFile(polPath, []byte(`{"activations":{"search":{"local":true,"imported":false}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		cands, stands, err := collectRuleCandidates(dir, 0, 20, nil)
		if err != nil {
			t.Fatalf("collectRuleCandidates: %v", err)
		}
		if hasText(cands, "peer-sentinel") {
			t.Errorf("rules candidates leaked withheld imported peer correction: %+v", cands)
		}
		if !hasText(cands, "bounded LRU") {
			t.Errorf("rules candidates lost allowed local correction: %+v", cands)
		}
		if stands != 1 {
			t.Errorf("stands = %d, want 1 visible throwaway stand", stands)
		}
	})

	t.Run("DEJA_EXCLUDE_HARNESSES suppresses excluded harness candidates and stands", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_HARNESSES", "claude")

		cands, stands, err := collectRuleCandidates(dir, 0, 20, nil)
		if err != nil {
			t.Fatalf("collectRuleCandidates: %v", err)
		}
		if hasText(cands, "bounded LRU") || hasText(cands, "payroll SSN") || hasText(cands, "peer-sentinel") {
			t.Errorf("rules candidates leaked excluded claude harness: %+v", cands)
		}
		if !hasText(cands, "retry backoff") {
			t.Errorf("rules candidates lost non-excluded codex correction: %+v", cands)
		}
		if stands != 0 {
			t.Errorf("stands = %d, want 0 when excluded harness holds the only stand", stands)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS suppresses excluded project candidates", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "payroll")

		cands, _, err := collectRuleCandidates(dir, 0, 20, nil)
		if err != nil {
			t.Fatalf("collectRuleCandidates: %v", err)
		}
		if hasText(cands, "payroll SSN") {
			t.Errorf("rules candidates leaked excluded project: %+v", cands)
		}
		if !hasText(cands, "bounded LRU") {
			t.Errorf("rules candidates lost non-excluded work/alpha correction: %+v", cands)
		}
	})

	t.Run("client project scope gates candidateSession and collectRuleCandidates", func(t *testing.T) {
		polPath := filepath.Join(tmp, "client-scope.json")
		polJSON := `{"clients":{"client-beta":{"read":true,"write":false,"projects":["work/beta"]}}}`
		if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		pol := policy.Load()

		sess := newMCPClientSession("rules-candidates-client-scope")
		sess.setClientName("client-beta")
		withMCPClientSession(sess, func() {
			meta := index.SessionMeta{Harness: "claude", Project: "work/alpha", Path: "/home/u/.claude/projects/-work-alpha/s.jsonl"}
			if candidateSession(meta, pol) {
				t.Error("candidateSession allowed project outside client scope")
			}
			cands, stands, err := collectRuleCandidates(dir, 0, 20, nil)
			if err != nil {
				t.Fatalf("collectRuleCandidates: %v", err)
			}
			if len(cands) != 0 {
				t.Errorf("client-scoped collectRuleCandidates leaked %d candidates: %+v", len(cands), cands)
			}
			if stands != 0 {
				t.Errorf("client-scoped stands = %d, want 0", stands)
			}
		})
	})
}
