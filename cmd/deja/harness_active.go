package main

import (
	"os"
	"strings"
)

func statusDetectActiveHarness() string {
	switch {
	case os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "":
		return "claude"
	case os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CODEX_CI") != "" || os.Getenv("CODEX_SANDBOX") != "" || os.Getenv("CODEX_MANAGED_BY_NPM") != "":
		return "codex"
	case os.Getenv("GEMINI_CLI") != "":
		return "gemini"
	case os.Getenv("OPENCODE") != "":
		return "opencode"
	case os.Getenv("CURSOR_AGENT") != "":
		return "cursor"
	case os.Getenv("ANTIGRAVITY_AGENT") != "":
		return "antigravity"
	case os.Getenv("KIMI_CLI") != "":
		return "kimi"
	case os.Getenv("GIGACODE_PACKAGED_LAUNCH") != "" || os.Getenv("GIGACODE_CLI") != "":
		return "gigacode"
	case os.Getenv("QWEN_CODE") != "":
		return "qwen"
	default:
		return ""
	}
}

func statusNormalizeHarnessInput(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude-code":
		return "claude"
	case "gemini-cli":
		return "gemini"
	case "cursor-cli":
		return "cursor"
	case "gigacode-cli":
		return "gigacode"
	default:
		return raw
	}
}
