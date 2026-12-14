package sources

import (
	"reflect"
	"strings"
	"testing"
)

// A Roo diff sent with CRLF line endings is the same edit as with LF: Roo
// splits a block on /\r?\n/. The markers already allowed for the \r, but the
// lines between them kept it, so every line of a replaced span ended in one.
// Cline's replace_in_file keeps it, as Cline does
// (TestClineDiffMarkersAsClineReadsThem).
func TestRooDiffCRLFRecordsTheSameEdit(t *testing.T) {
	const diff = "<<<<<<< SEARCH\n:start_line:42\n-------\n\tfor i := 0; i < attempts; i++ {\n\t\ttime.Sleep(delay)\n=======\n\tfor i := 0; i <= attempts; i++ {\n\t\ttime.Sleep(backoff.Next(delay))\n>>>>>>> REPLACE\n<<<<<<< SEARCH\n\treturn errors.New(\"gave up\")\n=======\n\treturn fmt.Errorf(\"gave up after %d attempts\", attempts)\n>>>>>>> REPLACE\n"
	call := func(diff string) []any {
		return []any{map[string]any{"type": "tool_use", "id": "t1", "name": "apply_diff", "input": map[string]any{"path": "internal/retry/loop.go", "diff": diff}}}
	}
	wantSpans, wantWrote := rooEditRecords(call(diff), "/checkout/retry")
	if len(wantSpans) != 2 || len(wantWrote) != 2 {
		t.Fatalf("the LF diff recorded %q and %q, want two blocks", wantSpans, wantWrote)
	}
	spans, wrote := rooEditRecords(call(strings.ReplaceAll(diff, "\n", "\r\n")), "/checkout/retry")
	if !reflect.DeepEqual(spans, wantSpans) || !reflect.DeepEqual(wrote, wantWrote) {
		t.Errorf("CRLF endings recorded\n%q\n%q\nwant the same as with LF\n%q\n%q", spans, wrote, wantSpans, wantWrote)
	}
}

// Roo and Kilo open a file at path.resolve(cwd, path). A `.` or `..` left in
// the record put segments in front of the file name that no file has, and
// blame matches a record against a file by its last two.
func TestRooDiffAbsPathResolvesDotSegments(t *testing.T) {
	for _, tc := range []struct{ p, workspace, want string }{
		{"loop.go", "/checkout/retry", "/checkout/retry/loop.go"},
		{"./internal/loop.go", "/checkout/retry/", "/checkout/retry/internal/loop.go"},
		{"./a/../loop.go", "/checkout/retry", "/checkout/retry/loop.go"},
		{"././loop.go", "/checkout/retry", "/checkout/retry/loop.go"},
		{"internal/./backoff/../loop.go", "/checkout/retry", "/checkout/retry/internal/loop.go"},
		{"../shared/loop.go", "/checkout/retry", "/checkout/shared/loop.go"},
		{"../../../loop.go", "/checkout/retry", "/loop.go"},
		{`internal\..\loop.go`, `C:\checkout\retry`, "C:/checkout/retry/loop.go"},
		{`..\..\..\loop.go`, `C:\checkout\retry`, "C:/loop.go"},
		{`..\loop.go`, `\\host\share\retry`, "//host/share/loop.go"},
	} {
		if got := rooAbsPath(tc.p, tc.workspace); got != tc.want {
			t.Errorf("rooAbsPath(%q, %q) = %q, want %q", tc.p, tc.workspace, got, tc.want)
		}
	}
}

