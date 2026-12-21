// Package refresh coordinates detached index refresh claims and cache artifact
// pruning across deja processes.
package refresh

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/proc"
)

const (
	// SentinelFile names the detached warmup claim sentinel inside the index directory.
	SentinelFile = "warmup.sentinel"
	// DoneFile records the timestamp of the last completed detached warmup.
	DoneFile = "warmup.done"
	// ClaimEnv carries the claim stamp passed to a detached warmup child.
	ClaimEnv = "DEJA_WARMUP_CLAIM"
	// SentinelEnv carries the path to the sentinel file passed to a detached warmup child.
	SentinelEnv = "DEJA_WARMUP_SENTINEL"
	// DefaultMemoryEnv passes deja's default GOMEMLIMIT to detached children when unset.
	DefaultMemoryEnv = "DEJA_DEFAULT_GOMEMLIMIT"
	// DefaultMemoryLimit caps memory usage for detached warmup children by default.
	DefaultMemoryLimit = "1536MiB"
)

// Starter launches a detached process and returns its PID.
type Starter func(cmd *exec.Cmd) (int, error)

// ProcessStartFn returns a PID's start token, liveness, and whether the OS answered.
type ProcessStartFn func(pid int) (start string, alive, known bool)

// OwnerState reports whether the process that claimed a sentinel is still alive.
type OwnerState int

const (
	// OwnerUnknown means owner liveness could not be confirmed on this host.
	OwnerUnknown OwnerState = iota
	// OwnerLive means the recorded owner process is currently running.
	OwnerLive
	// OwnerGone means the recorded owner process has exited or its PID was reused.
	OwnerGone
)

// Owner identifies the process holding a refresh sentinel claim.
type Owner struct {
	PID   int
	Start string
	Host  string
}

func (o Owner) line() string {
	return "owner " + strconv.Itoa(o.PID) + " " + o.Start + " " + o.Host
}

// Claim represents a parsed refresh sentinel timestamp and optional owner.
type Claim struct {
	Stamp int64
	Owner *Owner
}

// RequestOptions configures a single machine-index detached refresh request.
type RequestOptions struct {
	Exe           string
	Args          []string
	ExtraEnv      []string
	Cooldown      time.Duration
	IndexReady    bool
	RetryAfter    time.Duration
	DeadAfter     time.Duration
	StatusPresent func(dir string) bool
	ProcessStart  ProcessStartFn
	Starter       Starter
}

// Host returns the hostname stored in claim lines, or "-" when unavailable.
func Host() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "-"
	}
	return strings.Join(strings.Fields(h), "_")
}

// Within reports whether age lies within (-limit, limit).
func Within(age, limit time.Duration) bool {
	return age < limit && age > -limit
}

// ParseClaim parses a sentinel claim payload.
func ParseClaim(b []byte) (Claim, bool) {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) == 0 {
		return Claim{}, false
	}
	stamp, err := strconv.ParseInt(strings.TrimSpace(lines[0]), 10, 64)
	if err != nil {
		return Claim{}, false
	}
	c := Claim{Stamp: stamp}
	if len(lines) > 1 {
		f := strings.Fields(lines[1])
		if len(f) == 4 && f[0] == "owner" {
			if pid, perr := strconv.Atoi(f[1]); perr == nil && pid > 0 {
				c.Owner = &Owner{PID: pid, Start: f[2], Host: f[3]}
			}
		}
	}
	return c, true
}

// ReadClaim reads dir's warmup sentinel.
func ReadClaim(dir string) (Claim, bool) {
	b, err := os.ReadFile(filepath.Join(dir, SentinelFile))
	if err != nil {
		return Claim{}, false
	}
	return ParseClaim(b)
}

// State reports whether c's recorded owner is still running on host.
func State(c Claim, host string, processStart ProcessStartFn) OwnerState {
	if c.Owner == nil || c.Owner.Host != host || processStart == nil {
		return OwnerUnknown
	}
	start, alive, known := processStart(c.Owner.PID)
	switch {
	case !known:
		return OwnerUnknown
	case !alive || start != c.Owner.Start:
		return OwnerGone
	default:
		return OwnerLive
	}
}

// ClaimHeld reports whether an existing warmup claim still blocks new spawns.
func ClaimHeld(dir string, now time.Time, c Claim, retryAfter, deadAfter time.Duration, statusPresent func(string) bool, processStart ProcessStartFn) bool {
	switch State(c, Host(), processStart) {
	case OwnerLive:
		return true
	case OwnerGone:
		return false
	case OwnerUnknown:
		if retryAfter <= 0 {
			retryAfter = 10 * time.Minute
		}
		if deadAfter <= 0 {
			deadAfter = 2 * time.Minute
		}
		if !Within(now.Sub(time.Unix(0, c.Stamp)), retryAfter) {
			return false
		}
		if statusPresent != nil && statusPresent(dir) {
			return true
		}
		return Within(now.Sub(time.Unix(0, c.Stamp)), deadAfter)
	default:
		return false
	}
}

