package sources

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClaudeMemoryFrontmatterBOMAndFence(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		wantFM   map[string]string
		wantBody string
	}{
		{
			name:     "bom before opening fence",
			in:       "\uFEFF---\nname: rule\ndescription: keeps notes\n---\nbody line\n",
			wantFM:   map[string]string{"name": "rule", "description": "keeps notes"},
			wantBody: "body line\n",
		},
		{
			name:     "trailing whitespace on fences",
			in:       "--- \t\nname: rule\n--- \t\nbody line\n",
			wantFM:   map[string]string{"name": "rule"},
			wantBody: "body line\n",
		},
		{
			name:     "bom and fence whitespace",
			in:       "\uFEFF---  \ndeja: false\n---  \nbody",
			wantFM:   map[string]string{"deja": "false"},
			wantBody: "body",
		},
		{
			name:     "crlf fences",
			in:       "---\r\ndeja: false\r\n---\r\nbody",
			wantFM:   map[string]string{"deja": "false"},
			wantBody: "body",
		},
		{
			name:     "cr before bom",
			in:       "\r\uFEFF---\ndeja: false\n---\nbody",
			wantFM:   map[string]string{"deja": "false"},
			wantBody: "body",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fm, body := splitClaudeFrontmatter(c.in)
			if !maps.Equal(fm, c.wantFM) {
				t.Errorf("frontmatter = %v, want %v", fm, c.wantFM)
			}
			if body != c.wantBody {
				t.Errorf("body = %q, want %q", body, c.wantBody)
			}
		})
	}
}

func TestClaudeMemoryFrontmatterPassthrough(t *testing.T) {
	for _, in := range []string{"", "plain text", "\uFEFFplain", "---\nname: unterminated\nbody"} {
		fm, body := splitClaudeFrontmatter(in)
		if len(fm) != 0 || body != in {
			t.Errorf("splitClaudeFrontmatter(%q) = %v, %q; want no frontmatter and the input unchanged", in, fm, body)
		}
	}
}

func TestClaudeMemoryFrontmatterEmptyBlock(t *testing.T) {
	fm, body := splitClaudeFrontmatter("---\n---\nbody")
	if len(fm) != 0 || body != "body" {
		t.Errorf("empty frontmatter block = %v, %q; want no fields and %q", fm, body, "body")
	}
}

func TestClaudeMemoryVetoesBOMFrontmatter(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "note.md")
	if err := os.WriteFile(full, []byte("\uFEFF---\ndeja: false\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseClaudeMemoryFile(full, dir, nil); ok {
		t.Fatal("a BOM-prefixed deja:false note bypassed the veto")
	}
}

func TestClaudeMemoryVetoesCRLFBOMFrontmatter(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "note.md")
	if err := os.WriteFile(full, []byte("\r\uFEFF---\ndeja: false\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseClaudeMemoryFile(full, dir, nil); ok {
		t.Fatal(`a "\r\uFEFF"-prefixed deja:false note bypassed the veto`)
	}
}

func TestClaudeMemorySummaryRuneLength(t *testing.T) {
	body := "body sentence"
	// 61 two-byte runes: 122 bytes but well under the 120-rune cap.
	short := strings.Repeat("é", 61)
	if got := (ClaudeMemoryEntry{Description: short, Body: body}).Summary(); !strings.Contains(got, body) {
		t.Errorf("Summary() dropped the body for a 61-rune description: %q", got)
	}
	long := strings.Repeat("é", 120)
	if got := (ClaudeMemoryEntry{Description: long, Body: body}).Summary(); strings.Contains(got, body) {
		t.Errorf("Summary() appended the body for a 120-rune description: %q", got)
	}
}

func TestClaudeMemoryIndexSkipsLoadedLinkTargets(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, "MEMORY.md")
	body := "- [Rule](rule.md#details) - anchored rule\n" +
		"- [Win](notes\\win.md?rev=2) - windows rule\n" +
		"- [Keep](keep.md) - kept rule\n"
	if err := os.WriteFile(index, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := map[string]bool{"rule.md": true, "win.md": true}
	dirents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var indexEntry os.DirEntry
	for _, d := range dirents {
		if d.Name() == "MEMORY.md" {
			indexEntry = d
		}
	}
	if indexEntry == nil {
		t.Fatal("MEMORY.md not found in temp dir")
	}
	entries := parseClaudeMemoryIndexFile(index, dir, indexEntry, loaded)
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1: %+v", len(entries), entries)
	}
	if entries[0].Body != "kept rule" {
		t.Errorf("entry body = %q, want %q", entries[0].Body, "kept rule")
	}
}

func TestClaudeMemoryIndexLinkSuffix(t *testing.T) {
	cases := []struct {
		in         string
		wantText   string
		wantTarget string
	}{
		{"[Docs](docs.md#one)", "", "docs.md#one"},
		{"[Docs](docs.md?plain=1)", "", "docs.md?plain=1"},
		{`[Docs](docs\sub\page.md)`, "", `docs\sub\page.md`},
		{"[Docs](notes.txt)", "Docs", "notes.txt"},
	}
	for _, c := range cases {
		text, target := cleanClaudeMemoryIndexLine(c.in)
		if text != c.wantText || target != c.wantTarget {
			t.Errorf("cleanClaudeMemoryIndexLine(%q) = %q, %q; want %q, %q", c.in, text, target, c.wantText, c.wantTarget)
		}
	}
}

func FuzzClaudeMemoryParse(f *testing.F) {
	for _, seed := range []string{
		"",
		"plain text",
		"\uFEFF---\ndeja: false\n---\nbody",
		"---  \nname: rule\n---\tbody",
		"---\r\ndeja: false\r\n---\r\nbody",
		"\r\uFEFF---\ndeja: false\n---\nbody",
		"---\nname: rule\nunterminated",
		"- [Rule](rule.md#details) - anchored",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		fm, body := splitClaudeFrontmatter(text)
		if !strings.HasSuffix(text, body) {
			t.Fatalf("frontmatter body is not a suffix of the input: %q -> %q", text, body)
		}
		if utf8.ValidString(text) && !utf8.ValidString(body) {
			t.Fatalf("body lost UTF-8 validity: %q -> %q", text, body)
		}
		_ = claudeMemoryVetoed(fm)
		cleaned, target := cleanClaudeMemoryIndexLine(text)
		if target != "" {
			if path := claudeMemoryLinkPath(target); strings.ContainsAny(path, "#?\\") {
				t.Fatalf("link path %q still holds a fragment, query, or backslash", path)
			}
		}
		_ = ClaudeMemoryEntry{Description: text, Body: cleaned}.Summary()
	})
}
