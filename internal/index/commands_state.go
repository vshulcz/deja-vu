package index

import (
	"bufio"
	"encoding/binary"
	"errors"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// The command table and the session facts are mined from every command the
// record log holds, and each pass that rewrote a session walked the whole log
// for them twice: 0.6 s of a pass that replaced 20 of 40,000 sessions, and
// more where the log was not in the page cache. Each session's part of the
// command table is kept between passes beside it, as the command-failure walk
// keeps its own (#4288), and a pass reads again only the sessions whose
// commands it changed. The facts are per session already.

const (
	commandsStateFile = "commands-state.bin"
)

// commandsStateMagic changes with what the state means; a state of another
// one is walked again rather than read.
var commandsStateMagic = [8]byte{'D', 'J', 'C', 'M', 'D', 'S', '0', '6'}

func howCommandKey(cmd string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(cmd, "$ ")))
}

func commandsStatePath(dir string) string { return filepath.Join(dir, commandsStateFile) }

// commandsState is each session's commands as the log held them at Size.
type commandsState struct {
	// Generation and Size say which log and how much of it; Dead is how many
	// dead records its manifest listed. A pass that kills records names their
	// sessions, and anything else that kills one leaves the count behind.
	Generation string
	Size       int64
	Dead       int
	// Facts is the size of the session facts file written beside it, -1
	// for none: the facts are carried with the state, and a file another
	// writer left is read from the log again.
	Facts    int64
	Sessions map[string]*commandsSession
}

// factsStamp is the size of dir's session facts file, -1 when there is none.
func factsStamp(dir string) int64 {
	fi, err := os.Stat(sessionFactsPath(dir))
	if err != nil {
		return -1
	}
	return fi.Size()
}

// commandsSession is one session's part of the command table.
type commandsSession struct {
	// Paths are the files its command records name, as ids in the log's
	// string table, which a followed rename rewrites: a record from another
	// file than the row's is two transcripts sharing an id, which the table
	// does not attribute (see buildCommandsFromIndex).
	Paths []uint64
	// Runs[i] is what Paths[i] ran, by normalised command.
	Runs []map[string]*commandsRun
}

const (
	cmdRunTableOK uint8 = 1 << iota
	cmdRunUndated
	cmdRunUndatedFail
	cmdRunMixedExit
)

// commandsRun is one command in one session: the text and log offset of its
// first run there, how many runs, outcome/failure counters, and timestamps.
type commandsRun struct {
	Cmd      string
	First    int64
	Runs     int
	Outcomes int
	Failures int
	ExitCode int
	Flags    uint8
	Last     time.Time
	LastFail time.Time
}

// SessionCommandRun summarizes one normalized command executed within a session.
type SessionCommandRun struct {
	Cmd         string
	Low         string
	First       int64
	Runs        int
	Outcomes    int
	Failures    int
	ExitCode    int
	MixedExit   bool
	Last        time.Time
	LastFail    time.Time
	Undated     bool
	UndatedFail bool
}

func firstCommandLineHow(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	return s
}

func howScreenPreview(s string) string {
	r := []rune(s)
	if len(r) <= 80 {
		return s
	}
	return string(r[:80]) + "…"
}

func newCommandsState() *commandsState {
	return &commandsState{Sessions: map[string]*commandsSession{}}
}

// add takes one command record at off, in log order.
func (st *commandsState) add(key string, path uint64, text string, at time.Time, off int64) {
	rawBody, code, hasExit := CommandExitOutcome(strings.TrimRight(text, " \t\r\n"))
	line := strings.TrimSpace(firstCommandLineHow(rawBody))
	cmd := CanonicalRecurringCommand(line)
	if cmd == "" || (len(cmd) > commandTextMax && len(howScreenPreview(cmd)) > commandTextMax) {
		return
	}
	low := howCommandKey(cmd)
	if low == "" {
		return
	}
	tableOK := !strings.HasPrefix(rawBody, "\n") && len(cmd) <= commandTextMax && !sources.IsNonShellTaskDescription(cmd)
	s := st.Sessions[key]
	if s == nil {
		s = &commandsSession{}
		st.Sessions[key] = s
	}
	i := slices.Index(s.Paths, path)
	if i < 0 {
		i = len(s.Paths)
		s.Paths = append(s.Paths, path)
		s.Runs = append(s.Runs, map[string]*commandsRun{})
	}
	r := s.Runs[i][low]
	if r == nil {
		r = &commandsRun{Cmd: cmd, First: off}
		s.Runs[i][low] = r
	}
	if tableOK {
		r.Flags |= cmdRunTableOK
	}
	r.Runs++
	if hasExit {
		r.Outcomes++
		if code != 0 {
			if r.Failures > 0 && code != r.ExitCode {
				r.Flags |= cmdRunMixedExit
			}
			r.ExitCode = code
			r.Failures++
			if at.IsZero() {
				r.Flags |= cmdRunUndatedFail
			} else if at.After(r.LastFail) {
				r.LastFail = at
			}
		}
	}
	if at.IsZero() {
		r.Flags |= cmdRunUndated
	} else if at.After(r.Last) {
		r.Last = at
	}
}

