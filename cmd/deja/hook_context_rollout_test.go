package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A Codex home copied through a case-insensitive file system may come back with
// ROLLOUT-*.JSONL names, and a fresh thread or fork in it was not recognized
// (#7081).
func TestCodexRolloutMetaHeadMatchesTheNameInAnyCase(t *testing.T) {
	const meta = `{"type":"session_meta","payload":{"id":"child","forked_from_id":"parent"}}` + "\n"
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"rollout-2026-12-30T10-00-00-child.jsonl", true},
		{"ROLLOUT-2026-12-30T10-00-00-CHILD.JSONL", true},
		{"Rollout-2026-12-30T10-00-00-child.Jsonl", true},
		{"history.JSONL", false},
		{"ROLLOUT-2026-12-30T10-00-00-CHILD.TXT", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(p, []byte(meta), 0o644); err != nil {
				t.Fatal(err)
			}
			head, ok := codexRolloutMetaHead(p, "child")
			if ok != tc.want {
				t.Fatalf("recognized = %v, want %v", ok, tc.want)
			}
			if ok && (head.Harness != "codex" || head.Kind != "fork" || head.Parent != "parent") {
				t.Errorf("head = %+v, want a codex fork of parent", head)
			}
		})
	}
}
