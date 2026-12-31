package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDeepSeekLogGenerationIgnoresCase pins #7115: the suffix is the part
// another tool may have rewritten, so session.v4.JSONL.ZSTD is the same log as
// session.v4.jsonl.zstd and keeps its generation. The name itself is dsh's own
// spelling and session.V4.jsonl stays out, as TestDeepSeekLogNameGrammar says.
func TestDeepSeekLogGenerationIgnoresCase(t *testing.T) {
	for _, tc := range []struct {
		name string
		gen  int
		ok   bool
	}{
		{"session.jsonl", 0, true},
		{"session.JSONL", 0, true},
		{filepath.Join("s1", "session.v1.jsonl"), 1, true},
		{filepath.Join("s1", "session.v4.jsonl.ZSTD"), 4, true},
		{filepath.Join("s1", "session.v12.JSONL"), 12, true},
		{filepath.Join("s1", "session.V4.jsonl"), 0, false},
		{"session.EVENTS.JSONL", 0, false},
		{"session.v0.jsonl", 0, false},
		{"session.v.jsonl", 0, false},
	} {
		gen, ok := deepSeekLogGeneration(tc.name)
		if ok != tc.ok || (ok && gen != tc.gen) {
			t.Errorf("deepSeekLogGeneration(%q) = (%d, %v), want (%d, %v)",
				tc.name, gen, ok, tc.gen, tc.ok)
		}
	}
}

// TestReadDeepSeekLogDecodesUppercasedFrames covers the read half of #7115:
// the file is framed whatever its spelling, so its bytes are zstd frames and
// not JSONL. Returning them raw handed the parser compressed data.
func TestReadDeepSeekLogDecodesUppercasedFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.v4.jsonl.ZSTD")
	if !ZstdAvailable() {
		// Without the tool the decoder reports the file as undecodable; what
		// matters is that it is the decoder that answers.
		if err := os.WriteFile(path, []byte("not a zstd frame"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readDeepSeekLog(path); err == nil {
			t.Fatal("readDeepSeekLog handed a framed log back undecoded")
		}
		return
	}
	payload := "{\"type\":\"session\",\"id\":\"s1\"}\n"
	cmd := exec.CommandContext(t.Context(), "zstd", "-q", "-c")
	cmd.Stdin = strings.NewReader(payload)
	frame, err := cmd.Output()
	if err != nil {
		t.Fatalf("zstd compress: %v", err)
	}
	if err = os.WriteFile(path, frame, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readDeepSeekLog(path)
	if err != nil {
		t.Fatalf("readDeepSeekLog: %v", err)
	}
	if string(got) != payload {
		t.Errorf("readDeepSeekLog = %q, want %q", got, payload)
	}
}

// TestAnyZstdFramedSeesUppercasedSuffixes pins the third half of #7115:
// skip.go asks anyZstdFramed whether a listed log is a frame, to decide
// between "install zstd" and "this run produced nothing". An upper-cased
// suffix used to answer no.
func TestAnyZstdFramedSeesUppercasedSuffixes(t *testing.T) {
	for _, tc := range []struct {
		files []string
		want  bool
	}{
		{[]string{"a.jsonl.zstd"}, true},
		{[]string{"a.jsonl.ZSTD"}, true},
		{[]string{"a.jsonl.ZST"}, true},
		{[]string{"a.jsonl", "b.JSONL.ZSTD"}, true},
		{[]string{"a.jsonl", "b.jsonl"}, false},
		{nil, false},
	} {
		if got := anyZstdFramed(tc.files); got != tc.want {
			t.Errorf("anyZstdFramed(%v) = %v, want %v", tc.files, got, tc.want)
		}
	}
}
