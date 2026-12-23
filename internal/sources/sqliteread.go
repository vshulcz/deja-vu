package sources

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/proc"
)

// A read against a SQLite store is given up when it stops moving, not when a
// clock runs out. Ten minutes of wall time cut a Hermes store of 1,683
// sessions that was still reading on a slow disk — the sqlite3 child was
// waiting on file pages, not hung — and the store went missing from the index
// with exit 0 and nothing said (#5517).
//
// Moving is any byte from the child: a row, or the line `.progress` prints
// every thousand steps of SQLite's virtual machine. The second is what keeps a
// read alive through a sort or a scan that has no row to hand back yet, and it
// moves only while pages are arriving. sqlite3 buffers a pipe, so those lines
// land a few hundred at a time — every few hundred thousand steps, seconds
// apart on a slow disk against a budget of minutes. A sqlite3 without
// `.progress` (older than 3.22, or built without it) is judged by its rows.
const sqliteProgressArg = ".progress 1000"

// sqliteRead is one sqlite3 child under that rule. Callers use it like the
// exec.Cmd it wraps: set Stderr, then Output, or sqliteRows and Wait.
type sqliteRead struct {
	*exec.Cmd
	db          string
	budget      time.Duration
	last        atomic.Int64 // unix nanos of the last byte
	marked      atomic.Int64 // unix nanos of the last mark on the outer watch
	stalled     atomic.Bool
	killed      chan struct{}
	started     atomic.Bool
	waited      atomic.Bool
	quit        chan struct{}
	once        sync.Once
	watchDone   chan struct{}
	pipeOnce    sync.Once
	pipe        io.ReadCloser
	filter      *progressFilter
	stderr      *cappedBuffer
	stderrOwned bool
	waitOnce    sync.Once
	waitDone    chan error
	untrack     func()
}

func sqliteSetupArgs(withProgress bool) []string {
	setup := []string{".timeout 5000", ".mode list", ".headers off", ".stats off", ".timer off"}
	if withProgress {
		setup = append(setup, sqliteProgressArg)
	}
	return setup
}

// sqliteReadCmd builds a read against a SQLite store under the store read
// budget. The caller defers the release, which ends a child it never waited
// for. A read given up is an ordinary read error, a *StalledReadError, which every
// caller already handles: the harness reports it as unreadable and doctor
// names it, rather than the run sitting on it forever.
func sqliteReadCmd(db string, tail ...string) (*sqliteRead, func()) {
	budget := storeReadBudget()
	setup := sqliteSetupArgs(budget > 0 && sqlite3Progress())
	args := []string{"-readonly", sqliteTarget(db)}
	var in io.Reader
	if n := len(strings.Join(tail, "")); n > sqliteArgvMax {
		// Windows caps a command line near 32k; setup and SQL both go on stdin,
		// since a sqlite3 given a positional command ignores stdin.
		in = strings.NewReader(strings.Join(append(setup, tail...), "\n") + "\n")
	} else {
		args = append(append(args, setup...), tail...)
	}
	r := &sqliteRead{Cmd: proc.CommandContext(context.Background(), "sqlite3", args...), db: db, budget: budget, quit: make(chan struct{}), killed: make(chan struct{})}
	if in != nil {
		r.Stdin = in
	}
	return r, r.release
}

// sqliteArgvMax is the SQL length above which a read goes over stdin.
const sqliteArgvMax = 4000

// sqliteOutput is the same read for an answer wanted whole.
func sqliteOutput(db string, tail ...string) ([]byte, error) {
	cmd, stop := sqliteReadCmd(db, tail...)
	defer stop()
	return cmd.Output()
}

// stdout is the child's output with the progress lines taken out.
func (r *sqliteRead) stdout() (io.Reader, error) {
	pipe, err := r.StdoutPipe()
	if err != nil {
		return nil, err
	}
	r.pipe = pipe
	r.filter = &progressFilter{r: bufio.NewReaderSize(pipe, 64<<10), moved: r.moved, ended: r.ended}
	return r.filter, nil
}

// badJSONError distinguishes unexpected sqlite3 shell output (such as an
// unfiltered status line) from malformed JSON inside a row object.
func (r *sqliteRead) badJSONError(err error) error {
	if r != nil && r.filter != nil {
		if preview := r.filter.unexpectedLine(); preview != "" {
			return fmt.Errorf("bad sqlite json (unexpected shell output %q): %w", preview, err)
		}
	}
	return fmt.Errorf("bad sqlite json (malformed row JSON): %w", err)
}

