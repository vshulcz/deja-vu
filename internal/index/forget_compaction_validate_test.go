package index

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestForgetCompactionOnlyPopulatesMatchedBySelector(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))

	dir := filepath.Join(tmp, "index.db")
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"cmp-alpha-2", "cmp-alpha-1"} {
		_, err := PutCompaction(dir, CompactionState{
			Harness:      "claude",
			SessionID:    id,
			Workspace:    "/work/demo",
			Project:      "demo",
			SourceDigest: "digest-" + id,
			CapturedAt:   now,
			Data:         model.CompactionContext{Goal: model.ContextFact{Text: "keep " + id}},
		})
		if err != nil {
			t.Fatalf("PutCompaction(%s): %v", id, err)
		}
	}

	res, err := Forget(dir, ForgetOptions{
		Sessions: []string{"cmp-alpha", "cmp-alpha-1"},
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("Forget dry-run: %v", err)
	}
	wantAll := []string{"claude:cmp-alpha-1", "claude:cmp-alpha-2"}
	if got := res.MatchedBySelector["cmp-alpha"]; !slices.Equal(got, wantAll) {
		t.Fatalf("MatchedBySelector[cmp-alpha] = %v, want %v", got, wantAll)
	}
	wantOne := []string{"claude:cmp-alpha-1"}
	if got := res.MatchedBySelector["cmp-alpha-1"]; !slices.Equal(got, wantOne) {
		t.Fatalf("MatchedBySelector[cmp-alpha-1] = %v, want %v", got, wantOne)
	}
}

func TestForgetValidateRunsUnderLockBeforeUnindexedMutation(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	store := filepath.Join(tmp, "claude", "proj-p")
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"unidx-1", "unidx-2"} {
		rec := `{"type":"user","sessionId":"` + id + `","timestamp":"2026-07-11T10:00:00Z","cwd":"/p","message":{"role":"user","content":"hello ` + id + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(store, id+".jsonl"), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(tmp, "index.db")
	sentinel := errors.New("refused by validator")
	var gotCount int
	_, err := Forget(dir, ForgetOptions{
		Session: "unidx-",
		Validate: func(r ForgetResult) error {
			gotCount = r.Sessions
			return sentinel
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Forget err = %v, want %v", err, sentinel)
	}
	if gotCount != 2 {
		t.Fatalf("Validate saw Sessions = %d, want 2", gotCount)
	}
	if len(Tombstones()) != 0 {
		t.Fatalf("Tombstones = %v, want empty after validation refusal", Tombstones())
	}
}

func TestForgetSharedCountAndValidateBeforeIndexedMutation(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))

	for _, proj := range []string{"-one", "-two"} {
		sub := filepath.Join(tmp, "claude", proj)
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		rec := `{"type":"user","sessionId":"shared-id","timestamp":"2026-07-11T10:00:00Z","cwd":"` + proj + `","message":{"role":"user","content":"content ` + proj + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(sub, "shared-id.jsonl"), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("refused shared")
	var gotShared int
	_, err := Forget(dir, ForgetOptions{
		Session: "shared-id",
		Validate: func(r ForgetResult) error {
			gotShared = r.Shared
			return sentinel
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Forget err = %v, want %v", err, sentinel)
	}
	if gotShared != 1 {
		t.Fatalf("Validate saw Shared = %d, want 1", gotShared)
	}
	if Tombstoned("claude:shared-id") {
		t.Fatal("claude:shared-id was tombstoned despite Validate returning error")
	}
}

func TestUnforgetWithOptionsValidateAndDryRun(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	store := filepath.Join(tmp, "claude", "proj-p")
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"uf-1", "uf-2"} {
		rec := `{"type":"user","sessionId":"` + id + `","timestamp":"2026-07-11T10:00:00Z","cwd":"/p","message":{"role":"user","content":"body ` + id + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(store, id+".jsonl"), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir, ForgetOptions{Session: "uf-"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"claude:uf-1", "claude:uf-2"}

	res, err := UnforgetWithOptions(dir, "uf-", UnforgetOptions{DryRun: true, AllMatches: true})
	if err != nil {
		t.Fatalf("UnforgetWithOptions dry-run: %v", err)
	}
	if res.Lifted != 0 || !slices.Equal(res.Keys, want) {
		t.Fatalf("dry-run result = %+v, want Lifted=0 Keys=%v", res, want)
	}
	if len(Tombstones()) != 2 {
		t.Fatalf("dry-run mutated tombstones: %v", Tombstones())
	}

	sentinel := errors.New("validate refused unforget")
	var seen []string
	_, err = UnforgetWithOptions(dir, "uf-", UnforgetOptions{
		AllMatches: true,
		Validate: func(keys []string) error {
			seen = slices.Clone(keys)
			return sentinel
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Validate err = %v, want %v", err, sentinel)
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("Validate saw %v, want %v", seen, want)
	}
	if len(Tombstones()) != 2 {
		t.Fatalf("Validate refusal mutated tombstones: %v", Tombstones())
	}

	if _, err := UnforgetWithOptions(dir, "uf-", UnforgetOptions{AllMatches: false}); err == nil {
		t.Fatal("AllMatches=false succeeded on 2 tombstones, want error")
	}
	if len(Tombstones()) != 2 {
		t.Fatalf("ambiguous refusal mutated tombstones: %v", Tombstones())
	}
}
