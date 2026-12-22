package index

import (
	"testing"
	"time"
)

func TestCompactedCutoff(t *testing.T) {
	if _, ok := CompactedCutoff(t.TempDir(), ""); ok {
		t.Fatal("expected false for empty sessionID")
	}
	dir := t.TempDir()
	if _, ok := CompactedCutoff(dir, "missing"); ok {
		t.Fatal("expected false for empty compaction store")
	}

	ws := t.TempDir()
	captured := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	if _, err := PutCompaction(dir, CompactionState{
		SessionID:    "fallback-sess",
		Harness:      "claude",
		Workspace:    ws,
		Project:      "alpha",
		SourceDigest: "d1",
		CapturedAt:   captured,
	}); err != nil {
		t.Fatalf("PutCompaction fallback: %v", err)
	}
	if got, ok := CompactedCutoff(dir, "fallback-sess"); !ok || !got.Equal(captured) {
		t.Fatalf("fallback CompactedCutoff = (%v, %v), want (%v, true)", got, ok, captured)
	}

	through := captured.Add(5 * time.Minute)
	if _, err := PutCompaction(dir, CompactionState{
		SessionID:        "explicit-sess",
		Harness:          "claude",
		Workspace:        ws,
		Project:          "alpha",
		SourceDigest:     "d2",
		CapturedAt:       through.Add(time.Minute),
		CompactedThrough: through,
	}); err != nil {
		t.Fatalf("PutCompaction explicit: %v", err)
	}
	if got, ok := CompactedCutoff(dir, "explicit-sess"); !ok || !got.Equal(through) {
		t.Fatalf("explicit CompactedCutoff = (%v, %v), want (%v, true)", got, ok, through)
	}
}
