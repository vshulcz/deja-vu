package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/vshulcz/deja-vu/internal/embed"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestSidecarNoticeFlagsConcurrentRace(t *testing.T) {
	saidSidecarUnreadable.Store(false)
	saidSidecarStale.Store(false)
	t.Cleanup(func() {
		saidSidecarUnreadable.Store(false)
		saidSidecarStale.Store(false)
	})

	dir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(embed.Path(dir), []byte("DJVE\x01\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("unreadable_concurrent", func(t *testing.T) {
		saidSidecarUnreadable.Store(false)
		const workers = 16
		var nonEmpty atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if msg := unreadableSidecarNote(dir, errors.New("corrupt header")); msg != "" {
					nonEmpty.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if got := nonEmpty.Load(); got != 1 {
			t.Fatalf("unreadableSidecarNote emitted %d notices concurrently, want 1", got)
		}
	})

	t.Run("stale_concurrent", func(t *testing.T) {
		saidSidecarStale.Store(false)
		const workers = 16
		var nonEmpty atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if msg := staleSidecarNote(); msg != "" {
					nonEmpty.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if got := nonEmpty.Load(); got != 1 {
			t.Fatalf("staleSidecarNote emitted %d notices concurrently, want 1", got)
		}
	})

	t.Run("maybe_rerank_and_semantic_concurrent", func(t *testing.T) {
		t.Setenv("DEJA_EMBED_OFF", "0")
		t.Setenv("DEJA_EMBED", "")
		saidSidecarUnreadable.Store(false)
		null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = null.Close() }()

		const workers = 8
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range workers {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				<-start
				if id%2 == 0 {
					maybeRerank(dir, nil, search.Options{Query: "pool"}, null)
				} else {
					maybeSemantic(dir, nil, search.Options{Query: "pool"}, null)
				}
			}(i)
		}
		close(start)
		wg.Wait()
	})
}
