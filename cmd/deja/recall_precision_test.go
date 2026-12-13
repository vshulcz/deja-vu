package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestFocusSessionMarathonRejectsSubstringDecoysAndKeepsReply(t *testing.T) {
	messages := make([]model.Message, 360)
	for i := range messages {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages[i] = model.Message{
			Role: role,
			Text: fmt.Sprintf("turn %d build tests print process helper output", i),
		}
	}
	messages[250] = model.Message{
		Role: "user",
		Text: "did pr 42 merge in build tests",
	}
	messages[251] = model.Message{
		Role: "assistant",
		Text: "settled: switched backpressure queue to block producers",
	}

	s := model.Session{
		ID:       "marathon-pr-42",
		Harness:  "claude",
		Project:  "/repo",
		Updated:  time.Now().Add(-time.Hour),
		Messages: messages,
	}
	terms := []string{"pr", "build", "tests"}
	focused := focusSession(s, terms)
	if len(focused.Messages) == 0 || len(focused.Messages) > dejaVuMaxMessages {
		t.Fatalf("kept %d messages, want 1..%d", len(focused.Messages), dejaVuMaxMessages)
	}
	var sawPrompt, sawReply bool
	for _, m := range focused.Messages {
		if strings.Contains(m.Text, "did pr 42 merge") {
			sawPrompt = true
		}
		if strings.Contains(m.Text, "backpressure queue") {
			sawReply = true
		}
	}
	if !sawPrompt || !sawReply {
		t.Fatalf("focused marathon lost prompt (%v) or reply (%v); first=%q", sawPrompt, sawReply, focused.Messages[0].Text)
	}

	digest, _ := search.AutoRecallDigestShowing(
		[]model.Session{focused},
		promptHookBudget-recallFrameOverhead,
		terms,
		"did pr 42 merge",
	)
	if !strings.Contains(digest, "backpressure") {
		t.Fatalf("digest missed assistant conclusion:\n%s", digest)
	}
}

func TestWithoutSeenQuotesNormalizesModernSpeakerLabelsAndDatelessHeaders(t *testing.T) {
	seen := map[string]bool{}
	first := fmt.Sprintf(
		"- **claude** `sess-parent` (2026-12-01, repo):\n  - %spreserve retry budget\n  - %sswitched backpressure queue to block producers\n  - Ran: go test ./internal/queue",
		evidence.LabelUserRule,
		evidence.LabelModelSaid,
	)
	_, keys1, ok1 := withoutSeenQuotes(seen, first)
	if !ok1 || len(keys1) != 3 {
		t.Fatalf("initial block ok=%v keys=%d (%#v), want ok=true len=3", ok1, len(keys1), keys1)
	}
	for _, k := range keys1 {
		seen[k] = true
	}

	repeat := strings.Join([]string{
		"- **codex** `sess-fork`:",
		"  - User: preserve retry budget",
		"  - Assistant: switched backpressure queue to block producers",
		"  - Ran: go test ./internal/queue",
	}, "\n")
	filtered2, keys2, ok2 := withoutSeenQuotes(seen, repeat)
	if ok2 || len(keys2) != 0 || strings.TrimSpace(filtered2) != "" {
		t.Fatalf("repeat under dateless header survived: ok=%v keys=%#v body=%q", ok2, keys2, filtered2)
	}

	partial := strings.Join([]string{
		"- **codex** `sess-fork-2`:",
		"  - " + evidence.LabelUserRule + "preserve retry budget",
		"  - " + evidence.LabelModelSaid + "added bounded semaphore",
	}, "\n")
	filtered3, keys3, ok3 := withoutSeenQuotes(seen, partial)
	if !ok3 || len(keys3) != 1 {
		t.Fatalf("partial dateless block ok=%v keys=%#v, want ok=true len=1", ok3, keys3)
	}
	if !strings.Contains(filtered3, "sess-fork-2") || !strings.Contains(filtered3, "added bounded semaphore") {
		t.Fatalf("partial dateless block dropped header or fresh quote:\n%s", filtered3)
	}
	if strings.Contains(filtered3, "preserve retry budget") {
		t.Fatalf("partial dateless block kept already-seen quote:\n%s", filtered3)
	}

	cmdSeen := map[string]bool{}
	_, cmdKeys, cmdOK := withoutSeenQuotes(cmdSeen, "- **claude** `s1` (2026-12-01, repo):\n  - Ran: go test ./internal/queue")
	if !cmdOK || len(cmdKeys) != 1 {
		t.Fatalf("command quote block ok=%v keys=%#v", cmdOK, cmdKeys)
	}
	cmdSeen[cmdKeys[0]] = true
	_, modelKeys, modelOK := withoutSeenQuotes(cmdSeen, "- **claude** `s2`:\n  - "+evidence.LabelModelSaid+"go test ./internal/queue")
	if !modelOK || len(modelKeys) != 1 {
		t.Fatalf("command Ran prefix should stay distinct from Model said: ok=%v keys=%#v", modelOK, modelKeys)
	}
}

