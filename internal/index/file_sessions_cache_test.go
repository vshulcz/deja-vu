package index

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestFileSessionsByBaseMatchesCrossOSSameFileAndDedups(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)

	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "exact-match",
			Project: "app",
			Started: t0,
			Updated: t0.Add(1 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "update service handler", Time: t0},
				{Role: "files", Text: "/work/app/handlers/service.go\n/work/other/handlers/service.go", Time: t0},
			},
		},
		{
			Harness: "codex",
			ID:      "other-dir",
			Project: "app",
			Started: t0,
			Updated: t0.Add(2 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "update billing service", Time: t0},
				{Role: "files", Text: "/work/app/billing/service.go", Time: t0},
			},
		},
		{
			Harness: "gemini",
			ID:      "bare-name",
			Project: "app",
			Started: t0,
			Updated: t0.Add(3 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "edit bare service", Time: t0},
				{Role: "files", Text: "service.go", Time: t0},
			},
		},
		{
			Harness: "cursor",
			ID:      "windows-path",
			Project: "app",
			Started: t0,
			Updated: t0.Add(4 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "fix windows handler", Time: t0},
				{Role: "files", Text: `C:\repo\handlers\service.go`, Time: t0},
			},
		},
		{
			Harness: "claude",
			ID:      "unrelated",
			Project: "app",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "unrelated file", Time: t0},
				{Role: "files", Text: "/work/app/handlers/router.go", Time: t0},
			},
		},
	}
	writeTestStore(t, dir, sessions...)

	gotIDs := func(target string) []string {
		metas := FileSessions(dir, target)
		ids := make([]string, 0, len(metas))
		for _, m := range metas {
			ids = append(ids, m.ID)
		}
		slices.Sort(ids)
		return ids
	}

	want := []string{"bare-name", "exact-match", "windows-path"}
	if ids := gotIDs("/work/app/handlers/service.go"); !slices.Equal(ids, want) {
		t.Fatalf("FileSessions(abs) = %v, want %v", ids, want)
	}
	// Calling again should hit persistent byFileBase view and return identical deduped set.
	if ids := gotIDs("handlers/service.go"); !slices.Equal(ids, want) {
		t.Fatalf("FileSessions(dir/base) = %v, want %v", ids, want)
	}
	if ids := gotIDs(`D:\mirror\billing\service.go`); !slices.Equal(ids, []string{"bare-name", "other-dir"}) {
		t.Fatalf("FileSessions(windows) = %v, want [bare-name other-dir]", ids)
	}
	// Bare query matches any dir/base sharing basename.
	wantAll := []string{"bare-name", "exact-match", "other-dir", "windows-path"}
	if ids := gotIDs("service.go"); !slices.Equal(ids, wantAll) {
		t.Fatalf("FileSessions(bare) = %v, want %v", ids, wantAll)
	}
	if ids := FileSessions(dir, ""); len(ids) != 0 {
		t.Fatalf("FileSessions(\"\") = %v, want empty", ids)
	}
	if ids := FileSessions(dir, "."); len(ids) != 0 {
		t.Fatalf("FileSessions(\".\") = %v, want empty", ids)
	}

	// Verify tombstone visibility updates persistent visibleViews cleanly.
	if err := writeTombstones(map[string]bool{"codex:other-dir": true}); err != nil {
		t.Fatal(err)
	}
	invalidateTombstoneSnapshots()
	if ids := gotIDs("service.go"); !slices.Equal(ids, []string{"bare-name", "exact-match", "windows-path"}) {
		t.Fatalf("after tombstone FileSessions(bare) = %v, want [bare-name exact-match windows-path]", ids)
	}

	// Verify manifest update invalidates cached byFileBase.
	bump := t0.Add(10 * time.Minute)
	extra := model.Session{
		Harness: "claude",
		ID:      "new-service-edit",
		Project: "app",
		Started: bump,
		Updated: bump,
		Messages: []model.Message{
			{Role: "user", Text: "follow-up handler fix", Time: bump},
			{Role: "files", Text: "/work/app/handlers/service.go", Time: bump},
		},
	}
	writeTestStore(t, dir, slices.Concat(sessions, []model.Session{extra})...)
	// Ensure mtime shifts even on coarse filesystem clocks.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(dir, "manifest.gob"), future, future)
	_ = os.Chtimes(filepath.Join(dir, "sessions.bin"), future, future)

	ids := gotIDs("/work/app/handlers/service.go")
	if !slices.Contains(ids, "new-service-edit") {
		t.Fatalf("after manifest update FileSessions missing new session: %v", ids)
	}
}
