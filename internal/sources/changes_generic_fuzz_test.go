package sources

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

const genericEditLine = `{"type":"tool","name":"edit","args":{"file_path":"/work/app/pool.go","old_string":"MaxConns: 10","new_string":"MaxConns: 40"}}`

func writeGenericTranscript(tb testing.TB, name, body string) string {
	tb.Helper()
	p := filepath.Join(tb.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		tb.Fatal(err)
	}
	return p
}

func genericEdits(w *editWalker) string {
	got := make([]string, 0, len(w.out))
	for _, c := range w.out {
		got = append(got, c.Path+"|"+c.Old+"|"+c.New)
	}
	return strings.Join(got, " ")
}

// A transcript saved with a UTF-8 BOM is still read. The JSONL walk gets its
// lines through trimJSONSpace, which drops the BOM already; the whole-file
// decoder stopped at byte 0.
func TestGenericChangesWalkSkipsALeadingBOM(t *testing.T) {
	const bom = "\xef\xbb\xbf"
	want := "/work/app/pool.go|MaxConns: 10|MaxConns: 40"

	jsonl := writeGenericTranscript(t, "s.jsonl", bom+`{"cwd":"/work/app"}`+"\n"+genericEditLine+"\n")
	w := &editWalker{seen: map[Change]bool{}}
	if !walkGenericJSONL(jsonl, w) {
		t.Fatal("a BOM-prefixed JSONL transcript fell back to the whole-file decoder")
	}
	if got := genericEdits(w); got != want {
		t.Fatalf("JSONL: got %q, want %q", got, want)
	}
	if w.cwd != "/work/app" {
		t.Fatalf("JSONL: cwd %q, want /work/app", w.cwd)
	}

	whole := writeGenericTranscript(t, "s.json", bom+`[{"cwd":"/work/app"},`+genericEditLine+`]`)
	w = &editWalker{seen: map[Change]bool{}}
	if !walkGenericJSON(whole, w) {
		t.Fatal("walkGenericJSON could not open the transcript")
	}
	if got := genericEdits(w); got != want {
		t.Fatalf("JSON: got %q, want %q", got, want)
	}
	if w.cwd != "/work/app" {
		t.Fatalf("JSON: cwd %q, want /work/app", w.cwd)
	}
}

// A session whose directory is first named after line 8 still gets it: the
// walk keeps looking until it has one.
func TestGenericChangesWalkReadsACwdPastLineEight(t *testing.T) {
	lines := make([]string, 0, 13)
	lines = append(lines, `{"type":"session_start"}`)
	for range 10 {
		lines = append(lines, `{"type":"message","text":"thinking"}`)
	}
	lines = append(lines, `{"type":"meta","cwd":"/work/app"}`, genericEditLine)
	p := writeGenericTranscript(t, "s.jsonl", strings.Join(lines, "\n")+"\n")
	w := &editWalker{seen: map[Change]bool{}}
	walkGenericJSONL(p, w)
	if w.cwd != "/work/app" {
		t.Fatalf("cwd on line %d was missed: got %q", len(lines)-1, w.cwd)
	}

	// Gemini-style "directories" counts the same way.
	lines[len(lines)-2] = `{"type":"meta","directories":["/work/other"]}`
	p = writeGenericTranscript(t, "d.jsonl", strings.Join(lines, "\n")+"\n")
	w = &editWalker{seen: map[Change]bool{}}
	walkGenericJSONL(p, w)
	if w.cwd != "/work/other" {
		t.Fatalf("directories past line 8 was missed: got %q", w.cwd)
	}
}

// A Windows path's extension is read with backslashes as separators, so a
// dotted parent directory does not lend its dot to the file.
func TestGenericTranscriptExtReadsWindowsSeparators(t *testing.T) {
	for p, want := range map[string]string{
		`C:\repo.v1\session\file.jsonl`: ".jsonl",
		`C:\repo.v1\session\transcript`: "",
		`C:\logs.json\session\wire`:     "",
		`C:\repo\SESSION.JSON`:          ".json",
		"/home/u/repo.v1/s.jsonl":       ".jsonl",
	} {
		if got := genericTranscriptExt(p); got != want {
			t.Errorf("genericTranscriptExt(%q) = %q, want %q", p, got, want)
		}
	}
}

