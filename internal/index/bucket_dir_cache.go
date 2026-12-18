package index

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// Every postings read starts with the bucket's directory, the list of the
// tokens in that file, and each read parsed it off disk again: on a
// 19,000-session store that was 18 MB of allocation and a few percent of the
// CPU of every recall, for files that change only when the index is written.
// A long-lived process keeps them here.
//
// An entry is the directory of one file, and is used only for that file: the
// reader opens the file it reads from anyway, and a stat of that handle that
// does not match the entry's sends it back to the disk. A rebuild renames
// every file it writes into place, so a new file is a new identity, and a word
// blanked in place changes the time. On top of that the whole cache is
// dropped whenever the manifest cache takes another generation of the index
// (manifest_cache.go): a publish here or in another process, so directories of
// files no generation names are not kept.
//
// The entries are shared: callers must not modify them.
//
// The token catalog reads every directory of the index too, and keeps them
// for the part-of-word step. While it is cached, a directory it holds is the
// one a lookup gets, rather than a second copy of the same tokens: on a store
// of four million tokens, thirty recalls had cached 110 MB of directories,
// more than the whole catalog.

// cachedBucketDir is one bucket file's directory and the file it was read
// from: its entries in file order, a word blanked in place among them as
// noToken so the blocks after it are still where the running sum says. A live
// entry names its token by where it starts in text, where each ends at a zero
// byte (see vocab): without the "t" every key the index writes starts with,
// or, in a file holding some other key, the whole key (keys). text is the
// file's own for a directory read on its own, and the catalog's vocabulary
// for one the catalog read.
type cachedBucketDir struct {
	stat  os.FileInfo
	start uint64 // where the first block begins
	toks  []dirToken
	text  string
	keys  bool
	// sums[k] is where the block of toks[k*dirSumStride] begins, so a lookup
	// adds up a few blocks rather than every one before its own.
	sums []uint64
	// sorted says the live tokens are in order, as writeBucket leaves them,
	// so a lookup can halve. A word blanked in place breaks the order.
	sorted bool
}

const dirSumStride = 64

// readDirOf reads the directory of the bucket file f, which fi describes.
func readDirOf(f *indexBlobFile, fi os.FileInfo) (*cachedBucketDir, error) {
	r, size, err := bucketDirReader(f, fi)
	if err != nil {
		return nil, err
	}
	d := &cachedBucketDir{stat: fi}
	var text strings.Builder
	d.start, err = scanBucketDir(r, size, func(count uint64) {
		d.toks = make([]dirToken, 0, count)
		const maxPrealloc = 64 << 20
		est := maxPrealloc
		if c := cap(d.toks); c < maxPrealloc/12 {
			est = c * 12
		}
		if est > 0 {
			text.Grow(est)
		}
	}, func(tok []byte, n uint32) {
		// isBlankedWord, on the bytes as read.
		if bytes.IndexByte(tok, 0) >= 0 || bytes.IndexByte(tok, 0xff) >= 0 {
			d.toks = append(d.toks, dirToken{tok: noToken, n: n})
			return
		}
		d.keys = d.keys || len(tok) == 0 || tok[0] != 't'
		d.toks = append(d.toks, dirToken{tok: uint32(text.Len()), n: n}) //nolint:gosec // checked against noToken below
		text.Write(tok)
		text.WriteByte(0)
	})
	if err != nil {
		return nil, err
	}
	if text.Len() >= noToken {
		return nil, errCatalogTooLarge
	}
	d.text = text.String()
	if !d.keys {
		// Every key is a token behind its "t": name the token.
		for i := range d.toks {
			if d.toks[i].tok != noToken {
				d.toks[i].tok++
			}
		}
	}
	d.index()
	return d, nil
}

// index fills in sums and sorted from toks and text.
func (d *cachedBucketDir) index() {
	d.sums = make([]uint64, 0, (len(d.toks)+dirSumStride-1)/dirSumStride)
	d.sorted = true
	off, prev := d.start, -1
	for i, t := range d.toks {
		if i%dirSumStride == 0 {
			d.sums = append(d.sums, off)
		}
		off += uint64(t.n)
		if t.tok == noToken {
			continue
		}
		if prev >= 0 && d.name(prev) > d.name(i) {
			d.sorted = false
		}
		prev = i
	}
}

