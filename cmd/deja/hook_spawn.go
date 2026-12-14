package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// A spawned agent starts with no memory and no way to be given one.
//
// In practice, 289 of 328 sessions that had deja
// available were Task subagents, and they received a recall in 1% of them and
// called the tool in none. The reason is structural rather than a bar being
// too high: the per-prompt hook fires on what a person types, and a subagent's
// prompt is not typed — it is a tool input written by the parent. So the
// surface that carries memory never sees the work that most needs it, while
// the subagent does the reviewing, the hunting and the migrating.
//
// PreToolUse can rewrite a tool's input, which is the one place a subagent's
// prompt can still be reached. Fed through the same recall the per-prompt hook
// runs — same bar, same dedup, same policy — what comes back is appended to
// the prompt the subagent is about to receive.
//
// It is answered for grok alone now (see runHookSpawn): where the parent has
// recall of its own, the subagents handed a block never used one.

// spawnPromptFields is where each harness keeps the instruction it hands the
// spawned agent. Claude Code calls it prompt; the others that grew a subagent
// tool since have kept the name, and the fallbacks cost nothing.
var spawnPromptFields = []string{"prompt", "instructions", "task", "message", "objective"}

// isSpawnTool reports whether this action spawns an agent. Claude Code calls it
// Task; the name is matched case-insensitively because a harness that wires the
// hook with its own matcher may spell it differently.
func isSpawnTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "task", "agent", "subagent", "spawn_subagent", "spawn_agent", "dispatch_agent", "delegate_task", "invoke_subagent":
		return true
	}
	return false
}

// runHookSpawn answers a PreToolUse on the tool that spawns an agent. The reply
// carries the whole tool input back with the prompt extended, because a
// PreToolUse reply replaces the input rather than merging into it: dropping a
// field here would silently drop the subagent_type or the model the parent
// chose.
func runHookSpawn(dir string, input toolHookInput, raw []byte, stdout io.Writer) error {
	var payload struct {
		ToolInput map[string]json.RawMessage `json:"tool_input"`
		// Grok spells it camelCase. See hook_grok.go — and a rewritten tool
		// input is the one hook reply grok acts on, so reading its spelling is
		// the whole of what makes memory reach a subagent there.
		ToolInputCamel map[string]json.RawMessage `json:"toolInput"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil //nolint:nilerr // an unreadable payload means no reply
	}
	hasCamel := len(payload.ToolInput) == 0 && len(payload.ToolInputCamel) > 0
	if hasCamel {
		payload.ToolInput = payload.ToolInputCamel
	}
	if len(payload.ToolInput) == 0 {
		return nil
	}
	field, text := spawnPrompt(payload.ToolInput)
	if field == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	cwd := hookCWD(hookProjectPath(input.CWD, input.WorkspaceRoots))
	brief := coordSubagentBriefForSpawn(dir, input, raw)
	ruleBlock := defuseHostTriggers(spawnFileMatchedLiveRulesBlock(dir, cwd, input.SessionID, text))
	var expBlock string
	if planIndexReady(dir) {
		if exp := spawnExperienceBlock(dir, input.SessionID, cwd, text); exp != "" {
			expBlock = defuseHostTriggers(exp)
		}
	}
	var recallBlock string
	if hasCamel && planIndexReady(dir) {
		// Only grok runs historical prompt recall at spawn: elsewhere the parent
		// already has session-start and per-prompt recall. Live working-set briefs,
		// file-matched standing rules, and experience warnings reach all harnesses.
		recallBlock = spawnRecall(dir, input.SessionID, cwd, text)
		if recallBlock != "" {
			recallBlock = defuseHostTriggers(recallBlock)
			ruleBlock = filterLinesNotIn(ruleBlock, recallBlock)
			expBlock = filterLinesNotIn(expBlock, recallBlock)
		}
	}
	injected := frameCoalescedRecall(brief, ruleBlock, expBlock, recallBlock)
	if injected == "" {
		return nil
	}
	extended, err := json.Marshal(text + "\n\n" + injected)
	if err != nil {
		return nil //nolint:nilerr // a reply that cannot marshal means no reply
	}
	payload.ToolInput[field] = extended

	var resp struct {
		HookSpecificOutput struct {
			HookEventName      string                     `json:"hookEventName"`
			PermissionDecision string                     `json:"permissionDecision"`
			UpdatedInput       map[string]json.RawMessage `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	resp.HookSpecificOutput.HookEventName = "PreToolUse"
	// allow, not ask: this changes what the agent is told, not what it is
	// permitted to do, and a prompt for every spawned agent would make the
	// memory the most annoying thing in the session.
	resp.HookSpecificOutput.PermissionDecision = "allow"
	resp.HookSpecificOutput.UpdatedInput = payload.ToolInput
	b, err := json.Marshal(resp)
	if err != nil {
		return nil //nolint:nilerr // a reply that cannot marshal means no reply
	}
	fmt.Fprintln(stdout, string(b))
	return nil
}

func spawnPrompt(in map[string]json.RawMessage) (string, string) {
	for _, f := range spawnPromptFields {
		v, ok := in[f]
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err == nil && strings.TrimSpace(s) != "" {
			return f, s
		}
	}
	return "", ""
}

// spawnReaderPrefix marks the synthetic reader a spawn recalls under. The
// per-quote dedupe reads it: a spawned agent starts with nothing, so what the
// parent has already been shown is exactly what it needs.
const spawnReaderPrefix = "task:"

func filterLinesNotIn(block, haystack string) string {
	if strings.TrimSpace(block) == "" {
		return ""
	}
	if haystack == "" {
		return block
	}
	var kept []string
	for ln := range strings.SplitSeq(block, "\n") {
		if strings.TrimSpace(ln) == "" || strings.Contains(haystack, ln) {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

// spawnRecall runs the per-prompt hook over the spawned agent's instructions and
// returns the block it would have injected, or "" for the silence that is the
// usual answer.
//
// The parent's own session id is deliberately not used. Dedup and the cooldown
// are per session, and sharing the parent's would mean a recall the parent was
// shown a minute ago is withheld from an agent that has never seen anything —
// and that a fleet of ten agents spawned together all count as one reader.
// Keyed on the parent plus the instructions instead, so re-spawning the same
// agent twice is the repeat that gets suppressed.
func spawnRecall(dir, sid, cwd, text string) string {
	payload, err := json.Marshal(struct {
		Prompt    string `json:"prompt"`
		SessionID string `json:"session_id"`
		CWD       string `json:"cwd"`
	}{
		Prompt:    text,
		SessionID: spawnReaderPrefix + sid + ":" + shortHash(text),
		CWD:       cwd,
	})
	if err != nil {
		return ""
	}
	var out bytes.Buffer
	// plain: the block itself, not a hook envelope. It is going inside another
	// tool's input, where a JSON reply of its own would be read as text.
	if err := runHookPromptMode(dir, bytes.NewReader(payload), &out, true); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}
