package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitForExit(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(500 * time.Millisecond):
		t.Fatal(msg)
	}
}

func TestOrphanWatchExitsOnRecycledPID(t *testing.T) {
	const (
		tick  = 5 * time.Millisecond
		grace = 20 * time.Millisecond
	)
	var mu sync.Mutex
	curStart, curAlive, curKnown := "t1", true, true
	startOf := func(int) (string, bool, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curStart, curAlive, curKnown
	}
	last := time.Now().Add(-time.Second)
	exited := make(chan struct{}, 1)
	stop := startOrphanWatchWith(4242, startOf, func() time.Time { return last }, grace, tick, func() {
		select {
		case exited <- struct{}{}:
		default:
		}
	})
	defer stop()

	time.Sleep(30 * time.Millisecond)
	select {
	case <-exited:
		t.Fatal("exited while original parent identity was unchanged")
	default:
	}

	mu.Lock()
	curStart, curAlive, curKnown = "t2", true, true
	mu.Unlock()
	waitForExit(t, exited, "did not exit after parent PID was recycled to a new user process")
}

func TestOrphanWatchExitsWhenRecycledPIDIsUnreadable(t *testing.T) {
	const (
		tick  = 5 * time.Millisecond
		grace = 20 * time.Millisecond
	)
	var mu sync.Mutex
	curStart, curAlive, curKnown := "t1", true, true
	startOf := func(int) (string, bool, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curStart, curAlive, curKnown
	}
	last := time.Now().Add(-time.Second)
	exited := make(chan struct{}, 1)
	stop := startOrphanWatchWith(4242, startOf, func() time.Time { return last }, grace, tick, func() {
		select {
		case exited <- struct{}{}:
		default:
		}
	})
	defer stop()

	mu.Lock()
	curStart, curAlive, curKnown = "", true, false
	mu.Unlock()
	waitForExit(t, exited, "did not exit after parent PID was recycled to an unreadable process")
}

func TestOrphanWatchExitsWhenParentAlreadyDeadAtStartAndPIDRecycled(t *testing.T) {
	const (
		tick  = 5 * time.Millisecond
		grace = 20 * time.Millisecond
	)
	var calls atomic.Int32
	startOf := func(int) (string, bool, bool) {
		if calls.Add(1) == 1 {
			return "", false, true
		}
		return "t2", true, true
	}
	last := time.Now().Add(-time.Second)
	exited := make(chan struct{}, 1)
	stop := startOrphanWatchWith(4242, startOf, func() time.Time { return last }, grace, tick, func() {
		select {
		case exited <- struct{}{}:
		default:
		}
	})
	defer stop()

	waitForExit(t, exited, "did not exit when parent was dead at startup and PID was later recycled")
}

func TestOrphanWatchUnreadableParentStaysUntilDead(t *testing.T) {
	const (
		tick  = 5 * time.Millisecond
		grace = 20 * time.Millisecond
	)
	var mu sync.Mutex
	curStart, curAlive, curKnown := "", true, false
	startOf := func(int) (string, bool, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curStart, curAlive, curKnown
	}
	last := time.Now().Add(-time.Second)
	exited := make(chan struct{}, 1)
	stop := startOrphanWatchWith(4242, startOf, func() time.Time { return last }, grace, tick, func() {
		select {
		case exited <- struct{}{}:
		default:
		}
	})
	defer stop()

	time.Sleep(40 * time.Millisecond)
	select {
	case <-exited:
		t.Fatal("exited while unreadable parent remained alive")
	default:
	}

	mu.Lock()
	curStart, curAlive, curKnown = "", false, true
	mu.Unlock()
	waitForExit(t, exited, "did not exit once unreadable parent actually died")
}
