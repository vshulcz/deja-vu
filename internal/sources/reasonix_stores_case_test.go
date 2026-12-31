package sources

import (
	"path/filepath"
	"slices"
	"testing"
)

// isReasonixTranscriptName already accepts an upper-case transcript suffix, so
// the paths the store dedupe compares must use the same bare id. Otherwise a
// store copy and its `.JSONL` original are read as two different sessions.
func TestReasonixDedupesUpperCaseJSONLByName(t *testing.T) {
	root := t.TempDir()
	clearReasonixEnv(t, root)
	t.Setenv("DEJA_REASONIX_ROOT", root)
	proj := filepath.Join(root, "projects", "-workspace-demo")

	original := filepath.Join(proj, "sessions", "20260905-mirror.JSONL")
	writeJSONLines(t, original, map[string]any{"role": "user", "content": "hi"})

	dir := filepath.Join(proj, "sessions-v4", "20260905-mirror")
	writeReasonixFile(t, filepath.Join(dir, "events.frames"), "")
	writeJSONDoc(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"codec": reasonixV4Codec, "sessionId": "20260905-mirror",
	})
	mirrored := filepath.Join(dir, "events.frames")

	files := ReasonixSessionFiles()
	if slices.Contains(files, original) {
		t.Errorf("the upper-case original %s is read beside its store copy: %v", original, files)
	}
	if !slices.Contains(files, mirrored) {
		t.Errorf("the store copy %s is not read: %v", mirrored, files)
	}
}

// A migration names the transcript it came from in its manifest. A source
// written with an upper-case suffix was not marked superseded, so the file it
// replaced kept being read beside the migration.
func TestReasonixSupersedesUpperCaseJSONLSource(t *testing.T) {
	root := t.TempDir()
	clearReasonixEnv(t, root)
	t.Setenv("DEJA_REASONIX_ROOT", root)
	proj := filepath.Join(root, "projects", "-workspace-demo")

	original := filepath.Join(proj, "sessions", "20260905-migrated.JSONL")
	writeJSONLines(t, original, map[string]any{"role": "user", "content": "hi"})

	dir := filepath.Join(proj, "sessions-v4", "0a0a0a0a")
	writeReasonixFile(t, filepath.Join(dir, "events.frames"), "")
	writeJSONDoc(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"codec": reasonixV4Codec, "sessionId": "0a0a0a0a",
		"source": map[string]any{"path": original},
	})
	migrated := filepath.Join(dir, "events.frames")

	files := ReasonixSessionFiles()
	if slices.Contains(files, original) {
		t.Errorf("the superseded original %s is still read: %v", original, files)
	}
	if !slices.Contains(files, migrated) {
		t.Errorf("the migration %s is not read: %v", migrated, files)
	}
}