// table is the command table of the sessions in m, the one a walk of the
// log gives.
func (st *commandsState) table(m Manifest) (out []CommandUse) {
	type acc struct {
		use       CommandUse
		first     int64
		sessions  int
		byProject map[string]*projAcc
	}
	by := map[string]*acc{}
	t := tablesFromManifest(m)
	for key, s := range st.Sessions {
		meta, ok := m.Sessions[key]
		if !ok {
			continue
		}
		runs := s.Runs[0]
		if len(s.Paths) > 1 || foreignPath(t.lookup(s.Paths[0]), meta) {
			runs = map[string]*commandsRun{}
			for i, id := range s.Paths {
				if foreignPath(t.lookup(id), meta) {
					continue
				}
				for low, r := range s.Runs[i] {
					if r.Flags&cmdRunTableOK == 0 {
						continue
					}
					o := runs[low]
					if o == nil {
						c := *r
						runs[low] = &c
						continue
					}
					if r.First < o.First {
						o.Cmd, o.First = r.Cmd, r.First
					}
					o.Runs += r.Runs
					o.Outcomes += r.Outcomes
					o.Failures += r.Failures
					if r.Last.After(o.Last) {
						o.Last = r.Last
					}
				}
			}
		}
		for low, r := range runs {
			if r.Flags&cmdRunTableOK == 0 {
				continue
			}
			a := by[low]
			if a == nil {
				a = &acc{use: CommandUse{Command: r.Cmd}, first: r.First, byProject: map[string]*projAcc{}}
				by[low] = a
			} else if r.First < a.first {
				a.use.Command, a.first = r.Cmd, r.First
			}
			a.use.Runs += r.Runs
			a.use.Outcomes += r.Outcomes
			a.use.Failures += r.Failures
			a.sessions++
			pa := a.byProject[meta.Project]
			if pa == nil {
				pa = &projAcc{sessions: map[string]bool{}}
				a.byProject[meta.Project] = pa
			}
			pa.sessions[key] = true
			pa.outcomes += r.Outcomes
			pa.failures += r.Failures
			if newerRun(r.Last, key, pa) {
				pa.last, pa.lastKey = r.Last, key
			}
			if r.Last.After(a.use.Last) {
				a.use.Last = r.Last
			}
		}
	}
	for _, a := range by {
		if a.sessions < commandMinSessions {
			continue
		}
		a.use.Sessions = a.sessions
		a.use.ByProject = cappedProjects(a.byProject)
		out = append(out, a.use)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		return out[i].Command < out[j].Command
	})
	if len(out) > commandsMax {
		out = out[:commandsMax]
	}
	return out
}

// foreignPath reports whether a command record from the file p belongs to
// another transcript than meta's row: two transcripts in two directories
// sharing an id (#699). The row names the winner's project, and filing the
// other copy's commands under it is the leak ByProject exists to prevent, so
// the table leaves them out until a full build reads each copy as its own
// session. One conversation in two stores, as goose's migration left it, is
// one row of one project and not shared.
func foreignPath(p string, meta SessionMeta) bool {
	return meta.Shared && p != "" && meta.Path != "" && p != meta.Path && filepath.Dir(p) != filepath.Dir(meta.Path)
}

// commandRecordsMined counts the command records the command tables read,
// for the tests that keep a small pass from reading every one.
var commandRecordsMined atomic.Int64

