package sources

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAiderEditsCRLFMatchesLF(t *testing.T) {
	ts := time.Date(2026, 10, 8, 13, 12, 9, 0, time.UTC)

	runReply := func(format, reply string) (edits, wrote []string) {
		e := newAiderEdits(aiderResolver("/work/proj"))
		e.noteOutput("Model: openai/stub with " + format + " edit format")
		e.reply(reply, ts)
		for _, m := range e.applied("src/app.go") {
			switch m.Role {
			case RoleEdit:
				edits = append(edits, m.Text)
			case RoleWrote:
				wrote = append(wrote, m.Text)
			}
		}
		return edits, wrote
	}

	cases := []struct {
		name   string
		format string
		reply  string
	}{
		{
			name:   "diff",
			format: "diff",
			reply:  "Updating.\n\n**src/app.go:**\n```go\n<<<<<<< SEARCH\nfunc computeValue() int {\n\treturn 100000001\n}\n=======\nfunc computeValue() int {\n\treturn 200000002 // updated retry limit\n}\n>>>>>>> REPLACE\n```\n",
		},
		{
			name:   "udiff",
			format: "udiff",
			reply:  "Patching.\n\n~~~diff\n--- src/app.go\n+++ src/app.go\n@@ -1,3 +1,3 @@\n func computeValue() int {\n-\treturn 100000001\n+\treturn 200000002 // updated retry limit\n }\n~~~\n",
		},
		{
			name:   "whole",
			format: "whole",
			reply:  "Rewriting.\n\n`src/app.go:`\n~~~~go\npackage app\n\nfunc computeValue() int {\n\treturn 420000042 // rewritten value\n}\n~~~~\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lfEdits, lfWrote := runReply(tc.format, tc.reply)
			crlfReply := strings.ReplaceAll(tc.reply, "\n", "\r\n")
			crlfEdits, crlfWrote := runReply(tc.format, crlfReply)

			if !reflect.DeepEqual(crlfEdits, lfEdits) {
				t.Fatalf("CRLF edits = %q, want %q", crlfEdits, lfEdits)
			}
			if !reflect.DeepEqual(crlfWrote, lfWrote) {
				t.Fatalf("CRLF wrote = %q, want %q", crlfWrote, lfWrote)
			}
			if len(lfWrote) == 0 {
				t.Fatalf("expected non-empty wrote records for %s", tc.name)
			}
		})
	}

	// Also verify ParseAiderFile handles a full CRLF history identically to LF.
	lfDoc := aiderHistory("diff",
		"Updating.\n\nretry.py\n```python\n<<<<<<< SEARCH\n"+aiderOldRetry+"\n=======\ndef retry(fn, attempts=5):\n    return fn()\n>>>>>>> REPLACE\n```\n",
		"> Tokens: 10 sent, 10 received.  \n> Applied edit to retry.py  \n",
	)
	crlfDoc := strings.ReplaceAll(lfDoc, "\n", "\r\n")
	lfEdits, lfWrote, lfDir := aiderRecords(t, lfDoc)
	crlfEdits, crlfWrote, crlfDir := aiderRecords(t, crlfDoc)
	if len(lfEdits) == 0 || len(lfWrote) == 0 {
		t.Fatalf("expected non-empty LF records: edits=%q wrote=%q", lfEdits, lfWrote)
	}
	for i := range crlfEdits {
		crlfEdits[i] = strings.ReplaceAll(crlfEdits[i], crlfDir, lfDir)
	}
	for i := range crlfWrote {
		crlfWrote[i] = strings.ReplaceAll(crlfWrote[i], crlfDir, lfDir)
	}
	if !reflect.DeepEqual(crlfEdits, lfEdits) {
		t.Fatalf("ParseAiderFile CRLF edits = %q, want %q", crlfEdits, lfEdits)
	}
	if !reflect.DeepEqual(crlfWrote, lfWrote) {
		t.Fatalf("ParseAiderFile CRLF wrote = %q, want %q", crlfWrote, lfWrote)
	}
}

