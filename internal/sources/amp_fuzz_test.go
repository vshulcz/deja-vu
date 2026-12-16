package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAmpThread(tb testing.TB, body string) string {
	tb.Helper()
	p := filepath.Join(tb.TempDir(), "T-amp.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		tb.Fatal(err)
	}
	return p
}

const ampThreadBody = `{"id":"T-1","title":"Fix the parser","created":1767337445000,` +
	`"env":{"initial":{"trees":[{"uri":"file:///tmp/amp-project"}]}},` +
	`"messages":[{"role":"user","content":[{"type":"text","text":"Please fix the parser."}]},` +
	`{"role":"assistant","content":[{"type":"text","text":"Done."}]}]}`

// A thread saved with a UTF-8 BOM is read like one without. readJSONFile
// drops the BOM before ParseAmpFile decodes the body; this pins that.
func TestParseAmpFileReadsABOMHeader(t *testing.T) {
	for name, body := range map[string]string{
		"plain": ampThreadBody,
		"bom":   "\xef\xbb\xbf" + ampThreadBody,
	} {
		ss, err := ParseAmpFile(writeAmpThread(t, body))
		if err != nil || len(ss) != 1 {
			t.Fatalf("%s: ParseAmpFile = %v, %v", name, ss, err)
		}
		if got := len(ss[0].Messages); got != 2 {
			t.Fatalf("%s: got %d messages, want 2", name, got)
		}
		if ss[0].ID != "T-1" {
			t.Fatalf("%s: id = %q", name, ss[0].ID)
		}
	}
}

// A turn whose content is a plain JSON string is a message, as a block array
// is. An empty string adds nothing.
func TestParseAmpFileReadsPlainStringContent(t *testing.T) {
	body := `{"id":"T-2","created":1767337445000,"messages":[` +
		`{"role":"user","content":"What does this function do?"},` +
		`{"role":"assistant","content":[{"type":"text","text":"It parses."}]},` +
		`{"role":"user","content":""},` +
		`{"role":"assistant","content":"A plain answer."}]}`
	ss, err := ParseAmpFile(writeAmpThread(t, body))
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseAmpFile = %v, %v", ss, err)
	}
	got := make([]string, 0, len(ss[0].Messages))
	for _, m := range ss[0].Messages {
		got = append(got, m.Role+": "+m.Text)
	}
	want := []string{
		"user: What does this function do?",
		"assistant: It parses.",
		"assistant: A plain answer.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("messages:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAmpContentTexts(t *testing.T) {
	cases := map[string][]string{
		`"plain"`: {"plain"},
		`""`:      nil,
		`[{"type":"text","text":"a"},{"type":"tool_use","text":"x"},{"type":"text","text":""},{"type":"text","text":"b"}]`: {"a", "b"},
		`{"type":"text","text":"object"}`: nil,
		`null`:                            nil,
		`42`:                              nil,
	}
	for raw, want := range cases {
		got := ampContentTexts([]byte(raw))
		if strings.Join(got, "|") != strings.Join(want, "|") || len(got) != len(want) {
			t.Errorf("ampContentTexts(%s) = %q, want %q", raw, got, want)
		}
	}
}

// A UNC workspace keeps its server: file://server/share/repo is
// //server/share/repo (\\server\share\repo on Windows), not /share/repo.
func TestAmpProjectKeepsAUNCHost(t *testing.T) {
	cases := map[string]string{
		"file://server/share/repo":    filepath.FromSlash("//server/share/repo"),
		"file://fs01/team%20a/app":    filepath.FromSlash("//fs01/team a/app"),
		"file://localhost/tmp/proj":   "/tmp/proj",
		"file://LOCALHOST/tmp/proj":   "/tmp/proj",
		"file:///tmp/proj":            "/tmp/proj",
		"FILE:///tmp/proj":            "/tmp/proj",
		"file:///C:/work/app":         filepath.FromSlash("C:/work/app"),
		"file://C:/work/app":          filepath.FromSlash("C:/work/app"),
		"file:///tmp/my%20proj":       "/tmp/my proj",
		"https://example.com/a":       "fallback",
		"file:relative/path":          "fallback",
		"":                            "fallback",
		"file://":                     "fallback",
		"file:///tmp/proj?x=1#anchor": "/tmp/proj",
	}
	for uri, want := range cases {
		if got := ampProject(uri, "fallback"); got != want {
			t.Errorf("ampProject(%q) = %q, want %q", uri, got, want)
		}
	}
}

func FuzzParseAmpFile(f *testing.F) {
	f.Add([]byte(ampThreadBody))
	f.Add([]byte("\xef\xbb\xbf" + ampThreadBody))
	f.Add([]byte(`{"id":"T","created":1,"messages":[{"role":"user","content":"hi"}]}`))
	f.Add([]byte(`{"id":"T","created":1,"env":{"initial":{"trees":[{"uri":"file://server/share/repo"}]}},"messages":[{"role":"assistant","content":[{"type":"text","text":"x"}]}]}`))
	f.Add([]byte(`{"id":"T","created":1,"messages":[{"role":"user","content":""}]}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		p := filepath.Join(t.TempDir(), "T.json")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseAmpFile(p)
		if err != nil {
			return
		}
		for _, s := range ss {
			if s.ID == "" || len(s.Messages) == 0 {
				t.Fatalf("session without id or messages: %#v", s)
			}
			if s.Updated.Before(s.Started) && !s.Started.IsZero() {
				t.Fatalf("Updated %v before Started %v", s.Updated, s.Started)
			}
		}
		for _, text := range ampContentTexts(data) {
			if text == "" {
				t.Fatal("ampContentTexts returned an empty text")
			}
		}
		uri := string(data)
		got := ampProject(uri, "\x00fallback")
		if got == "\x00fallback" {
			return
		}
		if !strings.HasPrefix(strings.ToLower(uri), "file:") {
			t.Fatalf("ampProject(%q) = %q for a non-file URI", uri, got)
		}
	})
}
