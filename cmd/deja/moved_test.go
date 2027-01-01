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

func TestFilesMovedSinceSkipsDirectories(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	repo, runGit := initQuotedGitRepo(t)

	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	commit := func(msg string) {
		t.Helper()
		runGit("add", "-A")
		runGit("commit", "-m", msg)
	}

	writeFile("pkg/untouched_a.go", "v1\n")
	writeFile("pkg/untouched_b.go", "v1\n")
	writeFile("older/stale.go", "v1\n")
	writeFile("real.go", "v1\n")
	commit("initial")

	since := time.Now().Add(-24 * time.Hour)
	oldTime := since.Add(-time.Hour)

	writeFile("pkg/untouched_a.go", "v2\n")
	writeFile("pkg/untouched_b.go", "v2\n")
	writeFile("real.go", "v2\n")
	commit("post-session")

	churnNames := []string{"churn0", "churn1", "churn2", "churn3", "churn4", "churn5"}
	churnDirs := make([]string, 0, len(churnNames))
	for _, name := range churnNames {
		dir := filepath.Join(repo, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		churnDirs = append(churnDirs, dir)
	}

	recentTime := time.Now()
	newerDir := filepath.Join(repo, "pkg")
	olderDir := filepath.Join(repo, "older")
	realFile := filepath.Join(repo, "real.go")

	for _, p := range append([]string{newerDir, realFile}, churnDirs...) {
		if err := os.Chtimes(p, recentTime, recentTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(olderDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	t.Run("newer directory with committed files", func(t *testing.T) {
		got := filesMovedSince([]string{newerDir}, since, 5*time.Second)
		if got != (movedReport{}) {
			t.Errorf("filesMovedSince(%q) = %+v, want empty report", newerDir, got)
		}
		if note := movedNote(got); note != "" {
			t.Errorf("movedNote(%+v) = %q, want empty", got, note)
		}
	})

	t.Run("repo root with trailing separator", func(t *testing.T) {
		rootPath := repo + string(filepath.Separator)
		got := filesMovedSince([]string{rootPath}, since, 5*time.Second)
		if got != (movedReport{}) {
			t.Errorf("filesMovedSince(%q) = %+v, want empty report", rootPath, got)
		}
	})

	t.Run("older directory", func(t *testing.T) {
		got := filesMovedSince([]string{olderDir}, since, 5*time.Second)
		if got != (movedReport{}) {
			t.Errorf("filesMovedSince(%q) = %+v, want empty report", olderDir, got)
		}
	})

	t.Run("mixed directories and modified file without budget starvation", func(t *testing.T) {
		paths := make([]string, 0, 3+len(churnDirs))
		paths = append(paths, newerDir, olderDir)
		paths = append(paths, churnDirs...)
		paths = append(paths, realFile)

		got := filesMovedSince(paths, since, 5*time.Second)
		if got.Looked != 1 || got.Changed != 1 {
			t.Errorf("filesMovedSince(mixed) = %+v, want {Changed:1 Looked:1}", got)
		}
		const wantNote = "  1 file this session touched has changed since"
		if note := movedNote(got); note != wantNote {
			t.Errorf("movedNote(%+v) = %q, want %q", got, note, wantNote)
		}
	})

	t.Run("symlink to directory", func(t *testing.T) {
		linkDir := filepath.Join(repo, "pkg-link")
		if err := os.Symlink(newerDir, linkDir); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks require elevated privileges on Windows: %v", err)
			}
			t.Fatal(err)
		}
		got := filesMovedSince([]string{linkDir}, since, 5*time.Second)
		if got != (movedReport{}) {
			t.Errorf("filesMovedSince(%q) = %+v, want empty report", linkDir, got)
		}
	})
}
