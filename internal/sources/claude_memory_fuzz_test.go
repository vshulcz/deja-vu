package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestClaudeMemorySplitFrontmatterBOMAndFenceWhitespace(t *testing.T) {
	cases := map[string]string{
		"bom":          "\xEF\xBB\xBF---\nname: n\ndeja: false\n---\nbody\n",
		"bom+newlines": "\n\xEF\xBB\xBF\n---\nname: n\ndeja: false\n---\nbody\n",
		"open spaces":  "---  \t\nname: n\ndeja: false\n---\nbody\n",
		"close spaces": "---\nname: n\ndeja: false\n--- \t\nbody\n",
		"crlf":         "\xEF\xBB\xBF---\r\nname: n\r\ndeja: false\r\n---\r\nbody\r\n",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			fm, body := splitClaudeFrontmatter(in)
			if fm["name"] != "n" || !claudeMemoryVetoed(fm) {
				t.Fatalf("frontmatter not parsed: %#v", fm)
			}
			if strings.TrimSpace(body) != "body" {
				t.Fatalf("body = %q", body)
			}
		})
	}
	if fm, _ := splitClaudeFrontmatter("---x\nname: n\n---\n"); len(fm) != 0 {
		t.Fatalf("non-fence line parsed as frontmatter: %#v", fm)
	}
}

func TestClaudeMemorySummaryCountsRunes(t *testing.T) {
	desc := strings.Repeat("Ж", 60) // 60 runes, 120 bytes
	got := ClaudeMemoryEntry{Description: desc, Body: "extra body line"}.Summary()
	if !strings.HasSuffix(got, "extra body line") {
		t.Fatalf("short Cyrillic description lost body: %q", got)
	}
	long := strings.Repeat("a", 120)
	if got := (ClaudeMemoryEntry{Description: long, Body: "tail"}).Summary(); got != long {
		t.Fatalf("120-rune description should stand alone: %q", got)
	}
}

func TestClaudeMemoryIndexLinkFragmentsAndBackslashes(t *testing.T) {
	for _, target := range []string{"rule.md#details", "rule.md?x=1", "sub\\rule.md", "./rule.md#a?b", "RULE.MD#x"} {
		if text, got := cleanClaudeMemoryIndexLine("- [Rule](" + target + ")"); text != "" || got != target {
			t.Errorf("target %q: text=%q target=%q, want skipped markdown link", target, text, got)
		}
	}
	if text, _ := cleanClaudeMemoryIndexLine("- [Site](https://x.dev/page?a=1)"); text != "Site" {
		t.Errorf("non-md link with query lost title: %q", text)
	}
	if text, _ := cleanClaudeMemoryIndexLine("- [Notes](notes.md.txt#a)"); text != "Notes" {
		t.Errorf("non-md suffix wrongly treated as markdown: %q", text)
	}
}

func TestClaudeMemoryLoadIndexDedupsFragmentLinksAndBOMFrontmatter(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "projects")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	work := "/tmp/fuzzproj/app"
	memDir := filepath.Join(root, claudeEncodePath(work), "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	files := map[string]string{
		"rule.md":   "---\nname: rule\ndescription: Real rule text\ntype: feedback\n---\nBody.\n",
		"vetoed.md": "\xEF\xBB\xBF---\nname: v\ndescription: bom-veto-marker\ndeja: false\n---\nx\n",
		"MEMORY.md": "- [Rule](rule.md#details) — dup anchor\n- [Rule2](sub\\rule.md?v=1) — dup backslash\n- [Other](other.md#x) — kept standalone\n",
	}
	for name, c := range files {
		p := filepath.Join(memDir, name)
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now, now); err != nil {
			t.Fatal(err)
		}
	}
	entries := LoadClaudeAutoMemory([]string{work})
	all := make([]string, 0, len(entries))
	for _, e := range entries {
		all = append(all, e.Summary())
	}
	joined := strings.Join(all, "\n")
	if strings.Contains(joined, "dup anchor") || strings.Contains(joined, "dup backslash") {
		t.Errorf("index duplicates not skipped: %q", joined)
	}
	if strings.Contains(joined, "bom-veto-marker") {
		t.Errorf("BOM-prefixed vetoed note leaked: %q", joined)
	}
	if !strings.Contains(joined, "kept standalone") || !strings.Contains(joined, "Real rule text") {
		t.Errorf("expected entries missing: %q", joined)
	}
}

func FuzzClaudeMemoryParse(f *testing.F) {
	seeds := []string{
		"\xEF\xBB\xBF---\nname: n\ndescription: d\n---\nbody",
		"---\r\nname: n\r\n---\r\nbody\r\n",
		"---  \t\ndeja: false\n--- \nx",
		"- [Rule](rule.md#details) — text",
		"- [Rule](sub\\rule.md?x=1#y) — text",
		"- [Ж](https://x.dev/?q=1#f)",
		"---\n",
		"\xEF\xBB\xBF",
		strings.Repeat("Ж", 130),
		"[](",
		"[a](#)",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		fm, body := splitClaudeFrontmatter(in)
		_ = claudeMemoryVetoed(fm)
		if fm == nil {
			t.Fatal("nil frontmatter map")
		}
		if len(body) > len(in) {
			t.Fatalf("body longer than input")
		}
		sum := ClaudeMemoryEntry{Description: in, Body: body}.Summary()
		sum2 := ClaudeMemoryEntry{Body: in}.Summary()
		for line := range strings.SplitSeq(in, "\n") {
			text, target := cleanClaudeMemoryIndexLine(line)
			_ = claudeMemoryLinkIsMarkdown(target)
			base := claudeMemoryLinkBase(target)
			if strings.ContainsAny(base, "#?") {
				t.Fatalf("base %q retains fragment", base)
			}
			if utf8.ValidString(line) && (!utf8.ValidString(text) || !utf8.ValidString(target)) {
				t.Fatalf("invalid UTF-8 from valid line %q", line)
			}
		}
		if utf8.ValidString(in) && (!utf8.ValidString(sum) || !utf8.ValidString(sum2)) {
			t.Fatalf("invalid UTF-8 summary for valid input %q", in)
		}
	})
}
