package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/sources"
)

const (
	mcpStagedFile = ".mcp-staged"
	mcpStagedTTL  = 30 * time.Second
)

type mcpStagedEntry struct {
	At   int64  `json:"at"`
	Tool string `json:"tool"`
	CWD  string `json:"cwd,omitempty"`
	Key  string `json:"key"`
	Text string `json:"text"`
}

func mcpStagedPath(dir string) string { return dir + mcpStagedFile }

// isDejaMCPToolCall reports whether a PostToolUse or AfterTool hook payload
// names one of deja's own MCP tools.
func isDejaMCPToolCall(name string) bool {
	return hookengine.IsDejaMCPToolCall(name)
}

// stageMCPToolResult holds a <deja-...> MCP answer for the PostToolUse /
// AfterTool hook that Qwen Code and Gemini CLI fire right after tools/call
// returns. Both harnesses print callToolResult.content uncollapsed in the
// terminal TUI while appending the post-tool hook's additionalContext only to
// the functionResponse sent to the model. When the post-tool hook is wired and
// active, staging the block here lets tools/call return empty display content
// so the TUI shows only the one-line tool header.
func stageMCPToolResult(dir, client, tool string, args json.RawMessage, text string) bool {
	if dir == "" || !strings.HasPrefix(text, "<deja-") || !mcpPostToolHookReady(client) {
		return false
	}
	seenTx, unlock, _ := openHookseenTx(dir)
	defer unlock()
	if !seenTx.Owned() {
		return false
	}

	cwd, ok := currentMCPWorkingDir()
	if !ok {
		cwd = mcpWorkingDirFor(currentMCPClientSession())
	}
	if strings.TrimSpace(cwd) != "" {
		cwd = filepath.Clean(cwd)
	} else {
		cwd = ""
	}

	now := time.Now()
	entries := readMCPStagedEntries(dir, now)
	entries = append(entries, mcpStagedEntry{
		At:   now.UnixNano(),
		Tool: strings.TrimSpace(tool),
		CWD:  cwd,
		Key:  mcpStageKey(args),
		Text: text,
	})
	if len(entries) > 16 {
		entries = entries[len(entries)-16:]
	}
	b, err := json.Marshal(entries)
	if err != nil {
		return false
	}
	return atomicfile.Write(mcpStagedPath(dir), b, 0o600) == nil
}

// popStagedMCPToolResult takes the staged MCP answer matching a PostToolUse /
// AfterTool hook payload. Called while openHookseenTx(dir) is held and owned.
func popStagedMCPToolResult(dir string, input toolHookInput, raw []byte) string {
	if dir == "" {
		return ""
	}
	now := time.Now()
	entries := readMCPStagedEntries(dir, now)
	if len(entries) == 0 {
		return ""
	}
	var env struct {
		ToolInput     json.RawMessage `json:"tool_input"`
		ToolArgs      json.RawMessage `json:"toolArgs"`
		ToolArgsSnake json.RawMessage `json:"tool_args"`
	}
	_ = json.Unmarshal(raw, &env)
	var args json.RawMessage
	for _, cand := range []json.RawMessage{env.ToolInput, env.ToolArgs, env.ToolArgsSnake, input.ToolArgs, input.ToolArgsSnake} {
		trimmed := bytes.TrimSpace(cand)
		if len(trimmed) > 0 && string(trimmed) != "null" {
			args = trimmed
			break
		}
	}
	wantKey := mcpStageKey(args)
	wantTool := hookengine.CanonicalDejaMCPToolName(firstNonEmpty(input.ToolName, input.LLMToolName))
	wantCWD := hookProjectPath(input.CWD, input.WorkspaceRoots)
	if strings.TrimSpace(wantCWD) != "" {
		wantCWD = filepath.Clean(wantCWD)
	} else {
		wantCWD = ""
	}

	idx := -1
	for i, e := range entries {
		if e.Key == wantKey &&
			(e.Tool == "" || e.Tool == wantTool) &&
			(e.CWD == "" || filepath.Clean(e.CWD) == wantCWD) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ""
	}
	text := entries[idx].Text
	entries = append(entries[:idx], entries[idx+1:]...)
	if len(entries) == 0 {
		_ = os.Remove(mcpStagedPath(dir))
	} else if b, err := json.Marshal(entries); err == nil {
		_ = atomicfile.Write(mcpStagedPath(dir), b, 0o600)
	}
	return text
}

