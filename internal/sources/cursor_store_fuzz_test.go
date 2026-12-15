package sources

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A call with no arguments keys the same whether the store left args out (nil)
// or the transcript wrote `{}`.
func TestCursorCallKeyTreatsMissingAndEmptyArgsAlike(t *testing.T) {
	if cursorCallKey("ReadLints", nil) != cursorCallKey("ReadLints", map[string]any{}) {
		t.Fatal("nil and empty args key differently")
	}
	if cursorCallKey("ReadLints", nil) == cursorCallKey("ReadLints", map[string]any{"paths": nil}) {
		t.Fatal("an args map with a key keys as no args")
	}
	if cursorCallKey("ReadLints", nil) == cursorCallKey("Glob", nil) {
		t.Fatal("two tools with no args share a key")
	}
	rs := &cursorToolResults{calls: []cursorToolResult{{key: cursorCallKey("ReadLints", nil), text: "no lints"}}}
	if out, ok := rs.take("ReadLints", map[string]any{}); !ok || out != "no lints" {
		t.Fatalf("take = %q, %v; want the store result", out, ok)
	}
}

// The same pairing through a chat store: the store's tool-call has no args
// field, the transcript's tool_use has `"input":{}`, and the result still
// reaches the session.
func TestCursorStorePairsAZeroArgumentCall(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "")
	home := t.TempDir()
	t.Setenv("DEJA_CURSOR_CLI_ROOT", home)
	id := "0e7a7c1e-5b1d-4d4e-8f0a-3c2b1a0f9e8d"
	chat := filepath.Join(home, "chats", "wshash", id)
	if err := os.MkdirAll(chat, 0o755); err != nil {
		t.Fatal(err)
	}
	seedCursorStore(t, filepath.Join(chat, "store.db"), []string{
		`{"role":"assistant","content":[{"type":"tool-call","toolCallId":"c1","toolName":"ReadLints"}]}`,
		`{"role":"tool","content":[{"type":"tool-result","toolCallId":"c1","toolName":"ReadLints","result":"zeroargneedle: no linter errors"}]}`,
	})
	tdir := filepath.Join(home, "projects", "Users-me-work", "agent-transcripts", id)
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(tdir, id+".jsonl")
	lines := `{"role":"user","message":{"content":[{"type":"text","text":"lint it"}]}}
{"role":"assistant","message":{"content":[{"type":"tool_use","name":"ReadLints","input":{}}]}}
`
	if err := os.WriteFile(p, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseCursorTranscript(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse: %v %#v", err, ss)
	}
	for _, m := range ss[0].Messages {
		if m.Role == RoleToolOutput && m.Text == "zeroargneedle: no linter errors" {
			return
		}
	}
	t.Fatalf("the zero-argument call's result is missing: %#v", ss[0].Messages)
}

