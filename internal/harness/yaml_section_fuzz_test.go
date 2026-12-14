package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestYAMLSectionQuotingCommentBOMAndDropEmptyRegressions(t *testing.T) {
	t.Run("yamlKeyLine escaped double and single quotes", func(t *testing.T) {
		cases := []struct {
			name     string
			line     string
			wantKey  string
			wantRest string
			wantOK   bool
		}{
			{
				name:     "double-quoted key with escaped quote and colon",
				line:     `  "a\"b: c": val`,
				wantKey:  `"a\"b: c"`,
				wantRest: " val",
				wantOK:   true,
			},
			{
				name:     "double-quoted key ending with escaped backslash",
				line:     `  "a\\": val`,
				wantKey:  `"a\\"`,
				wantRest: " val",
				wantOK:   true,
			},
			{
				name:     "single-quoted key with doubled single quote and colon",
				line:     `  'a''b: c': val`,
				wantKey:  `'a''b: c'`,
				wantRest: " val",
				wantOK:   true,
			},
			{
				name:     "single-quoted key ending with doubled single quote",
				line:     `  'a''': val`,
				wantKey:  `'a'''`,
				wantRest: " val",
				wantOK:   true,
			},
			{
				name:   "unterminated double quote with trailing backslash",
				line:   `  "a\`,
				wantOK: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gotKey, gotRest, gotOK := yamlKeyLine(tc.line)
				if gotOK != tc.wantOK || gotKey != tc.wantKey || gotRest != tc.wantRest {
					t.Fatalf("yamlKeyLine(%q) = (%q, %q, %v), want (%q, %q, %v)",
						tc.line, gotKey, gotRest, gotOK, tc.wantKey, tc.wantRest, tc.wantOK)
				}
			})
		}
	})

	t.Run("stripYAMLComment and yamlExactKeyLine quote-aware hash and BOM", func(t *testing.T) {
		if got := stripYAMLComment(`"a \" # b" # trailing`); got != `"a \" # b" ` {
			t.Fatalf("stripYAMLComment double-quote = %q", got)
		}
		if got := stripYAMLComment(`'a '' # b' # trailing`); got != `'a '' # b' ` {
			t.Fatalf("stripYAMLComment single-quote = %q", got)
		}

		if !yamlExactKeyLine(`"ext #1": # real comment`, `"ext #1":`) {
			t.Fatal("yamlExactKeyLine failed on double-quoted # inside key")
		}
		if !yamlExactKeyLine(`'ext '' #1': # real comment`, `'ext '' #1':`) {
			t.Fatal("yamlExactKeyLine failed on single-quoted '' and # inside key")
		}
		if !yamlExactKeyLine("extensions: # comment\r\n", "extensions:") {
			t.Fatal("yamlExactKeyLine failed on CRLF and comment")
		}
		if yamlExactKeyLine("# extensions:", "extensions:") {
			t.Fatal("yamlExactKeyLine matched commented-out key")
		}
	})

	t.Run("yamlTopKeyEnd tolerates leading UTF-8 BOM", func(t *testing.T) {
		doc := "\xef\xbb\xbfextensions: # header\n  other: {}\n"
		at, err := yamlTopKeyEnd(doc, "extensions:")
		if err != nil {
			t.Fatalf("yamlTopKeyEnd error: %v", err)
		}
		want := len("\xef\xbb\xbfextensions: # header\n")
		if at != want {
			t.Fatalf("yamlTopKeyEnd offset = %d, want %d (rest=%q)", at, want, doc[at:])
		}
	})

	t.Run("dropEmptyYAMLKey handles tabs, CR, comments, and BOM", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want string
		}{
			{
				name: "trailing tab",
				in:   "other: 1\nextensions:\t\n",
				want: "other: 1\n",
			},
			{
				name: "trailing CR",
				in:   "other: 1\r\nextensions:\r\n",
				want: "other: 1\r\n",
			},
			{
				name: "trailing comment",
				in:   "other: 1\nextensions: # empty section\nnext: 2\n",
				want: "other: 1\nnext: 2\n",
			},
			{
				name: "BOM on empty section",
				in:   "\xef\xbb\xbfextensions: # comment\r\nother: 1\r\n",
				want: "\xef\xbb\xbfother: 1\r\n",
			},
			{
				name: "non-empty section with comment before child is kept",
				in:   "extensions: # header\n  # child comment\n  other: {}\n",
				want: "extensions: # header\n  # child comment\n  other: {}\n",
			},
			{
				name: "indented key is not treated as top-level section",
				in:   "parent:\n  extensions:\n",
				want: "parent:\n  extensions:\n",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := dropEmptyYAMLKey(tc.in, "extensions:")
				if got != tc.want {
					t.Fatalf("dropEmptyYAMLKey() = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("YAMLSectionSpec Wire/Probe/Unwire preserves comments and handles quoted keys + BOM", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.yaml")
		initial := "\xef\xbb\xbf# top comment\r\n" +
			"extensions: # section comment\r\n" +
			"  # keep sibling comment\r\n" +
			"  \"a\\\"b: #1\":\r\n" +
			"    enabled: true\r\n" +
			"  'c''d: #2':\r\n" +
			"    enabled: false\r\n"
		if err := os.WriteFile(p, []byte(initial), 0o644); err != nil {
			t.Fatal(err)
		}

		spec := &YAMLSectionSpec{
			HarnessName:      "goose",
			Path:             p,
			SectionKey:       "extensions:",
			DropEmptySection: true,
		}

		pr, err := spec.Probe()
		if err != nil || pr.Wired {
			t.Fatalf("initial Probe() = (%+v, %v), want unwired", pr, err)
		}

		w1, err := spec.Wire()
		if err != nil || w1.Action != ActionUpdated {
			t.Fatalf("first Wire() = (%+v, %v), want ActionUpdated", w1, err)
		}
		// Idempotency: wiring a second time must be a no-op.
		w2, err := spec.Wire()
		if err != nil || w2.Action != ActionUnchanged {
			t.Fatalf("second Wire() = (%+v, %v), want ActionUnchanged", w2, err)
		}

		pr2, err := spec.Probe()
		if err != nil || !pr2.Wired {
			t.Fatalf("Probe() after Wire = (%+v, %v), want wired", pr2, err)
		}

		afterWire, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"# top comment", "# section comment", "# keep sibling comment", `"a\"b: #1":`, `'c''d: #2':`} {
			if !strings.Contains(string(afterWire), want) {
				t.Fatalf("Wire() lost %q in:\n%s", want, string(afterWire))
			}
		}

		u1, err := spec.Unwire()
		if err != nil || u1.Action != ActionUpdated {
			t.Fatalf("first Unwire() = (%+v, %v), want ActionUpdated", u1, err)
		}
		u2, err := spec.Unwire()
		if err != nil || u2.Action != ActionUnchanged {
			t.Fatalf("second Unwire() = (%+v, %v), want ActionUnchanged", u2, err)
		}

		afterUnwire, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(afterUnwire), "deja:") {
			t.Fatalf("Unwire() left deja entry behind:\n%s", string(afterUnwire))
		}
		if !strings.Contains(string(afterUnwire), "# keep sibling comment") {
			t.Fatalf("Unwire() lost sibling comment:\n%s", string(afterUnwire))
		}
	})

	t.Run("yamlKeyName unwraps single quote pair and unescapes", func(t *testing.T) {
		cases := []struct {
			in, want string
		}{
			{`deja`, `deja`},
			{`"deja"`, `deja`},
			{`'deja'`, `deja`},
			{`'deja'''`, `deja'`},
			{`"'deja'"`, `'deja'`},
			{`"de\"ja"`, `de"ja`},
			{`"de\\ja"`, `de\ja`},
		}
		for _, tc := range cases {
			if got := yamlKeyName(tc.in); got != tc.want {
				t.Fatalf("yamlKeyName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}

		p := filepath.Join(t.TempDir(), "quotes.yaml")
		orig := "mcp_servers:\n  'deja''':\n    enabled: true\n  \"'deja'\":\n    enabled: true\n"
		if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := &YAMLSectionSpec{
			HarnessName: "hermes",
			Path:        p,
			SectionKey:  "mcp_servers:",
		}
		pr, err := spec.Probe()
		if err != nil || pr.Wired {
			t.Fatalf("Probe() on quoted non-deja keys = (%+v, %v), want unwired", pr, err)
		}
		if _, uerr := spec.Unwire(); uerr != nil {
			t.Fatalf("Unwire() failed: %v", uerr)
		}
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != orig {
			t.Fatalf("Unwire() modified unrelated quoted keys:\ngot:\n%s\nwant:\n%s", got, orig)
		}
	})

	t.Run("PadAppendedSection preserves trailing blank lines and unrelated EOF lines", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			orig string
		}{
			{name: "single trailing LF", orig: "profile: default\n"},
			{name: "double trailing LF", orig: "profile: default\n\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(p, []byte(tc.orig), 0o644); err != nil {
					t.Fatal(err)
				}
				spec := &YAMLSectionSpec{
					HarnessName:        "hermes",
					Path:               p,
					SectionKey:         "mcp_servers:",
					PadAppendedSection: true,
				}
				if _, err := spec.Wire(); err != nil {
					t.Fatalf("Wire() failed: %v", err)
				}
				if _, err := spec.Unwire(); err != nil {
					t.Fatalf("Unwire() failed: %v", err)
				}
				got, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.orig {
					t.Fatalf("round-trip mismatch:\ngot:  %q\nwant: %q", string(got), tc.orig)
				}
			})
		}

		p := filepath.Join(t.TempDir(), "top.yaml")
		orig := "mcp_servers:\n  deja:\n    enabled: true\nother: 1\n\n"
		if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := &YAMLSectionSpec{
			HarnessName:        "hermes",
			Path:               p,
			SectionKey:         "mcp_servers:",
			DropEmptySection:   true,
			PadAppendedSection: true,
		}
		if _, uerr := spec.Unwire(); uerr != nil {
			t.Fatalf("Unwire() failed: %v", uerr)
		}
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		want := "other: 1\n\n"
		if string(got) != want {
			t.Fatalf("Unwire() stripped unrelated EOF newline:\ngot:  %q\nwant: %q", string(got), want)
		}
	})

	t.Run("BOM doc-end, custom Ops BOM preservation, and yamlInlineValue commented header", func(t *testing.T) {
		if off := findYAMLDocEndOffset("\xef\xbb\xbf...\n"); off != len(utf8BOM) {
			t.Fatalf("findYAMLDocEndOffset with BOM = %d, want %d", off, len(utf8BOM))
		}
		if got := yamlInlineValue("extensions: # comment\nextensions: {}\n", "extensions:"); got != "{}" {
			t.Fatalf("yamlInlineValue = %q, want %q", got, "{}")
		}

		const customPath = "mem.yaml"
		files := map[string][]byte{
			customPath: []byte("\xef\xbb\xbfother: 1\n"),
		}
		added := map[string]bool{}
		spec := &YAMLSectionSpec{
			HarnessName: "custom-ops",
			Path:        customPath,
			SectionKey:  "extensions:",
			Ops: &Ops{
				ReadFile: func(path string) ([]byte, error) {
					return files[path], nil
				},
				WriteFile: func(path string, old, next []byte) (string, error) {
					if bytes.Equal(old, next) {
						return ActionUnchanged, nil
					}
					files[path] = append([]byte(nil), next...)
					return ActionUpdated, nil
				},
				RecordBlockAdded: func(path, bp string) {
					added[path+"\x00"+bp] = true
				},
				WasBlockAdded: func(path, bp string) bool {
					return added[path+"\x00"+bp]
				},
				ForgetBlockAdded: func(path, bp string) {
					delete(added, path+"\x00"+bp)
				},
			},
		}
		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire() with custom Ops failed: %v", err)
		}
		if !bytes.HasPrefix(files[customPath], utf8BOM) {
			t.Fatalf("Wire() with custom Ops dropped leading BOM: %q", files[customPath])
		}
		if _, err := spec.Unwire(); err != nil {
			t.Fatalf("Unwire() with custom Ops failed: %v", err)
		}
		if string(files[customPath]) != "\xef\xbb\xbfother: 1\n" {
			t.Fatalf("Unwire() with custom Ops = %q, want %q", files[customPath], "\xef\xbb\xbfother: 1\n")
		}
	})
}