func readMCPStagedEntries(dir string, now time.Time) []mcpStagedEntry {
	b, err := os.ReadFile(mcpStagedPath(dir))
	if err != nil {
		return nil
	}
	var all []mcpStagedEntry
	if json.Unmarshal(b, &all) != nil {
		return nil
	}
	cutoff := now.Add(-mcpStagedTTL).UnixNano()
	var kept []mcpStagedEntry
	for _, e := range all {
		if e.At >= cutoff && e.Text != "" {
			kept = append(kept, e)
		}
	}
	return kept
}

func mcpStageKey(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "{}"
	}
	var v any
	if json.Unmarshal(trimmed, &v) != nil {
		return string(trimmed)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(trimmed)
	}
	return string(b)
}

// mcpPostToolHookReady reports whether the connected MCP client is Qwen Code
// or Gemini CLI and has its post-tool hook wired to run deja hook-tool on
// deja's MCP tool calls. When unwired or disabled, tools/call returns the text
// inline so a server-only install still answers the model.
func mcpPostToolHookReady(client string) bool {
	c := strings.ToLower(strings.TrimSpace(client))
	switch {
	case strings.HasPrefix(c, "qwen"):
		return qwenFamilyMCPPostHookReady(sources.QwenConfigDir())
	case strings.HasPrefix(c, "gigacode"):
		return qwenFamilyMCPPostHookReady(sources.GigaCodeConfigDir())
	case strings.HasPrefix(c, "gemini"):
		return geminiMCPAfterHookReady()
	default:
		return false
	}
}

func qwenFamilyMCPPostHookReady(configDir string) bool {
	b, err := os.ReadFile(filepath.Join(configDir, "settings.json"))
	if err != nil {
		return false
	}
	var root map[string]any
	if json.Unmarshal([]byte(jsoncToJSON(string(b))), &root) != nil {
		return false
	}
	if off, _ := root["disableAllHooks"].(bool); off {
		return false
	}
	if hooksCfg, _ := root["hooksConfig"].(map[string]any); hooksCfg != nil {
		if en, ok := hooksCfg["enabled"].(bool); ok && !en {
			return false
		}
	}
	hooks, _ := root["hooks"].(map[string]any)
	return hookEntriesCoverMCP(hooks["PostToolUse"], "mcp__deja__")
}

func geminiMCPAfterHookReady() bool {
	if sb, err := os.ReadFile(filepath.Join(sources.GeminiHome(), "settings.json")); err == nil {
		var sroot map[string]any
		if json.Unmarshal([]byte(jsoncToJSON(string(sb))), &sroot) == nil {
			if cfg, _ := sroot["hooksConfig"].(map[string]any); cfg != nil {
				if en, ok := cfg["enabled"].(bool); ok && !en {
					return false
				}
			}
		}
	}
	b, err := os.ReadFile(geminiHooksPath())
	if err != nil {
		return false
	}
	var root map[string]any
	if json.Unmarshal([]byte(jsoncToJSON(string(b))), &root) != nil {
		return false
	}
	hooks, _ := root["hooks"].(map[string]any)
	return hookEntriesCoverMCP(hooks["AfterTool"], "mcp_deja_") ||
		hookEntriesCoverMCP(hooks["AfterTool"], "deja__")
}

func hookEntriesCoverMCP(entriesAny any, wantPrefix string) bool {
	entries, _ := entriesAny.([]any)
	for _, entryAny := range entries {
		entry, _ := entryAny.(map[string]any)
		if entry == nil || !entryHasCommand(entry, "deja hook-tool") {
			continue
		}
		m, _ := entry["matcher"].(string)
		m = strings.TrimSpace(m)
		if m == "" || m == "*" || strings.Contains(m, wantPrefix) {
			return true
		}
	}
	return false
}
