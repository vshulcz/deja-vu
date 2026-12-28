package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// collectReviewNotes reads notes.jsonl directly from disk rather than through
// the index, so it must still redact secrets, drop forgotten tombstoned notes,
// and respect DEJA_EXCLUDE_HARNESSES=deja.
func TestReviewNotesRedactSecretsHonorTombstonesAndHarnessExclusion(t *testing.T) {
	hermeticEnv(t)
	repo := initReviewRepo(t)
	t.Setenv("DEJA_REPO_DIR", repo)
	t.Chdir(repo)

	project := sources.ClaudeProjectName(repo)
	dayKeep := time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC)
	dayForget := time.Date(2026, 3, 14, 10, 0, 0, 0, time.UTC)

	if err := sources.AppendNoteTagged(project, "pool.go connects via "+fakeDSN, []string{"pool"}, dayKeep); err != nil {
		t.Fatal(err)
	}
	if err := sources.AppendNoteTagged(project, "pool.go old forgotten note sentinel-991", []string{"pool"}, dayForget); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	// Forget the 2026-03-14 note session via the normal privacy path.
	forgetSel := "deja:deja-" + dayForget.Local().Format("2006-01-02") + "-" + project
	res, err := index.Forget(dir, index.ForgetOptions{Session: forgetSel})
	if err != nil || res.Sessions != 1 {
		t.Fatalf("Forget(%q) = %+v, err=%v; want 1 session", forgetSel, res, err)
	}

	if err = os.WriteFile(filepath.Join(repo, "pool.go"), []byte("package main\nfunc pool() { /* changed */ }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := captureRun(t, "review", "--json")
	if err != nil {
		t.Fatalf("review --json: %v\n%s", err, out)
	}
	var env reviewEnvelopeJSON
	if err = json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if len(env.Notes) != 1 {
		t.Fatalf("got %d notes (%+v), want only the non-forgotten note", len(env.Notes), env.Notes)
	}
	noteText := env.Notes[0].Text
	if strings.Contains(noteText, fakePass) {
		t.Errorf("review leaked unredacted credential in note: %q", noteText)
	}
	if !strings.Contains(noteText, "[redacted:url-credentials]") {
		t.Errorf("review note missing redaction marker: %q", noteText)
	}
	if strings.Contains(out, "sentinel-991") {
		t.Errorf("review resurrected forgotten note:\n%s", out)
	}

	// Excluding the notes harness must also hide notes from review.
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "deja")
	excludedOut, err := captureRun(t, "review", "--json")
	if err != nil {
		t.Fatalf("review --json with excluded harness: %v\n%s", err, excludedOut)
	}
	var excludedEnv reviewEnvelopeJSON
	if err = json.Unmarshal([]byte(excludedOut), &excludedEnv); err != nil {
		t.Fatalf("unmarshal excluded: %v\n%s", err, excludedOut)
	}
	if len(excludedEnv.Notes) != 0 {
		t.Errorf("review returned notes despite DEJA_EXCLUDE_HARNESSES=deja: %+v", excludedEnv.Notes)
	}
}
