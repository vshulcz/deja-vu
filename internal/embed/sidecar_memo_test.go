package embed

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

// A sidecar read twice by one process is parsed once, and a rewrite of the file
// is seen by the next read.
func TestReadIsMemoisedUntilTheFileChanges(t *testing.T) {
	dir, records := threeSessionStore(t)
	mk := func(n int) Sidecar {
		vs := make([]Vector, 0, n)
		for _, r := range records[:n] {
			vs = append(vs, Vector{Offset: r.Offset, Key: r.Record.Key, Values: []float32{1, 0}})
		}
		return Sidecar{Model: "m", Generation: "g", Dim: 2, Covered: n, Vectors: vs}
	}
	if err := write(dir, mk(1)); err != nil {
		t.Fatal(err)
	}
	a, err := Read(dir)
	if err != nil || len(a.Vectors) != 1 {
		t.Fatalf("first read = %d vectors, err %v", len(a.Vectors), err)
	}
	if b, _ := Read(dir); len(b.Vectors) != 1 || &b.Vectors[0] != &a.Vectors[0] {
		t.Fatal("the second read parsed the file again")
	}
	if err := write(dir, mk(2)); err != nil {
		t.Fatal(err)
	}
	if c, _ := Read(dir); len(c.Vectors) != 2 {
		t.Fatalf("a rewritten sidecar read as %d vectors, want 2", len(c.Vectors))
	}
}

// The memo lets go of the vectors once no read has asked for them for memoIdle,
// so a long-lived process does not keep them between questions.
func TestReadMemoIsDroppedWhenIdle(t *testing.T) {
	dir, records := threeSessionStore(t)
	old := memoIdle
	memoIdle = 20 * time.Millisecond
	t.Cleanup(func() { memoIdle = old })
	car := Sidecar{Model: "m", Generation: "g", Dim: 2, Covered: 1, Vectors: []Vector{{Offset: records[0].Offset, Key: records[0].Record.Key, Values: []float32{1, 0}}}}
	if err := write(dir, car); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		readMemo.Lock()
		held := readMemo.car.Vectors != nil
		readMemo.Unlock()
		if !held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the memo still holds the vectors after it went idle")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if again, err := Read(dir); err != nil || len(again.Vectors) != 1 {
		t.Fatalf("read after the memo was dropped = %d vectors, err %v", len(again.Vectors), err)
	}
}

// Vectors are used only by the model and passage prefix that made them.
func TestMadeMatchesModelAndPassagePrefix(t *testing.T) {
	saidModelMismatch.Store(false)
	e5 := &Client{Model: "e5", PassagePrefix: "passage: "}
	if !e5.Made(Sidecar{Model: "e5|passage: "}) || !e5.Made(Sidecar{}) {
		t.Fatal("the client's own vectors were refused")
	}
	if e5.Made(Sidecar{Model: "e5"}) || (&Client{Model: "e5"}).Made(Sidecar{Model: "e5|passage: "}) || e5.Made(Sidecar{Model: "nomic|passage: "}) {
		t.Fatal("vectors of another model or prefix were taken")
	}
	if n := e5.MadeNote(Sidecar{Model: "e5"}); !strings.Contains(n, `"e5"`) || !strings.Contains(n, `"e5|passage: "`) {
		t.Fatalf("note = %q", n)
	}
	if e5.MadeNote(Sidecar{Model: "e5"}) != "" {
		t.Fatal("the note was repeated")
	}
}

// memoSidecar is a sidecar of n two-value vectors over the first n records; the
// byte size of the file depends on n alone, not on x.
func memoSidecar(records []index.OffsetRecord, n int, x float32) Sidecar {
	vs := make([]Vector, 0, n)
	for _, r := range records[:n] {
		vs = append(vs, Vector{Offset: r.Offset, Key: r.Record.Key, Values: []float32{x, 0}})
	}
	return Sidecar{Model: "m", Generation: "g", Dim: 2, Covered: n, Vectors: vs}
}

