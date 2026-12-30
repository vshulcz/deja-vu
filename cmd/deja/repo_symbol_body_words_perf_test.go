package main

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

func referenceIndexFileBodyWords(content string, bodyWords map[string]int, seenBody map[string]bool) {
	addBodyToken := func(w string) {
		if localizeStopWords[w] || commonFourLetterBodyStop[w] || bodyWords[w] >= 8 {
			return
		}
		bodyWords[w]++
		seenBody[w] = true
	}
	var cur []rune
	flush := func() {
		if len(cur) < 4 || len(cur) > 48 {
			cur = cur[:0]
			return
		}
		tok := string(cur)
		cur = cur[:0]
		low := strings.ToLower(tok)
		addBodyToken(low)
		if r := asciiMorphRoot(low); r != low && len(r) >= 5 {
			addBodyToken(r)
		}
		if hasMixedCaseOrUnderscore(tok) {
			for _, sub := range splitIdentifierWords(tok) {
				if len(sub) >= 5 {
					addBodyToken(sub)
					if r := asciiMorphRoot(sub); r != sub && len(r) >= 5 {
						addBodyToken(r)
					}
				}
			}
		}
	}
	for _, r := range content {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
}

func TestIndexFileBodyWordsMatchesReference(t *testing.T) {
	samples := make([]string, 0, 1005)
	samples = append(samples, "abc abcd abcde a_b_c_ QUASARWidget HTTPClient snake_case identifiers running retries retrying MISSING_Thing", "中文分隔 alpha🦖beta\x00gamma\xffdelta", strings.Repeat("a", 49)+" "+strings.Repeat("b", 48), strings.Repeat("Token token Tokenized Tokenizer other_word ", 1000))
	var unique strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&unique, "UniqueToken%d other_word Tokenizer ", i)
	}
	samples = append(samples, unique.String()+strings.Repeat("UniqueToken2999 UniqueToken0 other_word ", 24))
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // seeded for a reproducible differential test
	alphabet := []byte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_! /-\t\n\xff\xe4\xb8\xad")
	for range 1000 {
		b := make([]byte, rng.IntN(2048))
		for i := range b {
			b[i] = alphabet[rng.IntN(len(alphabet))]
		}
		samples = append(samples, string(b))
	}
	for i, s := range samples {
		a, b := map[string]int{}, map[string]int{}
		sa, sb := map[string]bool{}, map[string]bool{}
		referenceIndexFileBodyWords(s, a, sa)
		indexFileBodyWords(s, b, sb)
		if !maps.Equal(a, b) || !maps.Equal(sa, sb) {
			t.Fatalf("sample %d mismatch", i)
		}
	}
}

func BenchmarkIndexFileBodyWordsComparison(b *testing.B) {
	repeated := strings.Repeat("func handleQuasarWidget(snapshotCache *MemoryCache) { currentSession := repositorySessions[sessionID]; retryingWorkers := cache.LookupRecords(currentSession); for _, worker := range retryingWorkers { worker.UpdateCachedState() } } \n", 1000)
	src, err := os.ReadFile("repo_symbol_cache.go")
	if err != nil {
		b.Fatal(err)
	}
	var unique strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&unique, "UniqueExpression%d OneTimeIdentifier%d staleCacheRecord%d; ", i, i, i)
	}
	for _, corpus := range []struct{ name, content string }{{"repeated", repeated}, {"source", string(src)}, {"unique", unique.String()}} {
		for _, tc := range []struct {
			name string
			f    func(string, map[string]int, map[string]bool)
		}{{"reference", referenceIndexFileBodyWords}, {"candidate", indexFileBodyWords}} {
			b.Run(corpus.name+"/"+tc.name, func(b *testing.B) {
				b.SetBytes(int64(len(corpus.content)))
				b.ReportAllocs()
				for range b.N {
					tc.f(corpus.content, map[string]int{}, map[string]bool{})
				}
			})
		}
	}
}
