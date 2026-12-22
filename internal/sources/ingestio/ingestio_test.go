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

func TestHasExt(t *testing.T) {
	tests := []struct {
		name string
		path string
		exts []string
		want bool
	}{
		{"empty exts matches anything", "/home/alex/s.any", nil, true},
		{"lowercase match", "/home/alex/s.jsonl", []string{".jsonl"}, true},
		{"uppercase match", "/home/alex/s.JSONL", []string{".jsonl"}, true},
		{"mixed-case compound messages.json", "/home/alex/t1.MESSAGES.JSON", []string{".messages.json"}, true},
		{"mixed-case compound chat history", "/home/alex/.aider.Chat.History.MD", []string{".chat.history.md"}, true},
		{"multiple allowed exts", "/home/alex/s.JSON", []string{".json", ".jsonl"}, true},
		{"empty string ignored in exts", "/home/alex/s.jsonl", []string{"", ".jsonl"}, true},
		{"path shorter than ext", "a", []string{".jsonl"}, false},
		{"non-matching ext", "/home/alex/s.txt", []string{".jsonl"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HasExt(tt.path, tt.exts...); got != tt.want {
				t.Errorf("HasExt(%q, %v) = %v, want %v", tt.path, tt.exts, got, tt.want)
			}
		})
	}
}

func TestIsDriveSegment(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"C:", true},
		{"z:", true},
		{"", false},
		{"C", false},
		{"C:/", false},
		{"::", true},
	}
	for _, tt := range tests {
		if got := IsDriveSegment(tt.in); got != tt.want {
			t.Errorf("IsDriveSegment(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestDecodeURIEscapes(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"/home/alex/repo", "/home/alex/repo"},
		{"/home/alex/my%20repo%2Fsub", "/home/alex/my repo/sub"},
		{"c%3A/work", "c:/work"},
		{"c%3a/work", "c:/work"},
		{"100%", "100%"},
		{"100%2", "100%2"},
		{"100%G0", "100%G0"},
		{"100%0G", "100%0G"},
		{"100% done%20ok", "100% done ok"},
	}
	for _, tt := range tests {
		if got := DecodeURIEscapes(tt.in); got != tt.want {
			t.Errorf("DecodeURIEscapes(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestStripUTF8BOM(t *testing.T) {
	in := []byte("\xef\xbb\xbf{\"ok\":true}")
	got, n := StripUTF8BOM(in)
	if n != 3 || string(got) != `{"ok":true}` {
		t.Fatalf("StripUTF8BOM(bom) = (%q, %d), want (%q, 3)", got, n, `{"ok":true}`)
	}

	raw := []byte("\xef\xbb\xbf{\"seq\":1}\n{\"seq\":2}\n")
	body, removed := StripUTF8BOM(raw)
	firstLen := bytes.IndexByte(body, '\n') + 1
	if removed != 3 || firstLen <= 0 {
		t.Fatalf("StripUTF8BOM(jsonl) = removed=%d firstLen=%d, want 3 and >0", removed, firstLen)
	}
	if tail := raw[removed+firstLen:]; string(tail) != "{\"seq\":2}\n" {
		t.Fatalf("physical tail after BOM offset = %q, want %q", tail, "{\"seq\":2}\n")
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
	if got := CleanWorkspacePath("  /C:  "); got != "C:" {
		t.Errorf("CleanWorkspacePath(bare drive) = %q", got)
	}
	if got := CleanWorkspacePath(`  \C:\work\repo  `); got != `C:\work\repo` {
		t.Errorf("CleanWorkspacePath(drive backslash leading) = %q", got)
	}
	if got := CleanWorkspacePath(`  /C:\work\repo  `); got != `C:\work\repo` {
		t.Errorf("CleanWorkspacePath(drive backslash) = %q", got)
	}
	if got := CleanWorkspacePath("/C:foo/bar"); got != "/C:foo/bar" {
		t.Errorf("CleanWorkspacePath(non-drive prefix) = %q", got)
	}
	if got := CleanWorkspacePath("file:///home/alex/100% ok"); got != "/home/alex/100% ok" {
		t.Errorf("CleanWorkspacePath(invalid escape URI) = %q", got)
	}
	if got := CleanWorkspacePath("   "); got != "" {
		t.Errorf("CleanWorkspacePath(blank) = %q", got)
	}
}

func TestTrimExt(t *testing.T) {
	tests := []struct {
		path string
		ext  string
		want string
	}{
		{"s1.jsonl", ".jsonl", "s1"},
		{"s1.JSONL", ".jsonl", "s1"},
		{"s1.json", ".jsonl", "s1.json"},
		{"s1.jsonl.zst", ".jsonl", "s1.jsonl.zst"},
		{"s1.jsonl", "", "s1.jsonl"},
		{"", ".jsonl", ""},
	}
	for _, tt := range tests {
		if got := TrimExt(tt.path, tt.ext); got != tt.want {
			t.Errorf("TrimExt(%q, %q) = %q, want %q", tt.path, tt.ext, got, tt.want)
		}
	}
}
