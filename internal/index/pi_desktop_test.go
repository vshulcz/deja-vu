package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/search"
)

func TestPiDesktopIndexRewrite(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("USERPROFILE", tmp)
	root := filepath.Join(tmp, "sessions")
	t.Setenv("DEJA_PI_DESKTOP_ROOT", root)
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "session.jsonl")
	dir := filepath.Join(tmp, "index")
	check := func(query string, want int) {
		t.Helper()
		o := search.Options{Query: query, Harness: "pi-desktop"}
		if ensureErr := EnsureForSearch(dir, o, false, nil); ensureErr != nil {
			t.Fatal(ensureErr)
		}
		ss, searchErr := Search(dir, o)
		if searchErr != nil || len(ss) != want {
			t.Fatalf("search %q: %d hits, want %d, err=%v", query, len(ss), want, searchErr)
		}
	}
	// Existing desktop profiles can retain schema 1 until the next append.
	legacy := strings.Replace(string(data), `"schema":2`, `"schema":1`, 1)
	if err = os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	check("Synthetic fix complete", 1)
	check("IGNORE_THINKING", 0)
	// Regeneration rewrites an earlier message and upgrades the header,
	// rather than merely appending.
	replacement := strings.ReplaceAll(string(data), "Synthetic fix complete", "Rewritten unique response")
	if err = os.WriteFile(path, []byte(replacement), 0o600); err != nil {
		t.Fatal(err)
	}
	check("Rewritten unique response", 1)
	check("Synthetic fix complete", 0)
}
