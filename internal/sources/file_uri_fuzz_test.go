package sources

import (
	"strings"
	"testing"
)

func TestFileURIPath(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want string
		ok   bool
	}{
		{"posix path", "file:///home/alex/repo", "/home/alex/repo", true},
		{"single slash", "file:/home/alex/repo", "/home/alex/repo", true},
		{"uppercase scheme", "FILE:///home/alex/repo", "/home/alex/repo", true},
		{"mixed case scheme", "File:///home/alex/repo", "/home/alex/repo", true},
		{"localhost authority", "file://localhost/home/alex/repo", "/home/alex/repo", true},
		{"uppercase localhost", "file://LOCALHOST/home/alex/repo", "/home/alex/repo", true},
		{"windows drive", "file:///C:/Users/alex/repo", "C:/Users/alex/repo", true},
		{"windows drive lowercase", "file:///c:/Users/alex/repo", "c:/Users/alex/repo", true},
		{"windows drive root", "file:///C:", "C:", true},
		{"encoded drive colon", "file:///c%3A/Users/alex/repo", "c:/Users/alex/repo", true},
		{"windows drive on localhost", "file://localhost/C:/Users/alex/repo", "C:/Users/alex/repo", true},
		{"drive in authority", "file://C:/Users/alex/repo", "C:/Users/alex/repo", true},
		{"unc share", "file://server/share/proj", "//server/share/proj", true},
		{"unc share bare", "file://server", "//server", true},
		{"encoded space", "file:///home/alex/my%20repo", "/home/alex/my repo", true},
		{"encoded unicode", "file:///home/alex/%E9%A1%B9%E7%9B%AE", "/home/alex/项目", true},
		{"literal percent", "file:///home/alex/100%25%20done", "/home/alex/100% done", true},
		{"unescaped literal percent", "file:///home/alex/100% done", "/home/alex/100% done", true},
		{"trailing percent", "file:///home/alex/repo%", "/home/alex/repo%", true},
		{"query and fragment dropped", "file:///home/alex/repo?x=1#L2", "/home/alex/repo", true},
		{"drive-like folder kept", "file:///C:x/repo", "/C:x/repo", true},
		{"not a file uri", "/home/alex/repo", "", false},
		{"other scheme", "vscode-remote://ssh/home/alex", "", false},
		{"relative opaque", "file:repo", "", false},
		{"empty path", "file://", "", false},
		{"localhost only", "file://localhost", "", false},
		{"empty", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := fileURIPath(tt.uri)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("fileURIPath(%q) = %q, %v; want %q, %v", tt.uri, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestFileURIPathCallSites(t *testing.T) {
	tests := []struct {
		arg  string
		want string
	}{
		{"file:///C:/Users/alex/my%20repo/main.go", "C:/Users/alex/my repo/main.go"},
		{"file://localhost/home/alex/repo/main.go", "/home/alex/repo/main.go"},
		{"FILE:///home/alex/repo/main.go", "/home/alex/repo/main.go"},
		{"/home/alex/my%20repo/main.go", "/home/alex/my repo/main.go"},
		{"/home/alex/repo/main.go", "/home/alex/repo/main.go"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := antigravityArgPath(tt.arg); got != tt.want {
			t.Errorf("antigravityArgPath(%q) = %q, want %q", tt.arg, got, tt.want)
		}
	}
}

func FuzzFileURIPath(f *testing.F) {
	for _, seed := range []string{
		"file:///home/alex/repo",
		"FILE://localhost/home/alex/repo",
		"file:///C:/Users/alex/repo",
		"file://server/share/proj",
		"file:///home/alex/my%20repo",
		"file:///home/alex/100% done",
		"file://C:/x",
		"file:",
		"file://",
		"/home/alex/repo",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, uri string) {
		p, ok := fileURIPath(uri)
		if !ok {
			if p != "" {
				t.Fatalf("fileURIPath(%q) = %q with ok false", uri, p)
			}
			return
		}
		if p == "" {
			t.Fatalf("fileURIPath(%q) is empty with ok true", uri)
		}
		if len(uri) < 5 || !strings.EqualFold(uri[:5], "file:") {
			t.Fatalf("fileURIPath(%q) accepted a non-file URI", uri)
		}
		if len(p) >= 3 && p[0] == '/' && p[1] != '/' && isDriveSegment(p[1:3]) && (len(p) == 3 || p[3] == '/') {
			t.Fatalf("fileURIPath(%q) = %q keeps the slash before a drive", uri, p)
		}
		if !strings.HasPrefix(p, "/") && !isDriveSegment(p[:min(2, len(p))]) {
			t.Fatalf("fileURIPath(%q) = %q is neither rooted nor on a drive", uri, p)
		}
	})
}
