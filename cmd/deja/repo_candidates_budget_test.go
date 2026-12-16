package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestSessionRepoCandidatesDualCapsSignalSessionsAndClearsHookExpMemo(t *testing.T) {
	storeHookExpMemo("memo-key", []index.ExperienceItem{{Subject: "x"}}, false)
	releaseCaches()

	hookExpMemoMu.Lock()
	remainingMemo := len(hookExpMemo)
	hookExpMemoMu.Unlock()
	if remainingMemo != 0 {
		t.Fatalf("expected releaseCaches to clear hookExpMemo, got %d entries", remainingMemo)
	}

	tmp := hermeticEnv(t)
	repoDir := filepath.Join(tmp, "work", "org", "svc")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	enc := claudeTestProjectDir(repoDir)
	cwdJSON, err := json.Marshal(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	const totalSessions = 210
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range totalSessions {
		sid := fmt.Sprintf("slot-%03d", i)
		ts0 := baseTime.Add(time.Duration(i) * time.Hour).Format(time.RFC3339)
		ts1 := baseTime.Add(time.Duration(i)*time.Hour + time.Minute).Format(time.RFC3339)
		ruleText := fmt.Sprintf("Always run make check before editing files in worker pool slot %03d.", i)
		ruleJSON, err := json.Marshal(ruleText)
		if err != nil {
			t.Fatal(err)
		}
		sidJSON, _ := json.Marshal(sid)
		writeClaudeFixture(t, filepath.Join(claudeRoot, enc, sid+".jsonl"), sid, []string{
			`{"type":"user","entrypoint":"cli","sessionId":` + string(sidJSON) + `,"cwd":` + string(cwdJSON) + `,"timestamp":"` + ts0 + `","message":{"role":"user","content":` + string(ruleJSON) + `}}`,
			`{"type":"assistant","sessionId":` + string(sidJSON) + `,"cwd":` + string(cwdJSON) + `,"timestamp":"` + ts1 + `","message":{"role":"assistant","content":[{"type":"text","text":"noted"}]}}`,
		})
	}

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	seen := map[string]bool{}
	allowAll := func(string, string) bool { return true }
	inScope := func(string) bool { return true }
	add := func(c repoCandidate) {
		seen[c.Session] = true
	}
	if err := sessionRepoCandidatesDual(dir, repoDir, inScope, allowAll, allowAll, add, add); err != nil {
		t.Fatalf("sessionRepoCandidatesDual: %v", err)
	}

	const wantCap = 175 // 150 signalBudget + 25 recentBudget
	if len(seen) != wantCap {
		t.Fatalf("expected signal+recent sessions to equal cap %d, got %d distinct sessions", wantCap, len(seen))
	}
	if !seen["slot-209"] {
		t.Fatalf("expected newest signal session slot-209 to be retained")
	}
	if seen["slot-000"] {
		t.Fatalf("expected oldest signal session slot-000 to be evicted by cap")
	}
}
