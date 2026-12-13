// Copyright (c) 2026 the deja-vu authors. Licensed under the Apache License, Version 2.0.

package sources

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeRepoMemoryFile puts a memory file where AddRepoEntries would, under a
// temporary HOME, so nothing in the test touches the real one.
func writeRepoMemoryFile(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	p := RepoMemoryPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRepoMemoryStripsLeadingBOM(t *testing.T) {
	first := `{"id":"aaaaaaaaaa","kind":"decision","text":"first entry"}`
	second := `{"id":"bbbbbbbbbb","kind":"decision","text":"second entry"}`
	p := writeRepoMemoryFile(t, "\xef\xbb\xbf"+first+"\n"+second+"\n")

	entries, bad, err := ReadRepoMemory(p)
	if err != nil {
		t.Fatalf("ReadRepoMemory: %v", err)
	}
	if bad != 0 {
		t.Errorf("want no malformed lines, got %d", bad)
	}
	if len(entries) != 2 {
		t.Fatalf("want both entries past the BOM, got %d: %+v", len(entries), entries)
	}
	if entries[0].Text != "first entry" {
		t.Errorf("first entry was not the one behind the BOM: %+v", entries[0])
	}
}

func TestRepoMemoryBOMOnlyOnTheFirstLine(t *testing.T) {
	// A BOM on the second line is a malformed line, not something to forgive:
	// only the start of the file may carry one.
	body := `{"id":"aaaaaaaaaa","kind":"decision","text":"first"}` + "\n" +
		"\xef\xbb\xbf" + `{"id":"bbbbbbbbbb","kind":"decision","text":"second"}` + "\n"
	p := writeRepoMemoryFile(t, body)

	entries, bad, err := ReadRepoMemory(p)
	if err != nil {
		t.Fatalf("ReadRepoMemory: %v", err)
	}
	if len(entries) != 1 || bad != 1 {
		t.Errorf("want one entry and one bad line, got %d and %d", len(entries), bad)
	}
}

func TestRepoMemoryAddDedupesAfterCleaning(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))

	// A zero-width space is a format character, so CleanRepoText turns it into
	// a space and the two entries are the same fact. Hashing the raw text gave
	// each its own id, and the file ended up holding both.
	if _, err := AddRepoEntries(root, []RepoEntry{{Kind: "decision", Text: "Retry with\u200b jitter"}}); err != nil {
		t.Fatalf("first add: %v", err)
	}
	added, err := AddRepoEntries(root, []RepoEntry{{Kind: "decision", Text: "Retry with jitter"}})
	if err != nil {
		t.Fatalf("second add: %v", err)
	}
	if len(added) != 0 {
		t.Errorf("the same entry was added twice: %+v", added)
	}
	entries, _, err := ReadRepoMemory(RepoMemoryPath(root))
	if err != nil {
		t.Fatalf("ReadRepoMemory: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("want one entry in the file, got %d: %+v", len(entries), entries)
	}
}

func TestRepoMemoryAddFoldsKindLikeTheReadPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))

	// The read path lowercases the kind, so an entry handed over as "Decision"
	// is the same entry as one handed over as "decision".
	if _, err := AddRepoEntries(root, []RepoEntry{{Kind: "decision", Text: "one fact"}}); err != nil {
		t.Fatalf("first add: %v", err)
	}
	added, err := AddRepoEntries(root, []RepoEntry{{Kind: "Decision", Text: "one fact"}})
	if err != nil {
		t.Fatalf("add with a folded kind: %v", err)
	}
	if len(added) != 0 {
		t.Errorf("a mixed-case kind made a second entry: %+v", added)
	}
}

func TestRepoMemoryOffListReadStopsAtTheCap(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	canon := canonicalRepoPath(root)
	if canon == "" {
		t.Skip("this machine cannot canonicalise a temp path")
	}
	off := repoOffListPath()
	if err := os.MkdirAll(filepath.Dir(off), 0o755); err != nil {
		t.Fatal(err)
	}

	// Inside the cap: the path is found, whatever follows it.
	// One long line of padding, not many short ones: the point is the number of
	// bytes read, and a million one-character lines would only make the test slow.
	filler := strings.Repeat("#", repoConfigMax)
	if err := os.WriteFile(off, []byte(canon+"\n"+filler), 0o644); err != nil {
		t.Fatal(err)
	}
	if !RepoAutoDisabled(root) {
		t.Error("a path at the top of an oversized off-list was not read")
	}

	// Past the cap: the file is read up to the cap and no further, so the path
	// at the end is not seen. That is the fail-safe direction.
	if err := os.WriteFile(off, []byte(filler+"\n"+canon+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if RepoAutoDisabled(root) {
		t.Error("a path past the cap was read, so the read is not bounded")
	}
}

func TestRepoMemoryRepoListReadStopsAtTheCap(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	list := repoListPath()
	if err := os.MkdirAll(filepath.Dir(list), 0o755); err != nil {
		t.Fatal(err)
	}
	near := filepath.Join(root, "near", RepoMemoryDir, RepoMemoryName)
	far := filepath.Join(root, "far", RepoMemoryDir, RepoMemoryName)
	body := near + "\n" + strings.Repeat("#", repoConfigMax) + far + "\n"
	if err := os.WriteFile(list, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := readRepoList()
	if len(got) != 1 || got[0] != near {
		t.Errorf("want only the path inside the cap, got %v", got)
	}
}

func FuzzReadRepoMemory(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("\n\n"))
	f.Add([]byte(`{"id":"a","kind":"decision","text":"x"}`))
	f.Add([]byte("\xef\xbb\xbf" + `{"id":"a","kind":"decision","text":"x"}` + "\n"))
	f.Add([]byte(`{"id":"a","kind":"decision","text":"x"}` + "\n{\"id\""))
	f.Add([]byte(strings.Repeat(`{"kind":"decision","text":"x"}`, 64)))
	f.Add([]byte("\xef\xbb\xbf\xef\xbb\xbf{}\x00\xff"))

	f.Fuzz(func(t *testing.T, data []byte) {
		entries, bad, err := readRepoMemory(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("readRepoMemory returned an error for %d bytes: %v", len(data), err)
		}
		if bad < 0 {
			t.Fatalf("negative bad-line count: %d", bad)
		}
		if len(entries) > repoEntriesMax {
			t.Fatalf("more entries than the cap: %d", len(entries))
		}
		seen := map[string]bool{}
		for _, e := range entries {
			if seen[e.ID] {
				t.Fatalf("duplicate id %q survived", e.ID)
			}
			seen[e.ID] = true
			if !RepoKinds[e.Kind] {
				t.Fatalf("entry kept an unknown kind %q", e.Kind)
			}
			if e.Text == "" {
				t.Fatal("entry kept empty text")
			}
			if r := []rune(e.Text); len(r) > RepoTextMax+1 {
				t.Fatalf("text longer than the cap: %d runes", len(r))
			}
		}
	})
}
