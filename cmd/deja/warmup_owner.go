package main

import (
	"os"
	"strconv"
	"time"

	"github.com/vshulcz/deja-vu/internal/refresh"
)

// The warmup sentinel is a claim: its first line is the request stamp, and
// once the detached `deja index` starts it adds a second line naming itself —
// "owner <pid> <start> <host>". The start time is what tells the owner apart
// from a later process that got the same pid. Without the owner line, the only
// thing to go on was the age of the claim and of the status file, and a worker
// that went quiet under I/O contention for two minutes was replaced while it
// was still running, then replaced again (#5719).

// warmupClaimEnv carries the stamp of the claim a warmup child was started
// for, so it can tell its own claim from one that replaced it.
const warmupClaimEnv = refresh.ClaimEnv

type warmupClaim struct {
	stamp int64
	owner *warmupOwner
}

type warmupOwner struct {
	pid   int
	start string
	host  string
}

func (o warmupOwner) line() string {
	return "owner " + strconv.Itoa(o.pid) + " " + o.start + " " + o.host
}

type ownerState = refresh.OwnerState

const (
	ownerUnknown = refresh.OwnerUnknown // no owner line, another machine, or the OS would not say
	ownerLive    = refresh.OwnerLive
	ownerGone    = refresh.OwnerGone
)

func (c warmupClaim) toRefresh() refresh.Claim {
	out := refresh.Claim{Stamp: c.stamp}
	if c.owner != nil {
		out.Owner = &refresh.Owner{PID: c.owner.pid, Start: c.owner.start, Host: c.owner.host}
	}
	return out
}

func fromRefreshClaim(c refresh.Claim) warmupClaim {
	out := warmupClaim{stamp: c.Stamp}
	if c.Owner != nil {
		out.owner = &warmupOwner{pid: c.Owner.PID, start: c.Owner.Start, host: c.Owner.Host}
	}
	return out
}

// parseWarmupClaim reads a sentinel's content. ok is false for an empty or
// unreadable stamp; a malformed owner line is ignored, which leaves the claim
// to the time-based rules.
func parseWarmupClaim(b []byte) (warmupClaim, bool) {
	c, ok := refresh.ParseClaim(b)
	if !ok {
		return warmupClaim{}, false
	}
	return fromRefreshClaim(c), true
}

// state reports whether the claim's owner is still running.
func (c warmupClaim) state() ownerState {
	return refresh.State(c.toRefresh(), warmupHost(), processStart)
}

// warmupHost names this machine in a claim.
func warmupHost() string {
	return refresh.Host()
}

// readWarmupClaim reads the sentinel in dir.
func readWarmupClaim(dir string) (warmupClaim, bool) {
	c, ok := refresh.ReadClaim(dir)
	if !ok {
		return warmupClaim{}, false
	}
	return fromRefreshClaim(c), true
}

// warmupOwnerLive reports a claim whose owner is known to be running, however
// long ago it last published progress.
func warmupOwnerLive(dir string) bool {
	c, ok := readWarmupClaim(dir)
	return ok && c.state() == ownerLive
}

// ownWarmupClaim reports whether the sentinel at path is still the claim this
// warmup child was started for.
func ownWarmupClaim(path string) (warmupClaim, bool) {
	c, ok := refresh.OwnClaim(path)
	if !ok {
		return warmupClaim{}, false
	}
	return fromRefreshClaim(c), true
}

// adoptWarmupClaim writes this process into its claim as the owner.
func adoptWarmupClaim() {
	path := os.Getenv(refresh.SentinelEnv)
	if path == "" {
		return
	}
	if c, ok := ownWarmupClaim(path); ok {
		recordWarmupOwner(path, c.stamp, os.Getpid())
	}
}

// recordWarmupOwner writes pid into the claim stamped stamp, if the sentinel
// still holds that claim and pid is running.
func recordWarmupOwner(path string, stamp int64, pid int) {
	refresh.RecordOwner(path, stamp, pid, processStart)
}

// clearWarmupSentinel drops the claim this warmup child was started for.
func clearWarmupSentinel() {
	refresh.ReleaseClaim(os.Getenv(refresh.SentinelEnv))
}

// warmupClaimHeld decides whether an existing claim stands.
func warmupClaimHeld(dir string, now time.Time, c warmupClaim) bool {
	return refresh.ClaimHeld(dir, now, c.toRefresh(), warmupRetryAfter, warmupDeadAfter, func(d string) bool {
		return readWarmupStatus(d) != nil
	}, processStart)
}
