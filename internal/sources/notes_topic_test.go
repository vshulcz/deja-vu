package sources

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotesTopicDeduplicatesAcrossDays(t *testing.T) {
	tmp := t.TempDir()
	notesPath := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notesPath)

	if got := FormatTopicTag("Retry-Policy"); got != "topic:retry-policy" {
		t.Fatalf("FormatTopicTag = %q; want topic:retry-policy", got)
	}
	day1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	day2 := day1.Add(48 * time.Hour)
	if err := AppendNoteTagged("alpha", "Cap retries at two attempts.", []string{FormatTopicTag("retry-policy")}, day1); err != nil {
		t.Fatalf("AppendNoteTagged day1: %v", err)
	}
	if err := AppendNoteTagged("alpha", "Cap retries at three attempts.", []string{FormatTopicTag("retry-policy")}, day2); err != nil {
		t.Fatalf("AppendNoteTagged day2: %v", err)
	}
	ss, err := ParseNotesFileFromOffset(notesPath, 0)
	if err != nil {
		t.Fatalf("ParseNotesFileFromOffset: %v", err)
	}
	var count int
	var kept string
	for _, s := range ss {
		for _, m := range s.Messages {
			count++
			kept = m.Text
		}
	}
	if count != 1 || !strings.Contains(kept, "three attempts") {
		t.Fatalf("expected only newest topic note, got count=%d kept=%q", count, kept)
	}
}
