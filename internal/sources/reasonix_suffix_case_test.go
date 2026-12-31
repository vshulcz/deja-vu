package sources

import (
	"path/filepath"
	"slices"
	"testing"
)

// TestReasonixSessionFilesReadUppercasedTranscripts pins #7116: the transcript
// reader accepts a name spelled .JSONL, so the rest of ReasonixSessionFiles
// has to read the same spelling the same way. A store's manifest names the
// transcript it was migrated from, and the engine mirrors a JSONL into its
// sessions-v4 store under the same id; both used to keep the upper-cased file
// in the list, one as a second session and one as the unread original.
func TestReasonixSessionFilesReadUppercasedTranscripts(t *testing.T) {
	home := t.TempDir()
	clearReasonixEnv(t, home)
	root := ReasonixStateRoot()

	// A migration copies a transcript under a new id and records the original
	// in the manifest (session/migrate.go:310).
	migrated := filepath.Join(root, "sessions", "from-cli.JSONL")
	writeReasonixFile(t, migrated, "{}\n")
	dir := filepath.Join(root, "sessions-v4", "9f00")
	writeReasonixFile(t, filepath.Join(dir, "events.frames"), "")
	writeJSONDoc(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"codec": reasonixV4Codec, "sessionId": "9f00",
		"source": map[string]any{"path": migrated},
	})

	// The engine's mirror: the same id in both stores, the file in upper case.
	mirrored := filepath.Join(root, "sessions", "bbbb.JSONL")
	writeReasonixFile(t, mirrored, "{}\n")
	dir = filepath.Join(root, "sessions-v4", "bbbb")
	writeReasonixFile(t, filepath.Join(dir, "events.frames"), "")
	writeJSONDoc(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"codec": reasonixV4Codec, "sessionId": "bbbb",
	})

	got := ReasonixSessionFiles()
	if slices.Contains(got, migrated) {
		t.Errorf("the transcript a store migrated from is still read: %v", got)
	}
	if slices.Contains(got, mirrored) {
		t.Errorf("the mirrored transcript is read beside the store's copy: %v", got)
	}
	if len(got) != 2 {
		t.Errorf("session files = %v, want the two store sessions alone", got)
	}
}
