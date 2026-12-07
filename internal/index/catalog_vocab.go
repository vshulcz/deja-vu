package index

import (
	"errors"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// The catalog used to hold the store's vocabulary three times over: every
// bucket's directory with a string per token, a map of every distinct token,
// and the same tokens again as a slice per rune length. On a store of 4M
// distinct tokens that was 550 MB of a long-lived MCP server's heap for 57 MB
// of text, and it stayed there for the life of the process.
//
// vocab is that vocabulary held once: one string with every distinct token in
// it, each followed by a zero byte. No token holds one — a word blanked in
// place is written over with zeros, and a directory keeps no token for it
// (isBlankedWord) — so the zero is where a token ends, and a token is named by
// the offset it starts at.
//
// The tokens are ordered by rune-length bucket (tokenBucket), then by bytes,
// so the tokens of one length are one stretch of the string, which is the walk
// the close tier makes, and a token is found by binary search. cells marks
// where each length and first byte starts, so that search is over a few
// hundred tokens rather than millions.
type vocab struct {
	text string
	// cells[b*256+c] is where the tokens of length bucket b whose first byte
	// is c start in text; the empty token counts as first byte 0. One more
	// entry at the end closes the last cell.
	cells []uint32
	n     int
}

// identifierBuckets is where the buckets of the tokens that are identifiers
// rather than words (isIdentifier) start: one per length again, past every
// bucket of words, so a walk over lengths never reaches them while has still
// finds them where tokenBucket puts them. Kept by length, a cell of them is
// as short as a cell of words, which is what keeps the build's sort cheap.
const identifierBuckets = maxIndexedTokenLen + 2

const vocabBuckets = 2 * identifierBuckets

// noToken is a directory slot that holds no token: the postings block of a
// word blanked in place, kept so the offsets of the blocks after it still add
// up.
const noToken = math.MaxUint32

// dirToken is one entry of a bucket's directory as it is kept in memory
// (cachedBucketDir): its token as an offset into the text that holds it, and
// the length of its postings block. The block's offset is the running sum of
// the lengths before it, as it is in the file.
type dirToken struct {
	tok, n uint32
}

// errCatalogTooLarge is a vocabulary past what a 32-bit offset can name: four
// gigabytes of distinct words, which no transcript store comes near.
var errCatalogTooLarge = errors.New("token catalog exceeds 4 GiB")

// tokenBucket is the bucket of tok: its length, counted in runes as the close
// tier counts them, past identifierBuckets for an identifier.
func tokenBucket(tok string) int {
	if isASCIIString(tok) {
		if isIdentifier(tok) {
			return identifierBuckets + bucketFor(len(tok))
		}
		return bucketFor(len(tok))
	}
	return bucketFor(utf8.RuneCountInString(tok))
}

// The catalog serves the tiers that guess at what a reader meant: the close
// spelling, the other forms of a word, a word glued to another, a mark left
// off. On a real store a fifth of its tokens are no word anyone types —
// numbers, hashes and generated IDs — and no typo leads to one: 6168 is not a
// misspelling of 6169, and a correction that offers it is noise. They stay in
// the catalog for what it answers exactly (has; the close tier's own term; the
// part-of-word step, which finds a hash from its first characters) and out of
// the walks.
//
// isIdentifier is narrow on purpose: a word with a digit or two in it — k3s,
// ipv6, utf8, x86, mp3, h264, sha256, v1beta1, utf8mb4, i18n, 2fa — is a word,
// and so is a name a reader types from memory: nvme0n1p1, enp0s31f6,
// enp129s0f0np0, libqt5core5a. An identifier is ASCII and either all digits;
// or eight or more hex digits, at least one of them a digit and one a letter;
// or sixteen characters or more of letters and digits alternating in five runs
// or more, which is what a token, a key or a base64 fragment looks like and
// what nothing typed by hand does.
//
// The catalog asks it of every token it builds from, so it reads a byte's
// class from a table rather than branching on it — a hash alternates digits
// and letters at random, which no branch predicts — and a word leaves at its
// first letter no identifier of its length can hold: below eight characters
// only a number qualifies, below sixteen only a number or a hash.
func isIdentifier(tok string) bool {
	n := len(tok)
	if n == 0 {
		return false
	}
	stop := byte(identOther)
	switch {
	case n < 8:
		stop = identHex | identLetter | identOther
	case n < 16:
		stop = identLetter | identOther
	}
	seen, runs := byte(0), 1
	prev := identClass[tok[0]] & identDigit
	for i := range n {
		k := identClass[tok[i]]
		if k&stop != 0 {
			return false
		}
		seen |= k
		d := k & identDigit
		runs += int(d ^ prev)
		prev = d
	}
	switch seen {
	case identDigit:
		return true
	case identDigit | identHex:
		return n >= 8
	}
	return runs >= 5 && n >= 16
}

// The classes of a byte isIdentifier tells apart.
const (
	identDigit  = 1 << iota // 0-9
	identHex                // a-f
	identLetter             // g-z, A-Z
	identOther              // anything else, which no identifier holds
)

var identClass = func() (t [256]byte) {
	for i := range t {
		switch c := byte(i); {
		case c >= '0' && c <= '9':
			t[i] = identDigit
		case c >= 'a' && c <= 'f':
			t[i] = identHex
		case c >= 'g' && c <= 'z' || c >= 'A' && c <= 'Z':
			t[i] = identLetter
		default:
			t[i] = identOther
		}
	}
	return t
}()

func tokenCell(b int, tok string) int {
	if tok == "" {
		return b * 256
	}
	return b*256 + int(tok[0])
}

// has reports whether tok is in the vocabulary.
func (v *vocab) has(tok string) bool {
	c := tokenCell(tokenBucket(tok), tok)
	lo, hi := int(v.cells[c]), int(v.cells[c+1])
	// lo and hi stay on token starts; mid falls anywhere, and the token that
	// holds it starts after the zero before it.
	for lo < hi {
		mid := lo + (hi-lo)/2
		start := lo + strings.LastIndexByte(v.text[lo:mid], 0) + 1
		end := start + strings.IndexByte(v.text[start:], 0)
		switch c := strings.Compare(v.text[start:end], tok); {
		case c == 0:
			return true
		case c < 0:
			lo = end + 1
		default:
			hi = start
		}
	}
	return false
}

// eachIn visits every token of the length buckets lo through hi, in order.
func (v *vocab) eachIn(lo, hi int, fn func(string)) {
	if lo > hi {
		return
	}
	s := v.text[v.cells[lo*256]:v.cells[(hi+1)*256]]
	for s != "" {
		i := strings.IndexByte(s, 0)
		fn(s[:i])
		s = s[i+1:]
	}
}

// each visits every token the walks see: every bucket of words, without the
// identifiers.
func (v *vocab) each(fn func(string)) {
	v.eachIn(0, identifierBuckets-1, fn)
}

// readBucketDirAt reads the directory of the bucket file at p.
func readBucketDirAt(p string) (bucketDir, error) {
	d, f, err := openDirOf(p)
	if err != nil {
		return bucketDir{}, err
	}
	_ = f.Close()
	return bucketDir{path: p, dir: d}, nil
}

// newCatalogIndex builds the catalog from the directories of every bucket and
// overlay: the vocabulary once, and each directory naming its tokens in it,
// for the part-of-word step and for lookups. It takes the directories over.
func newCatalogIndex(files []bucketDir) (*tokenIndex, error) {
	total := 0
	for _, f := range files {
		for _, t := range f.dir.toks {
			if t.tok != noToken {
				total++
			}
		}
	}
	// Grouped by cell with a counting sort and sorted within each cell, which
	// on a real store is a few hundred tokens and mostly in order already: one
	// sort of four million strings cost more than the whole catalog used to.
	// Each token keeps the directory slot that named it, to name it again in
	// the vocabulary; a directory that keeps whole keys (cachedBucketDir)
	// keeps its own text.
	type ref struct {
		tok  string
		slot *uint32
	}
	cellOf := make([]uint16, total)
	counts := make([]int, vocabBuckets*256+1)
	e := 0
	for _, f := range files {
		for j, t := range f.dir.toks {
			if t.tok == noToken {
				continue
			}
			tok := f.dir.token(j)
			c := tokenCell(tokenBucket(tok), tok)
			cellOf[e] = uint16(c) //nolint:gosec // fewer than 65536 cells
			counts[c+1]++
			e++
		}
	}
	for c := 1; c < len(counts); c++ {
		counts[c] += counts[c-1]
	}
	refs := make([]ref, total)
	next := slices.Clone(counts)
	e = 0
	for _, f := range files {
		for j, t := range f.dir.toks {
			if t.tok == noToken {
				continue
			}
			c := cellOf[e]
			r := ref{tok: f.dir.token(j)}
			if !f.dir.keys {
				r.slot = &f.dir.toks[j].tok
			}
			refs[next[c]] = r
			next[c]++
			e++
		}
	}
	size := 0
	for c := range len(counts) - 1 {
		cell := refs[counts[c]:counts[c+1]]
		slices.SortFunc(cell, func(a, b ref) int { return strings.Compare(a.tok, b.tok) })
		for i, r := range cell {
			if i == 0 || r.tok != cell[i-1].tok {
				size += len(r.tok) + 1
			}
		}
	}
	if size >= noToken {
		return nil, errCatalogTooLarge
	}
	var text strings.Builder
	text.Grow(size)
	v := vocab{cells: make([]uint32, len(counts))}
	for c := range len(counts) - 1 {
		v.cells[c] = uint32(text.Len()) //nolint:gosec // size < noToken
		cell := refs[counts[c]:counts[c+1]]
		var at uint32
		for i, r := range cell {
			if i == 0 || r.tok != cell[i-1].tok {
				at = uint32(text.Len()) //nolint:gosec // size < noToken
				text.WriteString(r.tok)
				text.WriteByte(0)
				v.n++
			}
			if r.slot != nil {
				*r.slot = at
			}
		}
	}
	v.cells[len(counts)-1] = uint32(text.Len()) //nolint:gosec // size < noToken
	v.text = text.String()

	idx := &tokenIndex{vocab: v, dirs: files}
	if len(files) > 0 {
		idx.dirOf = make(map[string]*cachedBucketDir, len(files))
	}
	for _, f := range files {
		if !f.dir.keys {
			f.dir.text = v.text
		}
		idx.dirOf[f.path] = f.dir
	}
	idx.each(func(tok string) {
		if isASCIIString(tok) {
			return // no ASCII byte is a combining mark
		}
		if hasMark(tok) {
			idx.marked = append(idx.marked, tok)
		}
		if strings.ContainsAny(tok, "äöüß") {
			idx.umlauted = append(idx.umlauted, tok)
		}
	})
	return idx, nil
}
