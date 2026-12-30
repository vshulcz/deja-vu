package digest

import "testing"

func TestStripOrcaWorkerPreambleKeepsTask(t *testing.T) {
	const task = "Fix the retry backoff calculation in internal/queue/worker.go and add a unit test."
	dispatched := "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\n" +
		"=== CLI COMMANDS ===\n" +
		"The section after === TASK === holds your assignment.\n" +
		"<system-reminder>\npreamble reminder\n</system-reminder>\n\n" +
		"=== TASK ===\n\n" +
		task + "\n" +
		"<system-reminder>\nhost reminder\n</system-reminder>"

	if got := StripHarnessBlocks(dispatched); got != task {
		t.Errorf("StripHarnessBlocks(dispatched) = %q, want %q", got, task)
	}
	if got := StripClosedHarnessBlocks(dispatched); got != task {
		t.Errorf("StripClosedHarnessBlocks(dispatched) = %q, want %q", got, task)
	}
	// Dispatched worker directives are harness-orchestrated, not directly typed
	// by the user, so BeforeHarnessBlock must not expose them to standing user
	// rule extraction.
	if got := BeforeHarnessBlock(dispatched); got != "" {
		t.Errorf("BeforeHarnessBlock(dispatched) = %q, want empty", got)
	}
}

func TestStripOrcaWorkerPreambleCombinations(t *testing.T) {
	const task = "Always run `go test ./...` before committing."

	// AGENTS.md block ahead of an Orca worker prompt.
	withAgents := "# AGENTS.md instructions for /work/repo\n" +
		"<INSTRUCTIONS>\nFollow repository rules.\n</INSTRUCTIONS>\n\n" +
		"You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\n" +
		"=== TASK ===\n" +
		task
	if got := StripHarnessBlocks(withAgents); got != task {
		t.Errorf("StripHarnessBlocks(withAgents) = %q, want %q", got, task)
	}
	if got := StripClosedHarnessBlocks(withAgents); got != task {
		t.Errorf("StripClosedHarnessBlocks(withAgents) = %q, want %q", got, task)
	}

	// Trailing unclosed harness block after the task preserves each function's
	// existing truncation contract.
	withUnclosed := "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\n" +
		"=== TASK ===\n" +
		"Check timeout handling\n<system-reminder>\ntruncated reminder"
	if got := StripHarnessBlocks(withUnclosed); got != "Check timeout handling" {
		t.Errorf("StripHarnessBlocks(withUnclosed) = %q, want %q", got, "Check timeout handling")
	}
	const wantClosed = "Check timeout handling\n<system-reminder>\ntruncated reminder"
	if got := StripClosedHarnessBlocks(withUnclosed); got != wantClosed {
		t.Errorf("StripClosedHarnessBlocks(withUnclosed) = %q, want %q", got, wantClosed)
	}
	if got := BeforeHarnessBlock(withUnclosed); got != "" {
		t.Errorf("BeforeHarnessBlock(withUnclosed) = %q, want empty", got)
	}
}

func TestStripOrcaWorkerPreambleEdges(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantStrip  string
		wantBefore string
	}{
		{
			name: "crlf line endings",
			in: "  You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\r\n" +
				"=== CLI COMMANDS ===\r\n" +
				"Run checks before reporting.\r\n" +
				"=== TASK ===\r\n" +
				"Audit cache invalidation in store.go\r\n",
			wantStrip:  "Audit cache invalidation in store.go",
			wantBefore: "",
		},
		{
			name: "empty task after divider",
			in: "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\n" +
				"=== CLI COMMANDS ===\n" +
				"=== TASK ===",
			wantStrip:  "",
			wantBefore: "",
		},
		{
			name: "second task marker inside body is preserved",
			in: "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\n" +
				"=== TASK ===\n" +
				"Keep literal divider below:\n=== TASK ===\nsecond line",
			wantStrip:  "Keep literal divider below:\n=== TASK ===\nsecond line",
			wantBefore: "",
		},
		{
			name:       "header without task divider stays untouched",
			in:         "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\nNo divider on this turn.",
			wantStrip:  "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\nNo divider on this turn.",
			wantBefore: "You are working inside Orca, a multi-agent IDE. You are a dispatched worker.\nNo divider on this turn.",
		},
		{
			name: "quoted banner with prose on line 1 stays untouched even with divider below",
			in: "You are working inside Orca, a multi-agent IDE. You are a dispatched worker. Why is this shown?\n" +
				"Here is the example I am debugging:\n" +
				"=== TASK ===\n" +
				"Example",
			wantStrip: "You are working inside Orca, a multi-agent IDE. You are a dispatched worker. Why is this shown?\n" +
				"Here is the example I am debugging:\n" +
				"=== TASK ===\n" +
				"Example",
			wantBefore: "You are working inside Orca, a multi-agent IDE. You are a dispatched worker. Why is this shown?\n" +
				"Here is the example I am debugging:\n" +
				"=== TASK ===\n" +
				"Example",
		},
		{
			name:       "plain prose mentioning divider stays untouched",
			in:         "Why did the parser stop at === TASK === when reading a prompt?",
			wantStrip:  "Why did the parser stop at === TASK === when reading a prompt?",
			wantBefore: "Why did the parser stop at === TASK === when reading a prompt?",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripHarnessBlocks(tc.in); got != tc.wantStrip {
				t.Errorf("StripHarnessBlocks = %q, want %q", got, tc.wantStrip)
			}
			if got := StripClosedHarnessBlocks(tc.in); got != tc.wantStrip {
				t.Errorf("StripClosedHarnessBlocks = %q, want %q", got, tc.wantStrip)
			}
			if got := BeforeHarnessBlock(tc.in); got != tc.wantBefore {
				t.Errorf("BeforeHarnessBlock = %q, want %q", got, tc.wantBefore)
			}
		})
	}
}