// Start starts the child and the watch on it.
func (r *sqliteRead) Start() error {
	if r.Stderr == nil {
		r.stderr = &cappedBuffer{max: 32 << 10}
		r.Stderr = r.stderr
		r.stderrOwned = true
	}
	if err := r.Cmd.Start(); err != nil {
		return err
	}
	r.untrack = proc.TrackProcess(r.Process)
	r.started.Store(true)
	r.moved()
	if r.budget > 0 {
		r.watchDone = make(chan struct{})
		go r.watch()
	}
	return nil
}

// Output is exec.Cmd's Output through the filter and the watch.
func (r *sqliteRead) Output() ([]byte, error) {
	out, err := r.stdout()
	if err != nil {
		return nil, err
	}
	if err := r.Start(); err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(out)
	if werr := r.Wait(); werr != nil {
		return b, werr
	}
	return b, rerr
}

// sqliteReapWait is how long Wait waits for a child it killed. One blocked in
// the kernel on a mount that stopped answering is not reaped until the mount
// answers, and the run must not wait on it.
var sqliteReapWait = 5 * time.Second

// sqliteAbortGrace is how long abortWait waits for an already-exiting child to
// finish and flush stderr before closing its pipe and killing it.
var sqliteAbortGrace = 150 * time.Millisecond

func (r *sqliteRead) closePipe() {
	r.pipeOnce.Do(func() {
		if r.pipe != nil {
			_ = r.pipe.Close()
		}
	})
}

func (r *sqliteRead) untrackProcess() {
	if r.untrack != nil {
		r.untrack()
	}
}

func (r *sqliteRead) startWait() <-chan error {
	r.waitOnce.Do(func() {
		r.waitDone = make(chan error, 1)
		go func() {
			err := r.Cmd.Wait()
			r.untrackProcess()
			r.waitDone <- err
		}()
	})
	return r.waitDone
}

// Wait waits for the child; one given up reports why.
func (r *sqliteRead) Wait() error {
	done := r.startWait()
	var err error
	reaped := false
	select {
	case err = <-done:
		reaped = true
	case <-r.killed:
		select {
		case err = <-done:
			reaped = true
		case <-time.After(sqliteReapWait):
		}
	}
	r.waited.Store(true)
	r.stopWatch()
	if r.stalled.Load() {
		return r.stallError()
	}
	if reaped && err != nil && r.stderr != nil && r.stderrOwned {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ee.Stderr = r.stderr.Bytes()
			return withStderr(err, &r.stderr.buf)
		}
	}
	return err
}

// abortWait stops reading stdout mid-stream, gives an already-exiting child a
// short window to exit and flush stderr, and closes + kills a live writer so
// callers never deadlock on a full pipe.
func (r *sqliteRead) abortWait() (error, bool) {
	done := r.startWait()
	var err error
	reaped := false
	killedLive := false
	select {
	case err = <-done:
		reaped = true
	case <-r.killed:
		select {
		case err = <-done:
			reaped = true
		case <-time.After(sqliteReapWait):
		}
	case <-time.After(sqliteAbortGrace):
		killedLive = true
		r.closePipe()
		if r.Process != nil {
			_ = r.Process.Kill()
		}
		select {
		case err = <-done:
			reaped = true
		case <-time.After(sqliteReapWait):
		}
	}
	r.waited.Store(true)
	r.stopWatch()
	if r.stalled.Load() {
		return r.stallError(), false
	}
	if killedLive {
		return nil, true
	}
	if reaped && err != nil && r.stderr != nil && r.stderrOwned {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ee.Stderr = r.stderr.Bytes()
			return withStderr(err, &r.stderr.buf), false
		}
	}
	return err, false
}

func (r *sqliteRead) release() {
	r.stopWatch()
	if r.started.Load() && !r.waited.Load() && r.Process != nil {
		_ = r.Process.Kill()
		r.closePipe()
		r.untrackProcess()
	}
}

func (r *sqliteRead) stallError() error { return &StalledReadError{Path: r.db, Idle: r.budget} }

// ended is what the output says when it ends: the stall, if the read was
// given up, rather than whatever the closed pipe said.
func (r *sqliteRead) ended(err error) error {
	if r.stalled.Load() {
		return r.stallError()
	}
	r.moved()
	return err
}

// moved records progress, and passes it to a watch on the same path at most
// once a second, or four times a budget shorter than that: a store read
// through Watch is the same read.
func (r *sqliteRead) moved() {
	now := time.Now().UnixNano()
	r.last.Store(now)
	every := time.Second
	if r.budget > 0 {
		every = min(every, r.budget/4)
	}
	if now-r.marked.Load() >= int64(every) {
		r.marked.Store(now)
		markProgress(r.db)
	}
}

func (r *sqliteRead) stopWatch() {
	r.once.Do(func() { close(r.quit) })
	if r.watchDone != nil {
		<-r.watchDone
	}
}