// Roo Code's search_and_replace took a list of operations with use_regex on
// each. A regex operation's search is a pattern, not text the file held, and
// its replacement can carry $1, so it is left out the way a regex call is.
func TestRooDiffSkipsRegexOperations(t *testing.T) {
	in := map[string]any{"path": "internal/retry/backoff.go", "operations": []any{
		map[string]any{"search": "time.Sleep(time.Second * delay)", "replace": "time.Sleep(backoff.Next(delay))"},
		map[string]any{"search": "attempt([0-9]+)", "replace": "attempt_$1", "use_regex": true},
		map[string]any{"search": `maxRetries\s*=\s*(\d+)`, "replace": "maxRetries = $1 + 1", "use_regex": "true"},
		map[string]any{"search": "return lastErr", "replace": `return fmt.Errorf("retry: %w", lastErr)`, "use_regex": false},
	}}
	replaced, written := rooCallSides("search_and_replace", in)
	wantReplaced := []string{"time.Sleep(time.Second * delay)", "return lastErr"}
	wantWritten := []string{"time.Sleep(backoff.Next(delay))", `return fmt.Errorf("retry: %w", lastErr)`}
	if !reflect.DeepEqual(replaced, wantReplaced) || !reflect.DeepEqual(written, wantWritten) {
		t.Errorf("sides = %q / %q, want only the literal operations %q / %q", replaced, written, wantReplaced, wantWritten)
	}

	// A flag on the call still covers every operation in it.
	in["use_regex"] = true
	if r, w := rooCallSides("search_and_replace", in); r != nil || w != nil {
		t.Errorf("regex call recorded %q / %q, want nothing", r, w)
	}
}

// FuzzRooDiff checks that CRLF endings never change the blocks found in a diff
// (nor, in Roo's, their text), and that a path resolved against an absolute
// workspace keeps no `.` or `..` segment.
func FuzzRooDiff(f *testing.F) {
	f.Add("<<<<<<< SEARCH\n:start_line:42\n-------\n\tfor i := 0; i < n; i++ {\n=======\n\tfor i := range n {\n>>>>>>> REPLACE", "./a/../loop.go", "/checkout/retry")
	f.Add("------- SEARCH\n\treturn err\n=======\n\treturn fmt.Errorf(\"retry: %w\", err)\n+++++++ REPLACE\n", `internal\..\..\loop.go`, `C:\checkout\retry`)
	f.Add("<<<<<<< SEARCH\n=======\n>>>>>>> REPLACE\n<<<<<<< SEARCH\nnever closed", "../loop.go", `\\host\share\retry`)
	f.Fuzz(func(t *testing.T, diff, p, workspace string) {
		lf := strings.ReplaceAll(diff, "\r", "")
		crlf := strings.ReplaceAll(lf, "\n", "\r\n")
		for _, m := range []diffMarkers{rooMarkers, clineMarkers} {
			replaced, written := rooDiffSides(lf, m)
			crlfReplaced, crlfWritten := rooDiffSides(crlf, m)
			if !m.dropCR {
				crlfReplaced, crlfWritten = withoutCR(crlfReplaced), withoutCR(crlfWritten)
			}
			if !reflect.DeepEqual(crlfReplaced, replaced) || !reflect.DeepEqual(crlfWritten, written) {
				t.Fatalf("CRLF changed the sides of %q:\n%q / %q\nwant %q / %q", lf, crlfReplaced, crlfWritten, replaced, written)
			}
		}

		got := rooAbsPath(p, workspace)
		if p == "" || workspace == "" || isAbsolutePath(p) {
			if got != p {
				t.Fatalf("rooAbsPath(%q, %q) = %q, want the path untouched", p, workspace, got)
			}
			return
		}
		if !isAbsolutePath(workspace) {
			return
		}
		for seg := range strings.SplitSeq(got[len(rooVolume(slashed(workspace))):], "/") {
			if seg == "." || seg == ".." {
				t.Fatalf("rooAbsPath(%q, %q) = %q, which still has a %q segment", p, workspace, got, seg)
			}
		}
	})
}

// withoutCR is the sides of a Cline diff with the \r its lines keep taken out.
func withoutCR(sides []string) []string {
	if sides == nil {
		return nil
	}
	out := make([]string, len(sides))
	for i, s := range sides {
		out[i] = strings.ReplaceAll(s, "\r", "")
	}
	return out
}
