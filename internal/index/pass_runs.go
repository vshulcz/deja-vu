package index

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

// IndexTriggerEnv names the process-level caller label recorded in <dir>.runs.jsonl.
const IndexTriggerEnv = "DEJA_INDEX_TRIGGER"

const (
	maxIndexRuns   = 50
	minLockWaitRun = 100 * time.Millisecond
)

// IndexRun records one index write pass or significant lock wait in <dir>.runs.jsonl.
type IndexRun struct {
	TS         string `json:"ts"`
	PID        int    `json:"pid"`
	Trigger    string `json:"trigger"`
	Mode       string `json:"mode"`
	LockWaitMS int64  `json:"lock_wait_ms,omitempty"`
	WalkMS     int64  `json:"walk_ms,omitempty"`
	ReadMS     int64  `json:"read_ms,omitempty"`
	WriteMS    int64  `json:"write_ms,omitempty"`
	SyncMS     int64  `json:"sync_ms,omitempty"`
	TotalMS    int64  `json:"total_ms"`
	Files      int    `json:"files,omitempty"`
	Buckets    int    `json:"buckets,omitempty"`
	Syncs      int    `json:"syncs,omitempty"`
}

type heldLockTelemetry struct {
	wait      time.Duration
	walk      time.Duration
	trigger   string
	wrotePass bool
}

var (
	passMu             sync.Mutex
	processTrigger     string
	keepFreshTriggerFn func() string
	heldLocks          = map[string]*heldLockTelemetry{}
)

// SetPassTrigger overrides the default trigger label for index passes in this process.
func SetPassTrigger(trigger string) {
	passMu.Lock()
	processTrigger = strings.TrimSpace(trigger)
	passMu.Unlock()
}

// SetKeepFreshTriggerFn supplies a dynamic trigger label for KeepFresh passes.
func SetKeepFreshTriggerFn(fn func() string) {
	passMu.Lock()
	keepFreshTriggerFn = fn
	passMu.Unlock()
}

func indexRunsPath(dir string) string {
	return filepath.Clean(dir) + ".runs.jsonl"
}

func sanitizePassTrigger(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "auto"
	}
	var b strings.Builder
	b.Grow(min(len(raw), 48))
	for i := 0; i < len(raw) && b.Len() < 48; i++ {
		c := raw[i]
		switch {
		case c == ' ':
			b.WriteByte('-')
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == ':' || c == '(' || c == ')' || c == '.' || c == '-':
			b.WriteByte(c)
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "auto"
	}
	return out
}

func keepFreshTrigger() string {
	passMu.Lock()
	fn := keepFreshTriggerFn
	passMu.Unlock()
	if fn == nil {
		return ""
	}
	return sanitizePassTrigger(fn())
}

func activePassTrigger() string {
	passMu.Lock()
	procTrig := processTrigger
	passMu.Unlock()
	switch {
	case procTrig != "":
		return sanitizePassTrigger(procTrig)
	case os.Getenv(IndexTriggerEnv) != "":
		return sanitizePassTrigger(os.Getenv(IndexTriggerEnv))
	case os.Getenv("DEJA_WARMUP_SENTINEL") != "":
		return "warmup"
	case os.Getenv("DEJA_HOOK_REFRESH") != "":
		return "hook:refresh"
	case os.Getenv("DEJA_HOOK_EMBED") != "":
		return "hook:embed"
	default:
		return "auto"
	}
}

func noteIndexLockAcquired(dir string, wait time.Duration) {
	if dir == "" {
		return
	}
	trigger := activePassTrigger()
	key := filepath.Clean(dir)
	passMu.Lock()
	heldLocks[key] = &heldLockTelemetry{wait: wait, trigger: trigger}
	passMu.Unlock()
}

func setLockedPassTrigger(dir, trigger string) {
	if dir == "" || strings.TrimSpace(trigger) == "" {
		return
	}
	clean := sanitizePassTrigger(trigger)
	key := filepath.Clean(dir)
	passMu.Lock()
	if h := heldLocks[key]; h != nil {
		h.trigger = clean
	}
	passMu.Unlock()
}

