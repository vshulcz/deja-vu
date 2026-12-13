package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gooseHeaderDiff(header string) string {
	return "--- " + header + "\n+++ " + header + "\n@@ -1 +1 @@\n-x := 1\n+x := 2\n"
}

// A directory callPath written with a trailing separator resolves the diff's
// headers the way the same path without it does, with no doubled separator and
// with the shared leading directories still taken off the base (#6624).
func TestGooseTextEditorDiffTrailingSeparator(t *testing.T) {
	for _, tc := range []struct{ name, call, header, want string }{
		{"slash", "src/", "b/app.go", "src/app.go"},
		{"backslash", `src\`, "b/app.go", `src\app.go`},
		{"absolute slash", "/w/proj/src/", "b/app.go", "/w/proj/src/app.go"},
		{"windows", `C:\repo\src\`, "b/app.go", `C:\repo\src\app.go`},
		{"windows nested header", `C:\repo\src\`, "b/pkg/app.go", `C:\repo\src\pkg\app.go`},
		{"many slashes", "/w/proj/src///", "b/app.go", "/w/proj/src/app.go"},
		{"root", "/", "b/app.go", "/app.go"},
		{"root many", "///", "b/app.go", "/app.go"},
		{"drive root", `C:\`, "b/app.go", `C:\app.go`},
		{"shared suffix slash", "/w/proj/src/", "b/src/app.go", "/w/proj/src/app.go"},
		{"shared suffix two dirs", "/w/proj/internal/sources/", "b/internal/sources/app.go", "/w/proj/internal/sources/app.go"},
		{"shared suffix windows", `C:\repo\src\`, "b/src/app.go", `C:\repo\src\app.go`},
		{"shared suffix relative", "src/", "b/src/app.go", "src/app.go"},
		{"dotted directory", "/w/pkg.v2/", "b/app.go", "/w/pkg.v2/app.go"},
		{"absolute header", "/w/src/", "/abs/other.go", "/abs/other.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, _, _ := gooseTextEditorDiff(tc.call, gooseHeaderDiff(tc.header))
			if len(files) != 1 || files[0] != tc.want {
				t.Errorf("%s with %s: files %q, want %q", tc.call, tc.header, files, tc.want)
			}
		})
	}
}

// A trailing separator marks a directory even when the last element is the
// base name of a diff header; only a call path without one is taken for that
// file. Without the guard "/w/proj/src/" would read as the file "src" and the
// header would land beside it instead of under it.
func TestGooseTextEditorDiffTrailingSeparatorBeatsHeaderName(t *testing.T) {
	diff := gooseHeaderDiff("b/x/src")
	if files, _, _ := gooseTextEditorDiff("/w/proj/src/", diff); len(files) != 1 || files[0] != "/w/proj/src/x/src" {
		t.Errorf("with separator: files %q, want /w/proj/src/x/src", files)
	}
	if files, _, _ := gooseTextEditorDiff("/w/proj/src", diff); len(files) != 1 || files[0] != "/w/proj/x/src" {
		t.Errorf("without separator: files %q, want /w/proj/x/src", files)
	}
}

// A trailing separator changes nothing about where the files land.
func TestGooseTextEditorDiffTrailingSeparatorMatchesBare(t *testing.T) {
	for _, call := range []string{"/w/proj/src", "src", `C:\repo\src`, "/w/proj"} {
		for _, header := range []string{"b/app.go", "b/src/app.go", "b/pkg/app.go"} {
			diff := gooseHeaderDiff(header)
			want, _, _ := gooseTextEditorDiff(call, diff)
			// The tail is the path's own separator, which picks the one the
			// result is joined with.
			tail := "/"
			if strings.Contains(call, `\`) {
				tail = `\`
			}
			got, _, _ := gooseTextEditorDiff(call+tail, diff)
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("%q with %s: %q, want %q", call+tail, header, got, want)
			}
		}
	}
}

// File callPaths keep resolving as before the trailing-separator fix (#6624).
func TestGooseTextEditorDiffFileCallPathUnchanged(t *testing.T) {
	for _, tc := range []struct{ call, header, want string }{
		{"/w/proj/retry.go", "b/retry.go", "/w/proj/retry.go"},
		{"/w/proj/src/retry.go", "b/src/retry.go", "/w/proj/src/retry.go"},
		{`C:\w\proj\src\retry.go`, "b/src/retry.go", `C:\w\proj\src\retry.go`},
		{"/w/proj/src", "b/src/a.go", "/w/proj/src/a.go"},
		{"main.go", "b/util.go", "util.go"},
		{"/w/proj/retry.go", "/abs/other.go", "/abs/other.go"},
		{"", "b/a.go", "a.go"},
	} {
		if files, _, _ := gooseTextEditorDiff(tc.call, gooseHeaderDiff(tc.header)); len(files) != 1 || files[0] != tc.want {
			t.Errorf("%q with %s: files %q, want %q", tc.call, tc.header, files, tc.want)
		}
	}
}

// Resolved paths gain no doubled separator the call and the diff did not
// already carry, and no input panics.
func FuzzGooseTextEditorDiff(f *testing.F) {
	for _, call := range []string{
		"", "/", "///", "src/", `src\`, "/w/proj/src/", "/w/proj/src", "/w/proj/src/retry.go",
		`C:\repo\src\`, `C:\repo\src\app.go`, `C:\`, "main.go", "pkg.v2/", "a\nb/", "./", "../",
	} {
		for _, header := range []string{"b/app.go", "b/src/app.go", "b/pkg/app.go", "/abs/o.go", "/dev/null", "b/", ""} {
			f.Add(call, gooseHeaderDiff(header))
		}
	}
	f.Add("/w/proj/", "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old a\n+new a\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-old b\n+new b\n")
	f.Fuzz(func(t *testing.T, call, diff string) {
		files, _, _ := gooseTextEditorDiff(call, diff)
		inCall := slashed(call)
		if !strings.HasSuffix(inCall, "/") || strings.Contains(strings.TrimRight(inCall, "/"), "//") ||
			strings.Contains(slashed(diff), "//") || strings.ContainsAny(call, "\n\r") {
			return
		}
		for _, p := range files {
			if strings.Contains(slashed(p), "//") {
				t.Fatalf("call %q diff %q resolved to %q", call, diff, p)
			}
		}
	})
}

// A goose session file of any bytes parses without panicking, and what it
// returns is a goose session with messages.
func FuzzParseGooseJSONL(f *testing.F) {
	for _, seed := range []string{
		"",
		`{"id":"20250101_1","working_dir":"/w/proj","description":"fix"}` + "\n" +
			`{"role":"user","created":1735689600,"content":[{"type":"text","text":"why does the retry loop spin"}]}` + "\n" +
			`{"role":"assistant","created":1735689601,"content":[{"type":"text","text":"the backoff never grows"}]}` + "\n",
		`{"role":"assistant","content":[{"type":"toolRequest","id":"t1","toolCall":{"status":"success","value":{"name":"developer__text_editor","arguments":{"command":"str_replace","path":"/w/proj/src/","diff":"--- a/app.go\n+++ b/app.go\n@@ -1 +1 @@\n-x := 1\n+x := 2\n"}}}}]}` + "\n",
		`{"role":"assistant","content":[{"type":"toolRequest","id":"t2","toolCall":{"status":"success","value":{"name":"developer__text_editor","arguments":{"command":"str_replace","path":"C:\\repo\\src\\","diff":"--- a/src/app.go\n+++ b/src/app.go\n@@ -1 +1 @@\n-x := 1\n+x := 2\n"}}}}]}` + "\n",
		`{"role":"user","content":[{"type":"toolResponse","id":"t1","toolResult":{"status":"success","value":{"content":[{"type":"text","text":"ok"}],"isError":false}}}]}` + "\n",
		`{"role":"user","content":"plain string"}` + "\n{not json\n[]\nnull\n",
	} {
		f.Add(seed)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data string) {
		path := filepath.Join(dir, "fuzz.jsonl")
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		sessions, _ := ParseGooseFile(path)
		for _, s := range sessions {
			if s.Harness != "goose" || len(s.Messages) == 0 {
				t.Fatalf("session %+v", s)
			}
		}
	})
}
