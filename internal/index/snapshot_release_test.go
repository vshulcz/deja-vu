package index

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// An idle MCP server lets its caches go; the next read builds them again from
// disk, and a catalog a call finished building across the release is not kept.
func TestReleaseCachesDropsWhatTheNextReadRebuilds(t *testing.T) {
	resetAllSnapshotsForTest()
	t.Cleanup(resetAllSnapshotsForTest)
	dir := t.TempDir()
	p := filepath.Join(dir, "buckets", "tc.bin")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeBucket(p, map[string][]posting{"tcache": {{Off: 9, Sid: 2}}}); err != nil {
		t.Fatal(err)
	}

	first, err := tokenIndexCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again, againErr := tokenIndexCached(dir); againErr != nil || again != first {
		t.Fatalf("the catalog was not cached: %p then %p (%v)", first, again, againErr)
	}
	epoch := snapshotEpoch(dir)
	sig, err := bucketsSignature(dir)
	if err != nil {
		t.Fatal(err)
	}

	ReleaseCaches()
	if got := snapshotEpoch(dir); got != 0 {
		t.Fatalf("the snapshot survived the release at epoch %d", got)
	}
	if storeCatalogAtEpoch(dir, epoch, sig, first) {
		t.Fatal("a catalog built before the release was cached after it")
	}
	next, err := tokenIndexCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if next == first {
		t.Fatal("the next read was answered from the released catalog")
	}
	if !next.has("cache") {
		t.Fatal("the rebuilt catalog lost its token")
	}
}

func TestReleaseCachesRestsKeepFreshUntilAQuery(t *testing.T) {
	dir, path := keepFreshStore(t)
	t.Cleanup(resetAllSnapshotsForTest)
	synctest.Test(t, func(t *testing.T) {
		const every = time.Second
		stop := KeepFresh(dir, every, nil, io.Discard)
		defer stop()
		k := keptFresh(dir)
		synctest.Wait()
		if !k.checkedOnce() {
			t.Fatal("keeper did not check the index on startup")
		}
		k.verdict()
		before := indexedBytes(t, dir)
		writeLines(t, path, claudeLine("s1", "2026-01-01T00:01:00Z", "heron lantern"), claudeLine("s1", "2026-01-01T00:02:00Z", "quartz meadow"))

		ReleaseCaches()
		time.Sleep(3*every + every/2)
		synctest.Wait()
		if got := snapshotEpoch(dir); got != 0 {
			t.Fatalf("a periodic check refilled the released snapshot at epoch %d", got)
		}
		if got := indexedBytes(t, dir); got != before {
			t.Fatalf("a resting keeper indexed an append: %d -> %d bytes", before, got)
		}

		k.verdict()
		synctest.Wait()
		if got := indexedBytes(t, dir); got <= before {
			t.Fatalf("the next query did not wake the keeper: %d -> %d bytes", before, got)
		}
	})
}
