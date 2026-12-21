package main

import (
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/embed"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// An MCP server lives as long as the agent session that started it, days for
// some, and what it caches to answer quickly it used to keep for all of them:
// the token catalog alone is ~100 MB on a store of four million words, and a
// server nobody had asked anything for an hour held as much memory as one in
// the middle of a search. After a wait without a call that reads the index
// it lets the caches go and hands the memory back to the system. The
// next call reads them again, as the first call of the session did.

// startMCPIdle starts one watch for all connections of a long-lived server.
func startMCPIdle() *idleRelease {
	after := mcpDurationFrom(os.Getenv("DEJA_MCP_IDLE_RELEASE"), 5*time.Minute)
	return startIdleRelease(after, releaseCaches)
}

func storeBoundedSyncMap(m *sync.Map, key, val any, maxEntries int) {
	if _, exists := m.Load(key); !exists && maxEntries > 0 {
		n := 0
		var victim any
		var haveVictim bool
		m.Range(func(k, _ any) bool {
			if !haveVictim {
				victim, haveVictim = k, true
			}
			n++
			return n < maxEntries
		})
		if n >= maxEntries && haveVictim {
			m.Delete(victim)
		}
	}
	m.Store(key, val)
}

func releaseCaches() {
	clearHookExpMemo()
	repoSymbolMapCache.Clear()
	fileSessionDFCache.Clear()
	orientTreeCache.Clear()
	repoRemoteWordsCache.Clear()
	orientMainRepoRootCache.Clear()
	projectNamesCache.Clear()
	remoteProjectsCache.Clear()
	codexRolloutCache.Clear()
	usage.ReleaseCaches()
	index.ReleaseCaches()
	embed.ReleaseMemo()
	debug.FreeOSMemory()
}

// idleRelease releases the caches once per quiet spell. The first wait
// starts with the server, because the keeper reads the index before a call
// arrives. Further waits start when the last running call finishes.
type idleRelease struct {
	after   time.Duration
	release func()

	mu      sync.Mutex
	busy    int
	starts  uint64 // calls begun, so a timer armed before the latest knows it is stale
	timer   *time.Timer
	stopped bool
}

func startIdleRelease(after time.Duration, release func()) *idleRelease {
	if after <= 0 {
		return nil
	}
	r := &idleRelease{after: after, release: release}
	// Publish only after arming the timer under the lock: even the first
	// callback could run before AfterFunc has returned.
	r.mu.Lock()
	r.armLocked()
	r.mu.Unlock()
	return r
}

func (r *idleRelease) stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	r.disarmLocked()
}

func (r *idleRelease) disarmLocked() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// begin marks a call as running.
func (r *idleRelease) begin() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy++
	r.starts++
	r.disarmLocked()
}

// end marks a call begun as done, and starts the wait when it was the last.
func (r *idleRelease) end() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy--
	if r.busy == 0 && !r.stopped {
		r.armLocked()
	}
}

func (r *idleRelease) armLocked() {
	starts := r.starts
	r.timer = time.AfterFunc(r.after, func() { r.fire(starts) })
}

// fire releases unless a call has begun since the wait started. A call
// arriving during release waits before it can read and refill the caches.
func (r *idleRelease) fire(starts uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer == nil || r.starts != starts {
		return
	}
	r.timer = nil
	r.release()
}
