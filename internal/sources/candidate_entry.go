package sources

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

const (
	// RepoTextMax bounds a candidate entry text length.
	RepoTextMax  = 600
	repoFilesMax = 8
)

// RepoKinds lists candidate entry categories used by personal live rules and candidate mining.
var RepoKinds = map[string]bool{"decision": true, "rejected": true, "gotcha": true, "rule": true}

// RepoEntry is a normalized rule or candidate entry extracted from session history.
type RepoEntry struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Text     string   `json:"text"`
	Files    []string `json:"files,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Sessions int      `json:"sessions,omitempty"`
	Date     string   `json:"date"`
	From     string   `json:"from,omitempty"`
}

// RepoEntryID returns the content hash identifier for a candidate entry.
func RepoEntryID(kind, text string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(kind + "\x00" + strings.ToLower(strings.Join(strings.Fields(text), " "))))
	return fmt.Sprintf("%010x", h.Sum64()>>24)
}

// CleanRepoText folds an entry to a single line with control characters stripped.
func CleanRepoText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// CleanRepoFiles normalizes, deduplicates and bounds repo-relative file paths.
func CleanRepoFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, raw := range files {
		p := filepath.ToSlash(strings.TrimSpace(CleanRepoText(raw)))
		p = strings.TrimPrefix(p, "./")
		if p == "" || p == "." || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") || strings.ContainsRune(p, '\\') || len(p) > 200 {
			continue
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) >= repoFilesMax {
			break
		}
	}
	sort.Strings(out)
	return out
}

// CleanRepoCommit keeps only a short lowercase hexadecimal commit SHA.
func CleanRepoCommit(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) < 7 || len(s) > 40 {
		return ""
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	if len(s) > 12 {
		s = s[:12]
	}
	return s
}
