package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCommandCodeSession(tb testing.TB, body string) string {
	tb.Helper()
	p := filepath.Join(tb.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		tb.Fatal(err)
	}
	return p
}

// A sibling folder that shares the root's prefix is not under it; a path is
// compared cleaned, so a dot-dot that lands back inside the root still is.
func TestCommandCodeUnderRootNeedsADirectoryBoundary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "projects")
	t.Setenv("DEJA_COMMANDCODE_ROOT", root)
	cases := map[string]bool{
		filepath.Join(root, "proj", "s.jsonl"):                 true,
		filepath.Join(root, "s.jsonl"):                         true,
		filepath.Join(base, "projects-old", "proj", "s.jsonl"): false,
		filepath.Join(base, "projectsX", "s.jsonl"):            false,
		root + "-old" + string(filepath.Separator) + "s.jsonl": false,
		filepath.Join(root, "proj", "s.checkpoints.jsonl"):     false,
		filepath.Join(root, "proj", "s.prompts.jsonl"):         false,
		root: false,
		root + string(filepath.Separator) + ".." + string(filepath.Separator) + "projects" + string(filepath.Separator) + "s.jsonl": true,
		filepath.Join(root, "proj", "..", "..", "other", "s.jsonl"):                                                                 false,
		"s.jsonl": false,
	}
	for p, want := range cases {
		if got := CommandCodeUnderRoot(p); got != want {
			t.Errorf("CommandCodeUnderRoot(%q) = %v, want %v", p, got, want)
		}
	}

	// A root given with a trailing separator claims the same paths.
	t.Setenv("DEJA_COMMANDCODE_ROOT", root+string(filepath.Separator))
	if !CommandCodeUnderRoot(filepath.Join(root, "proj", "s.jsonl")) {
		t.Error("a root with a trailing separator lost its own transcripts")
	}
	if CommandCodeUnderRoot(filepath.Join(base, "projects-old", "s.jsonl")) {
		t.Error("a root with a trailing separator claimed a sibling")
	}
}

// A header saved with a UTF-8 BOM still names the session's directory.
func TestCommandCodeSessionDirSkipsABOM(t *testing.T) {
	const header = `{"type":"session","version":3,"id":"s1","cwd":"/private/tmp/proj-cc"}` + "\n"
	for name, body := range map[string]string{
		"plain": header,
		"bom":   "\xef\xbb\xbf" + header,
	} {
		if got := CommandCodeSessionDir(writeCommandCodeSession(t, body)); got != "/private/tmp/proj-cc" {
			t.Errorf("%s: CommandCodeSessionDir = %q, want /private/tmp/proj-cc", name, got)
		}
	}
	// Only the first line can open with a BOM: one later in the file is not
	// a record, and the next line's cwd is read.
	body := `{"type":"session","id":"s1"}` + "\n" +
		"\xef\xbb\xbf" + `{"cwd":"/later/bom"}` + "\n" +
		`{"cwd":"/work/app"}` + "\n"
	if got := CommandCodeSessionDir(writeCommandCodeSession(t, body)); got != "/work/app" {
		t.Errorf("BOM on a later line: CommandCodeSessionDir = %q, want /work/app", got)
	}
}

// A store synced from Windows keeps a drive or UNC cwd; it is absolute on
// every host. A relative or drive-relative cwd is still not a directory.
func TestCommandCodeSessionDirReadsWindowsCWD(t *testing.T) {
	cases := map[string]string{
		`C:\\Users\\alex\\proj`:   `C:\Users\alex\proj`,
		`C:/Users/alex/proj`:      `C:/Users/alex/proj`,
		`d:\\work`:                `d:\work`,
		`\\\\server\\share\\proj`: `\\server\share\proj`,
		`/tmp/proj`:               `/tmp/proj`,
		`proj`:                    "",
		`C:proj`:                  "",
		``:                        "",
	}
	for cwd, want := range cases {
		body := `{"type":"session","version":3,"id":"s1","cwd":"` + cwd + `"}` + "\n"
		if got := CommandCodeSessionDir(writeCommandCodeSession(t, body)); got != want {
			t.Errorf("cwd %s: CommandCodeSessionDir = %q, want %q", cwd, got, want)
		}
	}
}

func FuzzParseCommandCode(f *testing.F) {
	f.Add([]byte(commandCodeV3))
	f.Add([]byte("\xef\xbb\xbf" + commandCodeV3))
	f.Add([]byte(`{"type":"session","version":3,"id":"s1","cwd":"C:\\Users\\a\\p"}` + "\n"))
	f.Add([]byte(`{"type":"session","version":3,"id":"s1","cwd":"\\\\srv\\share\\p"}` + "\n"))
	f.Add([]byte(`{"cwd":"relative"}` + "\n" + `{"cwd":"/abs"}`))
	f.Add([]byte("projects-old/s.jsonl"))
	f.Fuzz(func(t *testing.T, data []byte) {
		base := t.TempDir()
		root := filepath.Join(base, "projects")
		t.Setenv("DEJA_COMMANDCODE_ROOT", root)
		dir := filepath.Join(root, "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "s.jsonl")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if !CommandCodeUnderRoot(p) {
			t.Fatalf("CommandCodeUnderRoot(%q) = false for a transcript in the root", p)
		}
		_, _ = ParseCommandCodeFile(p)
		if cwd := CommandCodeSessionDir(p); cwd != "" && !isAbsolutePath(cwd) {
			t.Fatalf("CommandCodeSessionDir = %q, not an absolute path", cwd)
		}

		// The input as a path: claimed only when it sits inside the root.
		in := string(data)
		if strings.ContainsRune(in, 0) {
			return
		}
		claimed := CommandCodeUnderRoot(in)
		inside := strings.HasPrefix(filepath.Clean(in), filepath.Clean(root)+string(filepath.Separator))
		if claimed && !inside {
			t.Fatalf("CommandCodeUnderRoot(%q) claimed a path outside %q", in, root)
		}
		sibling := filepath.Join(base, "projects-old", filepath.Base(in))
		if CommandCodeUnderRoot(sibling) {
			t.Fatalf("CommandCodeUnderRoot(%q) claimed a sibling folder", sibling)
		}
	})
}
