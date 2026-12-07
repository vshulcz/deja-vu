package index

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// newTokenIndex is the catalog of exactly the tokens in set, with no bucket
// directories behind it.
func newTokenIndex(set map[string]bool) *tokenIndex {
	toks := make([]string, 0, len(set))
	for tok := range set {
		toks = append(toks, tok)
	}
	idx, err := newCatalogIndex([]bucketDir{dirOfTokens("", 0, toks...)})
	if err != nil {
		panic(err)
	}
	idx.dirs, idx.dirOf = nil, nil
	return idx
}

// dirOfTokens is a directory of toks in that order, each with a one-byte
// postings block, as readBucketDirAt reads one.
func dirOfTokens(path string, start uint64, toks ...string) bucketDir {
	d := &cachedBucketDir{start: start, toks: make([]dirToken, 0, len(toks))}
	// Tokens, as a directory of keys that all start with "t" holds them.
	var text strings.Builder
	for _, tok := range toks {
		d.toks = append(d.toks, dirToken{tok: uint32(text.Len()), n: 1}) //nolint:gosec // a small fixture
		text.WriteString(tok)
		text.WriteByte(0)
	}
	d.text = text.String()
	d.index()
	return bucketDir{path: path, dir: d}
}

// The vocabulary answers membership and the length walk exactly as the map
// and the per-length slices it replaced did, across scripts, lengths past the
// overflow bucket, and tokens that sit in more than one directory.
func TestVocabMatchesASetOfItsTokens(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 3)) //nolint:gosec // a seeded fixture, not crypto
	alphabets := [][]rune{[]rune("abcxyz019_-."), []rune("абвгдежз"), []rune("áäöüßé"), []rune("ข้าวกา")}
	word := func(n int) string {
		al := alphabets[rng.IntN(len(alphabets))]
		r := make([]rune, n)
		for i := range r {
			r[i] = al[rng.IntN(len(al))]
		}
		return string(r)
	}
	set := map[string]bool{"": true, "a": true, strings.Repeat("q", maxIndexedTokenLen+9): true}
	for range 3000 {
		set[word(1+rng.IntN(maxIndexedTokenLen+6))] = true
	}
	// Two files that share half their tokens, as a bucket and its overlay do.
	var base, overlay []string
	for e := range set {
		if rng.IntN(2) == 0 {
			base = append(base, e)
		} else {
			overlay = append(overlay, e)
		}
		if rng.IntN(2) == 0 {
			base = append(base, e)
			overlay = append(overlay, e)
		}
	}
	idx, err := newCatalogIndex([]bucketDir{dirOfTokens("b", 0, base...), dirOfTokens("o", 0, overlay...)})
	if err != nil {
		t.Fatal(err)
	}
	if idx.n != len(set) {
		t.Fatalf("vocabulary holds %d tokens, want %d", idx.n, len(set))
	}
	for tok := range set {
		if !idx.has(tok) {
			t.Fatalf("has(%q) = false for a token of the catalog", tok)
		}
		if missing := tok + "ß"; !set[missing] && idx.has(missing) {
			t.Fatalf("has(%q) = true for a token outside the catalog", missing)
		}
	}
	for _, tok := range []string{"zz-not-there", "\x00", "ab\x00c"} {
		if !set[tok] && idx.has(tok) {
			t.Fatalf("has(%q) = true for a token outside the catalog", tok)
		}
	}
	for b := range vocabBuckets {
		var want, got []string
		for tok := range set {
			if bucketFor(utf8.RuneCountInString(tok)) == b {
				want = append(want, tok)
			}
		}
		idx.eachIn(b, b, func(tok string) { got = append(got, tok) })
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("length bucket %d walks %d tokens, want %d", b, len(got), len(want))
		}
	}
	// Each directory still names its own tokens, in its own order.
	for i, want := range [][]string{base, overlay} {
		var got []string
		for e := range idx.dirs[i].dir.entries {
			got = append(got, e.tok)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("directory %d names %d tokens, want %d", i, len(got), len(want))
		}
	}
}

// A directory kept in memory finds every key the file holds at the offset the
// file's own directory gives, and reads past words blanked in place: on its
// own, as the catalog's copy, and for keys that are not tokens behind a "t".
func TestDirectoryInMemoryMatchesTheFile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix string
	}{{"tokens", "t"}, {"other keys", "k"}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "buckets", "al.bin")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			// Past dirSumStride entries, so a lookup adds up from a stored
			// sum, with blanked words in runs among them.
			data := map[string][]posting{}
			gone := map[string]bool{}
			for i := range 200 {
				key := fmt.Sprintf("%salp%03d", tc.prefix, i)
				data[key] = []posting{{Off: int64(i * 10), Sid: uint32(i)}}
				if i%7 == 0 || (i > 60 && i < 70) {
					gone[key] = true
				}
			}
			if err := writeBucket(p, data); err != nil {
				t.Fatal(err)
			}
			if err := blankWords(p, gone); err != nil {
				t.Fatal(err)
			}
			legacy, f, err := openBucketDir(p)
			if err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
			want := map[string]bucketEntry{}
			for _, e := range legacy {
				want[e.tok] = e
			}
			own, f, err := openDirOf(p)
			if err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
			idx, err := tokenCatalogDirs(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range []*cachedBucketDir{own, idx.dirOf[p]} {
				for key := range data {
					got, ok := d.find(key)
					w, wok := want[key]
					if ok != wok || got.off != w.off || got.n != w.n {
						t.Fatalf("find(%q) = %+v %v, the file says %+v %v", key, got, ok, w, wok)
					}
				}
				if _, ok := d.find(tc.prefix + "alp999"); ok {
					t.Fatal("find reports a key the file does not hold")
				}
			}
			if idx.has(strings.TrimPrefix(tc.prefix+"alp063", "t")) || !idx.has(strings.TrimPrefix(tc.prefix+"alp071", "t")) {
				t.Fatal("the catalog keeps a blanked word or lost a live one")
			}
			bare := []string{"p1"}
			got, gotVariants, ok, err := substringPostingsFrom(idx.dirs, bare, nil)
			if err != nil || !ok {
				t.Fatalf("catalog read: ok=%v err=%v", ok, err)
			}
			wantPosts, wantVariants, _, err := substringPostingsFrom([]bucketDir{{path: p}}, bare, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) == 0 || !slices.Equal(got, wantPosts) || fmt.Sprint(gotVariants) != fmt.Sprint(wantVariants) {
				t.Fatalf("catalog read gives %v %v, disk read %v %v", got, gotVariants, wantPosts, wantVariants)
			}
		})
	}
}

// tokenCatalog is the catalog read off disk as a set.
func tokenCatalog(dir string) (map[string]bool, error) {
	idx, err := tokenCatalogDirs(dir)
	if err != nil {
		return nil, err
	}
	return idx.set(), nil
}

// tokenCatalogCached is the cached catalog as a set, for the tests that
// compare one catalog with another.
func tokenCatalogCached(dir string) (map[string]bool, error) {
	idx, err := tokenIndexCached(dir)
	if err != nil {
		return nil, err
	}
	return idx.set(), nil
}

func (v *vocab) set() map[string]bool {
	set := make(map[string]bool, v.n)
	v.each(func(tok string) { set[tok] = true })
	return set
}
