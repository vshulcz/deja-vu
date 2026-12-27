package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTombstoneMatchesMatchesForgetSelectors(t *testing.T) {
	importedID := ImportedSessionID("claude", "longs")
	importedKey := "claude:" + importedID
	longID := "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
	longKey := "claude:" + longID
	colonKey := "openclaw:agent:main:session-42"

	cases := []struct {
		name string
		key  string
		sel  string
		want bool
	}{
		// Imported session selectors (harness-scoped and bare).
		{"imported bare orig id", importedKey, "longs", true},
		{"imported harness orig id", importedKey, "claude:longs", true},
		{"imported mixed-case harness orig id", importedKey, "Claude:longs", true},
		{"imported wrong harness orig id", importedKey, "codex:longs", false},
		{"imported prefix of orig id rejected", importedKey, "claude:long", false},
		{"imported full local key", importedKey, importedKey, true},

		// Elided and case-variant harness selectors.
		{"elided bare id", longKey, "a1b2c3d4e…d6e7f8a9b0", true},
		{"elided harness-scoped id", longKey, "claude:a1b2c3d4e…d6e7f8a9b0", true},
		{"mixed-case harness prefix", longKey, "Claude:a1b2c3", true},
		{"wrong harness elided id", longKey, "codex:a1b2c3d4e…d6e7f8a9b0", false},

		// Session IDs containing colons.
		{"bare colon session id", colonKey, "agent:main:session-42", true},
		{"bare colon session id prefix", colonKey, "agent:main", true},
		{"harness-scoped colon session id", colonKey, "openclaw:agent:main:session-42", true},
		{"wrong harness colon session id", colonKey, "claude:agent:main:session-42", false},

		// Harness-wide and negative guards.
		{"harness-wide selector", "cursor:xyz", "cursor:", true},
		{"harness-wide case-insensitive", "cursor:xyz", "CURSOR:", true},
		{"bare letter does not match harness", "claude:abc", "c", false},
		{"colon-only selector matches nothing", "claude:abc", ":", false},
		{"empty selector matches nothing", "claude:abc", "", false},
		{"legacy bare key prefix", "legacy-12345", "legacy-12", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tombstoneMatches(tc.key, tc.sel); got != tc.want {
				t.Errorf("tombstoneMatches(%q, %q) = %v, want %v", tc.key, tc.sel, got, tc.want)
			}
		})
	}
}

// Forget and Unforget must accept the same selector string end to end:
// harness-scoped elided IDs, case-variant harness prefixes, and harness-scoped
// original IDs of imported sessions.
func TestForgetUnforgetRoundTripSelectors(t *testing.T) {
	t.Run("harness-scoped elided and mixed-case selectors", func(t *testing.T) {
		root, dir := allHarnessEnv(t)
		longID := "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
		write(t, filepath.Join(root, "claude", "-tmp-p", "s.jsonl"),
			claudeLine(longID, "2026-01-02T03:04:05Z", "roundtrip selector check"))
		if err := Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}

		for _, sel := range []string{
			"claude:a1b2c3d4e…d6e7f8a9b0",
			"Claude:a1b2c3d4",
		} {
			res, ferr := Forget(dir, ForgetOptions{Session: sel})
			if ferr != nil || res.Sessions != 1 {
				t.Fatalf("Forget(%q) = %+v, err=%v; want 1 session", sel, res, ferr)
			}
			if n := TombstoneMatches(sel); n != 1 {
				t.Fatalf("TombstoneMatches(%q) = %d, want 1", sel, n)
			}
			lifted, uerr := Unforget(dir, sel, nil)
			if uerr != nil || lifted != 1 {
				t.Fatalf("Unforget(%q) = %d, err=%v; want 1, nil", sel, lifted, uerr)
			}
		}
	})

	t.Run("harness-scoped original id of imported session", func(t *testing.T) {
		_, dir := allHarnessEnv(t)
		batch := filepath.Join(t.TempDir(), "batch")
		if err := os.MkdirAll(batch, 0o755); err != nil {
			t.Fatal(err)
		}
		rec := SyncRecord{
			Harness:   "claude",
			SessionID: "remote-orig-42",
			Project:   "work/app",
			Role:      "user",
			Text:      "imported session forgotten by harness:orig selector",
			Time:      time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC),
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if werr := os.WriteFile(filepath.Join(batch, "sync.jsonl"), append(raw, '\n'), 0o600); werr != nil {
			t.Fatal(werr)
		}
		if eerr := Ensure(dir, "", true, nil); eerr != nil {
			t.Fatal(eerr)
		}
		if n, ierr := Import(dir, batch); ierr != nil || n != 1 {
			t.Fatalf("Import = %d, %v; want 1, nil", n, ierr)
		}

		const sel = "claude:remote-orig-42"
		res, ferr := Forget(dir, ForgetOptions{Session: sel})
		if ferr != nil || res.Sessions != 1 {
			t.Fatalf("Forget(%q) = %+v, err=%v; want 1 session", sel, res, ferr)
		}
		if n := TombstoneMatches(sel); n != 1 {
			t.Fatalf("TombstoneMatches(%q) = %d, want 1", sel, n)
		}
		lifted, uerr := Unforget(dir, sel, nil)
		if uerr != nil || lifted != 1 {
			t.Fatalf("Unforget(%q) = %d, err=%v; want 1, nil", sel, lifted, uerr)
		}
	})
}
