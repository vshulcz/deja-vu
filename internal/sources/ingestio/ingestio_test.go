package ingestio

import (
	"bytes"
	"testing"
)

func TestUnderRoot(t *testing.T) {
	tests := []struct {
		name string
		path string
		root string
		exts []string
		want bool
	}{
		{"inside with ext", "/home/alex/.cursor/projects/a/s.jsonl", "/home/alex/.cursor/projects", []string{".jsonl"}, true},
		{"uppercase ext", "/home/alex/.cursor/projects/a/s.JSONL", "/home/alex/.cursor/projects", []string{".jsonl"}, true},
		{"multiple exts", "/home/alex/.gemini/chats/a.JSON", "/home/alex/.gemini/chats", []string{".json", ".jsonl"}, true},
		{"trailing slash root", "/home/alex/.pi/a.jsonl", "/home/alex/.pi/", []string{".jsonl"}, true},
		{"sibling prefix rejected", "/home/alex/.cursor/projects-alt/s.jsonl", "/home/alex/.cursor/projects", []string{".jsonl"}, false},
		{"sibling suffix rejected", "/home/alex/.pi2/s.jsonl", "/home/alex/.pi", []string{".jsonl"}, false},
		{"dotdot escape rejected", "/home/alex/.pi/../.pi2/s.jsonl", "/home/alex/.pi", []string{".jsonl"}, false},
		{"equal path rejected", "/home/alex/.pi", "/home/alex/.pi", nil, false},
		{"no ext filter", "/home/alex/.cursor/User/globalStorage/state.vscdb", "/home/alex/.cursor/User", nil, true},
		{"wrong ext rejected", "/home/alex/.pi/s.json", "/home/alex/.pi", []string{".jsonl"}, false},
		{"empty root", "/home/alex/.pi/s.jsonl", "", []string{".jsonl"}, false},
		{"empty path", "", "/home/alex/.pi", []string{".jsonl"}, false},
		{"windows separator sibling", `C:\Users\alex\.grok2\sessions\updates.jsonl`, `C:\Users\alex\.grok`, []string{".jsonl"}, false},
		{"windows separator inside", `C:\Users\alex\.grok\sessions\updates.jsonl`, `C:\Users\alex\.grok`, []string{".jsonl"}, true},
		{"root slash", "/tmp/a.jsonl", "/", []string{".jsonl"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := UnderRoot(tt.path, tt.root, tt.exts...); got != tt.want {
				t.Errorf("UnderRoot(%q, %q, %v) = %v, want %v", tt.path, tt.root, tt.exts, got, tt.want)
			}
		})
	}
}

func TestStripUTF8BOM(t *testing.T) {
	in := []byte("\xef\xbb\xbf{\"ok\":true}")
	got, n := StripUTF8BOM(in)
	if n != 3 || string(got) != `{"ok":true}` {
		t.Fatalf("StripUTF8BOM(bom) = (%q, %d), want (%q, 3)", got, n, `{"ok":true}`)
	}

	plain := []byte(`{"ok":true}`)
	got, n = StripUTF8BOM(plain)
	if n != 0 || !bytes.Equal(got, plain) {
		t.Fatalf("StripUTF8BOM(plain) = (%q, %d), want (%q, 0)", got, n, plain)
	}

	short := []byte{0xEF, 0xBB}
	got, n = StripUTF8BOM(short)
	if n != 0 || !bytes.Equal(got, short) {
		t.Fatalf("StripUTF8BOM(short) = (%v, %d), want unchanged", got, n)
	}
}

func TestDecodeFileURIAndCleanWorkspacePath(t *testing.T) {
	uris := []struct {
		uri  string
		want string
		ok   bool
	}{
		{"file:///home/alex/repo", "/home/alex/repo", true},
		{"FILE://localhost/home/alex/my%20repo", "/home/alex/my repo", true},
		{"file:///C:/Users/alex/repo", "C:/Users/alex/repo", true},
		{"file:///c%3A/Users/alex/repo", "c:/Users/alex/repo", true},
		{"file://C:/Users/alex/repo", "C:/Users/alex/repo", true},
		{`file://C:\Users\alex\repo\pool.go`, `C:\Users\alex\repo\pool.go`, true},
		{`file:///C:\Users\alex\repo\pool.go`, `C:\Users\alex\repo\pool.go`, true},
		{`file://c%3A\Users\alex\my%20repo`, `c:\Users\alex\my repo`, true},
		{"file://server/share/proj", "//server/share/proj", true},
		{"file:///home/alex/100% done", "/home/alex/100% done", true},
		{"file:///home/alex/repo?x=1#L2", "/home/alex/repo", true},
		{"file:repo", "", false},
		{"file://", "", false},
		{"/home/alex/repo", "", false},
	}
	for _, tt := range uris {
		got, ok := DecodeFileURI(tt.uri)
		if got != tt.want || ok != tt.ok {
			t.Errorf("DecodeFileURI(%q) = (%q, %v), want (%q, %v)", tt.uri, got, ok, tt.want, tt.ok)
		}
	}

	if got := CleanWorkspacePath("  file:///C:/work/my%20repo  "); got != "C:/work/my repo" {
		t.Errorf("CleanWorkspacePath(file URI) = %q", got)
	}
	if got := CleanWorkspacePath("  /C:/work/repo  "); got != "C:/work/repo" {
		t.Errorf("CleanWorkspacePath(drive slash) = %q", got)
	}
	if got := CleanWorkspacePath(`  /C:\work\repo  `); got != `C:\work\repo` {
		t.Errorf("CleanWorkspacePath(drive backslash) = %q", got)
	}
	if got := CleanWorkspacePath("   "); got != "" {
		t.Errorf("CleanWorkspacePath(blank) = %q", got)
	}
}
