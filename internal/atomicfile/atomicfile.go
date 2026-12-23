// Package atomicfile replaces a file's contents in one step, for the writers
// that are not behind a lock.
//
// Writing a temp file and renaming it is the shape deja already uses
// everywhere, and it holds as long as one writer is doing it. The temp name was
// derived from the destination, so two writers shared it: the second truncates
// what the first is still writing, the first renames a half-written file into
// place, and a reader gets a record that parses as nothing. Measured on the
// warmup status file, which two agents starting together both write: 180 of
// 18049 reads came back unparseable, and every one of those told the agent no
// build was running while one was (#1319).
//
// The index's own writers are excluded from this by `lockDir`, which is why
// they can keep their fixed temp names.
//
// The same writers append rather than replace when the file is a log, and they
// share the other half of the problem: a record left unterminated by a killed
// process. EndsMidLine is here for them — it writes nothing, but the callers
// are the same set and the reason is the same one.
package atomicfile

import (
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

type sysOps struct {
	createTemp func(dir, pattern string) (*os.File, error)
	write      func(f *os.File, b []byte) (int, error)
	sync       func(f *os.File) error
	close      func(f *os.File) error
	chmod      func(name string, mode os.FileMode) error
	rename     func(oldpath, newpath string) error
	remove     func(name string) error
}

func defaultSysOps() sysOps {
	return sysOps{
		createTemp: os.CreateTemp,
		write:      func(f *os.File, b []byte) (int, error) { return f.Write(b) },
		sync:       func(f *os.File) error { return f.Sync() },
		close:      func(f *os.File) error { return f.Close() },
		chmod:      os.Chmod,
		rename:     os.Rename,
		remove:     os.Remove,
	}
}

var ops = defaultSysOps()

type opsWriter struct{ f *os.File }

func (w opsWriter) Write(p []byte) (int, error) { return ops.write(w.f, p) }

// SharedGroup reports whether path belongs to an index configured for shared
// multi-user group access (#5759, #5772, #5807): either DEJA_SHARED_GROUP=1 is
// set in the environment, or the index directory (or an ancestor/base directory
// within 4 levels) carries the Unix setgid bit (os.ModeSetgid, chmod 2770).
func SharedGroup(path string) bool {
	if v := strings.TrimSpace(os.Getenv("DEJA_SHARED_GROUP")); v == "1" || strings.EqualFold(v, "true") {
		return true
	}
	if path == "" {
		return false
	}
	cur := filepath.Clean(path)
	for range 4 {
		if hasSetgidDir(cur) {
			return true
		}
		parent := filepath.Dir(cur)
		base := filepath.Base(cur)
		// Any "<indexDir>.<sidecar...>" file or directory inherits the
		// shared-group policy of its base index directory without a fixed list.
		for dot := strings.LastIndexByte(base, '.'); dot > 0; dot = strings.LastIndexByte(base, '.') {
			base = base[:dot]
			if hasSetgidDir(filepath.Join(parent, base)) {
				return true
			}
		}
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

func hasSetgidDir(dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir() && fi.Mode()&os.ModeSetgid != 0
}

// SharedPerm upgrades owner-only 0o600 permissions to group-read/write 0o660
// when SharedGroup(path) is true.
func SharedPerm(path string, perm os.FileMode) os.FileMode {
	if perm == 0o600 && SharedGroup(path) {
		return 0o660
	}
	return perm
}

// OpenSharedFile opens path with SharedPerm(path, perm) and ensures group
// read+write permissions when SharedGroup(path) is true.
func OpenSharedFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	shared := SharedGroup(path)
	if shared && perm == 0o600 {
		perm = 0o660
	}
	f, err := os.OpenFile(path, flag, perm)
	if err != nil {
		return nil, err
	}
	if shared && perm == 0o660 {
		_ = f.Chmod(0o660)
	}
	return f, nil
}

// MkdirSharedAll creates path and its parents with 0o770|os.ModeSetgid when
// SharedGroup(path) is true, or 0o700 otherwise.
func MkdirSharedAll(path string) error {
	if !SharedGroup(path) {
		return os.MkdirAll(path, 0o700)
	}
	if err := os.MkdirAll(path, 0o770|os.ModeSetgid); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o770|os.ModeSetgid)
	return nil
}

// publish renames the temp file into place, retrying briefly.
//
// Windows refuses a rename onto a file another handle has open, and a reader is
// exactly what these files have — the warmup status is polled by every surface
// while a build writes it. Measured on windows CI: three of four concurrent
// writers were denied. Unix succeeds on the first attempt and pays nothing.
//
// The wait grows and carries jitter, which is the part a flat retry got wrong
// (#3743): a reader polling in a loop and a writer sleeping the same 5 ms every
// time can phase-lock, so the writer wakes inside the reader's next open on
// every attempt and spends its whole budget without landing. Twenty attempts
// 5 ms apart were 100 ms of that; the schedule below is about 1.3 seconds, and
// the jitter is what stops the two loops from keeping step.
//
// Only that refusal is retried. Any other failed rename, and every failed
// rename on unix, is not going to change in a second, and a hook used to wait
// the whole schedule out before reporting it.
func publish(tmp, path string) error {
	err := ops.rename(tmp, path)
	for i := 0; err != nil && retryable(err) && i < renameTries; i++ {
		time.Sleep(renameBackoff(i))
		err = ops.rename(tmp, path)
	}
	return err
}

// Publish renames src over dst, retrying transient Windows sharing refusals
// while another process holds dst open for reading.
func Publish(src, dst string) error {
	return publish(src, dst)
}

// SetPublishHookForTest intercepts Publish renames and enables retry of
// Windows open-refusal errnos (ERROR_ACCESS_DENIED / ERROR_SHARING_VIOLATION)
// on any OS until the returned restore function is called.
func SetPublishHookForTest(fn func(oldpath, newpath string, realRename func(string, string) error) error) func() {
	prevRename := ops.rename
	prevRetryable := retryable
	ops.rename = func(oldpath, newpath string) error {
		return fn(oldpath, newpath, prevRename)
	}
	retryable = isOpenRefusal
	return func() {
		ops.rename = prevRename
		retryable = prevRetryable
	}
}

// refusedWhileOpen is the rename windows refuses because another handle has
// the destination open: ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION from
// the rename itself. Go opens files without FILE_SHARE_DELETE, so any reader
// holding the file causes it.
func refusedWhileOpen(err error) bool {
	return runtime.GOOS == "windows" && isOpenRefusal(err)
}

// retryable is what publish retries; a variable so the schedule can be driven
// on a platform that never refuses.
var retryable = refusedWhileOpen

// isOpenRefusal is refusedWhileOpen without the platform check, which is
// windows-only in effect: those error numbers mean something else elsewhere.
func isOpenRefusal(err error) bool {
	var le *os.LinkError
	if !errors.As(err, &le) || le.Op != "rename" {
		return false
	}
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == 5 || errno == 32)
}