// Cursor's trailer lines go whether or not the output sat in a fence, and an
// empty output is empty.
func TestCursorShellOutputDropsUnfencedTrailers(t *testing.T) {
	const trailer = "\n\nCommand completed in 420 ms.\n\nShell state (cwd, env vars) persists for subsequent calls."
	for _, c := range []struct{ in, want string }{
		{"Exit code: 0\n\nCommand output:\n\nhi" + trailer, "hi"},
		{"Exit code: 0\n\nCommand output:\n\n" + trailer, ""},
		{"Exit code: 0\n\nCommand output:" + trailer, ""},
		{"Exit code: 0" + trailer, ""},
		{"Exit code: 1\n\nCommand output:\n\nline one\nline two\n\nCommand completed in 3 ms.", "line one\nline two"},
		{"Exit code: 0\n\nCommand output:\n\nhi\n\nShell state (cwd, env vars) persists for subsequent calls.", "hi"},
		{"Exit code: 0\n\nCommand output:\n\nhi\n\nCommand completed in 1.5 s.", "hi"},
		// Fenced output is cut as before.
		{"Exit code: 0\n\nCommand output:\n\n```\nhi\n```" + trailer, "hi"},
		{"Exit code: 0\n\nCommand output:\n\n```\n```" + trailer, ""},
		// The words inside the output, or not at the end, stay.
		{"Exit code: 0\n\nCommand output:\n\n```\nCommand completed in 3 ms.\n```" + trailer, "Command completed in 3 ms."},
		{"Exit code: 0\n\nCommand output:\n\nCommand completed in 3 ms. and more", "Command completed in 3 ms. and more"},
		{"plain text", "plain text"},
	} {
		if got := cursorShellOutput(c.in); got != c.want {
			t.Errorf("cursorShellOutput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The tenth byte of a varint carries bit 63 only; anything larger overflows
// uint64 and the varint is rejected, as is an eleventh byte.
func TestProtoVarintRejectsOverflow(t *testing.T) {
	nine := bytes.Repeat([]byte{0xff}, 9)
	cases := []struct {
		in   []byte
		v    uint64
		n    int
		name string
	}{
		{[]byte{0x00}, 0, 1, "zero"},
		{[]byte{0x96, 0x01}, 150, 2, "150"},
		{append(append([]byte{}, nine...), 0x01), ^uint64(0), 10, "max uint64"},
		{append(append([]byte{}, nine...), 0x00), 1<<63 - 1, 10, "ten bytes, last zero"},
		{append(append([]byte{}, nine...), 0x02), 0, 0, "tenth byte 2 overflows"},
		{append(append([]byte{}, nine...), 0x7f), 0, 0, "tenth byte 0x7f overflows"},
		{append(append([]byte{}, nine...), 0x81, 0x00), 0, 0, "eleven bytes"},
		{[]byte{0x80}, 0, 0, "truncated"},
		{nil, 0, 0, "empty"},
	}
	for _, c := range cases {
		if v, n := protoVarint(c.in); v != c.v || n != c.n {
			t.Errorf("%s: protoVarint(%x) = %d, %d; want %d, %d", c.name, c.in, v, n, c.v, c.n)
		}
	}
	// A length whose tenth byte overflowed to zero read as an empty field,
	// and the walk went on into the bytes after it as if they were fields.
	// It now stops at the malformed length.
	root := append([]byte{0x0a}, bytes.Repeat([]byte{0x80}, 9)...)
	root = append(root, 0x02, 0x0a, 32)
	root = append(root, bytes.Repeat([]byte{0xab}, 32)...)
	if ids := protoChildIDs(root); len(ids) != 0 {
		t.Fatalf("protoChildIDs read %v from an overflowing length", ids)
	}
}

// appendVarint is the encoder protoVarint reads.
func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func FuzzProtoChildIDs(f *testing.F) {
	id := bytes.Repeat([]byte{0x11}, 32)
	f.Add(append([]byte{0x0a, 32}, id...))
	f.Add(append(append([]byte{0x0a, 32}, id...), 0x12, 3, 'a', 'b', 'c'))
	f.Add(append(append([]byte{0x0a}, bytes.Repeat([]byte{0xff}, 9)...), 0x02))
	f.Add([]byte{0x09, 1, 2, 3, 4, 5, 6, 7, 8, 0x0d, 1, 2, 3, 4})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, id := range protoChildIDs(b) {
			if len(id) != 64 {
				t.Fatalf("child id %q is not 32 bytes of hex", id)
			}
		}
		v, n := protoVarint(b)
		if n < 0 || n > 10 || n > len(b) {
			t.Fatalf("protoVarint consumed %d of %d bytes", n, len(b))
		}
		if n == 0 {
			if v != 0 {
				t.Fatalf("protoVarint rejected the input but returned %d", v)
			}
			return
		}
		// A varint read back re-encodes to the shortest form; the bytes it
		// came from decode to the same value.
		enc := appendVarint(nil, v)
		if v2, n2 := protoVarint(enc); v2 != v || n2 != len(enc) {
			t.Fatalf("round trip of %d: got %d, %d", v, v2, n2)
		}
	})
}

func FuzzCursorShellOutput(f *testing.F) {
	f.Add("Exit code: 0\n\nCommand output:\n\n```\nhi\n```\n\nCommand completed in 420 ms.\n\nShell state (cwd, env vars) persists for subsequent calls.")
	f.Add("Exit code: 0\n\nCommand output:\n\nhi\n\nCommand completed in 3 ms.")
	f.Add("Exit code: 1\n\nCommand output:\n\n\n\nShell state (cwd, env vars) persists for subsequent calls.")
	f.Add("Exit code: 2\n\nno such file")
	f.Add("````\nprinted ```fence```\n````")
	f.Fuzz(func(t *testing.T, in string) {
		out := cursorShellOutput(in)
		if out != strings.TrimSpace(out) {
			t.Fatalf("cursorShellOutput(%q) = %q, not trimmed", in, out)
		}
		if len(out) > len(in) {
			t.Fatalf("cursorShellOutput(%q) = %q grew", in, out)
		}
		// Without a fence nothing protects a trailer line, so none is left.
		if !strings.Contains(in, "`") && cursorShellTrailer.MatchString(out) {
			t.Fatalf("cursorShellOutput(%q) = %q still ends in a trailer", in, out)
		}
	})
}
