package index

import (
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestMatchSessionKey(t *testing.T) {
	sessions := map[string]SessionMeta{
		"claude:alpha-111": {Harness: "claude", ID: "alpha-111", OrigID: "orig-one"},
		"codex:alpha-222":  {Harness: "codex", ID: "alpha-222", OrigID: "orig-two"},
		"gemini:same":      {Harness: "gemini", ID: "same"},
		"cursor:same":      {Harness: "cursor", ID: "same"},
	}

	cases := []struct {
		name     string
		selector string
		want     string
		wantErr  string
	}{
		{name: "exact key", selector: "claude:alpha-111", want: "claude:alpha-111"},
		{name: "exact id", selector: "alpha-111", want: "claude:alpha-111"},
		{name: "exact orig id", selector: "orig-two", want: "codex:alpha-222"},
		{name: "unambiguous prefix", selector: "alpha-1", want: "claude:alpha-111"},
		{name: "harness prefix exact", selector: "cursor:same", want: "cursor:same"},
		{name: "harness prefix orig id", selector: "claude:orig-o", want: "claude:alpha-111"},
		{name: "ambiguous exact id", selector: "same", wantErr: "ambiguous session selector"},
		{name: "ambiguous prefix", selector: "alpha-", wantErr: "ambiguous session selector"},
		{name: "not found", selector: "missing", wantErr: "not found"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := matchSessionKey(sessions, tc.selector)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("matchSessionKey(%q) err = %v, want %q", tc.selector, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("matchSessionKey(%q) unexpected err: %v", tc.selector, err)
			}
			if got != tc.want {
				t.Fatalf("matchSessionKey(%q) = %q, want %q", tc.selector, got, tc.want)
			}
		})
	}
}

func TestSetSessionLifecycle(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	s := model.Session{
		Harness: "claude",
		ID:      "sess-life-1",
		Project: "demo",
		Updated: now,
		Messages: []model.Message{
			{Role: model.RoleUser, Text: "keep pool capped", Time: now},
		},
	}
	writeTestStore(t, dir, s)

	if err := SetSessionLifecycle(dir, "sess-life-1", "bogus", "nope", "2026-03-01T00:00:00Z"); err == nil {
		t.Fatal("expected invalid lifecycle state error")
	}

	if err := SetSessionLifecycle(dir, "sess-life", model.LifecycleSuperseded, "replaced by new card", "2026-03-01T00:00:00Z"); err != nil {
		t.Fatalf("SetSessionLifecycle: %v", err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	meta := m.Sessions["claude:sess-life-1"]
	if meta.Lifecycle != model.LifecycleSuperseded || meta.LifecycleNote != "replaced by new card" || meta.LifecycleAt != "2026-03-01T00:00:00Z" {
		t.Fatalf("unexpected lifecycle meta: %+v", meta)
	}

	// Clearing lifecycle state back to empty is allowed.
	if err = SetSessionLifecycle(dir, "claude:sess-life-1", "", "", ""); err != nil {
		t.Fatalf("SetSessionLifecycle clear: %v", err)
	}
	m, err = readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	meta = m.Sessions["claude:sess-life-1"]
	if meta.Lifecycle != "" || meta.LifecycleNote != "" || meta.LifecycleAt != "" {
		t.Fatalf("expected cleared lifecycle meta, got %+v", meta)
	}
}

func TestInvalidateSnapshotClearsExperienceMemo(t *testing.T) {
	dir := t.TempDir()
	norm := normSnapshotDir(dir)
	experienceMemo.mu.Lock()
	experienceMemo.dir = norm
	experienceMemo.cache = experienceSidecar{Sessions: map[string]experienceSessionCache{"k": {}}}
	experienceMemo.mu.Unlock()
	t.Cleanup(func() { invalidateExperienceMemo("") })

	invalidateSnapshot(dir)

	experienceMemo.mu.Lock()
	gotDir := experienceMemo.dir
	gotLen := len(experienceMemo.cache.Sessions)
	experienceMemo.mu.Unlock()
	if gotDir != "" || gotLen != 0 {
		t.Fatalf("experienceMemo not cleared: dir=%q len=%d", gotDir, gotLen)
	}
}
