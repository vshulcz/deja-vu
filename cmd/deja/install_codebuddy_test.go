package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuddyAutoChecksMCPBeforeHooks(t *testing.T) {
	for _, tc := range []struct {
		target, bad string
		flags       []string
	}{
		{"codebuddy-auto", `{"mcpServers":`, nil},
		{"workbuddy-auto", `{"mcpServers":[]}`, nil},
		{"workbuddy-auto", `{"mcpServers":`, []string{"--no-mcp"}},
		{"codebuddy-auto", "{// mine\n\"mcpServers\":null}", []string{"--dry-run"}},
	} {
		t.Run(tc.target+strings.Join(tc.flags, ""), func(t *testing.T) {
			hermeticEnv(t)
			settings, mcp := codeBuddySettingsPath(), codeBuddyMCPPath()
			if tc.target == "workbuddy-auto" {
				settings, mcp = workBuddySettingsPath(), workBuddyMCPPath()
			}
			writeFileMkdir(t, mcp, tc.bad)
			args := append([]string{"install", tc.target, "--no-index"}, tc.flags...)
			out, err := captureRun(t, args...)
			if err == nil || strings.Contains(err.Error(), "partially installed") || strings.Contains(out, "settings.json") {
				t.Fatalf("expected refusal before hooks: %v, %s", err, out)
			}
			if _, err := os.Stat(settings); !os.IsNotExist(err) {
				t.Fatalf("settings touched: %v", err)
			}
			if string(mustRead(t, mcp)) != tc.bad || len(readWiringState().Targets) != 0 {
				t.Fatal("changed MCP file or recorded failed install")
			}
		})
	}
}

func TestBuddyAutoRecordsConcurrentSave(t *testing.T) {
	for _, step := range []string{"hooks", "mcp", "statusline"} {
		t.Run(step, func(t *testing.T) {
			hermeticEnv(t)
			base, settings, mcp := "codebuddy", codeBuddySettingsPath(), codeBuddyMCPPath()
			if step == "mcp" {
				base, settings, mcp = "workbuddy", workBuddySettingsPath(), workBuddyMCPPath()
			}
			trigger, changed := settings, mcp
			switch step {
			case "hooks":
				changed = settings
			case "statusline":
				trigger, changed = mcp, settings
			}
			prev := beforeConfigReplace
			t.Cleanup(func() { beforeConfigReplace = prev })
			beforeConfigReplace = func(path string) {
				if filepath.Base(path) != filepath.Base(trigger) {
					return
				}
				if step == "hooks" {
					if _, err := os.Stat(settings); os.IsNotExist(err) {
						return
					}
				}
				beforeConfigReplace = prev
				writeFileMkdir(t, changed, "{")
			}
			if _, err := captureRun(t, "install", base+"-auto", "--no-index"); err == nil || !strings.Contains(err.Error(), "partially installed "+base) {
				t.Fatalf("expected partial installation after concurrent edit: %v", err)
			}
			state := readWiringState()
			if !slices.Equal(state.Targets, []string{base}) || !slices.Contains(state.Created, settings) || string(mustRead(t, changed)) != "{" {
				t.Fatalf("lost partial install or concurrent edit: targets=%v created=%v", state.Targets, state.Created)
			}
		})
	}
}

func TestBuddyAutoSkippedHooksAndUninstall(t *testing.T) {
	hermeticEnv(t)
	settings, mcp := workBuddySettingsPath(), workBuddyMCPPath()
	const other = `{"mcpServers":[]}`
	writeFileMkdir(t, mcp, other)
	if _, err := captureRun(t, "install", "workbuddy-auto", "--no-index", "--no-mcp", "--no-hook", "SessionStart"); err != nil {
		t.Fatal(err)
	}
	hooks := string(mustRead(t, settings))
	if strings.Contains(hooks, "SessionStart") || !strings.Contains(hooks, "UserPromptSubmit") || string(mustRead(t, mcp)) != other {
		t.Fatalf("ignored --no-hook or --no-mcp: %s", hooks)
	}
	writeFileMkdir(t, mcp, "{")
	if _, err := installWorkBuddyAuto("deja", true); err == nil {
		t.Fatal("expected malformed MCP error")
	}
	if b, err := os.ReadFile(settings); (err != nil && !os.IsNotExist(err)) || strings.Contains(string(b), "hook-prompt") {
		t.Fatalf("failed to remove hooks before MCP error: %v, %s", err, b)
	}
}

func TestBuddyAutoNoMCPWaitsForHooks(t *testing.T) {
	hermeticEnv(t)
	settings, mcp := workBuddySettingsPath(), workBuddyMCPPath()
	const own = `{"mcpServers":{"deja":{"command":"deja","args":["mcp"]}}}`
	writeFileMkdir(t, mcp, own)
	writeFileMkdir(t, settings, "{")
	if _, err := captureRun(t, "install", "workbuddy-auto", "--no-mcp", "--no-index"); err == nil || strings.Contains(err.Error(), "partially installed") {
		t.Fatalf("expected refusal before removing MCP: %v", err)
	}
	if string(mustRead(t, mcp)) != own || len(readWiringState().Targets) != 0 {
		t.Fatal("preflight changed MCP or recorded a target")
	}
}
