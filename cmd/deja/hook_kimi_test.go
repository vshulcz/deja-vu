package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func seedKimiHookWorkspace(t *testing.T) (dir, cwd string) {
	t.Helper()
	withStatsStores(t)
	hostsNoWarmup(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	old := time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "kimiwork", "k1.jsonl"), "k1", []string{
		`{"type":"user","sessionId":"k1","timestamp":"` + old + `","message":{"role":"user","content":"pgbouncer runs in transaction mode and prepared statements are off"}}`,
		`{"type":"assistant","sessionId":"k1","timestamp":"` + old + `","message":{"role":"assistant","content":"disabled prepared statements in config.toml and verified Edit target"}}`,
	})
	dir = index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	cwd = filepath.Join(t.TempDir(), "tmp", "kimiwork")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	t.Setenv("KIMI_CODE_HOME", filepath.Join(t.TempDir(), "kimi-home"))
	t.Setenv("DEJA_KIMI_ROOT", "")
	t.Setenv("PATH", t.TempDir())
	return dir, cwd
}

func runHookViaDeferred(t *testing.T, dir, name string, rest []string, payload any) string {
	t.Helper()
	b := mustMarshal(t, payload)
	withHookStdin(t, string(b))
	var err error
	out := captureStdout(t, func() {
		err = runHookDeferred(dir, name, rest, commands[name])
	})
	if err != nil {
		t.Fatalf("%s %v: %v", name, rest, err)
	}
	return out
}

func TestKimiHookContextVersionGateAndOnceDedup(t *testing.T) {
	t.Run("2.9+ emits SessionStart JSON and skips duplicate UserPromptSubmit --once", func(t *testing.T) {
		dir, cwd := seedKimiHookWorkspace(t)
		t.Setenv("DEJA_KIMI_VERSION", "2.9.0-canary.20261127")

		out := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      "session_k29",
			"cwd":             cwd,
			"source":          "startup",
		})
		var resp sessionStartHookResponse
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
			t.Fatalf("expected JSON from hook-context --kimi on 2.9+, got %q: %v", out, err)
		}
		if resp.HookSpecificOutput.HookEventName != "SessionStart" {
			t.Errorf("hookEventName = %q, want SessionStart", resp.HookSpecificOutput.HookEventName)
		}
		if strings.TrimSpace(resp.HookSpecificOutput.AdditionalContext) == "" {
			t.Fatalf("expected non-empty additionalContext in SessionStart JSON: %q", out)
		}

		// UserPromptSubmit fires right after SessionStart; --once must stay quiet.
		second := runHookViaDeferred(t, dir, "hook-context", []string{"--plain", "--once"}, map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "session_k29",
			"cwd":             cwd,
			"prompt":          "hello",
		})
		if strings.TrimSpace(second) != "" {
			t.Fatalf("expected UserPromptSubmit --once to skip after SessionStart injection, got %q", second)
		}
	})

	for _, tc := range []struct {
		name string
		ver  string
	}{
		{name: "2.8.1 stays silent on SessionStart so UserPromptSubmit delivers", ver: "2.8.1"},
		{name: "unset version with missing kimi binary falls back conservatively", ver: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, cwd := seedKimiHookWorkspace(t)
			t.Setenv("DEJA_KIMI_VERSION", tc.ver)

			out := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
				"hook_event_name": "SessionStart",
				"session_id":      "session_k28",
				"cwd":             cwd,
				"source":          "startup",
			})
			if strings.TrimSpace(out) != "" {
				t.Fatalf("expected silent SessionStart for %q, got %q", tc.ver, out)
			}

			second := runHookViaDeferred(t, dir, "hook-context", []string{"--plain", "--once"}, map[string]any{
				"hook_event_name": "UserPromptSubmit",
				"session_id":      "session_k28",
				"cwd":             cwd,
				"prompt":          "hello",
			})
			if strings.TrimSpace(second) == "" {
				t.Fatalf("expected UserPromptSubmit --once to deliver plain digest after skipped SessionStart")
			}
		})
	}
}