func noteIndexWalk(dir string, walk time.Duration) {
	if dir == "" || walk <= 0 {
		return
	}
	key := filepath.Clean(dir)
	passMu.Lock()
	if h := heldLocks[key]; h != nil {
		h.walk += walk
	}
	passMu.Unlock()
}

func consumeLockTelemetry(dir string) (wait, walk time.Duration, trigger string) {
	fallback := activePassTrigger()
	if dir == "" {
		return 0, 0, fallback
	}
	key := filepath.Clean(dir)
	passMu.Lock()
	h := heldLocks[key]
	if h != nil {
		wait, walk = h.wait, h.walk
		if h.trigger != "" {
			trigger = h.trigger
		}
		h.wait, h.walk = 0, 0
		h.wrotePass = true
	}
	passMu.Unlock()
	if trigger == "" {
		trigger = fallback
	}
	return wait, walk, trigger
}

func noteIndexLockReleased(dir string) {
	if dir == "" {
		return
	}
	key := filepath.Clean(dir)
	passMu.Lock()
	h := heldLocks[key]
	delete(heldLocks, key)
	passMu.Unlock()
	if h == nil || h.wrotePass || h.wait < minLockWaitRun {
		return
	}
	trigger := h.trigger
	if trigger == "" {
		trigger = "auto"
	}
	appendIndexRun(dir, IndexRun{
		TS:         time.Now().UTC().Format(time.RFC3339),
		PID:        os.Getpid(),
		Trigger:    trigger,
		Mode:       "lock-wait",
		LockWaitMS: h.wait.Milliseconds(),
		WalkMS:     h.walk.Milliseconds(),
		TotalMS:    (h.wait + h.walk).Milliseconds(),
	})
}

// ReadIndexRuns loads the bounded pass telemetry ledger stored beside dir.
func ReadIndexRuns(dir string) []IndexRun {
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(indexRunsPath(dir))
	if err != nil || len(data) == 0 {
		return nil
	}
	var out []IndexRun
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var run IndexRun
		if json.Unmarshal(line, &run) == nil && run.Mode != "" {
			out = append(out, run)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func appendIndexRun(dir string, run IndexRun) {
	if dir == "" || inReadOnlyBatch() {
		return
	}
	runs := ReadIndexRuns(dir)
	runs = append(runs, run)
	if len(runs) > maxIndexRuns {
		runs = runs[len(runs)-maxIndexRuns:]
	}
	var buf bytes.Buffer
	for _, r := range runs {
		b, err := json.Marshal(r)
		if err != nil {
			continue
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	_ = atomicfile.Write(indexRunsPath(dir), buf.Bytes(), 0o600)
}

func recordCompletedPass(dir, mode string, files int, passStart, writeStart time.Time, syncBefore syncSnapshot) {
	if dir == "" {
		return
	}
	now := time.Now()
	if writeStart.IsZero() {
		writeStart = now
	}
	waitDur, walkDur, trigger := consumeLockTelemetry(dir)
	syncDelta := currentSyncSnapshot().sub(syncBefore)
	readDur := max(writeStart.Sub(passStart), 0)
	rawWriteDur := max(now.Sub(writeStart), 0)
	syncDur := max(time.Duration(syncDelta.syncNanos), 0)
	writeDur := max(rawWriteDur-syncDur, 0)
	totalDur := waitDur + walkDur + max(now.Sub(passStart), 0)
	appendIndexRun(dir, IndexRun{
		TS:         now.UTC().Format(time.RFC3339),
		PID:        os.Getpid(),
		Trigger:    trigger,
		Mode:       mode,
		LockWaitMS: waitDur.Milliseconds(),
		WalkMS:     walkDur.Milliseconds(),
		ReadMS:     readDur.Milliseconds(),
		WriteMS:    writeDur.Milliseconds(),
		SyncMS:     syncDur.Milliseconds(),
		TotalMS:    totalDur.Milliseconds(),
		Files:      files,
		Buckets:    int(syncDelta.bucketFlushes),
		Syncs:      int(syncDelta.hardwareSyncs),
	})
}
