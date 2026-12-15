package sources

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOpencodeDiffKeepsHunkLinesThatReadLikeHeaders(t *testing.T) {
	patch := "--- a/db/cleanup.sql\n+++ b/db/cleanup.sql\n" +
		"@@ -1,3 +1,3 @@\n" +
		"--- drop the old view before the rename\n" +
		"-DROP VIEW legacy_orders;\n" +
		"+++retries_for_cleanup_job;\n" +
		"+DROP VIEW IF EXISTS legacy_orders;\n" +
		" COMMIT;\n"

	spans := unifiedDiffSpans("db/cleanup.sql", patch)
	want := "db/cleanup.sql\n-- drop the old view before the rename\nDROP VIEW legacy_orders;"
	if !slices.Equal(spans, []string{want}) {
		t.Errorf("spans = %q, want [%q]", spans, want)
	}
	added := addedLinesOfUnifiedDiff(patch)
	if added != "++retries_for_cleanup_job;\nDROP VIEW IF EXISTS legacy_orders;" {
		t.Errorf("added = %q", added)
	}
}

func TestOpencodeDiffSkipsTheHeadersOfALaterFile(t *testing.T) {
	patch := "--- a/one.go\n+++ b/one.go\n" +
		"@@ -1,1 +1,1 @@\n-oldFunctionName()\n+newFunctionName()\n" +
		"--- a/two.go\n+++ b/two.go\n" +
		"@@ -5 +5 @@\n-otherOldCall()\n+otherNewCall()\n"

	spans := unifiedDiffSpans("f", patch)
	if !slices.Equal(spans, []string{"f\noldFunctionName()", "f\notherOldCall()"}) {
		t.Errorf("spans = %q", spans)
	}
	if added := addedLinesOfUnifiedDiff(patch); added != "newFunctionName()\notherNewCall()" {
		t.Errorf("added = %q", added)
	}
}

func TestOpencodeDiffHeaderWithoutCountsKeepsTheOldRule(t *testing.T) {
	patch := "@@ something else @@\n--- a/x.go\n-removedLineHere()\n+++ b/x.go\n+addedLineHere()\n"
	if spans := unifiedDiffSpans("x.go", patch); !slices.Equal(spans, []string{"x.go\nremovedLineHere()"}) {
		t.Errorf("spans = %q", spans)
	}
	if added := addedLinesOfUnifiedDiff(patch); added != "addedLineHere()" {
		t.Errorf("added = %q", added)
	}
}

func FuzzOpencodeDiff(f *testing.F) {
	f.Add("--- a/q.sql\n+++ b/q.sql\n@@ -1,2 +1,2 @@\n--- note\n-old\n+++i;\n+new\n")
	f.Add("@@ -1 +1 @@\n-a\n+b\n--- a/next\n+++ b/next\n@@ -0,0 +1,2 @@\n+x\n+y\n")
	f.Add("@@ -1,99999999999999999999 +1,-3 @@\n-a\n+b\n")
	f.Add("@@\n\\ No newline at end of file\n")
	f.Add("--- a/q.sql\r\n+++ b/q.sql\r\n@@ -1 +1 @@\r\n-old\r\n+new\r\n")
	f.Add("\xef\xbb\xbf@@ -1 +1 @@\n-a\n+b\n")
	f.Add("")

	f.Fuzz(func(t *testing.T, patch string) {
		lines := strings.Split(patch, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimSuffix(l, "\r")
		}
		for _, span := range unifiedDiffSpans("f", patch) {
			if !strings.HasPrefix(span, "f\n") {
				t.Fatalf("span %q does not start with its file", span)
			}
		}
		// Each added line is one of the patch's "+" lines, header or not.
		if added := addedLinesOfUnifiedDiff(patch); added != "" {
			for l := range strings.SplitSeq(added, "\n") {
				if !slices.Contains(lines, "+"+l) {
					t.Fatalf("added line %q is not an added line of the patch", l)
				}
			}
		}
	})
}

func TestOpencodeDiffReadsACRLFPatchLikeLF(t *testing.T) {
	lf := "--- a/q.sql\n+++ b/q.sql\n@@ -1,2 +1,2 @@\n--- drop the old view first\n" +
		"-DROP VIEW legacy_orders;\n+++retries_for_cleanup_job;\n+DROP VIEW IF EXISTS legacy_orders;\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")

	if got, want := unifiedDiffSpans("q.sql", crlf), unifiedDiffSpans("q.sql", lf); !slices.Equal(got, want) {
		t.Errorf("CRLF spans = %q, want the LF spans %q", got, want)
	}
	lfAdded, crlfAdded := addedLinesOfUnifiedDiff(lf), addedLinesOfUnifiedDiff(crlf)
	if crlfAdded != lfAdded {
		t.Errorf("CRLF added = %q, want the LF lines %q", crlfAdded, lfAdded)
	}
	if got, want := WroteRecord("q.sql", crlfAdded), WroteRecord("q.sql", lfAdded); got == "" || got != want {
		t.Errorf("CRLF wrote record = %q, want the LF one %q", got, want)
	}
}

func TestOpencodeDiffFileWithABOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ses_bom0000000000000000000001.json")
	body := append([]byte{0xEF, 0xBB, 0xBF}, opencodeDiffFixture...)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseOpencodeDiff(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parsed %d sessions, err %v: a leading BOM hid the diff", len(ss), err)
	}
}
