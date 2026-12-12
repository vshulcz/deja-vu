package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/hookengine"
)

func TestHookSpawn0260ParityAndSingleSeal(t *testing.T) {
	idxDir, repoRoot, _, _ := buildColdRepoExperienceStore(t, true)
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	t.Setenv("DEJA_LIVE_RULES", "")
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	makeFakeGitRepo(t, repoRoot)
	withFrozenCoordClock(t, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))

	// Create target repo files so path matching sees an existing file in the repo.
	dbPath := filepath.Join(repoRoot, "internal", "store", "db.go")
	workerPath := filepath.Join(repoRoot, "pkg", "worker.go")
	for _, p := range []string{dbPath, workerPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package store\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Seed repo-local live standing rules: one matched to internal/store/db.go, one unmatched.
	dejaDir := filepath.Join(repoRoot, ".deja")
	if err := os.MkdirAll(dejaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	liveRules := strings.Join([]string{
		`{"id":"r-db","kind":"rule","text":"Keep SQLite WAL checkpoints out of hot read paths","files":["internal/store/db.go"],"date":"2026-11-01","from":"sess-11112222"}`,
		`{"id":"r-ui","kind":"rule","text":"Never touch legacy CSS variables","files":["web/styles.css"],"date":"2026-11-01","from":"sess-33334444"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dejaDir, "live_rules.jsonl"), []byte(liveRules), 0o644); err != nil {
		t.Fatal(err)
	}

	// Seed active parent edits via PreToolUse Edit so coordHandleToolFile records
	// them in .coord for both !hasCamel and hasCamel parent sessions.
	for _, parentID := range []string{"parent-snake", "parent-camel"} {
		coordRunToolHook(t, idxDir, map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"file_path": workerPath},
			"session_id":      parentID,
			"cwd":             repoRoot,
		})
	}

	t.Chdir(repoRoot)
	origPrompt := "Audit bullmq worker in internal/store/db.go"

	runAndCheck := func(t *testing.T, label string, payload map[string]any) {
		t.Helper()
		out := coordRunToolHook(t, idxDir, payload)
		if out == "" {
			t.Fatalf("%s: expected rewritten spawn payload, got empty output", label)
		}
		var resp spawnHookResponse
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("%s: unmarshal spawnHookResponse failed: %v (%q)", label, err, out)
		}
		for _, field := range []string{"prompt", "subagent_type", "description", "model"} {
			if _, ok := resp.HookSpecificOutput.UpdatedInput[field]; !ok {
				t.Errorf("%s: updatedInput dropped sibling field %q", label, field)
			}
		}
		var rewritten string
		if err := json.Unmarshal(resp.HookSpecificOutput.UpdatedInput["prompt"], &rewritten); err != nil {
			t.Fatalf("%s: decode prompt: %v", label, err)
		}
		prefix := origPrompt + "\n\n"
		if !strings.HasPrefix(rewritten, prefix) {
			t.Fatalf("%s: original prompt prefix lost: %q", label, rewritten)
		}
		injected := strings.TrimPrefix(rewritten, prefix)
		if !hookengine.IsSingleRecallFrame(injected) {
			t.Fatalf("%s: injected block is not a single <deja-recall> frame: %q", label, injected)
		}
		if strings.Count(rewritten, "<deja-recall>") != 1 || strings.Count(rewritten, "</deja-recall>") != 1 {
			t.Fatalf("%s: expected exactly one <deja-recall> seal, got %q", label, rewritten)
		}
		if !strings.Contains(injected, "Parent session context:") {
			t.Errorf("%s: missing parent coordination brief in %q", label, injected)
		}
		if !strings.Contains(injected, "Keep SQLite WAL checkpoints out of hot read paths") {
			t.Errorf("%s: missing file-matched standing rule in %q", label, injected)
		}
		if !strings.Contains(injected, "[experience]") {
			t.Errorf("%s: missing experience hotspot warning in %q", label, injected)
		}
		if strings.Contains(injected, "Never touch legacy CSS variables") {
			t.Errorf("%s: unexpected unmatched rule leaked into spawn prompt: %q", label, injected)
		}
		if got := strings.Count(injected, "Keep SQLite WAL checkpoints out of hot read paths"); got != 1 {
			t.Errorf("%s: file-matched standing rule appeared %d times, want 1: %q", label, got, injected)
		}
	}

	t.Run("snake_case_parity", func(t *testing.T) {
		runAndCheck(t, "snake_case", map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Agent",
			"tool_input": map[string]any{
				"prompt":        origPrompt,
				"subagent_type": "research",
				"description":   "db audit",
				"model":         "sonnet",
			},
			"session_id": "parent-snake",
			"cwd":        repoRoot,
		})
	})

	t.Run("camel_case_parity", func(t *testing.T) {
		runAndCheck(t, "camel_case", map[string]any{
			"hookEventName": "PreToolUse",
			"toolName":      "spawn_subagent",
			"toolInput": map[string]any{
				"prompt":        origPrompt,
				"subagent_type": "research",
				"description":   "db audit",
				"model":         "sonnet",
			},
			"sessionId": "parent-camel",
			"cwd":       repoRoot,
		})
	})

	t.Run("snake_case_quiet_when_nothing_matches", func(t *testing.T) {
		out := coordRunToolHook(t, idxDir, map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Agent",
			"tool_input": map[string]any{
				"prompt":        "Summarize README formatting guidelines",
				"subagent_type": "general-purpose",
			},
			"session_id": "parent-quiet",
			"cwd":        repoRoot,
		})
		if out != "" {
			t.Errorf("expected silence when no coord brief, file rule, or experience matches, got %q", out)
		}
	})

	t.Run("same_session_global_live_rule_without_deja_repo", func(t *testing.T) {
		t.Setenv("DEJA_REPO", "")
		globalRules := strings.Join([]string{
			`{"id":"r-parent-session","kind":"rule","text":"Prefer streaming cursor in internal/store/db.go","files":["internal/store/db.go"],"date":"2026-11-01","from":"parent-sess-only"}`,
			`{"id":"r-other-session","kind":"rule","text":"Must not leak from other global session","files":["internal/store/db.go"],"date":"2026-11-01","from":"other-session-id"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(idxDir, "live_rules.jsonl"), []byte(globalRules), 0o644); err != nil {
			t.Fatal(err)
		}
		out := coordRunToolHook(t, idxDir, map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Agent",
			"tool_input": map[string]any{
				"prompt":        "Review internal/store/db.go batching",
				"subagent_type": "general-purpose",
			},
			"session_id": "parent-sess-only",
			"cwd":        repoRoot,
		})
		if out == "" {
			t.Fatalf("expected same-session global rule to reach snake_case spawn prompt")
		}
		var resp spawnHookResponse
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("decode response: %v (%q)", err, out)
		}
		var rewritten string
		if err := json.Unmarshal(resp.HookSpecificOutput.UpdatedInput["prompt"], &rewritten); err != nil {
			t.Fatalf("decode rewritten prompt: %v", err)
		}
		if !strings.Contains(rewritten, "Prefer streaming cursor in internal/store/db.go") {
			t.Errorf("missing same-session global rule in %q", rewritten)
		}
		if strings.Contains(rewritten, "Must not leak from other global session") {
			t.Errorf("other session global rule leaked into %q", rewritten)
		}
	})
}

