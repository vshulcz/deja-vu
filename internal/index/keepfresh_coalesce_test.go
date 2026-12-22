package index

import (
	"io"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vshulcz/deja-vu/internal/query"
)

func appendLineAt(t *testing.T, path, line string, at time.Time) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte(line)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestKeepFreshCoalescesHotStreamingAppendsWhenUnqueried(t *testing.T) {
	dir, path := keepFreshStore(t)
	synctest.Test(t, func(t *testing.T) {
		const every = 5 * time.Second
		var staleCount int
		stop := KeepFresh(dir, every, func() { staleCount++ }, io.Discard)
		defer stop()
		k := keptFresh(dir)
		synctest.Wait()
		if !k.checkedOnce() {
			t.Fatal("keeper did not run startup check")
		}
		if _, err := EnsureForSearchStale(dir, query.Options{All: true}, io.Discard); err != nil {
			t.Fatal(err)
		}

		beforeStamp := Stamp(dir)
		beforeBytes := indexedBytes(t, dir)

		appendLineAt(t, path, claudeLine("s1", "2026-01-01T00:02:00Z", "ember cobalt"), time.Now())
		time.Sleep(every + 50*time.Millisecond)
		synctest.Wait()

		k.mu.Lock()
		runs1 := k.runs
		k.mu.Unlock()
		if runs1 < 2 {
			t.Fatalf("runs after first hot tick = %d, want >= 2", runs1)
		}
		if !k.deferred.Load() {
			t.Fatal("expected first hot append to be deferred")
		}
		if Stamp(dir) != beforeStamp || indexedBytes(t, dir) != beforeBytes {
			t.Fatalf("hot streaming append rewrote index prematurely: stamp %q->%q bytes %d->%d", beforeStamp, Stamp(dir), beforeBytes, indexedBytes(t, dir))
		}
		if staleCount != 0 {
			t.Fatalf("deferred hot append called onStale %d times", staleCount)
		}

		appendLineAt(t, path, claudeLine("s1", "2026-01-01T00:03:00Z", "quartz osprey"), time.Now())
		time.Sleep(every + 50*time.Millisecond)
		synctest.Wait()

		if Stamp(dir) != beforeStamp || indexedBytes(t, dir) != beforeBytes {
			t.Fatalf("second hot append rewrote index prematurely: bytes %d->%d", beforeBytes, indexedBytes(t, dir))
		}

		// Stop writing and let the transcript settle past keepActiveWriteSettle.
		time.Sleep(keepActiveWriteSettle + every)
		synctest.Wait()

		if k.deferred.Load() {
			t.Fatal("settled append remained deferred")
		}
		if Stamp(dir) == beforeStamp || indexedBytes(t, dir) <= beforeBytes {
			t.Fatalf("settled append was not absorbed: stamp %q->%q bytes %d->%d", beforeStamp, Stamp(dir), beforeBytes, indexedBytes(t, dir))
		}
		for _, tok := range []string{"ember", "osprey"} {
			got, err := Search(dir, query.Options{Query: tok, All: true})
			if err != nil || len(got) != 1 {
				t.Fatalf("Search %q: len=%d err=%v, want 1", tok, len(got), err)
			}
		}
	})
}

func TestKeepFreshQueryWakesDeferredStreamingAppend(t *testing.T) {
	dir, path := keepFreshStore(t)
	synctest.Test(t, func(t *testing.T) {
		const every = 5 * time.Second
		stop := KeepFresh(dir, every, nil, io.Discard)
		defer stop()
		k := keptFresh(dir)
		synctest.Wait()
		if _, err := EnsureForSearchStale(dir, query.Options{All: true}, io.Discard); err != nil {
			t.Fatal(err)
		}

		beforeStamp := Stamp(dir)
		beforeBytes := indexedBytes(t, dir)

		appendLineAt(t, path, claudeLine("s1", "2026-01-01T00:02:00Z", "cobalt osprey"), time.Now())
		time.Sleep(every + 50*time.Millisecond)
		synctest.Wait()

		if !k.deferred.Load() || Stamp(dir) != beforeStamp {
			t.Fatalf("expected append to be deferred: deferred=%v stampChanged=%v", k.deferred.Load(), Stamp(dir) != beforeStamp)
		}

		// Incoming query wakes the keeper immediately without waiting 30s.
		if _, err := EnsureForSearchStale(dir, query.Options{All: true}, io.Discard); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		if k.deferred.Load() {
			t.Fatal("query did not clear deferred flag")
		}
		if Stamp(dir) == beforeStamp || indexedBytes(t, dir) <= beforeBytes {
			t.Fatalf("query did not wake deferred append: bytes %d->%d", beforeBytes, indexedBytes(t, dir))
		}
		got, err := Search(dir, query.Options{Query: "osprey", All: true})
		if err != nil || len(got) != 1 {
			t.Fatalf("Search osprey: len=%d err=%v, want 1", len(got), err)
		}
	})
}
