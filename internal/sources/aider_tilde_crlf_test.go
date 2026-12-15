package sources

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAiderCRLF(t *testing.T) {
	reply := "retry.py\n```go\n<<<<<<< SEARCH\nfirst old line\nsecond old line\n=======\nfirst new line with enough content for indexing\nsecond new line\n>>>>>>> REPLACE\n```\n"
	lf, crlf := newAiderEdits(aiderResolver("")), newAiderEdits(aiderResolver(""))
	lf.reply(reply, time.Time{})
	crlf.reply(strings.ReplaceAll(reply, "\n", "\r\n"), time.Time{})
	if len(lf.pending) == 0 || !reflect.DeepEqual(lf.pending, crlf.pending) {
		t.Fatalf("LF records = %v, CRLF records = %v", lf.pending, crlf.pending)
	}

	history := aiderHistory("diff", reply, "> Applied edit to retry.py  \n")
	edits, wrote, dir := aiderRecords(t, strings.ReplaceAll(history, "\n", "\r\n"))
	path := filepath.Join(dir, "retry.py")
	if strings.Join(edits, "|") != path+"\nfirst old line\nsecond old line" {
		t.Fatalf("edits = %q", edits)
	}
	aiderWroteHas(t, wrote, path, "first new line with enough content for indexing")
}

func TestAiderTildeFence(t *testing.T) {
	for _, fence := range []string{"~~~", "~~~~"} {
		t.Run(fence, func(t *testing.T) {
			body := "```go\nfmt.Println(42)\n```\ntext after the inner fence must be indexed"
			after := "> Applied edit to retry.py  \n"
			for _, format := range []string{"whole", "diff"} {
				content := body
				if format == "diff" {
					content = "<<<<<<< SEARCH\nprevious example\n=======\n" + body + "\n>>>>>>> REPLACE"
				}
				reply := "retry.py\n" + fence + "markdown\n" + content + "\n" + fence + "\n"
				_, wrote, dir := aiderRecords(t, aiderHistory(format, reply, after))
				aiderWroteHas(t, wrote, filepath.Join(dir, "retry.py"), "text after the inner fence must be indexed")
			}
		})
	}
}

func TestAiderTildeDiff(t *testing.T) {
	reply := "~~~~diff\n--- app.go\n+++ app.go\n@@ ... @@\n-package oldname\n+package sufficientlylongpackagename\n~~~~\n"
	_, wrote, dir := aiderRecords(t, aiderHistory("udiff", reply, "> Applied edit to app.go  \n"))
	aiderWroteHas(t, wrote, filepath.Join(dir, "app.go"), "package sufficientlylongpackagename")
}

func TestAiderBlockFileMarkdownColon(t *testing.T) {
	for _, header := range []string{"**src/app.go:**", "**src/app.go**:", "`src/app.go:`"} {
		if got := aiderBlockFile([]string{header, "~~~go"}); got != "src/app.go" {
			t.Errorf("header %q gave %q", header, got)
		}
	}
}

func TestAiderFenceLength(t *testing.T) {
	lines := []string{"~~~~md", "~~~", "~~~~text", "~~~~~  ", "after"}
	if body, end := aiderFence(lines, 0); body != "~~~\n~~~~text" || end != 3 {
		t.Fatalf("body = %q, end = %d", body, end)
	}
}
