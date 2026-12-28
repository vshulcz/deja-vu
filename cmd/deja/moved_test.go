package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestMovedFilesCountDistinctRawGitPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	writeFile := func(repo, rel, body string) string {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return full
	}

	commit := func(runGit func(...string), msg string) {
		t.Helper()
		runGit("add", "-A")
		runGit("commit", "-m", msg)
	}

	cases := []struct {
		name        string
		quotepath   string
		files       []string
		modifyTwice string
		unixOnly    bool
	}{
		{
			name:        "quotepath true with non-ASCII and spaces",
			quotepath:   "true",
			files:       []string{"pkg/café.go", "my notes.txt"},
			modifyTwice: "pkg/café.go",
		},
		{
			name:        "non-ASCII, leading/trailing spaces, and newline paths",
			quotepath:   "false",
			files:       []string{"pkg/café.go", "my notes.txt", "line\nbreak.txt", "a.txt", " a.txt", "a.txt "},
			modifyTwice: "line\nbreak.txt",
			unixOnly:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unixOnly && runtime.GOOS == "windows" {
				t.Skip("trailing spaces and newlines in filenames are not valid on Windows")
			}
			repo, runGit := initQuotedGitRepo(t)
			runGit("config", "core.quotepath", tc.quotepath)
			oldFile := writeFile(repo, "unchanged.txt", "v1\n")
			var paths []string
			for _, rel := range tc.files {
				paths = append(paths, writeFile(repo, rel, "v1\n"))
			}
			commit(runGit, "initial")

			since := time.Now().Add(-24 * time.Hour)
			oldTime := since.Add(-time.Hour)
			if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
				t.Fatal(err)
			}

			for _, rel := range tc.files {
				writeFile(repo, rel, "v2\n")
			}
			commit(runGit, "modify all")

			writeFile(repo, tc.modifyTwice, "v3\n")
			commit(runGit, "modify twice")

			recentTime := time.Now()
			for _, p := range paths {
				if err := os.Chtimes(p, recentTime, recentTime); err != nil {
					t.Fatal(err)
				}
			}

			all := append([]string{oldFile}, paths...)
			got := filesMovedSince(all, since, 5*time.Second)
			if got.Looked != len(all) {
				t.Errorf("Looked = %d, want %d", got.Looked, len(all))
			}
			if got.Changed != len(tc.files) {
				t.Errorf("Changed = %d, want %d (files=%q)", got.Changed, len(tc.files), tc.files)
			}
		})
	}
}