// RecordOwner writes pid into sentinel if it still holds stamp and pid is live.
func RecordOwner(path string, stamp int64, pid int, processStart ProcessStartFn) {
	if processStart == nil || pid <= 0 {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	c, ok := ParseClaim(b)
	if !ok || c.Stamp != stamp {
		return
	}
	start, alive, known := processStart(pid)
	if !known || !alive {
		return
	}
	o := Owner{PID: pid, Start: start, Host: Host()}
	if c.Owner != nil && *c.Owner == o {
		return
	}
	body := strconv.FormatInt(stamp, 10) + "\n" + o.line() + "\n"
	_ = atomicfile.Write(path, []byte(body), 0o600)
}

// OwnClaim reports whether path still holds the claim named by ClaimEnv.
func OwnClaim(path string) (Claim, bool) {
	want := os.Getenv(ClaimEnv)
	if want == "" {
		return Claim{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Claim{}, false
	}
	c, ok := ParseClaim(b)
	if !ok || strconv.FormatInt(c.Stamp, 10) != want {
		return Claim{}, false
	}
	return c, true
}

// ReleaseClaim removes path if it still matches ClaimEnv (or unconditionally when ClaimEnv is unset).
func ReleaseClaim(path string) {
	if path == "" {
		return
	}
	if os.Getenv(ClaimEnv) == "" {
		_ = os.Remove(path)
		return
	}
	if _, ok := OwnClaim(path); ok {
		_ = os.Remove(path)
	}
}

// RecordDone writes the shared completion timestamp for dir.
func RecordDone(dir string, now time.Time) {
	if err := atomicfile.MkdirSharedAll(dir); err != nil {
		return
	}
	_ = atomicfile.NewStore(dir).Write(DoneFile, []byte(strconv.FormatInt(now.UnixNano(), 10)+"\n"))
}

// CompletedRecently reports whether dir finished a refresh within cooldown.
func CompletedRecently(dir string, cooldown time.Duration, now time.Time) bool {
	if cooldown <= 0 {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, DoneFile))
	if err != nil {
		return false
	}
	stamp, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return false
	}
	return Within(now.Sub(time.Unix(0, stamp)), cooldown)
}

// ClaimSentinel atomically creates sentinel with O_CREATE|O_EXCL, reclaiming stale claims.
func ClaimSentinel(sentinel string, held func(now time.Time, claim Claim, parsed bool, modTime time.Time) bool) (int64, bool) {
	if err := atomicfile.MkdirSharedAll(filepath.Dir(sentinel)); err != nil {
		return 0, false
	}
	now := time.Now()
	f, err := atomicfile.OpenSharedFile(sentinel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if !os.IsExist(err) {
			return 0, false
		}
		b, readErr := os.ReadFile(sentinel)
		fi, statErr := os.Stat(sentinel)
		if readErr == nil && statErr == nil {
			claim, parsed := ParseClaim(b)
			if held(now, claim, parsed, fi.ModTime()) {
				return 0, false
			}
			if os.Remove(sentinel) != nil {
				return 0, false
			}
		} else if !os.IsNotExist(readErr) && !os.IsNotExist(statErr) {
			return 0, false
		}
		f, err = atomicfile.OpenSharedFile(sentinel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return 0, false
		}
	}
	stamp := now.UnixNano()
	_, writeErr := fmt.Fprintln(f, stamp)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(sentinel)
		return 0, false
	}
	return stamp, true
}

// DefaultStarter spawns cmd detached, skipping go test binaries so tests never recurse.
func DefaultStarter(cmd *exec.Cmd) (int, error) {
	if strings.HasSuffix(strings.TrimSuffix(cmd.Path, ".exe"), ".test") {
		return 0, nil
	}
	return proc.StartDetachedPID(cmd)
}

// ChildMemoryEnv appends a soft GOMEMLIMIT and marker when base sets neither a non-empty GOMEMLIMIT nor GOGC.
func ChildMemoryEnv(base []string) []string {
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "GOMEMLIMIT="); ok && strings.TrimSpace(v) != "" {
			return base
		}
		if v, ok := strings.CutPrefix(kv, "GOGC="); ok && strings.TrimSpace(v) != "" {
			return base
		}
	}
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, DefaultMemoryEnv+"=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GOMEMLIMIT="+DefaultMemoryLimit, DefaultMemoryEnv+"=1")
}

// RequestIndex claims dir's single warmup sentinel and spawns opts.Exe detached.
func RequestIndex(dir string, opts RequestOptions) bool {
	if os.Getenv(SentinelEnv) != "" {
		return false
	}
	if err := atomicfile.MkdirSharedAll(dir); err != nil {
		return false
	}
	sentinel := filepath.Join(dir, SentinelFile)
	now := time.Now()
	if _, statErr := os.Stat(sentinel); os.IsNotExist(statErr) && opts.IndexReady && CompletedRecently(dir, opts.Cooldown, now) {
		return false
	}
	stamp, ok := ClaimSentinel(sentinel, func(t time.Time, claim Claim, parsed bool, modTime time.Time) bool {
		if !parsed {
			claim = Claim{Stamp: modTime.UnixNano()}
		}
		return ClaimHeld(dir, t, claim, opts.RetryAfter, opts.DeadAfter, opts.StatusPresent, opts.ProcessStart)
	})
	if !ok {
		return false
	}
	exe := opts.Exe
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return false
		}
	}
	args := opts.Args
	if len(args) == 0 {
		args = []string{"index"}
	}
	cmd := proc.CommandContext(context.Background(), exe, args...)
	env := ChildMemoryEnv(os.Environ())
	env = append(env, SentinelEnv+"="+sentinel, ClaimEnv+"="+strconv.FormatInt(stamp, 10))
	env = append(env, opts.ExtraEnv...)
	cmd.Env = env
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	defer func() { _ = devNull.Close() }()
	cmd.Stdout = devNull
	cmd.Stderr = cmd.Stdout
	starter := opts.Starter
	if starter == nil {
		starter = DefaultStarter
	}
	pid, err := starter(cmd)
	if err != nil {
		return false
	}
	if pid > 0 {
		RecordOwner(sentinel, stamp, pid, opts.ProcessStart)
	}
	return true
}
