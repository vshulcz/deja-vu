package index

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/refresh"
)

func TestIndexRunsRecordsRebuildAppendAndReplaceAndSurvivesSwap(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("USERPROFILE", home)
	claude := filepath.Join(home, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claude)
	dir := filepath.Join(home, "idx")
	path := filepath.Join(claude, "project", "s.jsonl")
	writeLines(t, path, claudeLine("s1", "2026-01-01T00:01:00Z", "heron lantern"))

	SetPassTrigger("cli:index")
	t.Cleanup(func() { SetPassTrigger("") })

	if err := Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	runs := ReadIndexRuns(dir)
	if len(runs) != 1 {
		t.Fatalf("after initial rebuild: len(runs)=%d, want 1 (%+v)", len(runs), runs)
	}
	if runs[0].Mode != "rebuild" || runs[0].Trigger != "cli:index" {
		t.Fatalf("initial run = %+v, want mode=rebuild trigger=cli:index", runs[0])
	}
	if runs[0].Buckets <= 0 || runs[0].Syncs <= 0 || runs[0].TotalMS < 0 {
		t.Fatalf("initial run metrics invalid: %+v", runs[0])
	}

	// Incremental append driven by KeepFresh with client-scoped trigger.
	SetKeepFreshTriggerFn(func() string { return "mcp:keepfresh(codex)" })
	t.Cleanup(func() { SetKeepFreshTriggerFn(nil) })

	stop := KeepFresh(dir, time.Hour, nil, io.Discard)
	defer stop()
	k := keptFresh(dir)
	waitUntil(t, "keeper startup check", k.checkedOnce)

	appendLineAt(t, path, claudeLine("s1", "2026-01-01T00:02:00Z", "quartz meadow"), time.Now())
	kickKeeper(k)

	runs = ReadIndexRuns(dir)
	if len(runs) != 2 {
		t.Fatalf("after keepfresh append: len(runs)=%d, want 2 (%+v)", len(runs), runs)
	}
	if runs[1].Mode != "append" || runs[1].Trigger != "mcp:keepfresh(codex)" {
		t.Fatalf("append run = %+v, want mode=append trigger=mcp:keepfresh(codex)", runs[1])
	}
	if runs[1].Files < 1 || runs[1].Buckets <= 0 || runs[1].Syncs <= 0 {
		t.Fatalf("append run metrics invalid: %+v", runs[1])
	}

	// Rewrite the first line so prefix sample changes and forces a replace pass.
	rewritten := claudeLine("s1", "2026-01-01T00:01:00Z", "falcon rewritten anchor") +
		claudeLine("s1", "2026-01-01T00:02:00Z", "quartz meadow")
	if err := os.WriteFile(path, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	runs = ReadIndexRuns(dir)
	if len(runs) != 3 {
		t.Fatalf("after replace pass: len(runs)=%d, want 3 (%+v)", len(runs), runs)
	}
	if !strings.HasPrefix(runs[2].Mode, "replace") {
		t.Fatalf("replace run mode = %q, want replace-* (%+v)", runs[2].Mode, runs[2])
	}
	if runs[0].Mode != "rebuild" || runs[1].Mode != "append" {
		t.Fatalf("earlier runs lost across replace swap: %+v", runs)
	}

	// Forced full rebuild directory swap must preserve prior runs.
	if err := Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}
	runs = ReadIndexRuns(dir)
	if len(runs) != 4 {
		t.Fatalf("after forced rebuild: len(runs)=%d, want 4 (%+v)", len(runs), runs)
	}
	if runs[3].Mode != "rebuild" || runs[0].Mode != "rebuild" || runs[1].Mode != "append" {
		t.Fatalf("runs across forced rebuild swap unexpected: %+v", runs)
	}
}

func TestIndexRunsSkipsNoOpCheckAndCapsAt50(t *testing.T) {
	dir, _ := keepFreshStore(t)
	base := len(ReadIndexRuns(dir))

	_, _ = UpToDate(dir, "")
	_, _, _ = CheckUpToDate(dir, "")
	if err := Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := len(ReadIndexRuns(dir)); got != base {
		t.Fatalf("no-op checks added %d ledger entries (base=%d got=%d)", got-base, base, got)
	}

	for i := 1; i <= 60; i++ {
		appendIndexRun(dir, IndexRun{
			TS:      time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC).Format(time.RFC3339),
			PID:     i,
			Trigger: "cli:index",
			Mode:    "append",
			TotalMS: int64(i),
			Files:   1,
			Buckets: 1,
			Syncs:   1,
		})
	}
	runs := ReadIndexRuns(dir)
	if len(runs) != maxIndexRuns {
		t.Fatalf("len(runs) = %d, want %d", len(runs), maxIndexRuns)
	}
	if runs[0].PID != 11 || runs[len(runs)-1].PID != 60 {
		t.Fatalf("ring buffer range PIDs = [%d..%d], want [11..60]", runs[0].PID, runs[len(runs)-1].PID)
	}

	raw := sanitizePassTrigger("mcp:keepfresh(/Users/alex/secret project)\n" + strings.Repeat("x", 60))
	if strings.ContainsAny(raw, "/\\\n\r ") || len(raw) > 48 || raw == "" {
		t.Fatalf("sanitizePassTrigger produced unsafe value: %q", raw)
	}
	if got := sanitizePassTrigger("   "); got != "auto" {
		t.Fatalf("sanitizePassTrigger(spaces) = %q, want auto", got)
	}
	if got := sanitizePassTrigger("mcp:keepfresh(codex)"); got != "mcp:keepfresh(codex)" {
		t.Fatalf("sanitizePassTrigger(mcp:keepfresh(codex)) = %q", got)
	}

	// PruneCacheArtifacts must keep <dir>.runs.jsonl intact.
	refresh.PruneCacheArtifacts(dir, time.Now().Add(48*time.Hour), nil)
	if _, err := os.Stat(indexRunsPath(dir)); err != nil {
		t.Fatalf("PruneCacheArtifacts removed runs ledger: %v", err)
	}

	// Shared group mode must leave the ledger group-writable.
	sharedDir := filepath.Join(t.TempDir(), "idx")
	if err := os.MkdirAll(sharedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_SHARED_GROUP", "1")
	chmodIndexDir(sharedDir)
	appendIndexRun(sharedDir, IndexRun{
		TS:      time.Now().UTC().Format(time.RFC3339),
		PID:     os.Getpid(),
		Trigger: "cli:index",
		Mode:    "rebuild",
		TotalMS: 5,
		Buckets: 1,
		Syncs:   1,
	})
	if got := UnsharedFiles(sharedDir); got != 0 {
		t.Fatalf("UnsharedFiles(%s) = %d, want 0 (runs path=%s)", sharedDir, got, fmt.Sprint(indexRunsPath(sharedDir)))
	}
}