func (r *sqliteRead) watch() {
	defer close(r.watchDone)
	t := time.NewTicker(min(max(r.budget/10, 10*time.Millisecond), 5*time.Second))
	defer t.Stop()
	for {
		select {
		case <-r.quit:
			return
		case <-t.C:
			if time.Since(time.Unix(0, r.last.Load())) < r.budget {
				continue
			}
			r.stalled.Store(true)
			_ = r.Process.Kill()
			close(r.killed)
			// A child the kill does not reach can still hold the pipe open:
			// close it so the reader returns.
			r.closePipe()
			return
		}
	}
}

// progressFilter drops the "Progress N" lines `.progress` writes among the
// rows, and reports every byte as movement.
type progressFilter struct {
	r        *bufio.Reader
	moved    func()
	ended    func(error) error
	pending  []byte
	midLine  bool
	err      error
	lastLine []byte
}

func (f *progressFilter) Read(p []byte) (int, error) {
	for len(f.pending) == 0 {
		if f.err != nil {
			return 0, f.err
		}
		chunk, err := f.r.ReadSlice('\n')
		if len(chunk) > 0 && f.moved != nil {
			f.moved()
		}
		atStart := !f.midLine
		f.midLine = errors.Is(err, bufio.ErrBufferFull)
		lineEnd := err == nil || errors.Is(err, io.EOF)
		if atStart && lineEnd && isProgressLine(chunk) {
			if err == nil {
				continue
			}
			if f.ended != nil {
				err = f.ended(err)
			}
			f.err = err
			return 0, f.err
		}
		if err != nil && !f.midLine {
			if f.ended != nil {
				err = f.ended(err)
			}
			f.err = err
		}
		if atStart && len(chunk) > 0 {
			const maxPreview = 80
			n := min(len(chunk), maxPreview)
			f.lastLine = append(f.lastLine[:0], chunk[:n]...)
		}
		f.pending = chunk
	}
	n := copy(p, f.pending)
	f.pending = f.pending[n:]
	return n, nil
}

func (f *progressFilter) unexpectedLine() string {
	trimmed := strings.TrimSpace(string(f.lastLine))
	if trimmed == "" || strings.HasPrefix(trimmed, "{") {
		return ""
	}
	return trimmed
}

// isProgressLine reports a whole line of the form "Progress 123".
func isProgressLine(b []byte) bool {
	rest, ok := bytes.CutPrefix(b, []byte("Progress "))
	if !ok {
		return false
	}
	rest = bytes.TrimSuffix(bytes.TrimSuffix(rest, []byte("\n")), []byte("\r"))
	if len(rest) == 0 {
		return false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// schemaChanged is the error for a store query that failed with nothing read,
// which is most often a harness that changed its schema. A read given up for
// making no progress before its first row says that instead.
func schemaChanged(store string, err error) error {
	var st *StalledReadError
	if errors.As(err, &st) {
		return err
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && !ee.Exited() {
		return err
	}
	return fmt.Errorf("%s: query failed, the store schema may have changed: %w", store, err)
}

// cappedBuffer keeps the first max bytes written to it. The buffer is a named
// field, not an embedded one: embedding promotes ReadFrom and WriteString,
// which io.Copy uses in place of Write and which know nothing of the cap.
type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte { return b.buf.Bytes() }

type sqliteIDCacheEntry struct {
	stamp string
	ids   map[string]bool
	valid bool
}

var sqliteIDCache sync.Map

func sqliteFileStamp(db string) (string, bool) {
	fi, err := os.Stat(db)
	if err != nil || fi.Size() == 0 {
		return "", false
	}
	f, err := os.Open(db)
	if err != nil {
		return "", false
	}
	var hdr [100]byte
	n, _ := f.Read(hdr[:])
	_ = f.Close()
	var walMod, walSize int64
	if wfi, err := os.Stat(db + "-wal"); err == nil {
		walMod, walSize = wfi.ModTime().UnixNano(), wfi.Size()
	}
	return fmt.Sprintf("%s|%d|%d|%x|%d|%d|%s", db, fi.ModTime().UnixNano(), fi.Size(), hdr[:n], walMod, walSize, os.Getenv("PATH")), true
}

func sqliteStoreLacks(db, id string, load func(string) (map[string]bool, bool)) bool {
	stamp, ok := sqliteFileStamp(db)
	if !ok {
		return false
	}
	if v, ok := sqliteIDCache.Load(db); ok {
		if e, ok := v.(sqliteIDCacheEntry); ok && e.stamp == stamp {
			return e.valid && !e.ids[id]
		}
	}
	ids, valid := load(db)
	sqliteIDCache.Store(db, sqliteIDCacheEntry{stamp: stamp, ids: ids, valid: valid})
	return valid && !ids[id]
}
