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
	alphabets := [][]rune{[]rune("abcxyz019_-."), []rune("abf0123"), []rune("абвгдежз"), []rune("áäöüßé"), []rune("ข้าวกา")}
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
			in := bucketFor(utf8.RuneCountInString(tok))
			if isIdentifier(tok) {
				in = identifierBuckets + bucketFor(len(tok))
			}
			if in == b {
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
	v.eachIn(0, vocabBuckets-1, func(tok string) { set[tok] = true })
	return set
}

// Numbers, hashes and generated IDs are no word a reader misspells: the
// close tier and did-you-mean never offer one, while an exact question about
// one — a stem form, the close tier's own term, the part-of-word step — still
// finds it.
func TestIdentifiersStayOutOfTheWalks(t *testing.T) {
	for _, tc := range []struct {
		tok  string
		want bool
	}{
		{"6168", true}, {"0", true}, {"20261207", true},
		{"c86b8cf8", true}, {"14c06aea075652a3", true}, {"5eb27b4", false},
		{"backend6mapv3name", true}, {"jiynze3ide5lju1otjd", true}, {"a1b2c3d4e5f6g7h8", true},
		{"a1b2c3d4e5f6g", false}, {"enp129s0f0np0", false}, {"libqt5core5a", false},
		{"a1b2c", false}, {"nvme1n1p1", false}, {"enp0s31f6", false}, {"wlp132s0f1", false},
		{"k3s", false}, {"ipv6", false}, {"utf8", false}, {"x86", false},
		{"mp3", false}, {"h264", false}, {"sha256", false}, {"v1beta1", false},
		{"v1alpha1", false}, {"utf8mb4", false}, {"i18n", false}, {"2fa", false},
		{"deadbeef", false}, {"c83b474", false}, {"cafe", false},
		{"x86_64", false}, {"127.0.0.1", false}, {"příkaz2", false}, {"", false},
	} {
		if got := isIdentifier(tc.tok); got != tc.want {
			t.Errorf("isIdentifier(%q) = %v, want %v", tc.tok, got, tc.want)
		}
	}

	idx := newTokenIndex(map[string]bool{
		"6168": true, "6169": true, "c86b8cf8": true, "c86b8cf9": true, "aebc12345": true,
		"deploy": true, "deplot": true, "k3s": true, "k3d": true,
	})
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"6160", nil},
		{"6168", []string{"6168"}},
		{"c86b8cf0", nil},
		{"äbc12345", nil},
		{"deploz", []string{"deplot", "deploy"}},
	} {
		if got := closeTokens(tc.query, idx); !slices.Equal(got, tc.want) {
			t.Errorf("closeTokens(%q) = %q, want %q", tc.query, got, tc.want)
		}
	}
	var walked []string
	idx.candidates(3, 1, func(tok string) { walked = append(walked, tok) })
	if !slices.Equal(walked, []string{"k3d", "k3s"}) {
		t.Errorf("a walk around three runes sees %q, want only the words", walked)
	}
	for _, tok := range []string{"6168", "c86b8cf8", "k3s", "deploy"} {
		if !idx.has(tok) {
			t.Errorf("has(%q) = false; an identifier is still in the catalog", tok)
		}
	}
	if got := stemMatches("6168", idx); !slices.Equal(got, []string{"6168"}) {
		t.Errorf("stemMatches(6168) = %q, want the number itself", got)
	}

	// The part-of-word step reaches a hash from its first characters.
	dir := t.TempDir()
	p := filepath.Join(dir, "buckets", "tc.bin")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeBucket(p, map[string][]posting{"tc86b8cf874ab12": {{Off: 7, Sid: 1}}, "tcache": {{Off: 9, Sid: 2}}}); err != nil {
		t.Fatal(err)
	}
	cat, err := tokenCatalogDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	posts, variants, ok, err := substringPostingsFrom(cat.dirs, []string{"c86b8cf"}, nil)
	if err != nil || !ok || len(posts) != 1 || posts[0].Off != 7 || !slices.Equal(variants["c86b8cf"], []string{"c86b8cf874ab12"}) {
		t.Errorf("part of a hash finds %v %v ok=%v err=%v", posts, variants, ok, err)
	}
}

// A typo beside a number still finds the number: the close tier widens the
// word, keeps the number as it is, and offers no neighbour for it, nor does
// did-you-mean.
func TestCloseTierKeepsAnIdentifierTerm(t *testing.T) {
	dir, add := bucketDirStore(t)
	add("near", "deploy 6168")
	add("other", "deploy 6169")
	add("near-word", "build 6168a")
	posts, variants, err := fuzzyPostings(dir, []string{"deploz", "6168"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(variants["6168"], []string{"6168"}) || !slices.Contains(variants["deploz"], "deploy") {
		t.Fatalf("variants = %q, want deploy for deploz and 6168 alone", variants)
	}
	if len(posts) == 0 {
		t.Fatal("deploz 6168 found nothing; the number was dropped from the intersection")
	}
	if got := DidYouMean(dir, "61686"); got != "" {
		t.Errorf("DidYouMean(61686) = %q, want nothing for a number", got)
	}
}

func TestSubstringPostingsFromKeepsOnlySurvivingVariants(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "buckets", "tb.bin")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeBucket(p, map[string][]posting{
		"tcache_live": {{Off: 10, Sid: 1}},
		"tcache_dead": {{Off: 20, Sid: 2}},
		"tcache_miss": {{Off: 30, Sid: 3}},
		"tstats_live": {{Off: 10, Sid: 1}},
		"tstats_dead": {{Off: 20, Sid: 2}},
	}); err != nil {
		t.Fatal(err)
	}
	cat, err := tokenCatalogDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	posts, variants, ok, err := substringPostingsFrom(cat.dirs, []string{"cache", "stats"}, []int64{20})
	if err != nil || !ok {
		t.Fatalf("substringPostingsFrom ok=%v err=%v", ok, err)
	}
	if len(posts) != 1 || posts[0].Off != 10 {
		t.Fatalf("posts = %+v, want only offset 10", posts)
	}
	if !slices.Equal(variants["cache"], []string{"cache_live"}) {
		t.Fatalf("cache variants = %v, want [cache_live]", variants["cache"])
	}
	if !slices.Equal(variants["stats"], []string{"stats_live"}) {
		t.Fatalf("stats variants = %v, want [stats_live]", variants["stats"])
	}
	empty, emptyVars, ok, err := substringPostingsFrom(cat.dirs, []string{"cache", "absent"}, nil)
	if err != nil || !ok || len(empty) != 0 || len(emptyVars) != 0 {
		t.Fatalf("absent term = (%v, %v, %v, %v), want empty ok", empty, emptyVars, ok, err)
	}
}
