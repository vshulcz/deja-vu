package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
	"github.com/vshulcz/deja-vu/internal/vault"
)

type note struct {
	TS      string `json:"ts"`
	Project string `json:"project"`
	Text    string `json:"text"`
	// Promoted-note fields. Session carries provenance (harness:id of the
	// source transcript), State its lifecycle: accepted, rejected,
	// superseded, stale. Corrections append a new entry; nothing rewrites.
	Kind    string   `json:"kind,omitempty"`
	Session string   `json:"session,omitempty"`
	State   string   `json:"state,omitempty"`
	Title   string   `json:"title,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	// SrcTS is when the source transcript was last updated. A note is a
	// distillation, so its evidence is as old as the session it came from.
	// Stamping the note with the moment someone typed `promote` made a
	// January conclusion the freshest thing in the store and sank the August
	// session that corrected it. Absent on notes written before this.
	SrcTS string `json:"src_ts,omitempty"`
}

// NotesFile is the path of deja's own notes file.
func NotesFile() string {
	if p := os.Getenv("DEJA_NOTES_FILE"); p != "" {
		return p
	}
	// An explicit XDG_DATA_HOME wins on every platform so relocation and
	// hermetic tests behave the same everywhere — an absolute one. A relative
	// value is ignored, as the spec says and as this repository already does
	// for XDG_CONFIG_HOME: followed, it puts the notes in whatever directory
	// the command ran in (#2790).
	if dir := ospaths.XDGDataHome(); dir != "" {
		return filepath.Join(dir, "deja", "notes.jsonl")
	}
	if runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil && dir != "" {
			return filepath.Join(dir, "deja", "notes.jsonl")
		}
		return filepath.Join(Home(), "AppData", "Roaming", "deja", "notes.jsonl")
	}
	return filepath.Join(Home(), ".local", "share", "deja", "notes.jsonl")
}

// NotesFiles lists the personal notes file when it is a regular file.
func NotesFiles() []string {
	p := NotesFile()
	if !isRegularFile(p) {
		return nil
	}
	return []string{p}
}

// IsNotesFile reports whether path is the personal notes file.
func IsNotesFile(path string) bool {
	return path == NotesFile()
}

// cleanTag removes what a tag cannot carry and cuts it to maxTagLen. A control
// byte in a tag reached notes.jsonl and every surface reading it, and an escape
// sequence is not something anyone meant to file a note under.
func cleanTag(t string) string {
	t = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, t)
	t = strings.Join(strings.Fields(t), "-")
	return truncateRunes(t, maxTagLen)
}

// maxTagLen bounds one tag. The count has been capped at 8 since tags landed;
// one tag's length was not bounded at all, so a 400-character tag was stored
// and printed whole (#1810). A handle someone types and searches for is short,
// and 64 bytes is well past anything anyone writes by hand.
const maxTagLen = 64

// NormalizeTags lowercases, trims a leading '#', drops empties/dupes and
// caps the count — tags are navigation handles, not prose.
func NormalizeTags(tags []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tags {
		t = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cleanTag(t)), "#"))
		if t == "" || seen[t] || len(out) >= 8 {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// AppendNote appends an untagged note for project.
func AppendNote(project, text string, now time.Time) error {
	return AppendNoteTagged(project, text, nil, now)
}

// maxNoteLine bounds one line of the scan below. A note longer than this is
// not compared — it is written, and the duplicate check simply does not claim
// to cover it.
const maxNoteLine = 4 << 20

// ErrNoteExists says the note is already on file: same project, same text.
// Appending it again cost the agent a line of every later recall for one fact
// (#1736), so the write is refused and the caller says so.
var ErrNoteExists = errors.New("note already remembered")

// noteAlreadyStored reports whether this exact note is on file already. The
// answer is advisory: two processes checking at once can both write, and a
// read error reads as "not a duplicate" so a save is never lost to one. A
// duplicate that slips through costs a repeated line, a refused save costs the
// fact.
// It
// reads the file rather than an index: a note written a second ago has not
// been indexed yet, and back-to-back saves are exactly the case this exists
// for. Promoted notes are skipped — those carry provenance and a lifecycle,
// and a `remember` is not a correction to one.
func noteAlreadyStored(path, project, text string) bool {
	dek, err := personalNotesDEK(path)
	if err != nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		line, tooLong, err := readNoteLine(br, maxNoteLine)
		if tooLong {
			// A note past the cap is not compared — that is what the cap says
			// — but it used to end the scan, so every note after it went
			// uncompared too and one oversized note turned the check off for
			// the whole store (#1812). notes.jsonl is append-only, so that
			// oversized line sits in front of everything written later.
			if err != nil {
				return false
			}
			continue
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			if plain, ok := openPersonalNoteLine(dek, line); ok {
				var n note
				if json.Unmarshal(plain, &n) == nil && n.Kind == "" &&
					n.Project == project && strings.TrimSpace(n.Text) == text {
					return true
				}
			}
		}
		if err != nil {
			return false
		}
	}
}

// readNoteLine reads one line, reporting a line past max rather than buffering
// it: the caller skips it and carries on down the file.
func readNoteLine(br *bufio.Reader, most int) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, e := br.ReadSlice('\n')
		// The cap is on the line's content; the newline that ends it is not
		// part of the note, and counting it made a line of exactly max bytes
		// look one byte too long.
		if len(buf)+len(bytes.TrimSuffix(chunk, []byte("\n"))) > most {
			tooLong = true
			buf = nil
		}
		if !tooLong {
			buf = append(buf, chunk...)
		}
		if errors.Is(e, bufio.ErrBufferFull) {
			continue
		}
		return buf, tooLong, e
	}
}

// AppendNoteTagged appends a note for project with tags.
func AppendNoteTagged(project, text string, tags []string, now time.Time) error {
	project = strings.TrimSpace(project)
	if project == "" {
		return errors.New("project required")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("text required")
	}
	path := NotesFile()
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
		return mkErr
	}
	unlock, lockErr := vault.LockNotesFile(path)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	dek, err := personalNotesDEK(path)
	if err != nil {
		return err
	}
	if noteAlreadyStored(path, project, strings.TrimSpace(text)) {
		return ErrNoteExists
	}
	if info, lstatErr := os.Lstat(path); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("notes file is a symlink")
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err = f.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = f.Close()
		return err
	}
	if now.IsZero() {
		now = time.Now()
	}
	if padErr := padTrailingNewline(f); padErr != nil {
		_ = f.Close()
		return padErr
	}
	raw, err := json.Marshal(note{TS: now.UTC().Format(time.RFC3339Nano), Project: project, Text: text, Tags: NormalizeTags(tags)})
	if err != nil {
		_ = f.Close()
		return err
	}
	line, err := sealPersonalNoteLine(dek, raw)
	if err != nil {
		_ = f.Close()
		return err
	}
	_, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// padTrailingNewline writes a newline into the append handle f when the file's
// existing content does not end with one. notes.jsonl is documented as a
// hand-editable file, so an editor that drops the final newline is a real
// input: without this, the next record is glued onto the last line and the
// reader — which decodes only the first JSON value per line — silently drops
// it. It reads the last byte through f's own descriptor (fstat + pread), so
// there is no second path lookup to race against the symlink guard above.
// Best effort: a stat or read error leaves the append untouched.
func padTrailingNewline(f *os.File) error {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return nil //nolint:nilerr // best effort, the append goes ahead
	}
	last := make([]byte, 1)
	if _, err = f.ReadAt(last, info.Size()-1); err != nil {
		return nil //nolint:nilerr // best effort, the append goes ahead
	}
	if last[0] == '\n' {
		return nil
	}
	_, err = f.Write([]byte{'\n'})
	return err
}

// LoadNotes reads deja's notes file as sessions.
func LoadNotes() []model.Session {
	// The error is recorded, not swallowed: notes are read straight here
	// rather than through parseFiles, so a notes file the process cannot read
	// looked exactly like one with nothing in it — 43 sessions of the user's
	// own decisions left the index and no line said so (#901).
	path := NotesFile()
	ss, err := ParseNotesFile(path)
	// A notes file that was never written is not a failure: every machine
	// starts without one, and reporting it made `deja index` warn about the
	// user's notes on a store that has none (#908).
	if !errors.Is(err, fs.ErrNotExist) {
		diagFileError(path, err)
	}
	return ss
}

// noteIDProject is the project name as a session id can carry it. An id is
// what every other surface keys on, and a project of "../../etc" put a path
// inside one.
func noteIDProject(project string) string {
	var b strings.Builder
	for _, r := range project {
		switch r {
		case '/', '\\', ':':
			b.WriteByte('-')
		case '.':
			// A dot is ordinary inside a name ("api.v2") and a way out of the
			// tree in a run of them.
			if strings.HasSuffix(b.String(), ".") {
				continue
			}
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		out = "notes"
	}
	if project != "" && out != project {
		h := fnv.New32a()
		_, _ = h.Write([]byte(project))
		return fmt.Sprintf("%s-%08x", out, h.Sum32())
	}
	return out
}

// ParseNotesFile reads a notes file from the start.
func ParseNotesFile(path string) ([]model.Session, error) {
	return ParseNotesFileFromOffset(path, 0)
}

// FormatTopicTag normalizes a topic key into a "topic:<key>" revision tag.
func FormatTopicTag(topic string) string {
	topic = strings.ToLower(strings.TrimSpace(cleanTag(topic)))
	topic = strings.TrimPrefix(topic, "topic:")
	var b strings.Builder
	for _, r := range topic {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '/' || r == '-' {
			b.WriteRune(r)
		} else if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	key := strings.Trim(b.String(), "-._/")
	if key == "" {
		return ""
	}
	return "topic:" + key
}

func scanNotesRange(path string, start, end int64, fn func(map[string]any)) error {
	dek, err := personalNotesDEK(path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return err
		}
	}
	src := boundedFrom(path, f, start)
	if end >= 0 {
		src = io.LimitReader(src, max(end-start, 0))
	}
	return scanJSONLReader(path, newVaultLineReader(src, dek, len(dek) == 0 && path == NotesFile()), fn)
}

func notesResumes(path string, offset int64) bool {
	if offset <= 0 {
		return true
	}
	tailTopics := map[string]bool{}
	err := scanNotesRange(path, offset, -1, func(m map[string]any) {
		if kind, _ := m["kind"].(string); kind == "promoted" {
			return
		}
		tags := noteTopicTags(m)
		if len(tags) == 0 {
			return
		}
		project, _ := m["project"].(string)
		project = strings.TrimSpace(project)
		if project == "" {
			project = "notes"
		}
		for _, tag := range tags {
			tailTopics[project+"\x00"+tag] = true
		}
	})
	if err != nil {
		return false
	}
	if len(tailTopics) == 0 {
		return true
	}
	conflict := false
	err = scanNotesRange(path, 0, offset, func(m map[string]any) {
		if conflict {
			return
		}
		if kind, _ := m["kind"].(string); kind == "promoted" {
			return
		}
		tags := noteTopicTags(m)
		if len(tags) == 0 {
			return
		}
		project, _ := m["project"].(string)
		project = strings.TrimSpace(project)
		if project == "" {
			project = "notes"
		}
		for _, tag := range tags {
			if tailTopics[project+"\x00"+tag] {
				conflict = true
				return
			}
		}
	})
	if err != nil {
		return false
	}
	return !conflict
}

// ParseNotesFileFromOffset reads a notes file from offset on, one session per project and day.
func ParseNotesFileFromOffset(path string, offset int64) ([]model.Session, error) {
	if fi, err := os.Lstat(path); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("notes: %s is not a regular file", path)
	}
	type topicRef struct {
		sessKey string
		msgIdx  int
		ts      time.Time
		seq     int
	}
	byDay := map[string]*model.Session{}
	latestTopic := map[string]topicRef{}
	removed := map[string]map[int]bool{}
	seq := 0
	markRemoved := func(sessKey string, msgIdx int) {
		m := removed[sessKey]
		if m == nil {
			m = map[int]bool{}
			removed[sessKey] = m
		}
		m[msgIdx] = true
	}
	err := scanJSONLFromOffset(path, offset, func(m map[string]any) {
		ts, _ := m["ts"].(string)
		project, _ := m["project"].(string)
		text, _ := m["text"].(string)
		t, parseErr := time.Parse(time.RFC3339Nano, ts)
		if parseErr != nil || strings.TrimSpace(text) == "" {
			// Counted, not just skipped: this is the one store a person writes
			// by hand, holding the one thing deja cannot re-derive, and a
			// hand-written "2026-01-03" parses as nothing. The promoted branch
			// below has counted its own refusals since #814 (#2005).
			diagMalformedLine(path)
			return
		}
		// A note written before deja recorded a project — or by a caller that
		// omitted it — is still the user's own decision, and the one class of
		// content deja cannot re-derive from anything else. It used to vanish
		// at index time with nothing reported (#771).
		project = strings.TrimSpace(project)
		if project == "" {
			project = "notes"
		}
		idProject := noteIDProject(project)
		if kind, _ := m["kind"].(string); kind == "promoted" {
			return
		}
		// The bucket day is the reader's day, not UTC's. The line is labelled
		// by the day the id names (#883) while every other line is rendered in
		// the reader's zone (#849), so east of UTC a note written a quarter of
		// an hour after a session was dated the day before it and `deja last`
		// printed its dates out of order (#911).
		day := t.In(localZone()).Format("2006-01-02")
		key := project + "\x00" + day
		s := byDay[key]
		if s == nil {
			s = &model.Session{ID: "deja-" + day + "-" + idProject, Harness: "deja", Project: project, Path: path}
			byDay[key] = s
		}
		s.Touch(t)
		if tagLine := renderNoteTags(m); tagLine != "" {
			text += " " + tagLine
		}
		msgIdx := len(s.Messages)
		s.Messages = append(s.Messages, model.Message{Role: "user", Text: text, Time: t})
		seq++
		for _, topicTag := range noteTopicTags(m) {
			tk := project + "\x00" + topicTag
			prev, exists := latestTopic[tk]
			if !exists {
				latestTopic[tk] = topicRef{sessKey: key, msgIdx: msgIdx, ts: t, seq: seq}
				continue
			}
			if !t.Before(prev.ts) {
				markRemoved(prev.sessKey, prev.msgIdx)
				latestTopic[tk] = topicRef{sessKey: key, msgIdx: msgIdx, ts: t, seq: seq}
			} else {
				markRemoved(key, msgIdx)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if offset > 0 && len(latestTopic) > 0 {
		prefixLatest := map[string]time.Time{}
		_ = scanNotesRange(path, 0, offset, func(m map[string]any) {
			if kind, _ := m["kind"].(string); kind == "promoted" {
				return
			}
			ts, _ := m["ts"].(string)
			t, parseErr := time.Parse(time.RFC3339Nano, ts)
			if parseErr != nil {
				return
			}
			text, _ := m["text"].(string)
			if strings.TrimSpace(text) == "" {
				return
			}
			project, _ := m["project"].(string)
			project = strings.TrimSpace(project)
			if project == "" {
				project = "notes"
			}
			for _, topicTag := range noteTopicTags(m) {
				tk := project + "\x00" + topicTag
				if prev, ok := prefixLatest[tk]; !ok || t.After(prev) {
					prefixLatest[tk] = t
				}
			}
		})
		for tk, ref := range latestTopic {
			if prevTS, ok := prefixLatest[tk]; ok && ref.ts.Before(prevTS) {
				markRemoved(ref.sessKey, ref.msgIdx)
			}
		}
	}
	out := make([]model.Session, 0, len(byDay))
	for key, s := range byDay {
		if drop := removed[key]; len(drop) > 0 {
			kept := make([]model.Message, 0, len(s.Messages)-len(drop))
			s.Started = time.Time{}
			s.Updated = time.Time{}
			for i, msg := range s.Messages {
				if drop[i] {
					continue
				}
				kept = append(kept, msg)
				s.Touch(msg.Time)
			}
			if len(kept) == 0 {
				continue
			}
			s.Messages = kept
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project == out[j].Project {
			return out[i].Started.Before(out[j].Started)
		}
		return out[i].Project < out[j].Project
	})
	return out, nil
}

func noteTopicTags(m map[string]any) []string {
	raw, _ := m["tags"].([]any)
	var out []string
	for _, tAny := range raw {
		t, ok := tAny.(string)
		if !ok || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "topic:") {
			continue
		}
		if norm := FormatTopicTag(t); norm != "" {
			out = append(out, norm)
		}
	}
	return out
}

func renderNoteTags(m map[string]any) string {
	raw, _ := m["tags"].([]any)
	var parts []string
	for _, tAny := range raw {
		if t, ok := tAny.(string); ok && t != "" {
			parts = append(parts, "#"+t)
		}
	}
	return strings.Join(parts, " ")
}
