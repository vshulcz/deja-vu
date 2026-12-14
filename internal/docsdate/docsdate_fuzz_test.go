package docsdate

import (
	"bytes"
	"testing"
)

// Every <aside> is sidebar, not article, whether or not there is an article
// around it.
func TestContentStripsEveryAside(t *testing.T) {
	for _, tc := range []struct{ page, want string }{
		{
			"<p>before</p><aside>nav</aside><p>mid</p><aside class=\"side\">nav</aside><p>after</p>",
			"<p>before</p><p>mid</p><p>after</p>",
		},
		{
			"<article><p>alpha</p><aside>nav</aside><p>beta</p><aside>nav</aside><p>gamma</p></article>",
			"<article><p>alpha</p><p>beta</p><p>gamma</p>",
		},
		// An unclosed <aside> is kept as it is, after any complete ones
		// before it have been stripped.
		{"<p>alpha</p><aside>nav</aside><p>beta</p><aside>nav", "<p>alpha</p><p>beta</p><aside>nav"},
		{"<p>alpha</p><aside>nav", "<p>alpha</p><aside>nav"},
		{"<aside>nav", "<aside>nav"},
		{"<article>alpha<aside>nav</aside><p>beta</p><aside>nav", "<article>alpha<p>beta</p><aside>nav"},
	} {
		if got := string(Content([]byte(tc.page))); got != tc.want {
			t.Errorf("Content(%q) = %q, want %q", tc.page, got, tc.want)
		}
	}
}

// "<article" only starts an article when a tag delimiter follows it, so a
// custom "<article-note>" element is not mistaken for one.
func TestContentRequiresArticleDelimiter(t *testing.T) {
	for _, tc := range []struct{ page, want string }{
		{"<article>body</article>", "<article>body"},
		{"<article class=\"x\">body</article>", "<article class=\"x\">body"},
		{"<article\tclass=\"x\">body</article>", "<article\tclass=\"x\">body"},
		{"<article\nclass=\"x\">body</article>", "<article\nclass=\"x\">body"},
		{"<article/>body</article>", "<article/>body"},
		{"<article-note>note</article-note><article>real body</article>", "<article>real body"},
		{"<article-note>note</article-note><p>plain</p>", "<article-note>note</article-note><p>plain</p>"},
		{"<articlex>fake</articlex><p>plain</p>", "<articlex>fake</articlex><p>plain</p>"},
		{"<article", "<article"},
	} {
		if got := string(Content([]byte(tc.page))); got != tc.want {
			t.Errorf("Content(%q) = %q, want %q", tc.page, got, tc.want)
		}
	}
}

// A change to any of these counts alone must not date the page: Arabic
// digits before a Chinese counter, a Russian agent count in any of its
// cases, and a spelled-out hundred.
func TestCountsBlankLocalizedAndHundredCounts(t *testing.T) {
	for _, tc := range []struct{ before, after, want string }{
		{"53 个编程智能体", "54 个编程智能体", "#个编程智能体"},
		{"53个编程智能体", "54个编程智能体", "#个编程智能体"},
		{"53 кодинг-агентами", "54 кодинг-агентами", "# кодинг-агентами"},
		{"53 кодинг-агентов", "54 кодинг-агентов", "# кодинг-агентов"},
		{"53 агентов", "54 агентов", "# агентов"},
		{"53 агента", "54 агента", "# агента"},
		{"53 агентам", "54 агентам", "# агентам"},
		{"one hundred agents", "two hundred agents", "# # agents"},
		{"a hundred agents", "a hundred agents", "a # agents"},
	} {
		if got := string(Content([]byte(tc.before))); got != tc.want {
			t.Errorf("Content(%q) = %q, want %q", tc.before, got, tc.want)
		}
		if got := string(Content([]byte(tc.after))); got != tc.want {
			t.Errorf("Content(%q) = %q, want %q", tc.after, got, tc.want)
		}
	}

	before := []byte(`<article><p>one hundred agents, 53 个编程智能体, 53 кодинг-агентами, 53 агентов</p></article>`)
	after := []byte(`<article><p>two hundred agents, 54 个编程智能体, 54 кодинг-агентами, 54 агентов</p></article>`)
	if !bytes.Equal(Content(before), Content(after)) {
		t.Errorf("a localized count-only change reads as new content:\n%s\n%s", Content(before), Content(after))
	}
}

// FuzzDocsDate checks that Content always terminates, does not mutate its
// input, is deterministic, and never grows the page.
func FuzzDocsDate(f *testing.F) {
	for _, seed := range []string{
		"",
		"<article>text</article>",
		"<article class=\"x\">text</article>",
		"<article-note>note</article-note><article>real</article>",
		"<articlex>fake</articlex>",
		"<article",
		"<p>before</p><aside>nav</aside><p>mid</p><aside>nav</aside><p>after</p>",
		"<article><p>alpha</p><aside>nav</aside><p>beta</p></article>",
		"<p>text</p><aside>nav",
		"<aside><aside>x</aside>y</aside>",
		"<aside/>text</aside>",
		"one hundred agents, 53 个编程智能体, 53 кодинг-агентами, 53 агентов",
		"forty-two agents, 四十二个工具, 42 agent stores",
		"\x00\xff<article>\x00</article><aside>\xff",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, page []byte) {
		orig := append([]byte(nil), page...)
		out := Content(page)
		if !bytes.Equal(page, orig) {
			t.Fatalf("Content mutated its input: %q became %q", orig, page)
		}
		if len(out) > len(page) {
			t.Fatalf("Content(%q) grew the page: %q", page, out)
		}
		if again := Content(page); !bytes.Equal(out, again) {
			t.Fatalf("Content(%q) is not deterministic: %q then %q", page, out, again)
		}
		_ = body(page)
		_ = counts(page)
	})
}