func TestKimiPostToolUseUpdatedToolOutputAndFallback(t *testing.T) {
	t.Run("2.9+ Edit delivers deferred recall via updatedToolOutput without repeating on prompt", func(t *testing.T) {
		dir := seedEditHistory(t)
		t.Setenv("KIMI_CODE_HOME", filepath.Join(t.TempDir(), "kimi-home"))
		t.Setenv("DEJA_KIMI_ROOT", "")
		t.Setenv("PATH", t.TempDir())
		t.Setenv("DEJA_KIMI_VERSION", "2.9.0")

		if out := runHookViaDeferred(t, dir, "hook-tool", []string{"--defer"}, map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      "kimi-edit-29",
			"cwd":             "/work/alpha",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"path": "config.go", "old_string": "a", "new_string": "b"},
			"tool_call_id":    "call_1",
		}); strings.TrimSpace(out) != "" {
			t.Fatalf("PreToolUse --defer emitted unexpected output: %q", out)
		}

		after := runHookViaDeferred(t, dir, "hook-tool-after", []string{"--kimi"}, map[string]any{
			"hook_event_name": "PostToolUse",
			"session_id":      "kimi-edit-29",
			"cwd":             "/work/alpha",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"path": "config.go"},
			"tool_output":     "Edited config.go",
			"is_error":        false,
		})
		var resp struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				UpdatedToolOutput string `json:"updatedToolOutput"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(after)), &resp); err != nil {
			t.Fatalf("expected PostToolUse JSON, got %q: %v", after, err)
		}
		if resp.HookSpecificOutput.HookEventName != "PostToolUse" {
			t.Errorf("hookEventName = %q, want PostToolUse", resp.HookSpecificOutput.HookEventName)
		}
		if !strings.HasPrefix(resp.HookSpecificOutput.UpdatedToolOutput, "Edited config.go\n\n") ||
			!strings.Contains(resp.HookSpecificOutput.UpdatedToolOutput, "sentinel") {
			t.Fatalf("updatedToolOutput missing original output + deferred recall: %q", resp.HookSpecificOutput.UpdatedToolOutput)
		}

		prompt := runHookViaDeferred(t, dir, "hook-prompt", []string{"--plain"}, map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "kimi-edit-29",
			"cwd":             "/work/alpha",
			"prompt":          "ok",
		})
		if strings.Contains(prompt, "sentinel") {
			t.Fatalf("deferred recall repeated on UserPromptSubmit after updatedToolOutput: %q", prompt)
		}
	})

	t.Run("2.9+ Edit at 2000-byte slice boundary defers to UserPromptSubmit instead of truncating", func(t *testing.T) {
		dir := seedEditHistory(t)
		t.Setenv("KIMI_CODE_HOME", filepath.Join(t.TempDir(), "kimi-home"))
		t.Setenv("DEJA_KIMI_ROOT", "")
		t.Setenv("PATH", t.TempDir())
		t.Setenv("DEJA_KIMI_VERSION", "2.9.0")

		_ = runHookViaDeferred(t, dir, "hook-tool", []string{"--defer"}, map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      "kimi-edit-long",
			"cwd":             "/work/alpha",
			"tool_name":       "Write",
			"tool_input":      map[string]any{"path": "config.go", "content": "x"},
		})
		after := runHookViaDeferred(t, dir, "hook-tool-after", []string{"--kimi"}, map[string]any{
			"hook_event_name": "PostToolUse",
			"session_id":      "kimi-edit-long",
			"cwd":             "/work/alpha",
			"tool_name":       "Write",
			"tool_input":      map[string]any{"path": "config.go"},
			"tool_output":     strings.Repeat("x", 2000),
			"is_error":        false,
		})
		if strings.TrimSpace(after) != "" {
			t.Fatalf("expected silent PostToolUse at 2000-byte cap, got %q", after)
		}
		prompt := runHookViaDeferred(t, dir, "hook-prompt", []string{"--plain"}, map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "kimi-edit-long",
			"cwd":             "/work/alpha",
			"prompt":          "ok",
		})
		if !strings.Contains(prompt, "sentinel") {
			t.Fatalf("expected deferred recall on UserPromptSubmit after 2000-byte fallback, got %q", prompt)
		}
	})

	t.Run("2.8.1 Edit defers to UserPromptSubmit", func(t *testing.T) {
		dir := seedEditHistory(t)
		t.Setenv("KIMI_CODE_HOME", filepath.Join(t.TempDir(), "kimi-home"))
		t.Setenv("DEJA_KIMI_ROOT", "")
		t.Setenv("PATH", t.TempDir())
		t.Setenv("DEJA_KIMI_VERSION", "2.8.1")

		_ = runHookViaDeferred(t, dir, "hook-tool", []string{"--defer"}, map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      "kimi-edit-28",
			"cwd":             "/work/alpha",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"path": "config.go", "old_string": "a", "new_string": "b"},
		})
		after := runHookViaDeferred(t, dir, "hook-tool-after", []string{"--kimi"}, map[string]any{
			"hook_event_name": "PostToolUse",
			"session_id":      "kimi-edit-28",
			"cwd":             "/work/alpha",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"path": "config.go"},
			"tool_output":     "Edited config.go",
			"is_error":        false,
		})
		if strings.TrimSpace(after) != "" {
			t.Fatalf("expected silent PostToolUse on 2.8.1, got %q", after)
		}
		prompt := runHookViaDeferred(t, dir, "hook-prompt", []string{"--plain"}, map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "kimi-edit-28",
			"cwd":             "/work/alpha",
			"prompt":          "ok",
		})
		if !strings.Contains(prompt, "sentinel") {
			t.Fatalf("expected deferred recall on UserPromptSubmit on 2.8.1, got %q", prompt)
		}
	})

	t.Run("PostToolUseFailure Bash defers fix pair on 2.9+ without inline output", func(t *testing.T) {
		seedFixPair(t, "panic: sql: database is closed", "make clean && make CGO_ENABLED=0")
		t.Setenv("KIMI_CODE_HOME", filepath.Join(t.TempDir(), "kimi-home"))
		t.Setenv("DEJA_KIMI_ROOT", "")
		t.Setenv("PATH", t.TempDir())
		t.Setenv("DEJA_KIMI_VERSION", "2.9.0")
		dir := os.Getenv("DEJA_INDEX_DIR")

		failure := map[string]any{
			"hook_event_name": "PostToolUseFailure",
			"session_id":      "kimi-bash-29",
			"cwd":             "/work/app",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": "make"},
			"tool_call_id":    "call_1",
			"is_error":        true,
			"error":           map[string]any{"code": "TOOL_ERROR", "message": "goroutine 1 [running]:\npanic: sql: database is closed"},
		}
		for strike := 1; strike <= 2; strike++ {
			if out := runHookViaDeferred(t, dir, "hook-tool-after", []string{"--kimi"}, failure); strings.TrimSpace(out) != "" {
				t.Fatalf("strike %d printed unexpected output: %q", strike, out)
			}
		}
		prompt := runHookViaDeferred(t, dir, "hook-prompt", []string{"--plain"}, map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "kimi-bash-29",
			"cwd":             "/work/app",
			"prompt":          "ok",
		})
		if !strings.Contains(prompt, "make clean && make CGO_ENABLED=0") {
			t.Fatalf("expected deferred fix pair on UserPromptSubmit, got %q", prompt)
		}
	})
}

func TestKimiAutoInstallUpgradeAndDoctor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("KIMI_CODE_HOME", "")
	t.Setenv("DEJA_KIMI_ROOT", "")
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(home, "index.db"))

	// Create a runnable fake binary on PATH so doctor reports wired rather than missing binary.
	binDir := t.TempDir()
	dejaName := "deja"
	if runtime.GOOS == "windows" {
		dejaName = "deja.exe"
	}
	dejaExe := filepath.Join(binDir, dejaName)
	if wErr := os.WriteFile(dejaExe, []byte("#!/bin/sh\nexit 0\n"), 0o755); wErr != nil {
		t.Fatal(wErr)
	}

	cfgDir := filepath.Join(home, ".kimi-code")
	if mErr := os.MkdirAll(cfgDir, 0o755); mErr != nil {
		t.Fatal(mErr)
	}
	cfgPath := filepath.Join(cfgDir, "config.toml")
	exe := hookExeInConfigs(dejaExe)

	// Pre-populate unmarked legacy tables alongside a user-owned hook and old marked entry.
	initial := strings.Join([]string{
		`[[hooks]]`,
		`event = "Stop"`,
		`command = "user-stop"`,
		``,
		kimiHookMarker,
		`[[hooks]]`,
		`event = "UserPromptSubmit"`,
		`command = ` + strconv.Quote(hookRun(exe, "hook-prompt", "--plain")),
		`timeout = 30`,
		``,
		`[[hooks]]`,
		`event = "PreToolUse"`,
		`matcher = "^mcp__deja__"`,
		`command = ` + strconv.Quote(hookRun(exe, "hook-mcp-call")),
		`timeout = 30`,
		``,
		`[[hooks]]`,
		`event = "PostToolUse"`,
		`matcher = "Bash"`,
		`command = ` + strconv.Quote(hookRun(exe, "hook-tool-after", "--defer")),
		`timeout = 30`,
		``,
		`[[hooks]]`,
		`event = "PostToolUseFailure"`,
		`matcher = "Bash"`,
		`command = ` + strconv.Quote(hookRun(exe, "hook-tool-after", "--defer")),
		`timeout = 30`,
		``,
	}, "\n")
	if wErr := os.WriteFile(cfgPath, []byte(initial), 0o600); wErr != nil {
		t.Fatal(wErr)
	}

	if _, iErr := installKimiAuto(dejaExe, false); iErr != nil {
		t.Fatalf("installKimiAuto: %v", iErr)
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)

	if strings.Contains(cfg, "hook-tool-after --defer") {
		t.Fatalf("upgrade left legacy hook-tool-after --defer behind:\n%s", cfg)
	}
	if strings.Contains(cfg, `matcher = "^mcp__deja__"`) {
		t.Fatalf("upgrade left legacy ^mcp__deja__ matcher behind:\n%s", cfg)
	}
	if !strings.Contains(cfg, `command = "user-stop"`) {
		t.Fatalf("upgrade dropped user-owned hook:\n%s", cfg)
	}
	for _, want := range []string{
		`event = "SessionStart"`,
		strconv.Quote(hookRun(exe, "hook-context", "--kimi")),
		strconv.Quote(hookRun(exe, "hook-context", "--plain", "--once")),
		strconv.Quote(hookRun(exe, "hook-prompt", "--plain")),
		strconv.Quote(hookRun(exe, "hook-precompact", "--harness", "kimi")),
		strconv.Quote(hookRun(exe, "hook-session-end")),
		`matcher = "^mcp__(plugin-deja_deja|deja)__"`,
		strconv.Quote(hookRun(exe, "hook-mcp-call")),
		`matcher = "^(Edit|Write|Bash)$"`,
		strconv.Quote(hookRun(exe, "hook-tool-after", "--kimi")),
		`matcher = "^(Edit|Write)$"`,
		strconv.Quote(hookRun(exe, "hook-tool", "--defer")),
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("upgraded config missing %q:\n%s", want, cfg)
		}
	}
	if got, want := strings.Count(cfg, kimiHookMarker), strings.Count(cfg, "[[hooks]]")-1; got != want {
		t.Errorf("markers=%d, want %d (one per managed hook table):\n%s", got, want, cfg)
	}

	var kimiRow *doctorAutoStatus
	for _, row := range collectDoctorAutoRecall() {
		if row.Name == "kimi" {
			r := row
			kimiRow = &r
			break
		}
	}
	if kimiRow == nil || kimiRow.State != "wired" || kimiRow.BinaryMissing {
		t.Fatalf("doctor auto-recall row for kimi = %+v, want wired and present binary", kimiRow)
	}
}

func TestKimiVersionDiscoveryAndHelpers(t *testing.T) {
	writeFakeKimi := func(t *testing.T, dir, unixBody, winBody string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		name, body := "kimi", unixBody
		if runtime.GOOS == "windows" {
			name, body = "kimi.cmd", winBody
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, s := range []string{"", "none", "abc123def", "only100", "2.", "2.x", "v2.8.9", "rev2.9.0", "sha1.9.0", "2.999999999999999999999999"} {
		if kimiSemverAtLeast29(s) {
			t.Errorf("kimiSemverAtLeast29(%q) = true, want false", s)
		}
	}
	for _, s := range []string{"kimi-code 2.9.0", "v2.10", "3.0.1"} {
		if !kimiSemverAtLeast29(s) {
			t.Errorf("kimiSemverAtLeast29(%q) = false, want true", s)
		}
	}

	prefix := t.TempDir()
	pkgDir := filepath.Join(prefix, "lib", "node_modules", "@moonshot-ai", "kimi-code")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"@moonshot-ai/kimi-code","version":"2.9.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(prefix, "bin")
	binPath := writeFakeKimi(t, binDir, "#!/bin/sh\nexit 1\n", "@exit /b 1\r\n")
	if got := kimiPackageVersionNear(binPath); got != "2.9.2" {
		t.Fatalf("kimiPackageVersionNear(%s) = %q, want 2.9.2", binPath, got)
	}

	// Non-matching package.json and malformed JSON must fall through to empty string.
	badRoot := filepath.Join(t.TempDir(), "a", "b", "c", "d", "bad")
	badPkgDir := filepath.Join(badRoot, "node_modules", "@moonshot-ai", "kimi-code")
	if err := os.MkdirAll(badPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badPkgDir, "package.json"), []byte(`{"name":"other-pkg","version":"9.9.9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badRoot, "package.json"), []byte(`{bad json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := kimiPackageVersionNear(filepath.Join(badRoot, "kimi")); got != "" {
		t.Fatalf("kimiPackageVersionNear(bad) = %q, want empty", got)
	}
	if got := kimiPackageVersionNear(filepath.Join(t.TempDir(), "missing", "kimi")); got != "" {
		t.Fatalf("kimiPackageVersionNear(missing) = %q, want empty", got)
	}

	t.Setenv("DEJA_KIMI_VERSION", "")
	t.Setenv("PATH", t.TempDir())
	if kimiSupportsHookOutputs() {
		t.Fatal("kimiSupportsHookOutputs() = true with empty PATH, want false")
	}

	t.Setenv("PATH", binDir)
	if !kimiSupportsHookOutputs() {
		t.Fatal("kimiSupportsHookOutputs() = false with 2.9.2 package.json near bin, want true")
	}

	origRun := runKimiVersion
	t.Cleanup(func() { runKimiVersion = origRun })

	cliDir := filepath.Join(t.TempDir(), "a", "b", "c", "d", "e", "cli")
	fakeBin := writeFakeKimi(t, cliDir, "#!/bin/sh\necho \"kimi, version 2.10.0\"\n", "@echo kimi, version 2.10.0\r\n")
	t.Setenv("PATH", cliDir)

	var seenTimeout bool
	runKimiVersion = func(ctx context.Context, gotBin string) ([]byte, error) {
		_, seenTimeout = ctx.Deadline()
		if gotBin != fakeBin {
			return nil, errors.New("unexpected bin: " + gotBin)
		}
		return []byte("kimi, version 2.10.0\n"), nil
	}
	if !kimiSupportsHookOutputs() {
		t.Fatal("kimiSupportsHookOutputs() = false with kimi --version 2.10.0, want true")
	}
	if !seenTimeout {
		t.Fatal("runKimiVersion did not receive a deadline context")
	}

	runKimiVersion = func(context.Context, string) ([]byte, error) {
		return nil, errors.New("exit status 1")
	}
	if kimiSupportsHookOutputs() {
		t.Fatal("kimiSupportsHookOutputs() = true when kimi --version fails, want false")
	}

	runKimiVersion = func(context.Context, string) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}
	if kimiSupportsHookOutputs() {
		t.Fatal("kimiSupportsHookOutputs() = true when kimi --version times out, want false")
	}

	// Smoke-check the default subprocess wrapper under a generous CI-safe timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := origRun(ctx, fakeBin)
	if err != nil {
		t.Fatalf("origRun(%q) err = %v", fakeBin, err)
	}
	if !kimiSemverAtLeast29(string(out)) {
		t.Fatalf("origRun(%q) output = %q, want >= 2.9.0", fakeBin, string(out))
	}

	dir, _ := seedKimiHookWorkspace(t)
	withHookStdin(t, `{"prompt":"hi"}`)
	if err := runKimiHook(dir, "hook-prompt", []string{"--kimi"}, func(string, []string) error { return nil }); err != nil {
		t.Fatalf("runKimiHook default branch err = %v", err)
	}
}

