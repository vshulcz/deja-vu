package index

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestLoadSessionsByMetasTailAndRoles(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)

	msgs := make([]model.Message, 0, 120)
	for i := range 60 {
		ts := t0.Add(time.Duration(i*2) * time.Minute)
		msgs = append(msgs,
			model.Message{Role: "user", Text: "ask turn", Time: ts},
			model.Message{Role: "assistant", Text: "reply turn", Time: ts.Add(time.Second)},
		)
	}
	sess := model.Session{
		Harness:  "claude",
		ID:       "tail-role-1",
		Project:  "alex/proj",
		Path:     "/Users/alex/proj/tail-role-1.jsonl",
		Started:  t0,
		Updated:  t0.Add(2 * time.Hour),
		Messages: msgs,
	}
	writeCopyCheckTestIndex(t, dir, []model.Session{sess})

	metas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "/Users/alex/proj", time.Time{}, 10)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("expected 1 meta, got %d", len(metas))
	}

	tailLoaded, err := LoadSessionsByMetasTail(dir, metas, 50)
	if err != nil {
		t.Fatalf("LoadSessionsByMetasTail: %v", err)
	}
	if len(tailLoaded) != 1 || len(tailLoaded[0].Messages) != 50 {
		t.Fatalf("LoadSessionsByMetasTail len = %d msgs=%d, want 1 session with 50 msgs", len(tailLoaded), len(tailLoaded[0].Messages))
	}

	userLoaded, err := LoadSessionsByMetasRoles(dir, metas, []string{"user"})
	if err != nil {
		t.Fatalf("LoadSessionsByMetasRoles: %v", err)
	}
	if len(userLoaded) != 1 || len(userLoaded[0].Messages) != 60 {
		t.Fatalf("LoadSessionsByMetasRoles len = %d msgs=%d, want 1 session with 60 user msgs", len(userLoaded), len(userLoaded[0].Messages))
	}
	for i, m := range userLoaded[0].Messages {
		if m.Role != "user" {
			t.Fatalf("message[%d] role = %q, want user", i, m.Role)
		}
	}

	if _, recentErr := RecentProjectMetasUnder("", []string{"alex/proj"}, "", time.Time{}, 10); recentErr == nil {
		t.Fatal("expected error reading unbuilt default index")
	}

	freshMetas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "", t0.Add(time.Hour), 10)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder(since): %v", err)
	}
	if len(freshMetas) != 1 {
		t.Fatalf("RecentProjectMetasUnder(since) len = %d, want 1", len(freshMetas))
	}

	staleMetas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "", t0.Add(5*time.Hour), 10)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder(future): %v", err)
	}
	if len(staleMetas) != 0 {
		t.Fatalf("RecentProjectMetasUnder(future) len = %d, want 0", len(staleMetas))
	}

	if emptyTail, tailErr := LoadSessionsByMetasTail(dir, nil, 50); tailErr != nil || len(emptyTail) != 0 {
		t.Fatalf("LoadSessionsByMetasTail(nil) = (%v, %v), want nil", emptyTail, tailErr)
	}

	fullLoaded, err := LoadSessionsByMetas(dir, metas)
	if err != nil {
		t.Fatalf("LoadSessionsByMetas: %v", err)
	}
	if len(fullLoaded) != 1 || len(fullLoaded[0].Messages) != 120 {
		t.Fatalf("LoadSessionsByMetas len=%d msgs=%d, want 1 with 120 msgs", len(fullLoaded), len(fullLoaded[0].Messages))
	}

	allRoleLoaded, err := LoadSessionsByMetasRoles(dir, metas, []string{""})
	if err != nil {
		t.Fatalf("LoadSessionsByMetasRoles(empty role): %v", err)
	}
	if len(allRoleLoaded) != 1 || len(allRoleLoaded[0].Messages) != 120 {
		t.Fatalf("LoadSessionsByMetasRoles(empty role) len=%d msgs=%d, want 1 with 120 msgs", len(allRoleLoaded), len(allRoleLoaded[0].Messages))
	}
}
