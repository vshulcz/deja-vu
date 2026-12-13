package hookengine

import (
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

var cleanFilePathURICases = []struct {
	name, in, want string
}{
	{"posix path", "/Users/alex/repo/a.go", "/Users/alex/repo/a.go"},
	{"windows path", `C:\Users\alex\repo\a.go`, `C:\Users\alex\repo\a.go`},
	{"empty", "", ""},
	{"quoted file uri with an encoded space", `"file:///tmp/my%20repo/app.go"`, "/tmp/my repo/app.go"},
	{"single quotes and outer spaces", "  'file:///tmp/a.go'  ", "/tmp/a.go"},
	{"uppercase scheme", "FILE:///tmp/a.go", "/tmp/a.go"},
	{"mixed-case scheme", "File:///tmp/a.go", "/tmp/a.go"},
	{"localhost authority", "file://localhost/Users/alex/repo/a.go", "/Users/alex/repo/a.go"},
	{"uppercase localhost", "file://LOCALHOST/tmp/a.go", "/tmp/a.go"},
	{"localhost with no path", "file://localhost", ""},
	{"localhost root", "file://localhost/", "/"},
	{"scheme alone", "file://", ""},
	{"scheme alone in quotes", `"file://"`, ""},
	{"root", "file:///", "/"},
	{"windows drive", "file:///C:/Users/alex/repo/a.go", "C:/Users/alex/repo/a.go"},
	{"lowercase drive", "file:///c:/x/a.go", "c:/x/a.go"},
	{"bare drive", "file:///C:", "C:"},
	{"drive after localhost", "file://localhost/C:/x/a.go", "C:/x/a.go"},
	{"drive with backslashes", `file:///C:\x\a.go`, `C:\x\a.go`},
	{"drive in the authority slot", "file://C:/Users/alex/a.go", "C:/Users/alex/a.go"},
	{"encoded drive colon", "file:///C%3A/x/a.go", "C:/x/a.go"},
	{"unc share", "file://server/share/repo/a.go", "//server/share/repo/a.go"},
	{"unc share with no path", "file://server", "//server"},
	{"unc share in the four-slash form", "file:////server/share/a.go", "//server/share/a.go"},
	{"literal percent next to an escape", "file:///tmp/100%/my%20repo/a.go", "/tmp/100%/my repo/a.go"},
	{"truncated escape", "file:///tmp/a%2", "/tmp/a%2"},
	{"non-hex escape", "file:///tmp/a%zz", "/tmp/a%zz"},
	{"utf-8 escapes", "file:///tmp/%E2%82%AC", "/tmp/\u20ac"},
	{"not a drive: two letters", "file:///Cx/a.go", "/Cx/a.go"},
	{"not a drive: digit", "file:///1:/a.go", "/1:/a.go"},
	{"not a drive: colon without separator", "file:///C:x", "/C:x"},
	{"other scheme", "filex:///tmp/a.go", "filex:///tmp/a.go"},
}

func TestCleanFilePathURI(t *testing.T) {
	for _, tc := range cleanFilePathURICases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanFilePath(tc.in); got != tc.want {
				t.Errorf("CleanFilePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCleanFilePathURIReachesFirstNonScratchPath(t *testing.T) {
	got := FirstNonScratchPath("", "file:///C:/Users/alex/repo/a.go")
	if got != "C:/Users/alex/repo/a.go" {
		t.Fatalf("FirstNonScratchPath = %q", got)
	}
	// An empty URI is skipped, so the next candidate is used.
	got = FirstNonScratchPath("file://", "file://localhost", "/srv/repo/a.go")
	if got != "/srv/repo/a.go" {
		t.Fatalf("FirstNonScratchPath with empty URIs = %q", got)
	}
}

func FuzzCleanFilePathURI(f *testing.F) {
	for _, tc := range cleanFilePathURICases {
		f.Add(tc.in)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := CleanFilePath(s)
		if got != strings.TrimSpace(got) {
			t.Fatalf("CleanFilePath(%q) = %q, has surrounding spaces", s, got)
		}

		// A path with no "%" survives a file:/// round trip unchanged, and
		// so does any path after escaping, except that a drive letter
		// loses its root slash.
		p := "/" + strings.TrimLeft(strings.TrimSpace(s), "/")
		if p != strings.TrimSpace(p) || !utf8.ValidString(p) {
			return
		}
		want := p
		if hasDriveAfterSlash(p) {
			want = p[1:]
		}
		escaped := (&url.URL{Path: p}).EscapedPath()
		if got := CleanFilePath("file://" + escaped); got != want {
			t.Fatalf("escaped round trip of %q via %q = %q, want %q", p, escaped, got, want)
		}
		if !strings.Contains(p, "%") {
			if got := CleanFilePath("file://" + p); got != want {
				t.Fatalf("raw round trip of %q = %q, want %q", p, got, want)
			}
		}
	})
}