func writeTestAsar(t *testing.T, path, pkgJSON string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	indexBytes, err := json.Marshal(map[string]any{
		"files": map[string]any{
			"package.json": map[string]any{
				"offset": "0",
				"size":   len(pkgJSON),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	paddedLen := (len(indexBytes) + 3) &^ 3
	headerSize := uint32(8 + paddedLen) //nolint:gosec // test fixture ASAR header fits in uint32
	buf := make([]byte, 8+int(headerSize)+len(pkgJSON))
	binary.LittleEndian.PutUint32(buf[0:4], 4)
	binary.LittleEndian.PutUint32(buf[4:8], headerSize)
	binary.LittleEndian.PutUint32(buf[8:12], headerSize-4)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(indexBytes))) //nolint:gosec // test fixture index fits in uint32
	copy(buf[16:], indexBytes)
	copy(buf[8+int(headerSize):], pkgJSON)
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestKimiHookOutputsOverridesAndDesktopDetection(t *testing.T) {
	origDetect := detectKimiHost
	t.Cleanup(func() { detectKimiHost = origDetect })

	t.Run("DEJA_KIMI_HOOK_OUTPUTS overrides CLI and Desktop versions", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("DEJA_KIMI_VERSION", "2.8.1")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "1.5.1")

		for _, v := range []string{"1", "true", "YES", " on "} {
			t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", v)
			if !kimiSupportsHookOutputs() {
				t.Fatalf("DEJA_KIMI_HOOK_OUTPUTS=%q should force true", v)
			}
		}

		t.Setenv("DEJA_KIMI_VERSION", "2.9.0")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "1.6.0")
		for _, v := range []string{"0", "false", "NO", " off "} {
			t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", v)
			if kimiSupportsHookOutputs() {
				t.Fatalf("DEJA_KIMI_HOOK_OUTPUTS=%q should force false", v)
			}
		}

		// Invalid value falls through to version checks.
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "maybe")
		if !kimiSupportsHookOutputs() {
			t.Fatal("unrecognized DEJA_KIMI_HOOK_OUTPUTS should fall through to DEJA_KIMI_VERSION=2.9.0")
		}
	})

	t.Run("Desktop 1.6 enables outputs even with CLI 2.8.1 installed", func(t *testing.T) {
		dir, cwd := seedKimiHookWorkspace(t)
		cliPrefix := t.TempDir()
		cliPkg := filepath.Join(cliPrefix, "lib", "node_modules", "@moonshot-ai", "kimi-code")
		if err := os.MkdirAll(cliPkg, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cliPkg, "package.json"), []byte(`{"name":"@moonshot-ai/kimi-code","version":"2.8.1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cliBinDir := filepath.Join(cliPrefix, "bin")
		if err := os.MkdirAll(cliBinDir, 0o755); err != nil {
			t.Fatal(err)
		}
		cliName := "kimi"
		if runtime.GOOS == "windows" {
			cliName = "kimi.cmd"
		}
		if err := os.WriteFile(filepath.Join(cliBinDir, cliName), []byte("@echo 2.8.1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", cliBinDir)
		t.Setenv("DEJA_KIMI_VERSION", "")
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "")

		// Build a Desktop 1.6 app bundle with Info.plist and kap-server ancestor.
		appRoot := filepath.Join(t.TempDir(), "Kimi Code.app")
		plistDir := filepath.Join(appRoot, "Contents")
		if err := os.MkdirAll(plistDir, 0o755); err != nil {
			t.Fatal(err)
		}
		plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleShortVersionString</key><string>1.6.0-canary.20261130105144-1bf92ea</string></dict></plist>`
		if err := os.WriteFile(filepath.Join(plistDir, "Info.plist"), []byte(plist), 0o600); err != nil {
			t.Fatal(err)
		}

		detectKimiHost = func() kimiHostInfo {
			return classifyKimiAncestors([]kimiAncestor{
				{exe: "/usr/local/bin/node", args: []string{"node", "recall.mjs"}},
				{cmdLine: filepath.Join(appRoot, "Contents", "Resources", "kap-server") + " --stdio"},
				{cmdLine: filepath.Join(appRoot, "Contents", "MacOS", "Kimi Code")},
			})
		}

		if !kimiSupportsHookOutputs() {
			t.Fatal("expected Desktop 1.6 host to support hook outputs despite CLI 2.8.1 on PATH")
		}

		out := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      "desktop_16",
			"cwd":             cwd,
			"source":          "startup",
		})
		var resp sessionStartHookResponse
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
			t.Fatalf("expected SessionStart JSON on Desktop 1.6, got %q: %v", out, err)
		}
		if strings.TrimSpace(resp.HookSpecificOutput.AdditionalContext) == "" {
			t.Fatalf("expected non-empty additionalContext on Desktop 1.6: %q", out)
		}
	})

	t.Run("Desktop 1.5.1 stays conservative even if CLI 2.9.0 is on PATH", func(t *testing.T) {
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "")
		t.Setenv("DEJA_KIMI_VERSION", "2.9.0")

		desktopDir := t.TempDir()
		writeTestAsar(t, filepath.Join(desktopDir, "resources", "app.asar"), `{"name":"kimi-code-desktop","version":"1.5.1"}`)
		exePath := filepath.Join(desktopDir, "Kimi Code.exe")
		detectKimiHost = func() kimiHostInfo {
			return classifyKimiAncestors([]kimiAncestor{
				{exe: filepath.Join(desktopDir, "resources", "kap-server.exe")},
				{exe: exePath},
			})
		}
		if kimiSupportsHookOutputs() {
			t.Fatal("Desktop 1.5.1 should not enable hook outputs even when DEJA_KIMI_VERSION=2.9.0")
		}

		// Upgrading the asar to 1.6.0 enables outputs.
		writeTestAsar(t, filepath.Join(desktopDir, "resources", "app.asar"), `{"name":"kimi-code-desktop","version":"1.6.0"}`)
		if !kimiSupportsHookOutputs() {
			t.Fatal("Desktop 1.6.0 via app.asar should enable hook outputs")
		}
	})

	t.Run("DEJA_KIMI_DESKTOP_VERSION scopes to Desktop and unknown hosts, not CLI", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "")
		t.Setenv("DEJA_KIMI_VERSION", "")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "1.6.0")

		detectKimiHost = func() kimiHostInfo { return kimiHostInfo{kind: kimiHostUnknown} }
		if !kimiSupportsHookOutputs() {
			t.Fatal("DEJA_KIMI_DESKTOP_VERSION=1.6.0 should enable outputs when host is unknown")
		}

		detectKimiHost = func() kimiHostInfo { return kimiHostInfo{kind: kimiHostDesktop} }
		if !kimiSupportsHookOutputs() {
			t.Fatal("DEJA_KIMI_DESKTOP_VERSION=1.6.0 should enable outputs when host is Desktop")
		}

		// When active host is CLI 2.8.1, DEJA_KIMI_DESKTOP_VERSION=1.6.0 must not enable it.
		cliDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(cliDir, "package.json"), []byte(`{"name":"@moonshot-ai/kimi-code","version":"2.8.1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cliExe := filepath.Join(cliDir, "kimi")
		detectKimiHost = func() kimiHostInfo {
			return classifyKimiAncestors([]kimiAncestor{{exe: cliExe}})
		}
		if kimiSupportsHookOutputs() {
			t.Fatal("CLI 2.8.1 host must ignore DEJA_KIMI_DESKTOP_VERSION=1.6.0")
		}
	})

	t.Run("classifyKimiAncestors distinguishes Desktop, kimi web CLI, node CLI, and unrelated apps", func(t *testing.T) {
		// Unpacked Desktop resources/app/package.json
		unpackedDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(unpackedDir, "resources", "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unpackedDir, "resources", "app", "package.json"), []byte(`{"name":"kimi-code-app","version":"1.6.1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		got := classifyKimiAncestors([]kimiAncestor{
			{exe: filepath.Join(unpackedDir, "Kimi.exe")},
		})
		if got.kind != kimiHostDesktop || got.desktopVer != "1.6.1" {
			t.Fatalf("unpacked Desktop Kimi.exe = %+v, want kimiHostDesktop 1.6.1", got)
		}

		// kimi web spawns kap-server under kimi CLI -> stays kimiHostCLI
		cliWeb := classifyKimiAncestors([]kimiAncestor{
			{exe: "/usr/local/bin/kap-server"},
			{exe: "/usr/local/bin/kimi"},
		})
		if cliWeb.kind != kimiHostCLI || cliWeb.binPath != "/usr/local/bin/kimi" {
			t.Fatalf("kimi web ancestors = %+v, want kimiHostCLI", cliWeb)
		}

		// node running @moonshot-ai/kimi-code uses pkgPath, never binPath=node
		nodeCLI := classifyKimiAncestors([]kimiAncestor{
			{exe: "/usr/bin/node", args: []string{"node", "/opt/lib/node_modules/@moonshot-ai/kimi-code/bin/kimi.js"}},
		})
		if nodeCLI.kind != kimiHostCLI || nodeCLI.binPath != "" || !strings.Contains(nodeCLI.pkgPath, "@moonshot-ai/kimi-code") {
			t.Fatalf("node CLI ancestors = %+v, want kimiHostCLI with pkgPath", nodeCLI)
		}

		// Terminal.app is NOT Kimi Desktop
		termRoot := filepath.Join(t.TempDir(), "Terminal.app", "Contents")
		if err := os.MkdirAll(termRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(termRoot, "Info.plist"), []byte(`<plist><dict><key>CFBundleIdentifier</key><string>com.apple.Terminal</string><key>CFBundleShortVersionString</key><string>2.14</string></dict></plist>`), 0o600)
		termHost := classifyKimiAncestors([]kimiAncestor{
			{cmdLine: filepath.Join(termRoot, "MacOS", "Terminal")},
		})
		if termHost.kind != kimiHostUnknown {
			t.Fatalf("Terminal.app classified as %+v, want kimiHostUnknown", termHost)
		}
	})

	t.Run("kimiDesktopSemverAtLeast16 edge cases", func(t *testing.T) {
		for _, bad := range []string{"", "1.5.9", "1.5.1", "0.9.0", "rev1.6.0"} {
			if kimiDesktopSemverAtLeast16(bad) {
				t.Errorf("kimiDesktopSemverAtLeast16(%q) = true, want false", bad)
			}
		}
		for _, good := range []string{"1.6.0", "1.6.0-canary.20261130105144-1bf92ea", "v1.6", "2.0.0"} {
			if !kimiDesktopSemverAtLeast16(good) {
				t.Errorf("kimiDesktopSemverAtLeast16(%q) = false, want true", good)
			}
		}
	})

	t.Run("KIMI_CLI env marks active host as CLI when ancestors are unknown", func(t *testing.T) {
		t.Setenv("KIMI_CLI", "1")
		info := kimiDetectHostReal()
		if info.kind != kimiHostCLI {
			t.Fatalf("kimiDetectHostReal() with KIMI_CLI=1 = %+v, want kimiHostCLI", info)
		}
	})

	t.Run("kimiAncestors smoke check", func(t *testing.T) {
		anc := kimiAncestors(4)
		if len(anc) == 0 {
			t.Fatal("kimiAncestors(4) returned empty slice")
		}
	})

	t.Run("Desktop bundle fallbacks, invalid ASAR, and PE helper branches", func(t *testing.T) {
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "")
		t.Setenv("DEJA_KIMI_VERSION", "")

		// Desktop host with no readable version stays conservatively false.
		detectKimiHost = func() kimiHostInfo { return kimiHostInfo{kind: kimiHostDesktop} }
		if kimiSupportsHookOutputs() {
			t.Fatal("Desktop host with empty version should return false")
		}

		// .app bundle without Info.plist falls back to Contents/Resources/app.asar.
		appBundle := filepath.Join(t.TempDir(), "Kimi Desktop.app")
		writeTestAsar(t, filepath.Join(appBundle, "Contents", "Resources", "app.asar"), `{"name":"@moonshot-ai/kimi-code-desktop","version":"1.6.2"}`)
		if got := kimiDesktopVersionFromPath(filepath.Join(appBundle, "Contents", "MacOS", "Kimi Desktop")); got != "1.6.2" {
			t.Fatalf("kimiDesktopVersionFromPath(.app asar) = %q, want 1.6.2", got)
		}

		// CFBundleVersion fallback when CFBundleShortVersionString is absent.
		plistPath := filepath.Join(t.TempDir(), "Info.plist")
		if err := os.WriteFile(plistPath, []byte(`<plist><dict><key>CFBundleVersion</key><string>1.6.3</string></dict></plist>`), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := kimiInfoPlistVersion(plistPath); got != "1.6.3" {
			t.Fatalf("kimiInfoPlistVersion(CFBundleVersion) = %q, want 1.6.3", got)
		}
		if got := kimiInfoPlistVersion(filepath.Join(t.TempDir(), "missing.plist")); got != "" {
			t.Fatalf("kimiInfoPlistVersion(missing) = %q, want empty", got)
		}

		// Electron ancestor with packed app.asar resolves Desktop version.
		elecDir := t.TempDir()
		writeTestAsar(t, filepath.Join(elecDir, "resources", "app.asar"), `{"name":"kimi-code-app","version":"1.6.4"}`)
		elecHost := classifyKimiAncestors([]kimiAncestor{{exe: filepath.Join(elecDir, "electron")}})
		if elecHost.kind != kimiHostDesktop || elecHost.desktopVer != "1.6.4" {
			t.Fatalf("electron Desktop host = %+v, want kimiHostDesktop 1.6.4", elecHost)
		}

		// Malformed / non-matching ASARs must safely return empty.
		badAsar := filepath.Join(t.TempDir(), "bad.asar")
		if err := os.WriteFile(badAsar, []byte("not-an-asar-header-at-all"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := kimiAsarPackageVersion(badAsar); got != "" {
			t.Fatalf("kimiAsarPackageVersion(bad) = %q, want empty", got)
		}
		otherAsar := filepath.Join(t.TempDir(), "other.asar")
		writeTestAsar(t, otherAsar, `{"name":"other-app","version":"9.9.9"}`)
		if got := kimiAsarPackageVersion(otherAsar); got != "" {
			t.Fatalf("kimiAsarPackageVersion(other) = %q, want empty", got)
		}

		// PE helper predicates and missing/non-PE handling.
		if !isKimiDesktopExeForPE(filepath.Join(t.TempDir(), "Kimi Code.exe")) {
			t.Fatal("isKimiDesktopExeForPE(Kimi Code.exe) = false, want true")
		}
		if isKimiDesktopExeForPE(filepath.Join(t.TempDir(), "node.exe")) {
			t.Fatal("isKimiDesktopExeForPE(node.exe) = true, want false")
		}
		if got := kimiDesktopVersionFromPath(filepath.Join(t.TempDir(), "Kimi Code.exe")); got != "" {
			t.Fatalf("kimiDesktopVersionFromPath(missing exe) = %q, want empty", got)
		}
	})

	t.Run("stdin client_type separates CLI from Desktop even with Desktop override set", func(t *testing.T) {
		dir, cwd := seedKimiHookWorkspace(t)
		cliBinDir := t.TempDir()
		cliPkgDir := filepath.Join(cliBinDir, "node_modules", "@moonshot-ai", "kimi-code")
		if err := os.MkdirAll(cliPkgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cliPkgDir, "package.json"), []byte(`{"name":"@moonshot-ai/kimi-code","version":"2.8.1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cliName := "kimi"
		if runtime.GOOS == "windows" {
			cliName = "kimi.cmd"
		}
		if err := os.WriteFile(filepath.Join(cliBinDir, cliName), []byte("@echo 2.8.1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", cliBinDir)
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "")
		t.Setenv("DEJA_KIMI_VERSION", "")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "1.6.0")
		detectKimiHost = func() kimiHostInfo { return kimiHostInfo{kind: kimiHostUnknown} }

		// client_type=kimi_code_cli keeps CLI 2.8.1 on the fallback path even when Desktop 1.6 override is set.
		cliOut := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      "cli-client-type",
			"cwd":             cwd,
			"client_type":     "kimi_code_cli",
			"source":          "startup",
		})
		if strings.TrimSpace(cliOut) != "" {
			t.Fatalf("expected silent SessionStart for client_type=kimi_code_cli on 2.8.1, got %q", cliOut)
		}

		// client_type=kimi_code_desktop uses Desktop 1.6 override despite CLI 2.8.1 on PATH.
		deskOut := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      "desktop-client-type",
			"cwd":             cwd,
			"client_type":     "kimi_code_desktop",
			"source":          "startup",
		})
		var resp sessionStartHookResponse
		if err := json.Unmarshal([]byte(strings.TrimSpace(deskOut)), &resp); err != nil {
			t.Fatalf("expected SessionStart JSON for client_type=kimi_code_desktop, got %q: %v", deskOut, err)
		}
		if strings.TrimSpace(resp.HookSpecificOutput.AdditionalContext) == "" {
			t.Fatalf("expected non-empty additionalContext for client_type=kimi_code_desktop: %q", deskOut)
		}

		if got := kimiPayloadHostKind([]byte(`{"clientType":"desktop"}`)); got != kimiHostDesktop {
			t.Fatalf("kimiPayloadHostKind(camelCase desktop) = %v, want kimiHostDesktop", got)
		}
		if got := kimiPayloadHostKind([]byte(`not-json`)); got != kimiHostUnknown {
			t.Fatalf("kimiPayloadHostKind(invalid) = %v, want kimiHostUnknown", got)
		}
	})
}

func TestKimiHookOutputsEdgeCases(t *testing.T) {
	t.Run("nearer kimi CLI wins over outer Desktop ancestor and Desktop wins when closer", func(t *testing.T) {
		gotCLI := classifyKimiAncestors([]kimiAncestor{
			{exe: "/usr/local/bin/kimi", args: []string{"/usr/local/bin/kimi"}},
			{exe: "/Applications/Kimi Code.app/Contents/MacOS/Kimi Code"},
		})
		if gotCLI.kind != kimiHostCLI {
			t.Fatalf("classifyKimiAncestors(CLI inside Desktop) = %+v, want kimiHostCLI", gotCLI)
		}

		gotDesktop := classifyKimiAncestors([]kimiAncestor{
			{exe: "/Applications/Kimi Code.app/Contents/MacOS/Kimi Code"},
			{exe: "/usr/local/bin/kimi", args: []string{"/usr/local/bin/kimi"}},
		})
		if gotDesktop.kind != kimiHostDesktop {
			t.Fatalf("classifyKimiAncestors(Desktop inside CLI) = %+v, want kimiHostDesktop", gotDesktop)
		}
	})

	t.Run("explicit client_type overrides opposite ancestor detection in both directions", func(t *testing.T) {
		dir, cwd := seedKimiHookWorkspace(t)
		t.Setenv("DEJA_KIMI_HOOK_OUTPUTS", "")
		t.Setenv("DEJA_KIMI_VERSION", "2.8.1")
		t.Setenv("DEJA_KIMI_DESKTOP_VERSION", "1.6.0")
		detectKimiHost = func() kimiHostInfo {
			return kimiHostInfo{kind: kimiHostDesktop, desktopVer: "1.6.0"}
		}
		outCLI := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      "cli-in-desktop",
			"cwd":             cwd,
			"client_type":     "kimi_code_cli",
			"source":          "startup",
		})
		if strings.TrimSpace(outCLI) != "" {
			t.Fatalf("expected silent SessionStart for client_type=kimi_code_cli 2.8.1 inside Desktop 1.6.0, got %q", outCLI)
		}

		detectKimiHost = func() kimiHostInfo {
			return kimiHostInfo{kind: kimiHostCLI, binPath: "/usr/local/bin/kimi"}
		}
		outDesktop := runHookViaDeferred(t, dir, "hook-context", []string{"--kimi"}, map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      "desktop-over-cli",
			"cwd":             cwd,
			"client_type":     "kimi_code_desktop",
			"source":          "startup",
		})
		var resp sessionStartHookResponse
		if err := json.Unmarshal([]byte(strings.TrimSpace(outDesktop)), &resp); err != nil {
			t.Fatalf("expected JSON for client_type=kimi_code_desktop over CLI, got %q: %v", outDesktop, err)
		}
	})

	t.Run("kimiAppBundleFromCmdLine handles quoted and edge-case .app paths", func(t *testing.T) {
		for _, tc := range []struct {
			in   string
			want string
		}{
			{`sh -c "/Applications/Kimi Code.app/Contents/MacOS/Kimi Code"`, `/Applications/Kimi Code.app`},
			{`"/Applications/Kimi Code.app"`, `/Applications/Kimi Code.app`},
			{`env APP='/Applications/Kimi Code.app/Contents/MacOS/Kimi Code'`, `/Applications/Kimi Code.app`},
			{`/Applications/Kimi Code.app/Contents/MacOS/Kimi`, `/Applications/Kimi Code.app`},
			{`/Applications/foo.apple/bar`, ``},
			{`plain binary without bundle`, ``},
		} {
			if got := kimiAppBundleFromCmdLine(tc.in); got != tc.want {
				t.Errorf("kimiAppBundleFromCmdLine(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("bundle discovery, symlink traversal, Info.plist identity, and ASAR bounds", func(t *testing.T) {
		// Bundle stem without "kimi" still matches via Info.plist identity.
		appRoot := filepath.Join(t.TempDir(), "Electron.app")
		if err := os.MkdirAll(filepath.Join(appRoot, "Contents", "Resources", "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(appRoot, "Contents", "Info.plist"), []byte(`<plist><dict><key>CFBundleIdentifier</key><string>com.moonshot.kimi-code-desktop</string></dict></plist>`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(appRoot, "Contents", "Resources", "app", "package.json"), []byte(`{"name":"kimi-code-desktop","version":"1.6.5"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if !kimiIsDesktopAppBundle(appRoot) {
			t.Fatal("kimiIsDesktopAppBundle should match Info.plist identity")
		}
		if got := kimiDesktopVersionFromAppBundle(appRoot); got != "1.6.5" {
			t.Fatalf("kimiDesktopVersionFromAppBundle(package.json fallback) = %q, want 1.6.5", got)
		}

		// Symlink inside nested dir walks upward via kimiDesktopBundleVersionNear.
		realBin := filepath.Join(appRoot, "Contents", "MacOS", "helper")
		if err := os.MkdirAll(filepath.Dir(realBin), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(realBin, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(t.TempDir(), "kimi-link")
		if err := os.Symlink(realBin, sym); err != nil {
			t.Fatal(err)
		}
		if got := kimiDesktopBundleVersionNear(sym); got != "1.6.5" {
			t.Fatalf("kimiDesktopBundleVersionNear(symlink) = %q, want 1.6.5", got)
		}

		// readLimitedFile rejects files larger than limit.
		bigFile := filepath.Join(t.TempDir(), "big.txt")
		if err := os.WriteFile(bigFile, []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readLimitedFile(bigFile, 4); err == nil {
			t.Fatal("readLimitedFile(over limit) succeeded, want error")
		}

		// ASAR header valid size=4 but pointing past EOF returns empty safely.
		truncAsar := filepath.Join(t.TempDir(), "trunc.asar")
		var hdr [16]byte
		binary.LittleEndian.PutUint32(hdr[0:4], 4)
		binary.LittleEndian.PutUint32(hdr[4:8], 32)
		binary.LittleEndian.PutUint32(hdr[12:16], 16)
		if err := os.WriteFile(truncAsar, hdr[:], 0o600); err != nil {
			t.Fatal(err)
		}
		if got := kimiAsarPackageVersion(truncAsar); got != "" {
			t.Fatalf("kimiAsarPackageVersion(truncated) = %q, want empty", got)
		}
	})
}
