// Package model holds the session and message types every source normalizes into.
package model

import "time"

// ContextRef identifies the normalized transcript record that supplied a
// compaction-context entry. The text stays beside the claim; this reference
// lets a reader distinguish something the user said, an assistant conclusion,
// and a command the harness recorded.
type ContextRef struct {
	SessionID string    `json:"session_id"`
	Harness   string    `json:"harness"`
	Role      string    `json:"role"`
	At        time.Time `json:"at,omitzero"`
}

// ContextFact is transcript-derived text with its source record.
type ContextFact struct {
	Text       string     `json:"text"`
	Provenance ContextRef `json:"provenance"`
}

// ContextTest is a verification command recorded by a harness. Outcome is
// "passed" only for an explicit exit 0, "failed" for an explicit non-zero
// exit, and "recorded" when the transcript contains no exit status.
type ContextTest struct {
	Command        string     `json:"command"`
	Outcome        string     `json:"outcome"`
	Branch         string     `json:"branch,omitempty"`
	AfterRefSwitch bool       `json:"after_ref_switch,omitempty"`
	Provenance     ContextRef `json:"provenance"`
}

// ContextOpenItem is an explicitly labelled gap or conflict from the
// transcript. It deliberately does not infer open work from ordinary prose.
type ContextOpenItem struct {
	Text       string     `json:"text"`
	Provenance ContextRef `json:"provenance"`
}

// ContextCheckpoint records verified-done, in-flight, and open subtask state
// derived from transcript file edits, verification runs, and open carry items.
type ContextCheckpoint struct {
	Status     string     `json:"status"` // "verified", "in_flight", "open"
	Text       string     `json:"text"`
	Evidence   string     `json:"evidence,omitempty"`
	Provenance ContextRef `json:"provenance"`
}

// RepositoryFreshness is captured by the compaction hook. Digest receives it
// as data so transcript extraction never runs git or turns an unavailable
// repository check into an unstated clean result.
type RepositoryFreshness struct {
	Head          string    `json:"head,omitempty"`
	Branch        string    `json:"branch,omitempty"`
	WorktreeState string    `json:"worktree_state,omitempty"`
	CheckedAt     time.Time `json:"checked_at,omitzero"`
	Error         string    `json:"error,omitempty"`
}

// CompactionContext is the bounded, transcript-derived state saved at a
// compaction boundary. Every substantive entry has normalized-record
// provenance. It contains no inference that a test passed or a task remains
// open beyond what the transcript itself explicitly records.
type CompactionContext struct {
	Objective   ContextFact         `json:"objective"`
	Goal        ContextFact         `json:"goal,omitzero"`
	Rules       []ContextFact       `json:"rules,omitempty"`
	Modified    []ContextFact       `json:"modified,omitempty"`
	Conclusions []ContextFact       `json:"conclusions,omitempty"`
	DeadEnds    []ContextFact       `json:"dead_ends,omitempty"`
	Tests       []ContextTest       `json:"tests,omitempty"`
	Gaps        []ContextOpenItem   `json:"gaps,omitempty"`
	Conflicts   []ContextOpenItem   `json:"conflicts,omitempty"`
	Checkpoint  []ContextCheckpoint `json:"checkpoint,omitempty"`
	Sources     []ContextRef        `json:"sources,omitempty"`
	Freshness   RepositoryFreshness `json:"freshness"`
	Carry       []ContextCarry      `json:"carry,omitempty"`
	Truncated   bool                `json:"truncated,omitempty"`
}

// ContextCarry is one line of the "keep until closed" list: something the
// transcript left open that a host summary tends to drop, carried from one
// compaction to the next until the transcript closes it. Kind is "awaiting"
// (a question to the user), "open" (a #N not yet merged or closed), "verdict"
// (a hypothesis settled) or "recheck" (a check deferred to later). Key is the
// "#N" list for open items and the normalized text otherwise; Age counts the
// compactions the line has been carried through.
type ContextCarry struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Key  string `json:"key,omitempty"`
	Age  int    `json:"age,omitempty"`
}