func TestAiderEditsTildeFences(t *testing.T) {
	ts := time.Date(2026, 10, 8, 13, 12, 9, 0, time.UTC)

	t.Run("whole_tilde_with_inner_backtick_fences", func(t *testing.T) {
		e := newAiderEdits(aiderResolver("/work/proj"))
		e.noteOutput("Model: openai/stub with whole edit format")
		afterLine := "After inner fences, the whole block continues."
		reply := "Here is the doc.\n\nREADME.md\n~~~~markdown\n# Title\n\n```go\nfmt.Println(\"inside\")\n```\n\n~~~\ninner shorter tilde\n~~~\n\n" + afterLine + "\n~~~~\n"
		e.reply(reply, ts)

		msgs := e.applied("README.md")
		if len(msgs) != 1 || msgs[0].Role != RoleWrote {
			t.Fatalf("msgs = %+v, want 1 RoleWrote", msgs)
		}
		h, ok := HashWrittenLine(afterLine)
		if !ok {
			t.Fatal("line too short")
		}
		if p, has := WroteRecordHas(msgs[0].Text, h); !has || p != filepath.Clean("/work/proj/README.md") {
			t.Fatalf("wrote record missing content after inner fences: %q", msgs[0].Text)
		}
	})

	t.Run("diff_tilde_wrapping_search_replace_with_inner_backticks", func(t *testing.T) {
		e := newAiderEdits(aiderResolver("/work/proj"))
		e.noteOutput("Model: openai/stub with diff edit format")
		reply := "Updating doc.\n\n**docs/guide.md:**\n~~~~markdown\n<<<<<<< SEARCH\n```sh\nold-cmd --flag=before\n```\n=======\n```sh\nnew-cmd --flag=after-update\n```\n>>>>>>> REPLACE\n~~~~\n"
		e.reply(reply, ts)

		msgs := e.applied("docs/guide.md")
		var edits, wrote []string
		for _, m := range msgs {
			switch m.Role {
			case RoleEdit:
				edits = append(edits, m.Text)
			case RoleWrote:
				wrote = append(wrote, m.Text)
			}
		}
		wantEdit := filepath.Clean("/work/proj/docs/guide.md") + "\n```sh\nold-cmd --flag=before\n```"
		if len(edits) != 1 || edits[0] != wantEdit {
			t.Fatalf("edits = %q, want [%q]", edits, wantEdit)
		}
		aiderWroteHas(t, wrote, filepath.Clean("/work/proj/docs/guide.md"), "new-cmd --flag=after-update")
	})

	t.Run("udiff_tilde_with_inner_backticks", func(t *testing.T) {
		e := newAiderEdits(aiderResolver("/work/proj"))
		e.noteOutput("Model: openai/stub with udiff edit format")
		reply := "Updating.\n\n~~~diff\n--- docs/guide.md\n+++ docs/guide.md\n@@ -1,3 +1,3 @@\n ```sh\n-old-cmd --flag=before\n+new-cmd --flag=after-update\n ```\n~~~\n"
		e.reply(reply, ts)

		msgs := e.applied("docs/guide.md")
		var edits, wrote []string
		for _, m := range msgs {
			switch m.Role {
			case RoleEdit:
				edits = append(edits, m.Text)
			case RoleWrote:
				wrote = append(wrote, m.Text)
			}
		}
		wantEdit := filepath.Clean("/work/proj/docs/guide.md") + "\nold-cmd --flag=before"
		if len(edits) != 1 || edits[0] != wantEdit {
			t.Fatalf("edits = %q, want [%q]", edits, wantEdit)
		}
		aiderWroteHas(t, wrote, filepath.Clean("/work/proj/docs/guide.md"), "new-cmd --flag=after-update")
	})
}

func TestAiderBlockFileBoldAndBacktickHeaders(t *testing.T) {
	cases := []struct {
		name  string
		above []string
		want  string
	}{
		{name: "bold_colon_outside", above: []string{"**src/app.go**:", "```go"}, want: "src/app.go"},
		{name: "bold_colon_inside", above: []string{"**src/app.go:**", "```go"}, want: "src/app.go"},
		{name: "backtick_colon_inside", above: []string{"`src/app.go:`", "~~~go"}, want: "src/app.go"},
		{name: "backtick_colon_outside", above: []string{"`src/app.go`:", "~~~~go"}, want: "src/app.go"},
		{name: "heading_bold_colon_inside", above: []string{"### **src/app.go:**", "```go"}, want: "src/app.go"},
		{name: "heading_backtick_colon_inside", above: []string{"### `src/app.go:`", "~~~go"}, want: "src/app.go"},
		{name: "prose_with_spaces", above: []string{"Here is the file:", "```go"}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := aiderBlockFile(tc.above); got != tc.want {
				t.Fatalf("aiderBlockFile(%q) = %q, want %q", tc.above, got, tc.want)
			}
		})
	}
}
