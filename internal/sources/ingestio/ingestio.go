// Package ingestio provides bounded streaming readers and cross-platform path
// helpers for transcript ingestion.
package ingestio

import (
	"bytes"
	"path/filepath"
	"strings"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// UnderRoot reports whether path lies strictly inside root (never matching a
// sibling prefix like root+"-alt") and, when exts are given, ends with one of
// those extensions ignoring ASCII case. It performs no filesystem syscalls.
func UnderRoot(path, root string, exts ...string) bool {
	if path == "" || root == "" {
		return false
	}
	p := filepath.Clean(path)
	r := strings.TrimRight(filepath.Clean(root), `/\`)
	if r == "" {
		if len(p) == 0 || (p[0] != '/' && p[0] != '\\') {
			return false
		}
	} else {
		if len(p) <= len(r) || !strings.HasPrefix(p, r) {
			return false
		}
		if p[len(r)] != '/' && p[len(r)] != '\\' {
			return false
		}
	}
	return HasExt(p, exts...)
}

// HasExt reports whether path ends with any of exts, ignoring ASCII case.
// When exts is empty it returns true.
func HasExt(path string, exts ...string) bool {
	if len(exts) == 0 {
		return true
	}
	for _, ext := range exts {
		if ext != "" && len(path) >= len(ext) && strings.EqualFold(path[len(path)-len(ext):], ext) {
			return true
		}
	}
	return false
}

// TrimExt removes ext from the end of path, ignoring ASCII case, and returns
// path unchanged when it ends in anything else.
func TrimExt(path, ext string) string {
	if ext != "" && HasExt(path, ext) {
		return path[:len(path)-len(ext)]
	}
	return path
}

// StripUTF8BOM removes a leading UTF-8 byte order mark and returns the sliced
// bytes together with the number of bytes removed (0 or 3) so offset-based
// JSONL readers can preserve physical file offsets.
func StripUTF8BOM(b []byte) ([]byte, int) {
	if bytes.HasPrefix(b, utf8BOM) {
		return b[len(utf8BOM):], len(utf8BOM)
	}
	return b, 0
}

// IsDriveSegment reports whether s has the two-byte Windows drive shape "C:".
func IsDriveSegment(s string) bool {
	return len(s) == 2 && s[1] == ':'
}

// DecodeFileURI converts a file:// URI (RFC 8089) to a path with percent
// escapes decoded. The scheme is matched in any case, a localhost authority is
// dropped, a slash before a Windows drive is removed (file:///C:/repo ->
// C:/repo), and a UNC share keeps its host (//server/share/repo). An invalid
// % sequence is preserved literally. ok is false for non-file URIs.
func DecodeFileURI(uri string) (string, bool) {
	if len(uri) < len("file:") || !strings.EqualFold(uri[:len("file:")], "file:") {
		return "", false
	}
	rest := uri[len("file:"):]
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	host := ""
	if strings.HasPrefix(rest, "//") {
		rest = rest[2:]
		i := strings.IndexAny(rest, "/\\")
		if i < 0 {
			i = len(rest)
		}
		host, rest = rest[:i], rest[i:]
	}
	if !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "\\") && (host == "" || rest != "") {
		return "", false
	}
	host = DecodeURIEscapes(host)
	p := DecodeURIEscapes(rest)
	switch {
	case IsDriveSegment(host):
		p = host + p
	case host != "" && !strings.EqualFold(host, "localhost"):
		return "//" + host + p, true
	case len(p) >= 3 && (p[0] == '/' || p[0] == '\\') && IsDriveSegment(p[1:3]) && (len(p) == 3 || p[3] == '/' || p[3] == '\\'):
		p = p[1:]
	}
	if p == "" {
		return "", false
	}
	return p, true
}

// DecodeURIEscapes decodes valid %XX sequences in s and leaves any other '%'
// byte intact so paths such as "100% done" survive.
func DecodeURIEscapes(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHexDigit(s[i+1]) && isHexDigit(s[i+2]) {
			b.WriteByte(unhexDigit(s[i+1])<<4 | unhexDigit(s[i+2]))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// CleanWorkspacePath trims whitespace, decodes a file:// URI when present, and
// drops a stray leading slash before a Windows drive segment (/C:/work ->
// C:/work) without touching the filesystem.
func CleanWorkspacePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if decoded, ok := DecodeFileURI(p); ok {
		return decoded
	}
	if len(p) >= 3 && (p[0] == '/' || p[0] == '\\') && IsDriveSegment(p[1:3]) && (len(p) == 3 || p[3] == '/' || p[3] == '\\') {
		return p[1:]
	}
	return p
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhexDigit(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}