// Sibling Windows directories share only the drive, which is no project
// directory: commonDir gives "" for them, as it does for POSIX siblings
// under "/".
func TestCommonDirDoesNotStopAtABareDrive(t *testing.T) {
	for _, tc := range []struct {
		paths []string
		want  string
	}{
		{[]string{"C:/alpha/a.go", "C:/beta/b.go"}, ""},
		{[]string{`C:\alpha\a.go`, `C:\beta\b.go`}, ""},
		{[]string{"c:/alpha/a.go", "c:/beta/b.go"}, ""},
		{[]string{"C:/a.go"}, ""},
		{[]string{"C:/alpha/a.go", "D:/alpha/b.go"}, ""},
		{[]string{"C:/repo/a/x.go", "C:/repo/b/y.go"}, "C:/repo"},
		{[]string{`C:\repo\a\x.go`, `C:\repo\a\y.go`}, "C:/repo/a"},
		{[]string{"/alpha/a.go", "/beta/b.go"}, ""},
		{[]string{"/work/app/a.go", "/work/app/pkg/b.go"}, "/work/app"},
	} {
		cs := make([]Change, 0, len(tc.paths))
		for _, p := range tc.paths {
			cs = append(cs, Change{Path: p})
		}
		if got := commonDir(cs); got != tc.want {
			t.Errorf("commonDir(%q) = %q, want %q", tc.paths, got, tc.want)
		}
	}
}

// FuzzGenericChangesWalk feeds arbitrary transcripts through both walks and
// commonDir: nothing panics, every change has a one-line path, the directory
// found is never a bare drive, and every absolute path sits under it.
func FuzzGenericChangesWalk(f *testing.F) {
	f.Add([]byte("\xef\xbb\xbf" + `{"cwd":"/work/app"}` + "\n" + genericEditLine + "\n"))
	f.Add([]byte(`{"x":1}` + "\n" + strings.Repeat(`{"t":"m"}`+"\n", 9) + `{"cwd":"C:\\work"}` + "\n" + genericEditLine + "\n"))
	f.Add([]byte(`[{"name":"edit","args":{"path":"C:/alpha/a.go","old_str":"a","new_str":"b"}},{"name":"edit","args":{"path":"C:/beta/b.go","old_str":"a","new_str":"b"}}]`))
	f.Add([]byte(`{"name":"apply_patch","input":"*** Begin Patch\n*** Update File: /w/a.go\n@@\n-a\n+b\n*** End Patch"}`))
	f.Add([]byte("\xef\xbb\xbf\xef\xbb\xbf{}"))
	f.Add([]byte("not json\n{\"cwd\":\"/x\"}"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<16 {
			return
		}
		dir := t.TempDir()
		for _, name := range []string{"s.jsonl", "s.json"} {
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
			w := &editWalker{seen: map[Change]bool{}}
			if name == "s.jsonl" {
				if !walkGenericJSONL(p, w) {
					walkGenericJSON(p, w)
				}
			} else {
				walkGenericJSON(p, w)
			}
			for _, c := range w.out {
				if c.Path == "" || strings.ContainsAny(c.Path, "\n\r") {
					t.Fatalf("change with a bad path %q", c.Path)
				}
			}
			d := commonDir(w.out)
			if driveRoot(d) || d == "/" || d == "." {
				t.Fatalf("commonDir returned the root %q", d)
			}
			if d == "" {
				continue
			}
			for _, c := range w.out {
				// compared clean, as relTo compares them: //w/a.go sits under /w
				p := path.Clean(strings.ReplaceAll(c.Path, `\`, "/"))
				if absPath(p) && utf8.ValidString(p) && !strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") && p != d {
					t.Fatalf("absolute path %q is not under commonDir %q", p, d)
				}
			}
		}
	})
}