// buildCommandTables writes the command table, the session facts and the
// state behind them for the index in tmp, whose manifest is m. The state dir's
// index left is taken when it describes tmp's log but for the sessions in
// redo, the ones whose command records this pass changed; priorDead is how
// many dead records dir's manifest listed. Without one, every command in the
// log is read.
func buildCommandTables(dir, tmp string, m Manifest, priorDead int, redo map[string]bool) {
	log := filepath.Join(tmp, "records.bin")
	fi, err := os.Stat(log)
	if err != nil {
		return
	}
	size := fi.Size()
	t := tablesFromManifest(m)
	if err := t.ensureCipher(dir); err != nil {
		return
	}
	st, facts := carriedCommandsState(dir, m, priorDead, size)
	if st != nil {
		redo = commandsTail(log, t, st.Size, size, redo)
		if redo == nil || int64(len(redo)) > int64(len(m.Sessions))/offsetsWalkShare+1 {
			st = nil
		}
	}
	msgs := map[string][]model.Message{}
	take := func(off int64, payload []byte, want func(string) bool) error {
		kid, pid, rid, _, ok := recordPrefix(payload)
		if !ok {
			return errShortRecord
		}
		if t.lookup(rid) != roleCommand || !want(t.lookup(kid)) {
			return nil
		}
		r, err := decodeRecord(payload, t)
		if err != nil {
			return err
		}
		commandRecordsMined.Add(1)
		st.add(r.Key, pid, r.Text, r.Time, off)
		// The facts are the row's copy's, as the table is (see commandSessions).
		if !foreignPath(r.SourcePath, m.Sessions[r.Key]) {
			msgs[r.Key] = append(msgs[r.Key], model.Message{Role: roleCommand, Text: r.Text, Time: r.Time, Branch: r.Branch})
		}
		return nil
	}
	stateChanged := len(redo) > 0
	if st != nil {
		for key := range redo {
			delete(st.Sessions, key)
			delete(facts, key)
		}
		if len(redo) > 0 {
			want := func(key string) bool { return redo[key] }
			ok, err := eachStoredRecordOfKeys(tmp, size, t, redo, want, map[string]bool{roleCommand: true}, func(off int64, payload []byte) error {
				return take(off, payload, want)
			}, func(string, []int64) {})
			if err != nil || !ok {
				st = nil
			}
		}
	}
	if st == nil {
		stateChanged = true
		st, facts, msgs = newCommandsState(), map[string]SessionFact{}, map[string][]model.Message{}
		f, err := openIndexFile(log)
		if err != nil {
			return
		}
		all := func(string) bool { return true }
		err = walkStored(io.LimitReader(f, size), t, 0, func(off int64, payload []byte) error {
			return take(off, payload, all)
		})
		_ = f.Close()
		if err != nil {
			return
		}
	}
	factsChanged := len(redo) > 0 || stateChanged
	for key := range facts {
		if _, ok := m.Sessions[key]; !ok {
			delete(facts, key)
			factsChanged = true
		}
	}
	for key, ms := range msgs {
		if _, ok := m.Sessions[key]; !ok {
			continue
		}
		// The log holds a session's commands in the order they were written
		// rather than in time order, and the facts keep them most recent first.
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].Time.Before(ms[j].Time) })
		if f, ok := sessionFactOf(ms); ok {
			facts[key] = f
			factsChanged = true
		}
	}
	for key := range st.Sessions {
		if _, ok := m.Sessions[key]; !ok {
			delete(st.Sessions, key)
			stateChanged = true
		}
	}
	if out := st.table(m); len(out) == 0 {
		_ = os.Remove(commandsPath(tmp))
	} else {
		_ = writeGobAtomic(commandsPath(tmp), out)
	}
	if len(facts) == 0 {
		_ = os.Remove(sessionFactsPath(tmp))
	} else if factsChanged || dir != tmp {
		_ = writeGobAtomic(sessionFactsPath(tmp), facts)
	} else if _, err := os.Stat(sessionFactsPath(tmp)); err != nil {
		_ = writeGobAtomic(sessionFactsPath(tmp), facts)
	}
	if stateChanged || factsChanged || len(facts) == 0 || dir != tmp || st.Generation != m.Generation || st.Size != size || st.Dead != len(m.DeadRecords) {
		st.Generation, st.Size, st.Dead = m.Generation, size, len(m.DeadRecords)
		st.Facts = factsStamp(tmp)
		_ = writeCommandsStateFile(tmp, st)
	}
}

// carriedCommandsState is the state and the session facts dir's index left,
// when they describe the log a pass over it leaves in tmp up to size: the
// same generation, nothing killed since but by that pass, and no more than
// size of it. A table capped at its bound is not the whole of it.
func carriedCommandsState(dir string, m Manifest, priorDead int, size int64) (*commandsState, map[string]SessionFact) {
	st, ok := readCommandsStateFile(dir)
	if !ok {
		return nil, nil
	}
	if m.Generation == "" || st.Generation != m.Generation || st.Dead != priorDead || st.Size > size {
		return nil, nil
	}
	facts := map[string]SessionFact{}
	if err := readGob(sessionFactsPath(dir), &facts); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if factsStamp(dir) != st.Facts {
		return nil, nil
	}
	return st, facts
}

// commandTablesBehind reports whether a command or an output in dir's log is
// past what the command tables were mined from. A pass that appends one
// commits the log first and the tables after, so one killed in between left
// them stale, and a pass appending none never asked again.
func commandTablesBehind(dir string, m Manifest) bool {
	gen, from, ok := commandsStateHead(dir)
	if !ok || gen != m.Generation {
		return true
	}
	path := filepath.Join(dir, "records.bin")
	fi, err := os.Stat(path)
	if err != nil || from == fi.Size() {
		return false
	}
	// A tail this long is walked by the rebuild that moves the state past
	// it, rather than again on every pass that adds none.
	if from > fi.Size() || fi.Size()-from > commandsTailWalkMax {
		return true
	}
	t := tablesFromManifest(m)
	f, err := openRecordFile(path, t)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if _, err = f.Seek(from, io.SeekStart); err != nil {
		return false
	}
	errFound := errors.New("found")
	err = walkStored(io.LimitReader(f, fi.Size()-from), t, from, func(_ int64, payload []byte) error {
		_, _, rid, _, ok := recordPrefix(payload)
		if !ok {
			return errShortRecord
		}
		if r := t.lookup(rid); r == roleCommand || r == roleToolOutput {
			return errFound
		}
		return nil
	})
	return errors.Is(err, errFound)
}

// commandsTailWalkMax is how much of the log past the command state a pass
// that appended no command reads to find one.
const commandsTailWalkMax = 4 << 20

// commandsStateHead is the generation and log size the state in dir names,
// read without the rest of it.
func commandsStateHead(dir string) (gen string, size int64, ok bool) {
	f, err := openIndexBlobFile(commandsStatePath(dir))
	if err != nil {
		return "", 0, false
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 512)
	n, _ := io.ReadFull(f, b)
	b = b[:n]
	if len(b) < len(commandsStateMagic) || [8]byte(b[:8]) != commandsStateMagic {
		return "", 0, false
	}
	b = b[8:]
	l, k := binary.Uvarint(b)
	if k <= 0 || l > uint64(len(b)-k) { //nolint:gosec // Uvarint used at most len(b) bytes
		return "", 0, false
	}
	gen, b = string(b[k:k+int(l)]), b[k+int(l):] //nolint:gosec // l is checked against len(b) above
	v, k := binary.Uvarint(b)
	if k <= 0 {
		return "", 0, false
	}
	return gen, int64(v), true //nolint:gosec // written from a non-negative size
}

