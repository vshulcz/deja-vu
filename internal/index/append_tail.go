package index

import (
	"cmp"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

// A pass that only adds records, an ordinary append or an import, writes them
// to the live log and files their postings beside the live buckets, then
// commits its manifest. Killed before the commit, it left a log longer than
// the manifest says, which reads as damage, and the next pass read every
// source again for it (#6928).

// tailPendingFile marks a live index a pass is adding records to in place. It
// holds the size the log had before. Not append.pending: a deja that knows
// only that mark would cut the log and leave the postings, which then point
// into whatever the next pass writes there. One that knows neither rebuilds.
const tailPendingFile = "tail.pending"

// beforeTailCommit, when set, runs once a pass has added its records and
// postings and before it commits them; a test fails the pass there.
var beforeTailCommit func() error

// markTail marks dir before the first record is added to it. A mark that
// cannot be written costs a killed pass the rebuild it always did, so it does
// not stop this one.
func markTail(dir string, old Manifest) {
	if hasRecordsSizeStamp(old) {
		_ = writeIndexFile(filepath.Join(dir, tailPendingFile), []byte(strconv.FormatInt(old.RecordsSize, 10)))
	}
}

// unmarkTail takes the mark away right before the manifest is committed. The
// commit writes sessions.bin first: a pass killed between the two leaves the
// new sessions' rows there, and with their records cut, one whose transcript
// is gone by the next pass would stay listed with nothing in it. From here on
// a killed pass is still rebuilt for.
func unmarkTail(dir string) error {
	if beforeTailCommit != nil {
		if err := beforeTailCommit(); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(dir, tailPendingFile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// recoverTail takes back what a pass killed between markTail and unmarkTail
// added to dir. Only a lock holder calls it. The postings go before the log is
// cut: until it is, the log is longer than the manifest committed, and a store
// this could not finish on is rebuilt as before.
func recoverTail(dir string) {
	_ = atomicfile.RecoverPending(filepath.Join(dir, tailPendingFile), func(b []byte) error {
		size, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			return err
		}
		m, err := readManifest(dir)
		if err != nil {
			return err
		}
		// Another size is a deja that does not know the mark, committing past
		// it since: the mark says nothing about what the log holds now.
		if !hasRecordsSizeStamp(m) || m.RecordsSize != size {
			return nil
		}
		fi, err := os.Stat(filepath.Join(dir, "records.bin"))
		if err != nil {
			return err
		}
		if fi.Size() <= size {
			return nil
		}
		if err := dropPostingsFrom(dir, size); err != nil {
			return err
		}
		return undoAppendErr(dir, size)
	})
}

// dropPostingsFrom drops the postings of the records at off and past it from
// every postings file of the index at dir. A file left with none stays, empty:
// the manifest may have counted it.
func dropPostingsFrom(dir string, off int64) error {
	defer invalidateDerivedSnapshot(dir)
	buckets := filepath.Join(dir, "buckets")
	entries, err := os.ReadDir(buckets)
	if err != nil {
		return err
	}
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed error
	)
	work := make(chan string)
	for range min(runtime.NumCPU(), 8) {
		wg.Go(func() {
			for p := range work {
				if err := dropFilePostingsFrom(p, off); err != nil {
					mu.Lock()
					failed = cmp.Or(failed, err)
					mu.Unlock()
				}
			}
		})
	}
	for _, e := range entries {
		p := filepath.Join(buckets, e.Name())
		switch {
		case e.IsDir():
		case isPostingsFile(e.Name()):
			work <- p
		case isTempIndexArtifact(e.Name()):
			// Half of a postings file the pass was writing.
			_ = os.Remove(p)
		}
	}
	close(work)
	wg.Wait()
	return failed
}

// dropFilePostingsFrom is dropPostingsFrom for the postings file at p, which
// is written again only when it holds any.
func dropFilePostingsFrom(p string, off int64) error {
	data, err := readBucketFile(p)
	if err != nil {
		return err
	}
	dropped := false
	for tok, posts := range data {
		n := sort.Search(len(posts), func(i int) bool { return posts[i].Off >= off })
		if n == len(posts) {
			continue
		}
		dropped = true
		if n == 0 {
			delete(data, tok)
		} else {
			data[tok] = posts[:n]
		}
	}
	if !dropped {
		return nil
	}
	return writeBucket(p, data)
}