func FuzzYAMLSection(f *testing.F) {
	seeds := []string{
		"",
		"\n\n",
		"   \n\t\r\n",
		"\xef\xbb\xbfextensions:\n  deja:\n    enabled: true\n",
		"\xef\xbb\xbfextensions: # comment\r\n  \"a\\\"b: #1\": {}\r\n  'c''d: #2':\r\n    enabled: false\r\n",
		"other: 1\nextensions:\t# empty with tab\n...\n",
		"extensions:\n  deja:\n    enabled: false\n",
		"extensions:\n  - list_item\n",
		"extensions: {}\n",
		"extensions:\nextensions:\n",
		"\"a\\\n'b''\n# only comment\n",
		"mcp_servers:\n  # keep me\n  \"x:y\":\n    enabled: true\n",
		"# deja-fuzz-keep-comment\nextensions:\n  other: {}\n",
	}
	for i, s := range seeds {
		f.Add([]byte(s), uint8(i))
	}

	f.Fuzz(func(t *testing.T, raw []byte, mode uint8) {
		if len(raw) > 64<<10 {
			return
		}

		// Exercise low-level YAML helpers directly for panic freedom on arbitrary bytes.
		doc := string(raw)
		_ = stripYAMLComment(doc)
		_ = yamlExactKeyLine(doc, "extensions:")
		_, _, _ = yamlKeyLine(doc)
		_, _ = yamlTopKeyEnd(doc, "extensions:")
		_ = dropEmptyYAMLKey(doc, "extensions:")

		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}

		secKey := "extensions:"
		if mode&1 != 0 {
			secKey = "mcp_servers:"
		}
		spec := &YAMLSectionSpec{
			HarnessName:        "fuzz-yaml",
			Path:               p,
			SectionKey:         secKey,
			DropEmptySection:   mode&2 != 0,
			RespectDocEnd:      mode&4 != 0,
			PadAppendedSection: mode&8 != 0,
			CheckInlineValue:   mode&16 != 0,
		}

		// Capture whether secKey was absent before Wire() so we can verify full round-trip.
		lfOrig := string(normalizeLF(raw))
		atBefore, errBefore := yamlTopKeyEnd(ensureTrailingLF(lfOrig), secKey)

		// Probe must never panic.
		_, _ = spec.Probe()

		// Wire must never panic; when it succeeds, verify idempotency, comment preservation, and Unwire round-trip.
		w1, err := spec.Wire()
		if err != nil {
			// Unwire should still be panic-free even if Wire rejected the input.
			_, _ = spec.Unwire()
			return
		}

		pr, err := spec.Probe()
		if err != nil {
			t.Fatalf("Probe() after successful Wire() failed: %v (wire=%+v)", err, w1)
		}
		if !pr.Wired {
			t.Fatalf("Probe().Wired = false after successful Wire() (wire=%+v)", w1)
		}

		// Idempotency: a second Wire() must be a no-op (except when bare '\r' without '\r\n'
		// gets turned into '\r\n' on the first write, in which case the third Wire() is a no-op).
		w2, err := spec.Wire()
		if err != nil {
			t.Fatalf("second Wire() failed: %v", err)
		}
		if w2.Action != ActionUnchanged {
			w3, werr := spec.Wire()
			if werr != nil {
				t.Fatalf("third Wire() failed: %v", werr)
			}
			if w3.Action != ActionUnchanged {
				t.Fatalf("third Wire().Action = %q, want %q (w2=%q)", w3.Action, ActionUnchanged, w2.Action)
			}
		}

		// Preserve standalone comment lines that were present in the input.
		const sentinelComment = "# deja-fuzz-keep-comment"
		if strings.Contains(doc, sentinelComment) {
			afterWire, rerr := os.ReadFile(p)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if !strings.Contains(string(afterWire), sentinelComment) {
				t.Fatalf("Wire() dropped sentinel comment")
			}
		}

		// Unwire must succeed after Wire, and a second Unwire must be a no-op.
		if _, uerr := spec.Unwire(); uerr != nil {
			t.Fatalf("Unwire() after Wire() failed: %v", uerr)
		}
		u2, err := spec.Unwire()
		if err != nil {
			t.Fatalf("second Unwire() failed: %v", err)
		}
		if u2.Action != ActionUnchanged {
			t.Fatalf("second Unwire().Action = %q, want %q", u2.Action, ActionUnchanged)
		}
		prAfter, err := spec.Probe()
		if err != nil {
			t.Fatalf("Probe() after Unwire() failed: %v", err)
		}
		if prAfter.Wired {
			t.Fatalf("Probe().Wired = true after Unwire()")
		}
		if errBefore == nil && atBefore < 0 {
			afterUnwire, rerr := os.ReadFile(p)
			if rerr != nil {
				t.Fatal(rerr)
			}
			wantLF := ""
			if lfOrig != "" {
				wantLF = string(normalizeLF([]byte(ensureTrailingLF(lfOrig))))
			}
			if gotLF := string(normalizeLF(afterUnwire)); gotLF != wantLF {
				t.Fatalf("Wire()+Unwire() round-trip mismatch:\ngot:  %q\nwant: %q", gotLF, wantLF)
			}
			wantBOM := bytes.HasPrefix(raw, utf8BOM) && len(afterUnwire) > 0
			if bytes.HasPrefix(afterUnwire, utf8BOM) != wantBOM {
				t.Fatalf("Wire()+Unwire() BOM mismatch: got=%v want=%v", bytes.HasPrefix(afterUnwire, utf8BOM), wantBOM)
			}
		}
	})
}
