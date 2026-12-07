package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// EnsureNoWait reports busy at once whenever another deja holds the lock, with
// an index on disk or without one. EnsureUnlessBusy waits in the second case,
// which is the case a detached hook refresh meets on a first build or a floor
// rebuild; with the lock free it builds like Ensure.
func TestEnsureNoWaitNeverWaitsForAHeldLock(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("DEJA_NO_AUTO_INDEX", "")
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	proj := filepath.Join(claudeRoot, "-tmp-app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"nowait1","timestamp":"2026-01-02T03:04:05Z",` +
		`"message":{"role":"user","content":"the quetzalcoatl migration"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, "nowait1.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	built := filepath.Join(tmp, "built.db")
	if err := Ensure(built, "", true, nil); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"built index", built},
		{"unbuilt index", filepath.Join(tmp, "unbuilt.db")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unlock, err := lockDir(tc.dir)
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				busy bool
				err  error
			}
			done := make(chan result, 1)
			go func() {
				b, e := EnsureNoWait(tc.dir, nil)
				done <- result{b, e}
			}()
			select {
			case r := <-done:
				if r.err != nil || !r.busy {
					t.Errorf("held lock: busy=%v err=%v, want busy and no error", r.busy, r.err)
				}
			case <-time.After(5 * time.Second):
				unlock()
				t.Fatal("EnsureNoWait waited for a lock another deja holds")
			}
			unlock()

			busy, err := EnsureNoWait(tc.dir, nil)
			if err != nil || busy {
				t.Fatalf("free lock: busy=%v err=%v, want a build", busy, err)
			}
			if m, err := readManifest(tc.dir); err != nil || len(m.Sessions) != 1 {
				t.Fatalf("free lock did not leave an index with the session: %v", err)
			}
		})
	}
}

// A lock file that cannot be created is an error, not a lock someone holds:
// reporting it busy would retry forever against an index that can never be
// written.
func TestEnsureNoWaitReportsAnUnwritableLock(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("DEJA_NO_AUTO_INDEX", "")
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	// A regular file where the parent directory would be fails the same way
	// on every platform and for root, unlike a mode bit.
	blocker := filepath.Join(tmp, "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	busy, err := EnsureNoWait(filepath.Join(blocker, "index.db"), nil)
	if err == nil || busy {
		t.Fatalf("busy=%v err=%v, want an error and not busy", busy, err)
	}
}

// With automatic updates off it writes nothing and answers the way Ensure
// does: an index that is not there says how to build it.
func TestEnsureNoWaitRespectsManualMode(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NO_AUTO_INDEX", "1")
	dir := filepath.Join(tmp, "index.db")
	busy, err := EnsureNoWait(dir, nil)
	if busy || !IsManualStop(err) {
		t.Fatalf("busy=%v err=%v, want the manual-mode stop", busy, err)
	}
	if _, err := os.Stat(dir + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("manual mode created a lock file: %v", err)
	}
}
