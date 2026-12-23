package main

import (
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestMCPIdleReleaseFromEnv(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"":       5 * time.Minute,
		"0":      0,
		"2.5":    2500 * time.Millisecond,
		"10m":    10 * time.Minute,
		"junk":   5 * time.Minute,
		"-1":     5 * time.Minute,
		"-1m":    5 * time.Minute,
		"-0":     5 * time.Minute,
		"-0.5ns": 5 * time.Minute,
		"+Inf":   5 * time.Minute,
		"1e10":   5 * time.Minute,
	} {
		t.Run(in, func(t *testing.T) {
			t.Setenv("DEJA_MCP_IDLE_RELEASE", in)
			synctest.Test(t, func(t *testing.T) {
				r := startMCPIdle()
				defer r.stop()
				var got time.Duration
				if r != nil {
					got = r.after
				}
				if got != want {
					t.Fatalf("DEJA_MCP_IDLE_RELEASE=%q gives %v, want %v", in, got, want)
				}
			})
		})
	}
}

func TestIdleReleaseWaitsForQuiet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const after = time.Minute
		var released atomic.Int32
		r := startIdleRelease(after, func() { released.Add(1) })
		defer r.stop()
		check := func(wait time.Duration, want int32) {
			t.Helper()
			time.Sleep(wait)
			synctest.Wait()
			if got := released.Load(); got != want {
				t.Fatalf("released %d times, want %d", got, want)
			}
		}

		check(after/2, 0)
		check(after/2, 1)
		check(2*after, 1)

		r.begin()
		r.end()
		check(after/2, 1)
		r.begin()
		check(after, 1)
		r.end()
		check(after/2, 1)
		check(after/2, 2)

		r.begin()
		r.stop()
		r.end()
		check(2*after, 2)
	})
}

// Requests on different connections can overlap. A release must wait for
// the last of them, not just for whichever one finished most recently.
func TestIdleReleaseUnderConcurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const after = time.Minute
		var released atomic.Int32
		r := startIdleRelease(after, func() { released.Add(1) })
		defer r.stop()

		finish := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			r.begin()
			<-finish
			r.end()
		})
		synctest.Wait()
		var shorter sync.WaitGroup
		for range 8 {
			shorter.Go(func() {
				for range 200 {
					r.begin()
					r.end()
				}
			})
		}
		shorter.Wait()
		time.Sleep(2 * after)
		synctest.Wait()
		during := released.Load()
		close(finish)
		wg.Wait()
		time.Sleep(after)
		synctest.Wait()
		if got := released.Load(); during != 0 || got != 1 {
			t.Fatalf("releases during calls = %d, after = %d, want 0 and 1", during, got)
		}
	})
}

func TestMCPServerReportsCallsToTheIdleWatch(t *testing.T) {
	for method, readsIndex := range map[string]bool{
		"ping": false, "tools/list": false, "prompts/list": false, "resources/templates/list": false,
		"initialize": true, "tools/call": true,
	} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const after = time.Minute
				var released atomic.Int32
				idle := startIdleRelease(after, func() { released.Add(1) })
				defer idle.stop()
				srv := newMCPSurface(t.TempDir(), json.NewEncoder(io.Discard), false, idle)
				finish := make(chan struct{})
				prevHandler := mcpHandler
				mcpHandler = func(string, rpcRequest) (any, int, string) {
					<-finish
					return nil, 0, ""
				}
				defer func() { mcpHandler = prevHandler }()

				time.Sleep(after / 2)
				done := make(chan struct{})
				go func() {
					defer close(done)
					srv.Serve(rpcRequest{ID: json.RawMessage(`1`), Method: method})
					srv.Wait()
				}()
				synctest.Wait()
				time.Sleep(after)
				synctest.Wait()
				during := released.Load()
				close(finish)
				<-done
				var wantDuring int32
				if !readsIndex {
					wantDuring = 1
				}
				if during != wantDuring {
					t.Fatalf("%s: released %d times during the call, want %d", method, during, wantDuring)
				}
				time.Sleep(after)
				synctest.Wait()
				if got := released.Load(); got != 1 {
					t.Fatalf("%s: released %d times, want 1", method, got)
				}
			})
		})
	}
}