func TestParallelSubagentsReceiveCompactRecallWithoutProjectCooldownStarvation(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), filepath.Base(proj))
	base := time.Now().Add(-48 * time.Hour).UTC()
	writeClaudeFixture(t, filepath.Join(store, "hist-bp-1.jsonl"), "hist-bp-1", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"hist-bp-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"wire backpressure_throttle into worker_pool"}}`, proj, base.Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"hist-bp-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"decision: backpressure_throttle caps worker_pool queue at 64 items"}}`, proj, base.Add(time.Minute).Format(time.RFC3339)),
	})
	for i := range 3 {
		sid := fmt.Sprintf("noise-%d", i)
		at := base.Add(time.Duration(i+2) * time.Hour)
		writeClaudeFixture(t, filepath.Join(store, sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":"adjust metric_flush interval for batch %d"}}`, sid, proj, at.Format(time.RFC3339), i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"settled: metric_flush interval set to 30 seconds"}}`, sid, proj, at.Add(time.Minute).Format(time.RFC3339)),
		})
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	runPrompt := func(sid, parentID, transcriptPath string) string {
		var out bytes.Buffer
		payload := fmt.Sprintf(`{"prompt":"check backpressure_throttle limit in worker_pool","session_id":%q,"parent_session_id":%q,"transcript_path":%q,"cwd":%q}`, sid, parentID, transcriptPath, proj)
		if err := runHookPromptMode(dir, strings.NewReader(payload), &out, true); err != nil {
			t.Fatalf("runHookPromptMode(%s): %v", sid, err)
		}
		return out.String()
	}

	sub1Out := runPrompt("subagent-1", "parent-main", filepath.Join(tmp, "subagents", "agent-1.jsonl"))
	if !strings.Contains(sub1Out, "<deja-recall") {
		t.Fatalf("subagent-1 got no recall:\n%s", sub1Out)
	}
	if strings.Contains(sub1Out, "64 items") {
		t.Fatalf("subagent-1 expected compact pointer instead of full digest:\n%s", sub1Out)
	}

	sub2Out := runPrompt("subagent-2", "parent-main", filepath.Join(tmp, "subagents", "agent-2.jsonl"))
	if !strings.Contains(sub2Out, "<deja-recall") {
		t.Fatalf("subagent-2 starved by project cooldown:\n%s", sub2Out)
	}
	if strings.Contains(sub2Out, "64 items") {
		t.Fatalf("subagent-2 expected compact pointer instead of full digest:\n%s", sub2Out)
	}

	parentOut := runPrompt("parent-main", "", "")
	if !strings.Contains(parentOut, "<deja-recall") || !strings.Contains(parentOut, "64 items") {
		t.Fatalf("parent-main starved or missed full digest:\n%s", parentOut)
	}
}

func TestDensestMessagesEdgeCasesAndReplayBenchHelper(t *testing.T) {
	if got := densestMessages(nil, nil, nil, 3); got != nil {
		t.Fatalf("expected nil for empty messages, got %+v", got)
	}
	sample := []model.Message{
		{Role: "user", Text: "alpha beta gamma"},
		{Role: "user", Text: "alpha beta gamma"},
		{Role: "user", Text: "alpha"},
	}
	low := []string{"alpha beta gamma", "alpha beta gamma", "alpha"}
	if got := densestMessages(sample, low, []string{"alpha", "beta"}, 0); got != nil {
		t.Fatalf("expected nil for limit<=0, got %+v", got)
	}
	if got := densestMessages(sample, low, []string{"absent"}, 2); len(got) != 0 {
		t.Fatalf("expected empty slice when no term hits, got %+v", got)
	}
	// Non-selective fallback trims sharp score drop (1*3 < 3*2) and enforces limit.
	dropped := densestMessages(sample, low, []string{"alpha", "beta", "gamma"}, 5)
	if len(dropped) != 2 {
		t.Fatalf("expected 2 dense messages before drop-off, got %d", len(dropped))
	}
	capped := densestMessages(sample, low, []string{"alpha", "beta", "gamma"}, 1)
	if len(capped) != 1 {
		t.Fatalf("expected limit=1 cap, got %d", len(capped))
	}

	// hookReplayFollowup reports true unprimed and false once .hookseen is primed.
	hermeticEnv(t)
	scope := "replay-repo"
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), scope)
	now := time.Now().Add(-48 * time.Hour).UTC()
	writeClaudeFixture(t, filepath.Join(store, "p1.jsonl"), "p1", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"p1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"wire backpressure_throttle into worker_pool"}}`, "/"+scope, now.Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"p1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"decision: backpressure_throttle caps worker_pool queue at 64 items"}}`, "/"+scope, now.Add(time.Minute).Format(time.RFC3339)),
	})
	for i := range 3 {
		sid := fmt.Sprintf("replay-noise-%d", i)
		at := now.Add(time.Duration(i+2) * time.Hour)
		writeClaudeFixture(t, filepath.Join(store, sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":"tune metric_flush interval batch %d"}}`, sid, "/"+scope, at.Format(time.RFC3339), i),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"settled: metric_flush interval set to 30 seconds"}}`, sid, "/"+scope, at.Add(time.Minute).Format(time.RFC3339)),
		})
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	const replayQ = "check backpressure_throttle limit in worker_pool"
	t.Setenv("CLAUDE_PROJECT_DIR", "/preset")
	if !hookReplayFollowup(dir, scope, replayQ) {
		t.Fatal("expected unprimed hookReplayFollowup to detect emitted <deja-recall>")
	}
	if got := os.Getenv("CLAUDE_PROJECT_DIR"); got != "/preset" {
		t.Fatalf("CLAUDE_PROJECT_DIR = %q, want /preset", got)
	}
	_ = os.Unsetenv("CLAUDE_PROJECT_DIR")
	if hookReplayFollowup(dir, scope, replayQ) {
		t.Fatal("expected primed hookReplayFollowup to deduplicate replay follow-ups")
	}

	// runBenchPrompt text output renders the replay dedup summary row.
	prevMeasure := measurePromptFn
	measurePromptFn = func(seed int64) (promptReport, error) {
		return promptReport{
			Seed:        seed,
			ReplayDedup: promptArmReport{Cases: 2},
		}, nil
	}
	defer func() { measurePromptFn = prevMeasure }()

	var runErr error
	out := captureStdout(t, func() {
		runErr = runBenchPrompt([]string{"--seed=42"})
	})
	if runErr != nil {
		t.Fatalf("runBenchPrompt: %v", runErr)
	}
	if !strings.Contains(out, "replay dedup") {
		t.Fatalf("expected replay dedup row in output:\n%s", out)
	}
}
