package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// An exclude file that cannot be read withholds every store (#6871). Lookups
// that asked the map for the harness by name missed the `*` that says so and
// kept serving sessions indexed earlier.
func TestUnreadableExcludeFileWithholdsIndexedSessions(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	t.Setenv("DEJA_STORES", "claude")
	root := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	project := filepath.Join(root, "-work-payments")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	ts := now.Add(-10 * time.Minute).Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(project, "s1.jsonl"), []byte(
		`{"type":"user","sessionId":"s1","cwd":"/work/payments","timestamp":"`+ts+`","message":{"role":"user","content":"fix retry backoff in payments"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	served := func() (recent int, byID bool, prefix int) {
		t.Helper()
		metas, err := RecentProjectMetasUnder(dir, []string{"work/payments"}, "", time.Time{}, 5)
		if err != nil {
			t.Fatal(err)
		}
		_, ok, err := FindByID(dir, "s1")
		if err != nil {
			t.Fatal(err)
		}
		return len(metas), ok, len(PrefixHarnesses(dir, "s1"))
	}
	if recent, byID, prefix := served(); recent != 1 || !byID || prefix != 1 {
		t.Fatalf("before: recent=%d byID=%v prefix=%d, want the session from each", recent, byID, prefix)
	}

	// A directory where the file belongs fails to read on every platform and
	// for root, which a mode bit does not.
	if err := os.MkdirAll(sources.ExcludePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if recent, byID, prefix := served(); recent != 0 || byID || prefix != 0 {
		t.Fatalf("unreadable exclude file: recent=%d byID=%v prefix=%d, want nothing served", recent, byID, prefix)
	}
	if got := sources.StoresToRead(); len(got) != 0 {
		t.Fatalf("unreadable exclude file: %d stores still read", len(got))
	}

	// Nothing was dropped from the index: the session is back with the file.
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sources.ExcludePath()); err != nil {
		t.Fatal(err)
	}
	if recent, byID, prefix := served(); recent != 1 || !byID || prefix != 1 {
		t.Fatalf("after: recent=%d byID=%v prefix=%d, want the session back", recent, byID, prefix)
	}
}
