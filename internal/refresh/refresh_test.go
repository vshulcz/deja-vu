package refresh

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRequestIndexSingleClaimAndMemoryLimit(t *testing.T) {
	dir := t.TempDir()
	var calls int
	var capturedEnv []string
	var capturedArgs []string
	t.Setenv(SentinelEnv, "")
	t.Setenv("GOMEMLIMIT", "")
	t.Setenv("GOGC", "")

	fakeStart := func(cmd *exec.Cmd) (int, error) {
		calls++
		capturedEnv = slices.Clone(cmd.Env)
		capturedArgs = slices.Clone(cmd.Args)
		return 4242, nil
	}
	liveProc := func(pid int) (string, bool, bool) {
		if pid == 4242 {
			return "t0", true, true
		}
		return "", false, true
	}

	opts := RequestOptions{
		Exe:          "/usr/bin/deja-fake",
		Args:         []string{"index"},
		Cooldown:     90 * time.Second,
		RetryAfter:   10 * time.Minute,
		DeadAfter:    2 * time.Minute,
		ProcessStart: liveProc,
		Starter:      fakeStart,
	}
	if !RequestIndex(dir, opts) {
		t.Fatal("first RequestIndex returned false, want true")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if !slices.Contains(capturedArgs, "index") {
		t.Fatalf("args = %v, want index", capturedArgs)
	}
	if !slices.Contains(capturedEnv, "GOMEMLIMIT="+DefaultMemoryLimit) {
		t.Fatalf("env missing GOMEMLIMIT=%s", DefaultMemoryLimit)
	}
	if !slices.Contains(capturedEnv, DefaultMemoryEnv+"=1") {
		t.Fatalf("env missing %s=1", DefaultMemoryEnv)
	}
	var sawSentinel, sawClaim bool
	for _, kv := range capturedEnv {
		if strings.HasPrefix(kv, SentinelEnv+"=") {
			sawSentinel = true
		}
		if strings.HasPrefix(kv, ClaimEnv+"=") {
			sawClaim = true
		}
	}
	if !sawSentinel || !sawClaim {
		t.Fatalf("missing sentinel/claim env: sentinel=%v claim=%v", sawSentinel, sawClaim)
	}

	// Second call while owner PID 4242 is live must not spawn another worker.
	if RequestIndex(dir, opts) {
		t.Fatal("second RequestIndex returned true while owner is live")
	}
	if calls != 1 {
		t.Fatalf("calls after live duplicate = %d, want 1", calls)
	}
}

func TestRequestIndexRespectsUserMemoryEnv(t *testing.T) {
	base := []string{"PATH=/bin", "GOMEMLIMIT=2GiB"}
	got := ChildMemoryEnv(base)
	if slices.Contains(got, "GOMEMLIMIT="+DefaultMemoryLimit) {
		t.Fatalf("overrode explicit GOMEMLIMIT: %v", got)
	}

	baseGOGC := []string{"PATH=/bin", "GOGC=80"}
	gotGOGC := ChildMemoryEnv(baseGOGC)
	if slices.Contains(gotGOGC, "GOMEMLIMIT="+DefaultMemoryLimit) {
		t.Fatalf("added GOMEMLIMIT despite explicit GOGC: %v", gotGOGC)
	}
}

func TestRequestIndexCooldownAndReclaimDeadOwner(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	t.Setenv(SentinelEnv, "")
	RecordDone(dir, now)
	calls := 0
	opts := RequestOptions{
		Exe:        "/usr/bin/deja-fake",
		Args:       []string{"index"},
		Cooldown:   90 * time.Second,
		IndexReady: true,
		RetryAfter: 10 * time.Minute,
		DeadAfter:  2 * time.Minute,
		Starter: func(*exec.Cmd) (int, error) {
			calls++
			return 5151, nil
		},
		ProcessStart: func(pid int) (string, bool, bool) {
			return "", false, true
		},
	}
	if RequestIndex(dir, opts) {
		t.Fatal("expected cooldown to suppress RequestIndex when IndexReady=true")
	}
	// When index is not ready, cooldown must not suppress the build.
	opts.IndexReady = false
	if !RequestIndex(dir, opts) || calls != 1 {
		t.Fatalf("expected non-ready index to bypass cooldown; calls=%d", calls)
	}
	// Write a dead owner sentinel and ensure reclaim succeeds.
	sentinel := filepath.Join(dir, SentinelFile)
	oldStamp := now.Add(-time.Hour).UnixNano()
	body := strconv.FormatInt(oldStamp, 10) + "\nowner 99999 old " + Host() + "\n"
	if err := os.WriteFile(sentinel, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if !RequestIndex(dir, opts) || calls != 2 {
		t.Fatalf("expected dead owner sentinel to be reclaimed; calls=%d", calls)
	}
}

func TestDefaultStarterSkipsTestBinary(t *testing.T) {
	for _, p := range []string{"/tmp/pkg.test", `C:\tmp\pkg.test.exe`} {
		pid, err := DefaultStarter(&exec.Cmd{Path: p})
		if err != nil || pid != 0 {
			t.Fatalf("DefaultStarter(%q) = (%d, %v), want (0, nil)", p, pid, err)
		}
	}
}

func TestReleaseClaimRemovesOnlyMatchingClaim(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, SentinelFile)
	if err := os.WriteFile(sentinel, []byte("200\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SentinelEnv, sentinel)
	t.Setenv(ClaimEnv, "100")
	ReleaseClaim(sentinel)
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("mismatched claim deleted sentinel: %v", err)
	}
	t.Setenv(ClaimEnv, "200")
	ReleaseClaim(sentinel)
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("matching claim left sentinel behind: %v", err)
	}
}

func TestRequestIndexPreservesSentinelOnStarterFailure(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, SentinelFile)
	if err := os.WriteFile(sentinel, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SentinelEnv, "")
	calls := 0
	opts := RequestOptions{
		Exe:        "/usr/bin/deja-fake",
		Args:       []string{"index"},
		Cooldown:   90 * time.Second,
		RetryAfter: 10 * time.Minute,
		DeadAfter:  2 * time.Minute,
		Starter: func(*exec.Cmd) (int, error) {
			calls++
			return 0, os.ErrPermission
		},
	}
	if RequestIndex(dir, opts) {
		t.Fatal("first RequestIndex returned true on starter error")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	b, err := os.ReadFile(sentinel)
	if err != nil || string(b) == "1\n" {
		t.Fatalf("failed warmup sentinel = %q, err=%v", b, err)
	}
	// Back-to-back callers must see the fresh claim timestamp instead of retrying immediately.
	if RequestIndex(dir, opts) {
		t.Fatal("second RequestIndex returned true after starter error")
	}
	if calls != 1 {
		t.Fatalf("calls after backoff = %d, want 1", calls)
	}
}