// commandsTail adds to redo the sessions with a command in the log at path
// between from and to, which the state does not cover. nil when the log
// cannot be read there.
func commandsTail(path string, t *recordTables, from, to int64, redo map[string]bool) map[string]bool {
	out := make(map[string]bool, len(redo))
	for key := range redo {
		out[key] = true
	}
	if from >= to {
		return out
	}
	f, err := openRecordFile(path, t)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if _, err = f.Seek(from, io.SeekStart); err != nil {
		return nil
	}
	err = walkStored(io.LimitReader(f, to-from), t, from, func(_ int64, payload []byte) error {
		kid, _, rid, _, ok := recordPrefix(payload)
		if !ok {
			return errShortRecord
		}
		if t.lookup(rid) == roleCommand {
			out[t.lookup(kid)] = true
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}

// writeCommandsState leaves st, taken from the log a build wrote into tmp,
// for the first pass after it.
func writeCommandsState(tmp string, st *commandsState, m Manifest) {
	fi, err := os.Stat(filepath.Join(tmp, "records.bin"))
	if err != nil || m.Generation == "" {
		return
	}
	st.Generation, st.Size, st.Dead = m.Generation, fi.Size(), len(m.DeadRecords)
	st.Facts = factsStamp(tmp)
	_ = writeCommandsStateFile(tmp, st)
}

// writeCommandsStateFile writes st into dir in DJCMDS06 format. Only recurring
// command texts (count >= 2) enter the shared dictionary; single-use commands
// are stored inline inside each length-prefixed session payload so readers can
// skip non-matching sessions without allocating. No fsync, like the offset
// table: it is a cache checked against the log it names, and one that does not
// decode is walked again.
func writeCommandsStateFile(dir string, st *commandsState) error {
	keys := slices.Sorted(maps.Keys(st.Sessions))
	freq := map[string]int{}
	for _, key := range keys {
		s := st.Sessions[key]
		for i := range s.Paths {
			for _, r := range s.Runs[i] {
				freq[r.Cmd]++
			}
		}
	}
	dictID := map[string]uint64{}
	var tb []byte
	for _, key := range keys {
		s := st.Sessions[key]
		for i := range s.Paths {
			lows := slices.Sorted(maps.Keys(s.Runs[i]))
			for _, low := range lows {
				cmd := s.Runs[i][low].Cmd
				if freq[cmd] < 2 {
					continue
				}
				if _, ok := dictID[cmd]; ok {
					continue
				}
				id := uint64(len(dictID))
				dictID[cmd] = id
				tb = binary.AppendUvarint(tb, uint64(len(cmd)))
				tb = append(tb, cmd...)
			}
		}
	}
	var body []byte
	var sessBuf []byte
	for _, key := range keys {
		s := st.Sessions[key]
		sessBuf = sessBuf[:0]
		sessBuf = binary.AppendUvarint(sessBuf, uint64(len(s.Paths)))
		for i, id := range s.Paths {
			sessBuf = binary.AppendUvarint(sessBuf, id)
			lows := slices.Sorted(maps.Keys(s.Runs[i]))
			sessBuf = binary.AppendUvarint(sessBuf, uint64(len(lows)))
			for _, low := range lows {
				r := s.Runs[i][low]
				if cid, ok := dictID[r.Cmd]; ok {
					sessBuf = binary.AppendUvarint(sessBuf, cid<<1)
				} else {
					sessBuf = binary.AppendUvarint(sessBuf, (uint64(len(r.Cmd))<<1)|1)
					sessBuf = append(sessBuf, r.Cmd...)
				}
				sessBuf = binary.AppendUvarint(sessBuf, uint64(r.First))    //nolint:gosec // record offsets are non-negative
				sessBuf = binary.AppendUvarint(sessBuf, uint64(r.Runs))     //nolint:gosec // run counts are non-negative
				sessBuf = binary.AppendUvarint(sessBuf, uint64(r.Outcomes)) //nolint:gosec // outcome counts are non-negative
				sessBuf = binary.AppendUvarint(sessBuf, uint64(r.Failures)) //nolint:gosec // failure counts are non-negative
				sessBuf = binary.AppendVarint(sessBuf, int64(r.ExitCode))
				sessBuf = append(sessBuf, r.Flags)
				sessBuf = binary.AppendVarint(sessBuf, recordNanos(r.Last))
				if r.Failures > 0 {
					sessBuf = binary.AppendVarint(sessBuf, recordNanos(r.LastFail))
				}
			}
		}
		body = binary.AppendUvarint(body, uint64(len(key)))
		body = append(body, key...)
		body = binary.AppendUvarint(body, uint64(len(sessBuf)))
		body = append(body, sessBuf...)
	}
	out := append([]byte{}, commandsStateMagic[:]...)
	out = binary.AppendUvarint(out, uint64(len(st.Generation)))
	out = append(out, st.Generation...)
	out = binary.AppendUvarint(out, uint64(st.Size)) //nolint:gosec // file sizes are non-negative
	out = binary.AppendUvarint(out, uint64(st.Dead)) //nolint:gosec // dead counts are non-negative
	out = binary.AppendVarint(out, st.Facts)
	out = binary.AppendUvarint(out, uint64(len(tb)))
	out = binary.AppendUvarint(out, uint64(len(dictID)))
	out = append(out, tb...)
	out = binary.AppendUvarint(out, uint64(len(keys)))
	full := append(out, body...)
	full = binary.LittleEndian.AppendUint32(full, crc32.ChecksumIEEE(full))
	return writeFileAtomic(commandsStatePath(dir), full)
}

type commandsStream struct {
	r        *bufio.Reader
	replay   *bufio.Reader
	size     int64
	consumed int64
	crc      hash.Hash32
	wantCRC  uint32
	bad      bool
}

func newCommandsStream(f *indexBlobFile, dataSize int64, wantCRC uint32) *commandsStream {
	crc := crc32.NewIEEE()
	return &commandsStream{
		r:       bufio.NewReaderSize(io.TeeReader(io.LimitReader(f, dataSize), crc), 64<<10),
		size:    dataSize,
		crc:     crc,
		wantCRC: wantCRC,
	}
}

func (cs *commandsStream) seekReplay(f *indexBlobFile, offset int64) bool {
	if offset < 0 || offset > cs.size {
		cs.bad = true
		return false
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		cs.bad = true
		return false
	}
	lim := io.LimitReader(f, cs.size-offset)
	if cs.replay == nil {
		cs.replay = bufio.NewReaderSize(lim, 64<<10)
	} else {
		cs.replay.Reset(lim)
	}
	cs.r = cs.replay
	cs.consumed = offset
	cs.bad = false
	return true
}

func (cs *commandsStream) validEOF() bool {
	return !cs.bad && cs.consumed == cs.size && cs.crc.Sum32() == cs.wantCRC
}

func (cs *commandsStream) remaining() uint64 {
	if cs.bad || cs.consumed >= cs.size {
		return 0
	}
	return uint64(cs.size - cs.consumed) //nolint:gosec // consumed < size checked above
}

func (cs *commandsStream) readByte() byte {
	if cs.bad || cs.consumed >= cs.size {
		cs.bad = true
		return 0
	}
	b, err := cs.r.ReadByte()
	if err != nil {
		cs.bad = true
		return 0
	}
	cs.consumed++
	return b
}

func (cs *commandsStream) uvarint() uint64 {
	var x uint64
	var s uint
	for i := range binary.MaxVarintLen64 {
		b := cs.readByte()
		if cs.bad {
			return 0
		}
		if b < 0x80 {
			if i == binary.MaxVarintLen64-1 && b > 1 {
				cs.bad = true
				return 0
			}
			return x | uint64(b)<<s
		}
		x |= uint64(b&0x7f) << s
		s += 7
	}
	cs.bad = true
	return 0
}

func (cs *commandsStream) varint() int64 {
	ux := cs.uvarint()
	x := int64(ux >> 1) //nolint:gosec // standard zigzag decoding matching encoding/binary.Varint
	if ux&1 != 0 {
		x = ^x
	}
	return x
}

func (cs *commandsStream) readExactInto(dst []byte) {
	if cs.bad || uint64(len(dst)) > cs.remaining() {
		cs.bad = true
		return
	}
	n, err := io.ReadFull(cs.r, dst)
	if err != nil {
		cs.bad = true
		return
	}
	cs.consumed += int64(n)
}

func (cs *commandsStream) discard(n uint64) {
	if cs.bad || n > cs.remaining() {
		cs.bad = true
		return
	}
	for n > 0 {
		chunk := min(n, 1<<30)
		got, err := cs.r.Discard(int(chunk)) //nolint:gosec // chunk capped at 1<<30
		if err != nil {
			cs.bad = true
			return
		}
		cs.consumed += int64(got)
		n -= uint64(got) //nolint:gosec // got is non-negative
	}
}

func (cs *commandsStream) readHeader() (gen string, size int64, dead int, facts int64, ok bool) {
	var magic [8]byte
	cs.readExactInto(magic[:])
	if cs.bad || magic != commandsStateMagic {
		return "", 0, 0, 0, false
	}
	genLen := cs.uvarint()
	if cs.bad || genLen > cs.remaining() {
		return "", 0, 0, 0, false
	}
	genBuf := make([]byte, genLen)
	cs.readExactInto(genBuf)
	sz := cs.uvarint()
	dd := cs.uvarint()
	facts = cs.varint()
	if cs.bad || sz > math.MaxInt64 || dd > uint64(math.MaxInt) {
		return "", 0, 0, 0, false
	}
	return string(genBuf), int64(sz), int(dd), facts, true //nolint:gosec // bounded against MaxInt64 and MaxInt
}

func (cs *commandsStream) readTexts() ([]string, bool) {
	tbLen := cs.uvarint()
	nt := cs.uvarint()
	if cs.bad || tbLen > cs.remaining() || nt > tbLen {
		return nil, false
	}
	if nt == 0 {
		return nil, tbLen == 0
	}
	tbBuf := make([]byte, tbLen)
	cs.readExactInto(tbBuf)
	if cs.bad {
		return nil, false
	}
	pos := 0
	for range nt {
		ln, n := binary.Uvarint(tbBuf[pos:])
		if n <= 0 || ln > uint64(len(tbBuf)-pos-n) {
			return nil, false
		}
		pos += n + int(ln) //nolint:gosec // ln checked against remaining bytes above
	}
	if pos != len(tbBuf) {
		return nil, false
	}
	tbArena := string(tbBuf)
	tbBuf = nil
	texts := make([]string, nt)
	pos = 0
	var hdr [binary.MaxVarintLen64]byte
	for i := range texts {
		hn := copy(hdr[:], tbArena[pos:])
		ln, n := binary.Uvarint(hdr[:hn])
		pos += n
		texts[i] = tbArena[pos : pos+int(ln)] //nolint:gosec // validated above
		pos += int(ln)                        //nolint:gosec // validated above
	}
	return texts, true
}

func readCommandsSessionRun(b []byte, pos *int, texts []string) (commandsRun, bool) {
	p := *pos
	num := func() (uint64, bool) {
		v, n := binary.Uvarint(b[p:])
		if n <= 0 {
			return 0, false
		}
		p += n
		return v, true
	}
	tag, ok := num()
	if !ok {
		return commandsRun{}, false
	}
	var cmd string
	if tag&1 == 0 {
		idx := tag >> 1
		if idx >= uint64(len(texts)) {
			return commandsRun{}, false
		}
		cmd = texts[idx]
	} else {
		ln := tag >> 1
		if ln > uint64(len(b)-p) {
			return commandsRun{}, false
		}
		cmd = string(b[p : p+int(ln)]) //nolint:gosec // ln checked against len(b)-p above
		p += int(ln)                   //nolint:gosec // ln checked against len(b)-p above
	}
	firstVal, ok := num()
	if !ok {
		return commandsRun{}, false
	}
	runsVal, ok := num()
	if !ok {
		return commandsRun{}, false
	}
	outcomesVal, ok := num()
	if !ok {
		return commandsRun{}, false
	}
	failuresVal, ok := num()
	if !ok {
		return commandsRun{}, false
	}
	exitVal, n := binary.Varint(b[p:])
	if n <= 0 || p+n >= len(b) {
		return commandsRun{}, false
	}
	p += n
	flags := b[p]
	p++
	lastNS, n := binary.Varint(b[p:])
	if n <= 0 {
		return commandsRun{}, false
	}
	p += n
	r := commandsRun{
		Cmd:      cmd,
		First:    int64(firstVal),  //nolint:gosec // written from non-negative values
		Runs:     int(runsVal),     //nolint:gosec // written from non-negative values
		Outcomes: int(outcomesVal), //nolint:gosec // written from non-negative values
		Failures: int(failuresVal), //nolint:gosec // written from non-negative values
		ExitCode: int(exitVal),
		Flags:    flags,
	}
	if lastNS != zeroTimeUnixNano {
		r.Last = time.Unix(0, lastNS)
	}
	if r.Failures > 0 {
		failNS, n := binary.Varint(b[p:])
		if n <= 0 {
			return commandsRun{}, false
		}
		p += n
		if failNS != zeroTimeUnixNano {
			r.LastFail = time.Unix(0, failNS)
		}
	}
	*pos = p
	return r, true
}

func validateCommandsSessionPayload(b []byte, nt int) bool {
	p := 0
	num := func() (uint64, bool) {
		v, n := binary.Uvarint(b[p:])
		if n <= 0 {
			return 0, false
		}
		p += n
		return v, true
	}
	np, ok := num()
	if !ok || np == 0 || np > uint64(len(b)-p) {
		return false
	}
	for range np {
		if _, ok := num(); !ok {
			return false
		}
		nr, ok := num()
		if !ok || nr > uint64(len(b)-p) {
			return false
		}
		for range nr {
			tag, ok := num()
			if !ok {
				return false
			}
			if tag&1 == 0 {
				if tag>>1 >= uint64(nt) {
					return false
				}
			} else {
				ln := tag >> 1
				if ln > uint64(len(b)-p) {
					return false
				}
				p += int(ln) //nolint:gosec // ln checked against len(b)-p above
			}
			if _, ok := num(); !ok { // first
				return false
			}
			if _, ok := num(); !ok { // runs
				return false
			}
			if _, ok := num(); !ok { // outcomes
				return false
			}
			failures, ok := num()
			if !ok {
				return false
			}
			_, n := binary.Varint(b[p:]) // exit code
			if n <= 0 || p+n >= len(b) {
				return false
			}
			p += n + 1                  // exit code + flags
			_, n = binary.Varint(b[p:]) // last
			if n <= 0 {
				return false
			}
			p += n
			if failures > 0 {
				_, n = binary.Varint(b[p:]) // lastFail
				if n <= 0 {
					return false
				}
				p += n
			}
		}
	}
	return p == len(b)
}

func openCommandsStream(dir string) (*indexBlobFile, *commandsStream, bool) {
	f, err := openIndexBlobFile(commandsStatePath(dir))
	if err != nil {
		return nil, nil, false
	}
	plainSize, err := f.PlainSize()
	if err != nil || plainSize < int64(len(commandsStateMagic))+4 {
		_ = f.Close()
		return nil, nil, false
	}
	dataSize := plainSize - 4
	var tail [4]byte
	if _, err := f.ReadAt(tail[:], dataSize); err != nil {
		_ = f.Close()
		return nil, nil, false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, nil, false
	}
	return f, newCommandsStream(f, dataSize, binary.LittleEndian.Uint32(tail[:])), true
}

// readCommandsStateFile is the state in dir, false when there is none this
// build can read.
func readCommandsStateFile(dir string) (*commandsState, bool) {
	f, cs, ok := openCommandsStream(dir)
	if !ok {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	gen, size, dead, facts, ok := cs.readHeader()
	if !ok {
		return nil, false
	}
	texts, ok := cs.readTexts()
	if !ok {
		return nil, false
	}
	ns := cs.uvarint()
	if cs.bad || ns > cs.remaining() {
		return nil, false
	}
	st := newCommandsState()
	st.Generation, st.Size, st.Dead, st.Facts = gen, size, dead, facts
	var keyBuf, sessBuf []byte
	for range ns {
		keyLen := cs.uvarint()
		if cs.bad || keyLen > cs.remaining() {
			return nil, false
		}
		if cap(keyBuf) < int(keyLen) { //nolint:gosec // bounded by remaining file bytes
			keyBuf = make([]byte, keyLen)
		} else {
			keyBuf = keyBuf[:keyLen]
		}
		cs.readExactInto(keyBuf)
		payloadLen := cs.uvarint()
		if cs.bad || payloadLen == 0 || payloadLen > cs.remaining() {
			return nil, false
		}
		if cap(sessBuf) < int(payloadLen) { //nolint:gosec // bounded by remaining file bytes
			sessBuf = make([]byte, payloadLen)
		} else {
			sessBuf = sessBuf[:payloadLen]
		}
		cs.readExactInto(sessBuf)
		if cs.bad {
			return nil, false
		}
		key := string(keyBuf)
		pos := 0
		np, n := binary.Uvarint(sessBuf[pos:])
		if n <= 0 || np == 0 || np > uint64(len(sessBuf)-pos-n) {
			return nil, false
		}
		pos += n
		s := &commandsSession{
			Paths: make([]uint64, 0, np),
			Runs:  make([]map[string]*commandsRun, 0, np),
		}
		for range np {
			pid, n := binary.Uvarint(sessBuf[pos:])
			if n <= 0 {
				return nil, false
			}
			pos += n
			nr, n := binary.Uvarint(sessBuf[pos:])
			if n <= 0 || nr > uint64(len(sessBuf)-pos-n) {
				return nil, false
			}
			pos += n
			s.Paths = append(s.Paths, pid)
			runs := make(map[string]*commandsRun, nr)
			s.Runs = append(s.Runs, runs)
			for range nr {
				r, ok := readCommandsSessionRun(sessBuf, &pos, texts)
				if !ok {
					return nil, false
				}
				rc := r
				runs[howCommandKey(r.Cmd)] = &rc
			}
		}
		if pos != len(sessBuf) {
			return nil, false
		}
		st.Sessions[key] = s
	}
	if !cs.validEOF() {
		return nil, false
	}
	return st, true
}

func mergeCommandsRun(o, r commandsRun) commandsRun {
	if r.Failures > 0 {
		if o.Failures > 0 && (o.Flags&cmdRunMixedExit != 0 || r.Flags&cmdRunMixedExit != 0 || r.ExitCode != o.ExitCode) {
			o.Flags |= cmdRunMixedExit
		} else if r.Flags&cmdRunMixedExit != 0 {
			o.Flags |= cmdRunMixedExit
		}
		if o.Failures == 0 || r.First >= o.First {
			o.ExitCode = r.ExitCode
		}
		if r.Flags&cmdRunUndatedFail != 0 {
			o.Flags |= cmdRunUndatedFail
		}
		if r.LastFail.After(o.LastFail) {
			o.LastFail = r.LastFail
		}
	}
	if r.Flags&cmdRunUndated != 0 {
		o.Flags |= cmdRunUndated
	}
	if r.Last.After(o.Last) {
		o.Last = r.Last
	}
	o.Runs += r.Runs
	o.Outcomes += r.Outcomes
	o.Failures += r.Failures
	if r.First < o.First {
		o.Cmd, o.First = r.Cmd, r.First
	}
	return o
}

// EachCachedSessionCommand streams per-session normalized command summaries
// from DJCMDS06 commands-state.bin when it matches the current visible manifest
// and records.bin size. Skipped sessions are discarded without decoding or
// allocating, and fn is only called after the entire file validates. Returns
// used=false when callers should fall back to scanning records.bin directly.
func EachCachedSessionCommand(dir string, keepSession func(SessionMeta) bool, fn func(SessionMeta, SessionCommandRun)) (used bool, err error) {
	if dir == "" {
		dir = DefaultDir()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return false, err
	}
	if m.Generation == "" {
		return false, nil
	}
	recFI, err := os.Stat(filepath.Join(dir, "records.bin"))
	if err != nil {
		return false, nil
	}
	f, cs, ok := openCommandsStream(dir)
	if !ok {
		return false, nil
	}
	defer func() { _ = f.Close() }()
	gen, size, dead, _, ok := cs.readHeader()
	if !ok || gen != m.Generation || dead != len(m.DeadRecords) || size != recFI.Size() {
		return false, nil
	}
	texts, ok := cs.readTexts()
	if !ok {
		return false, nil
	}
	ns := cs.uvarint()
	if cs.bad || ns > cs.remaining() {
		return false, nil
	}
	sessionsOffset := cs.consumed
	keepBits := make([]uint64, (ns+63)/64)
	var keptMeta []SessionMeta
	var keyBuf, sessBuf []byte
	for i := range ns {
		keyLen := cs.uvarint()
		if cs.bad || keyLen > cs.remaining() {
			return false, nil
		}
		if cap(keyBuf) < int(keyLen) { //nolint:gosec // bounded by remaining file bytes
			keyBuf = make([]byte, keyLen)
		} else {
			keyBuf = keyBuf[:keyLen]
		}
		cs.readExactInto(keyBuf)
		payloadLen := cs.uvarint()
		if cs.bad || payloadLen == 0 || payloadLen > cs.remaining() {
			return false, nil
		}
		meta, exists := m.Sessions[string(keyBuf)]
		if !exists || (keepSession != nil && !keepSession(meta)) {
			cs.discard(payloadLen)
			continue
		}
		if cap(sessBuf) < int(payloadLen) { //nolint:gosec // bounded by remaining file bytes
			sessBuf = make([]byte, payloadLen)
		} else {
			sessBuf = sessBuf[:payloadLen]
		}
		cs.readExactInto(sessBuf)
		if cs.bad || !validateCommandsSessionPayload(sessBuf, len(texts)) {
			return false, nil
		}
		keepBits[i>>6] |= 1 << (i & 63)
		keptMeta = append(keptMeta, meta)
	}
	if !cs.validEOF() {
		return false, nil
	}
	var t *recordTables
	for _, km := range keptMeta {
		if km.Shared {
			t = tablesFromManifest(m)
			break
		}
	}
	isForeign := func(pid uint64, meta SessionMeta) bool {
		return meta.Shared && t != nil && foreignPath(t.lookup(pid), meta)
	}
	keyBuf = nil
	m = Manifest{}
	if len(keptMeta) == 0 {
		return true, nil
	}
	if !cs.seekReplay(f, sessionsOffset) {
		return false, nil
	}
	emit := func(meta SessionMeta, low string, r commandsRun) {
		fn(meta, SessionCommandRun{
			Cmd:         r.Cmd,
			Low:         low,
			First:       r.First,
			Runs:        r.Runs,
			Outcomes:    r.Outcomes,
			Failures:    r.Failures,
			ExitCode:    r.ExitCode,
			MixedExit:   r.Flags&cmdRunMixedExit != 0,
			Last:        r.Last,
			LastFail:    r.LastFail,
			Undated:     r.Flags&cmdRunUndated != 0,
			UndatedFail: r.Flags&cmdRunUndatedFail != 0,
		})
	}
	keptIdx := 0
	for i := range ns {
		keyLen := cs.uvarint()
		if cs.bad || keyLen > cs.remaining() {
			return false, nil
		}
		cs.discard(keyLen)
		payloadLen := cs.uvarint()
		if cs.bad || payloadLen == 0 || payloadLen > cs.remaining() {
			return false, nil
		}
		if keepBits[i>>6]&(1<<(i&63)) == 0 {
			cs.discard(payloadLen)
			continue
		}
		if cap(sessBuf) < int(payloadLen) { //nolint:gosec // bounded by remaining file bytes
			sessBuf = make([]byte, payloadLen)
		} else {
			sessBuf = sessBuf[:payloadLen]
		}
		cs.readExactInto(sessBuf)
		if cs.bad {
			return false, nil
		}
		meta := keptMeta[keptIdx]
		keptIdx++
		pb := sessBuf
		pos := 0
		np, _ := binary.Uvarint(pb[pos:])
		pos += uvarintLen(np)
		if np == 1 {
			pid, n := binary.Uvarint(pb[pos:])
			pos += n
			if !isForeign(pid, meta) {
				nr, n := binary.Uvarint(pb[pos:])
				pos += n
				for range nr {
					r, ok := readCommandsSessionRun(pb, &pos, texts)
					if !ok {
						return false, nil
					}
					emit(meta, howCommandKey(r.Cmd), r)
				}
				continue
			}
			// Reset to re-read single foreign path cleanly through the loop.
			pos = uvarintLen(np)
		}
		merged := map[string]commandsRun{}
		for range np {
			pid, n := binary.Uvarint(pb[pos:])
			pos += n
			skip := isForeign(pid, meta)
			nr, n := binary.Uvarint(pb[pos:])
			pos += n
			for range nr {
				r, ok := readCommandsSessionRun(pb, &pos, texts)
				if !ok {
					return false, nil
				}
				if skip {
					continue
				}
				low := howCommandKey(r.Cmd)
				if o, exists := merged[low]; exists {
					merged[low] = mergeCommandsRun(o, r)
				} else {
					merged[low] = r
				}
			}
		}
		for low, r := range merged {
			emit(meta, low, r)
		}
	}
	return true, nil
}
