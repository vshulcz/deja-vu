package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestReleaseCachesClearsExperienceMemo(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	s := model.Session{
		Harness: "claude",
		ID:      "rss-memo-1",
		Project: "proj-rss",
		Started: t0,
		Updated: t0.Add(time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `redislock` in favor of postgres advisory locks.", Time: t0},
		},
	}
	writeTestStore(t, dir, s)
	invalidateExperienceMemo("")

	items, err := ProjectExperience(dir, nil)
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	if len(items) == 0 {
		t.Fatalf("expected experience items to populate memo")
	}

	experienceMemo.mu.Lock()
	popDir := experienceMemo.dir
	popLen := len(experienceMemo.cache.Sessions)
	experienceMemo.mu.Unlock()
	if popDir == "" || popLen == 0 {
		t.Fatalf("expected populated experienceMemo before ReleaseCaches, got dir=%q sessions=%d", popDir, popLen)
	}

	ReleaseCaches()

	experienceMemo.mu.Lock()
	afterDir := experienceMemo.dir
	afterLen := len(experienceMemo.cache.Sessions)
	experienceMemo.mu.Unlock()
	if afterDir != "" || afterLen != 0 {
		t.Fatalf("expected ReleaseCaches to clear experienceMemo, got dir=%q sessions=%d", afterDir, afterLen)
	}
}

func TestExperienceSidecarPersistDoesNotHoldIndexLockDuringMining(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	s := model.Session{
		Harness: "claude",
		ID:      "rss-lock-1",
		Project: "proj-lock",
		Started: t0,
		Updated: t0.Add(time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Dropped `bullmq` and switched to `pg-boss` for durability.", Time: t0},
		},
	}
	writeTestStore(t, dir, s)
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	_ = os.Remove(sidecarPath)
	invalidateExperienceMemo("")

	var hooked bool
	var lockHeld bool
	var lockCheckErr error
	defer setExperienceMineHook(func(string) {
		hooked = true
		unlock, ok, err := tryLockDir(dir)
		if err != nil {
			lockCheckErr = err
			return
		}
		if !ok {
			lockHeld = true
			return
		}
		unlock()
	})()

	items, err := ProjectExperience(dir, nil)
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	if len(items) == 0 {
		t.Fatalf("expected extracted experience items")
	}
	if !hooked {
		t.Fatalf("expected experience mining hook to run")
	}
	if lockCheckErr != nil {
		t.Fatalf("tryLockDir inside mine hook failed: %v", lockCheckErr)
	}
	if lockHeld {
		t.Fatalf("index dir lock was held during experience session mining")
	}
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("expected persisted %s on disk: %v", experienceSidecarFile, err)
	}
}