// A rewrite through write is seen by the next read even when the new file has
// the size and the modification time of the one the memo holds.
func TestWriteDropsTheMemoEvenWhenSizeAndTimeAreUnchanged(t *testing.T) {
	dir, records := threeSessionStore(t)
	if err := write(dir, memoSidecar(records, 2, 1)); err != nil {
		t.Fatal(err)
	}
	if a, err := Read(dir); err != nil || a.Vectors[0].Values[0] != 1 {
		t.Fatalf("first read = %+v, err %v", a.Vectors, err)
	}
	st, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := write(dir, memoSidecar(records, 2, 7)); err != nil {
		t.Fatal(err)
	}
	// The clock of a coarse file system, or two writes in one tick.
	if err := os.Chtimes(Path(dir), st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(Path(dir)); err != nil || now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
		t.Fatalf("the rewrite does not look like the old file (%v), so this measures nothing", err)
	}
	if b, err := Read(dir); err != nil || b.Vectors[0].Values[0] != 7 {
		t.Fatalf("the read after a rewrite = %+v, err %v; want the new vectors", b.Vectors, err)
	}
}

// The memo is trusted for one file only: a file with another size, another
// modification time or another path is parsed afresh, whichever of the three
// still matches. The files here are changed behind write's back.
func TestReadMemoNoticesAChangedSizeTimeOrPath(t *testing.T) {
	dir, records := threeSessionStore(t)
	other := t.TempDir()
	// contents writes a sidecar into a scratch directory and returns its bytes.
	// It goes through write, which drops the memo, so every file is made before
	// the first read.
	contents := func(n int, x float32) []byte {
		t.Helper()
		if err := write(other, memoSidecar(records, n, x)); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(Path(other))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	put := func(target string, b []byte, mod time.Time) {
		t.Helper()
		if err := os.WriteFile(Path(target), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(Path(target), mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	one, two, five, nine := contents(1, 1), contents(2, 1), contents(2, 5), contents(2, 9)
	mod := time.Now().Add(-time.Hour).Truncate(time.Second)
	put(dir, one, mod)
	if a, err := Read(dir); err != nil || len(a.Vectors) != 1 || a.Vectors[0].Values[0] != 1 {
		t.Fatalf("first read = %+v, err %v", a.Vectors, err)
	}

	// Another size, the same time.
	put(dir, two, mod)
	if b, err := Read(dir); err != nil || len(b.Vectors) != 2 {
		t.Fatalf("a file of another size read as %d vectors, err %v; want 2", len(b.Vectors), err)
	}

	// The same size, another time.
	put(dir, five, mod.Add(time.Minute))
	if c, err := Read(dir); err != nil || c.Vectors[0].Values[0] != 5 {
		t.Fatalf("a file of another time read as %+v, err %v; want the new vectors", c.Vectors, err)
	}

	// Another path, the same size and time.
	elsewhere := t.TempDir()
	put(dir, five, mod)
	if _, err := Read(dir); err != nil {
		t.Fatal(err)
	}
	put(elsewhere, nine, mod)
	if d, err := Read(elsewhere); err != nil || d.Vectors[0].Values[0] != 9 {
		t.Fatalf("a file at another path read as %+v, err %v; want its own vectors", d.Vectors, err)
	}
}

func TestStaleTimerDoesNotEvictFreshMemo(t *testing.T) {
	dir, records := threeSessionStore(t)
	old := memoIdle
	t.Cleanup(func() {
		memoIdle = old
		readMemo.Lock()
		clearMemoLocked()
		readMemo.Unlock()
	})
	if err := write(dir, memoSidecar(records, 1, 1)); err != nil {
		t.Fatal(err)
	}

	memoIdle = 5 * time.Millisecond
	if _, err := Read(dir); err != nil {
		t.Fatal(err)
	}

	readMemo.Lock()
	time.Sleep(15 * time.Millisecond)
	memoIdle = time.Hour
	touchMemo()
	readMemo.Unlock()

	time.Sleep(20 * time.Millisecond)
	readMemo.Lock()
	held := readMemo.car.Vectors != nil
	readMemo.Unlock()
	if !held {
		t.Fatal("stale idle timer evicted refreshed readMemo")
	}
}

func TestReadCoalescesConcurrentMisses(t *testing.T) {
	dir, records := threeSessionStore(t)
	if err := write(dir, memoSidecar(records, 2, 3)); err != nil {
		t.Fatal(err)
	}
	readMemo.Lock()
	clearMemoLocked()
	readMemo.Unlock()

	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	saved := readFileHook
	readFileHook = func(path string) (Sidecar, error) {
		calls.Add(1)
		once.Do(func() { close(entered) })
		<-release
		return saved(path)
	}
	t.Cleanup(func() { readFileHook = saved })

	const waiters = 8
	start := make(chan struct{})
	cars := make([]Sidecar, waiters)
	errs := make([]error, waiters)
	var wg sync.WaitGroup
	for i := range waiters {
		wg.Go(func() {
			<-start
			cars[i], errs[i] = Read(dir)
		})
	}
	close(start)

	<-entered
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	for i := range waiters {
		if errs[i] != nil || len(cars[i].Vectors) != 2 {
			t.Fatalf("reader %d = (%d vectors, %v), want 2 vectors", i, len(cars[i].Vectors), errs[i])
		}
		if &cars[i].Vectors[0] != &cars[0].Vectors[0] {
			t.Fatalf("reader %d parsed separate Sidecar slice instead of sharing coalesced result", i)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("readFileHook called %d times for concurrent identical Read misses, want 1", got)
	}
}

func TestReleaseMemoDropsVectorsAndRejectsAnInFlightLoad(t *testing.T) {
	dir, records := threeSessionStore(t)
	if err := write(dir, memoSidecar(records, 1, 3)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ReleaseMemo)
	readVector := func() *Vector {
		t.Helper()
		car, err := Read(dir)
		if err != nil || len(car.Vectors) != 1 {
			t.Fatalf("Read = (%d vectors, %v), want 1 vector", len(car.Vectors), err)
		}
		return &car.Vectors[0]
	}
	first := readVector()
	ReleaseMemo()
	if next := readVector(); next == first {
		t.Fatal("read after release returned the old cached vector")
	}

	ReleaseMemo()
	loading, resume := make(chan struct{}), make(chan struct{})
	saved := readFileHook
	readFileHook = func(path string) (Sidecar, error) {
		close(loading)
		<-resume
		return saved(path)
	}
	t.Cleanup(func() { readFileHook = saved })
	loaded := make(chan Sidecar, 1)
	go func() {
		car, _ := Read(dir)
		loaded <- car
	}()
	<-loading
	ReleaseMemo()
	close(resume)
	car := <-loaded
	readFileHook = saved
	if len(car.Vectors) != 1 || car.Vectors[0].Values[0] != 3 {
		t.Fatalf("the started read lost its vector: %+v", car.Vectors)
	}
	if next := readVector(); next == &car.Vectors[0] {
		t.Fatal("read after release reused the load that started before it")
	}
}

func TestMadeNoteConcurrentOnce(t *testing.T) {
	saidModelMismatch.Store(false)
	t.Cleanup(func() { saidModelMismatch.Store(false) })

	e5 := &Client{Model: "e5", PassagePrefix: "passage: "}
	const workers = 16
	var nonEmpty atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range workers {
		wg.Go(func() {
			<-start
			if note := e5.MadeNote(Sidecar{Model: "e5"}); note != "" {
				nonEmpty.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := nonEmpty.Load(); got != 1 {
		t.Fatalf("MadeNote emitted %d notices concurrently, want 1", got)
	}
}
