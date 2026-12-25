package doctor

import (
	"sync/atomic"
	"testing"
	"time"
)

// The text report and the JSON document read their rows in the order the
// checks were given; a check that finishes late must not move its row.

type stubCheck struct {
	run func() int
}

func (c stubCheck) Run() int { return c.run() }

func TestRunOrderedReturnsRowsInTheChecksOrder(t *testing.T) {
	// Three checks; each blocks until its release fires. Release them in the
	// opposite order to the checks, so the last check finishes first.
	releases := [3]chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	for i := range releases {
		releases[i] = make(chan struct{})
	}
	checks := make([]Check[int], 3)
	for i := range checks {
		i := i
		checks[i] = stubCheck{run: func() int {
			<-releases[i]
			return 10 + i
		}}
	}
	done := make(chan []int)
	go func() { done <- RunOrdered(3, checks) }()

	// Every check must be running before the first release fires: the runner
	// starts them all and only the band holds them back.
	time.Sleep(50 * time.Millisecond)
	for i := 2; i >= 0; i-- {
		close(releases[i])
	}
	rows := <-done
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	for i, row := range rows {
		if row != 10+i {
			t.Errorf("rows[%d] = %d, want %d", i, row, 10+i)
		}
	}
}

func TestRunOrderedKeepsTheBand(t *testing.T) {
	var running, peak atomic.Int64
	const checks = 6
	made := make([]Check[int], checks)
	for i := range made {
		made[i] = stubCheck{run: func() int {
			defer running.Add(-1)
			now := running.Add(1)
			for {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
			return 0
		}}
	}
	RunOrdered(2, made)
	if got := peak.Load(); got > 2 {
		t.Errorf("peak concurrent checks = %d, want at most 2", got)
	}
	if got := peak.Load(); got < 2 {
		t.Errorf("peak concurrent checks = %d, want the band itself (2): the runner must start checks, not walk them", got)
	}
}

func TestRunOrderedWithoutABandWalksTheChecks(t *testing.T) {
	var running, peak atomic.Int64
	const checks = 4
	made := make([]Check[int], checks)
	for i := range made {
		made[i] = stubCheck{run: func() int {
			defer running.Add(-1)
			now := running.Add(1)
			for {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			return i
		}}
	}
	RunOrdered(0, made)
	if got := peak.Load(); got != 1 {
		t.Errorf("peak concurrent checks = %d, want 1", got)
	}
}

func TestRunOrderedWithNoChecksReturnsNoRows(t *testing.T) {
	rows := RunOrdered[int](8, nil)
	if len(rows) != 0 {
		t.Errorf("rows = %d, want 0", len(rows))
	}
}

// The runner must wait for every check before it returns: a caller that reads
// the rows right after the call may never see a partial walk.

func TestRunOrderedWaitsForTheLastCheck(t *testing.T) {
	var ran atomic.Bool
	checks := []Check[int]{stubCheck{run: func() int {
		time.Sleep(80 * time.Millisecond)
		ran.Store(true)
		return 1
	}}}
	RunOrdered(1, checks)
	if !ran.Load() {
		t.Fatal("RunOrdered returned before the check finished")
	}
}