func TestSingleSealCoalescing0260(t *testing.T) {
	if got := frameCoalescedRecall("", "   \n\t "); got != "" {
		t.Fatalf("empty input should return empty string, got %q", got)
	}
	if got := frameCoalescedRecallSep("\n", ""); got != "" {
		t.Fatalf("empty sep input should return empty string, got %q", got)
	}

	alpha := frameRecall("alpha")
	double := frameRecall("alpha") + "\n\n" + frameRecall(evidence.LabelUserRule+"beta")
	combined := frameCoalescedRecall("  ", alpha, double, "gamma", "alpha")
	if !hookengine.IsSingleRecallFrame(combined) {
		t.Fatalf("coalesced output is not a single <deja-recall> frame: %q", combined)
	}
	if !strings.HasPrefix(combined, hookengine.RuleFrameHeader) {
		t.Errorf("coalesced output with user rule did not promote to RuleFrameHeader: %q", combined)
	}
	if strings.Count(combined, "alpha") != 1 {
		t.Errorf("duplicate chunk alpha appeared more than once: %q", combined)
	}
	for _, want := range []string{"beta", "gamma"} {
		if !strings.Contains(combined, want) {
			t.Errorf("coalesced output missing %q: %q", want, combined)
		}
	}

	var briefPlainBuf bytes.Buffer
	parentBrief := frameRecall("parent active edit") + "\n\n" + frameRecall("recent check")
	emitParentBriefWithoutDigest(t.TempDir(), &briefPlainBuf, parentBrief, "SessionStart", true)
	briefOut := strings.TrimSpace(briefPlainBuf.String())
	if !hookengine.IsSingleRecallFrame(briefOut) || strings.Count(briefOut, "<deja-recall>") != 1 {
		t.Errorf("emitParentBriefWithoutDigest(plain) expected single <deja-recall> frame, got %q", briefOut)
	}

	var briefJSONBuf bytes.Buffer
	emitParentBriefWithoutDigest(t.TempDir(), &briefJSONBuf, parentBrief, "SessionStart", false)
	var briefResp sessionStartHookResponse
	if err := json.Unmarshal(briefJSONBuf.Bytes(), &briefResp); err != nil {
		t.Fatalf("decode emitParentBriefWithoutDigest json: %v", err)
	}
	if !hookengine.IsSingleRecallFrame(briefResp.HookSpecificOutput.AdditionalContext) {
		t.Errorf("emitParentBriefWithoutDigest(json) expected single frame, got %q", briefResp.HookSpecificOutput.AdditionalContext)
	}

	var nudgeBuf bytes.Buffer
	if err := emitNudgeOnly(&nudgeBuf, false, frameRecall("nudge one")+"\n\n"+frameRecall("nudge two")); err != nil {
		t.Fatal(err)
	}
	var nudgeResp sessionStartHookResponse
	if err := json.Unmarshal(nudgeBuf.Bytes(), &nudgeResp); err != nil {
		t.Fatalf("decode emitNudgeOnly json: %v", err)
	}
	if !hookengine.IsSingleRecallFrame(nudgeResp.HookSpecificOutput.AdditionalContext) {
		t.Errorf("emitNudgeOnly expected single <deja-recall> frame, got %q", nudgeResp.HookSpecificOutput.AdditionalContext)
	}
}