// renameBackoff is how long attempt i waits: doubling from renameWait to
// renameWaitMax, plus up to half of itself again at random.
func renameBackoff(i int) time.Duration {
	d := min(renameWait<<min(i, renameShifts), renameWaitMax)
	return d + time.Duration(rand.Int64N(int64(d)/2+1)) //nolint:gosec // jitter, not a secret
}

const (
	renameTries   = 30
	renameWait    = 2 * time.Millisecond
	renameWaitMax = 40 * time.Millisecond
	// How many doublings reach the ceiling from renameWait; past it the shift
	// is clamped rather than left to grow.
	renameShifts = 5
)

// sweptDirs remembers the directories this process has already tidied, so the
// sweep below costs one listing per directory per run rather than one per
// write — the warmup status is written four times a second.
var sweptDirs sync.Map

// sweepStale removes temp files this package left behind. A fixed temp name was
// reused by the next writer and so cleaned itself up; a unique one is not, and
// a process killed between creating it and renaming it leaves a file nothing
// would ever look at again. An hour is well past any write: these are one
// buffer and one rename apart.
func sweepStale(dir, base string) {
	if _, done := sweptDirs.LoadOrStore(dir+"\x00"+base, true); done {
		return
	}
	matches, err := filepath.Glob(filepath.Join(dir, "."+base+".tmp-*"))
	if err != nil {
		return
	}
	for _, m := range matches {
		if fi, err := os.Stat(m); err == nil && time.Since(fi.ModTime()) > time.Hour {
			_ = os.Remove(m)
		}
	}
}

// Staged holds a temp file written beside its target path, ready to publish
// via Commit or discard via Abort.
type Staged struct {
	tmp       string
	dst       string
	committed bool
	aborted   bool
}

