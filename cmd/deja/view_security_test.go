package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestWriteViewHTMLUses0600Permissions(t *testing.T) {
	setupLocalIndex(t)
	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	out := filepath.Join(t.TempDir(), "view.html")

	path, _, err := writeViewHTML(dir, out)
	if err != nil {
		t.Fatalf("writeViewHTML: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("view HTML file mode = %o, want 0600", info.Mode().Perm())
	}
}

func TestBrowserOpenCommandAvoidsCmdExeOnWindows(t *testing.T) {
	winPath := `C:\tmp\a&calc.html`
	name, args := browserOpenCommand("windows", winPath)
	if name != "rundll32" {
		t.Fatalf("windows opener binary = %q, want rundll32", name)
	}
	wantWin := []string{"url.dll,FileProtocolHandler", winPath}
	if !slices.Equal(args, wantWin) {
		t.Fatalf("windows opener args = %v, want %v", args, wantWin)
	}

	macPath := "/tmp/view.html"
	name, args = browserOpenCommand("darwin", macPath)
	if name != "open" || !slices.Equal(args, []string{macPath}) {
		t.Fatalf("darwin opener = (%q, %v), want (\"open\", [%s])", name, args, macPath)
	}

	linuxPath := "/tmp/view.html"
	name, args = browserOpenCommand("linux", linuxPath)
	if name != "xdg-open" || !slices.Equal(args, []string{linuxPath}) {
		t.Fatalf("linux opener = (%q, %v), want (\"xdg-open\", [%s])", name, args, linuxPath)
	}
}
