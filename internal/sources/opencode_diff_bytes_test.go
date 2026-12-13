package sources

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// An opencode diff file written by a Windows editor (or copied through one)
// can carry a UTF-8 BOM. The JSON is the same, and dropping the whole session
// because of three bytes loses its only record of what it changed.
func TestOpencodeDiffWithBOMStillParses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEJA_OPENCODE_DIFFS", dir)
	path := filepath.Join(dir, "ses_bomOKtQ9luutwjr7S.json")
	if err := os.WriteFile(path, append([]byte("\xEF\xBB\xBF"), []byte(opencodeDiffFixture)...), 0o644); err != nil {
		t.Fatal(err)
	}

	ss, err := ParseOpencodeDiff(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("parsed %d sessions, want 1 — a BOM must not hide the diff", len(ss))
	}
}

// A CRLF patch is the same diff as an LF one. The trailing carriage return is
// not part of the line, so hashing it changes every WroteRecord and every span
// on a Windows checkout.
func TestUnifiedDiffCRLFMatchesLF(t *testing.T) {
	lf := "--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@\n-a\n-b\n+a2\n+b2\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")

	if got, want := addedLinesOfUnifiedDiff(crlf), addedLinesOfUnifiedDiff(lf); got != want {
		t.Errorf("added lines: CRLF %q, LF %q", got, want)
	}
	if got, want := unifiedDiffSpans("x.go", crlf), unifiedDiffSpans("x.go", lf); !reflect.DeepEqual(got, want) {
		t.Errorf("spans: CRLF %q, LF %q", got, want)
	}
}