// Stage creates a temp file beside path, runs fn against it, optionally syncs
// it to disk, closes it, and applies SharedPerm(path, perm). On any error it
// removes the temp file before returning.
func Stage(path string, perm os.FileMode, syncFile bool, fn func(io.Writer) error) (*Staged, error) {
	dir := filepath.Dir(path)
	f, err := ops.createTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = ops.remove(tmp)
	}
	if err := fn(opsWriter{f: f}); err != nil {
		_ = ops.close(f)
		cleanup()
		return nil, err
	}
	if syncFile {
		if err := ops.sync(f); err != nil {
			_ = ops.close(f)
			cleanup()
			return nil, err
		}
	}
	if err := ops.close(f); err != nil {
		cleanup()
		return nil, err
	}
	if err := ops.chmod(tmp, SharedPerm(path, perm)); err != nil {
		cleanup()
		return nil, err
	}
	return &Staged{tmp: tmp, dst: path}, nil
}

// Path returns the staged temp file path, or "" if s is nil.
func (s *Staged) Path() string {
	if s == nil {
		return ""
	}
	return s.tmp
}

// Commit atomically publishes the staged file over its target path.
func (s *Staged) Commit() error {
	if s == nil || s.committed {
		return nil
	}
	if s.aborted {
		return errors.New("atomicfile: commit on aborted stage")
	}
	defer sweepStale(filepath.Dir(s.dst), filepath.Base(s.dst))
	if err := publish(s.tmp, s.dst); err != nil {
		_ = ops.remove(s.tmp)
		s.aborted = true
		return err
	}
	s.committed = true
	return nil
}

// Abort deletes an uncommitted staged temp file. Calling Abort after Commit
// is a safe no-op.
func (s *Staged) Abort() {
	if s == nil || s.committed || s.aborted {
		return
	}
	s.aborted = true
	_ = ops.remove(s.tmp)
}

// WriteStream is Write for content too large to hold twice: the embedding
// sidecar is megabytes of vectors, and buffering it to hand over as one slice
// would double that for no gain. fn writes the whole file; if it returns an
// error nothing is published.
func WriteStream(path string, perm os.FileMode, fn func(io.Writer) error) error {
	s, err := Stage(path, perm, false, fn)
	if err != nil {
		return err
	}
	return s.Commit()
}

// WriteStreamSync works like WriteStream, calling Sync on the temp file before
// closing and publishing.
func WriteStreamSync(path string, perm os.FileMode, fn func(io.Writer) error) error {
	s, err := Stage(path, perm, true, fn)
	if err != nil {
		return err
	}
	return s.Commit()
}

// Write replaces path with b. The temp file is created beside it, so the rename
// stays on one filesystem, and its name is unique, so concurrent writers do not
// share it. On any failure the temp file is removed rather than left on a disk
// that may have just filled up.
func Write(path string, b []byte, perm os.FileMode) error {
	return writeBytes(path, b, perm, false)
}

// WriteSync atomically replaces path with b, calling Sync on the temp file
// before publishing so durable markers and policy files survive crashes.
func WriteSync(path string, b []byte, perm os.FileMode) error {
	return writeBytes(path, b, perm, true)
}

func writeBytes(path string, b []byte, perm os.FileMode, syncFile bool) error {
	s, err := Stage(path, perm, syncFile, func(w io.Writer) error {
		_, wErr := w.Write(b)
		return wErr
	})
	if err != nil {
		return err
	}
	return s.Commit()
}

// WritePending durably records a crash-recovery intent marker beside a store.
func WritePending(markerPath string, payload []byte) error {
	return WriteSync(markerPath, payload, 0o600)
}

// RecoverPending reads markerPath if present and runs apply(payload). The
// marker stays on disk unless apply returns nil, preventing premature removal
// when rollback or truncation fails.
func RecoverPending(markerPath string, apply func(payload []byte) error) error {
	payload, err := os.ReadFile(markerPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := apply(payload); err != nil {
		return err
	}
	if err := ops.remove(markerPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// EndsMidLine reports whether a line-oriented file's last byte is anything but
// a newline — a record whose writer was killed before it finished. A caller
// appending to such a file writes onto that line unless it closes it first, and
// the glued line then parses as neither record: measured on the usage log
// (#1901), the injection snapshots (#1965) and the hook dedup file (#1967).
//
// The file must be open for reading; O_WRONLY silently reports a clean end. A
// file that cannot be read is treated as ending cleanly, because none of these
// writers may fail a recall over their own bookkeeping.
func EndsMidLine(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return false
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], fi.Size()-1); err != nil {
		return false
	}
	return last[0] != '\n'
}