// openDirOf opens the bucket file at p and reads its directory. The file is
// left open for the caller to read blocks from.
func openDirOf(p string) (*cachedBucketDir, *indexBlobFile, error) {
	f, err := openIndexBlobFile(p)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	d, err := readDirOf(f, fi)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return d, f, nil
}

// name is what the live entry i holds in text: its token, or its whole key
// when the directory keeps keys.
func (d *cachedBucketDir) name(i int) string {
	rest := d.text[d.toks[i].tok:]
	return rest[:strings.IndexByte(rest, 0)]
}

// token is the live entry i's token: its key without the "t", as the catalog
// has always had it.
func (d *cachedBucketDir) token(i int) string {
	if d.keys {
		return strings.TrimPrefix(d.name(i), "t")
	}
	return d.name(i)
}

// off is where the block of entry i begins.
func (d *cachedBucketDir) off(i int) uint64 {
	k := i / dirSumStride
	off := d.sums[k]
	for _, t := range d.toks[k*dirSumStride : i] {
		off += uint64(t.n)
	}
	return off
}

// find is the entry of the key tok.
func (d *cachedBucketDir) find(tok string) (bucketEntry, bool) {
	name := tok
	if !d.keys {
		var ok bool
		if name, ok = strings.CutPrefix(tok, "t"); !ok {
			return bucketEntry{}, false // every key here is a token behind a "t"
		}
	}
	if d.sorted {
		lo, hi := 0, len(d.toks)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			// The live entry at or after mid; the blanked ones before it are
			// nobody's.
			i := mid
			for i < hi && d.toks[i].tok == noToken {
				i++
			}
			if i == hi {
				hi = mid
				continue
			}
			switch c := strings.Compare(d.name(i), name); {
			case c == 0:
				return bucketEntry{tok: tok, off: d.off(i), n: d.toks[i].n}, true
			case c < 0:
				lo = i + 1
			default:
				hi = mid
			}
		}
		return bucketEntry{}, false
	}
	for i, t := range d.toks {
		if t.tok != noToken && d.name(i) == name {
			return bucketEntry{tok: tok, off: d.off(i), n: t.n}, true
		}
	}
	return bucketEntry{}, false
}

// entries is the directory's live entries in file order, each with its token
// rather than its key.
func (d *cachedBucketDir) entries(yield func(bucketEntry) bool) {
	off := d.start
	for i, t := range d.toks {
		at := off
		off += uint64(t.n)
		if t.tok == noToken {
			continue
		}
		if !yield(bucketEntry{tok: d.token(i), off: at, n: t.n}) {
			return
		}
	}
}

// bucketDirOf is the directory of the bucket file f, just opened from p: the
// cached one while f is the file it was read from, read off f otherwise.
func bucketDirOf(p string, f *indexBlobFile) (*cachedBucketDir, error) {
	dir := filepath.Dir(filepath.Dir(p))
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	norm := normSnapshotDir(dir)
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	d := snap.byPath[p]
	if (d == nil || !sameFileVersion(d.stat, fi)) && snap.catalogOK {
		d = snap.catalogIdx.dirOf[p]
	}
	if d != nil && sameFileVersion(d.stat, fi) {
		snapshots.touchLocked(norm)
		snapshots.mu.Unlock()
		return d, nil
	}
	wantEpoch := snap.epoch
	snapshots.mu.Unlock()
	d, err = readDirOf(f, fi)
	if err != nil {
		return nil, err
	}
	storeBucketDirAtEpoch(dir, wantEpoch, p, d)
	return d, nil
}

// sameFileVersion reports whether two stats saw the same file, unchanged: the
// same file, not one of the same size, since a rebuild renames a new bucket in
// and a coarse clock can give it the old time.
func sameFileVersion(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// dropBucketDirs forgets the cached directories of the index in dir.
func dropBucketDirs(dir string) {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return
	}
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	snap.byPath = nil
	snap.catalogOK, snap.catalogIdx, snap.catalogSig = false, nil, ""
	snap.cooccurStat, snap.cooccurMap = nil, nil
	snap.epoch = snapshots.nextEpochLocked()
	snapshots.touchLocked(norm)
	snapshots.mu.Unlock()
}
