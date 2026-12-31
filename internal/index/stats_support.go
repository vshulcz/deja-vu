package index

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

// StatsSessionStamp tracks session metadata independently of record changes
// and presentation order.
type StatsSessionStamp struct {
	Updated       int64
	Started       int64
	Counted       int
	Words         int
	LastMsg       uint64
	Opening       uint64
	Title         string
	Project       string
	From          string
	Path          string
	Harness       string
	ID            string
	Shared        bool
	SharedUpdated int64
	SharedStarted int64
	Copies        int
	Lifecycle     string
}

func stampNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func sessionStampFor(meta SessionMeta) StatsSessionStamp {
	return StatsSessionStamp{
		Updated:       stampNano(meta.Updated),
		Started:       stampNano(meta.Started),
		Counted:       meta.Counted,
		Words:         meta.Words,
		LastMsg:       meta.LastMsg,
		Opening:       meta.Opening,
		Title:         meta.Title,
		Project:       meta.Project,
		From:          meta.From,
		Path:          meta.Path,
		Harness:       meta.Harness,
		ID:            meta.ID,
		Shared:        meta.Shared,
		SharedUpdated: stampNano(meta.SharedUpdated),
		SharedStarted: stampNano(meta.SharedStarted),
		Copies:        len(meta.Copies),
		Lifecycle:     meta.Lifecycle,
	}
}

func effectiveRecordsSize(dir string, m Manifest) int64 {
	if hasRecordsSizeStamp(m) {
		return m.RecordsSize
	}
	fi, err := os.Stat(filepath.Join(dir, "records.bin"))
	if err != nil {
		return 0
	}
	return fi.Size()
}

// ReadSidecarGob decodes a vault-aware sidecar gob file stored inside dir.
func ReadSidecarGob(dir, name string, dst any) error {
	if dir == "" {
		dir = DefaultDir()
	}
	return readGob(filepath.Join(dir, filepath.Base(name)), dst)
}

// WriteSidecarGob atomically writes v as a vault-aware sidecar gob file inside dir.
func WriteSidecarGob(dir, name string, src any) error {
	if dir == "" {
		dir = DefaultDir()
	}
	return writeGobAtomic(filepath.Join(dir, filepath.Base(name)), src)
}

// StatsLog identifies the record prefix covered by cached summaries.
type StatsLog struct {
	IndexVersion int
	Generation   string
	RecordsSize  int64
	DeadRecords  int
}

// StatsManifest holds the visible manifest snapshot and per-session cache stamps.
type StatsManifest struct {
	StatsLog
	Sessions map[string]SessionMeta
	Stamps   map[string]StatsSessionStamp
	dir      string
	tables   *recordTables
	file     os.FileInfo
}

// AppendedKeys reports which sessions gained records since prev. A rewrite
// can change a middle message without changing any session metadata. Only
// reuse a prefix we know is still live, and include even span-only appends.
func (sm StatsManifest) AppendedKeys(prev StatsLog) ([]string, bool) {
	if prev.IndexVersion != sm.IndexVersion || prev.Generation == "" || prev.Generation != sm.Generation ||
		prev.DeadRecords != sm.DeadRecords || prev.RecordsSize < 0 || prev.RecordsSize > sm.RecordsSize {
		return nil, false
	}
	if prev.RecordsSize == sm.RecordsSize {
		return nil, true
	}
	f, err := openRecordFile(filepath.Join(sm.dir, "records.bin"), sm.tables)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	offsets := make(map[string][]int64)
	if _, err := scanRecordOffsetsTail(f, sm.tables, prev.RecordsSize, sm.RecordsSize, nil, offsets); err != nil {
		return nil, false
	}
	return slices.Collect(maps.Keys(offsets)), true
}

// ReadStatsManifest returns the visible manifest snapshot together with
// per-session change stamps, validating that records.bin is intact.
func ReadStatsManifest(dir string) (StatsManifest, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	unlock, ok, err := tryLockDir(dir)
	if err != nil {
		return StatsManifest{}, err
	}
	if ok {
		defer unlock()
	}
	file := manifestGeneration(dir)
	m, err := readVisibleManifest(dir)
	if err != nil {
		return StatsManifest{}, fmt.Errorf("manifest: %w", err)
	}
	if !recordsReadable(dir, m) {
		return StatsManifest{}, fmt.Errorf("%w: records.bin size does not match the manifest (crash-truncated or uncommitted tail)", errCorruptIndex)
	}
	stamps := make(map[string]StatsSessionStamp, len(m.Sessions))
	for k, meta := range m.Sessions {
		stamps[k] = sessionStampFor(meta)
	}
	return StatsManifest{
		StatsLog: StatsLog{
			IndexVersion: m.Version,
			Generation:   m.Generation,
			RecordsSize:  effectiveRecordsSize(dir, m),
			DeadRecords:  len(m.DeadRecords),
		},
		Sessions: m.Sessions,
		Stamps:   stamps,
		dir:      dir,
		tables:   tablesFromManifest(m),
		file:     file,
	}, nil
}

// SessionSpans holds the edit-span count and deduplicated file paths for one session.
type SessionSpans struct {
	Spans int
	Files []string
}

// ErrStatsChanged asks the caller to retry the whole report. Retrying just
// the misses could combine new records with hits from a different snapshot.
var ErrStatsChanged = errors.New("index changed while loading stats")

// LoadSessions reads messages and span inventory in one keyed pass. Edit
// bodies stay out of both the returned messages and the cache.
func (sm StatsManifest) LoadSessions(keys []string) ([]model.Session, map[string]SessionSpans, error) {
	if len(keys) == 0 {
		return nil, nil, nil
	}
	unlock, ok, err := tryLockDir(sm.dir)
	if err != nil {
		return nil, nil, err
	}
	if ok {
		defer unlock()
	}
	if !sameGeneration(sm.file, manifestGeneration(sm.dir)) {
		return nil, nil, ErrStatsChanged
	}
	want := make(map[string]bool, len(keys))
	byKey := make(map[string]int, len(keys))
	sessions := make([]model.Session, 0, len(keys))
	for _, k := range keys {
		if meta, exists := sm.Sessions[k]; exists && !want[k] {
			want[k] = true
			byKey[k] = len(sessions)
			sessions = append(sessions, sessionFromMeta(meta))
		}
	}
	if len(sessions) == 0 {
		return nil, nil, nil
	}
	roles := servableRoles(query.Options{StubToolOutput: true})
	roles[roleEdit] = true
	spans := make(map[string]SessionSpans)
	files := make(map[string]map[string]bool)
	records := filepath.Join(sm.dir, "records.bin")
	err = eachRecordForKeysInRoles(records, sm.tables, want, roles, func(r Record) {
		if r.Role != roleEdit {
			s := &sessions[byKey[r.Key]]
			s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time, Branch: r.Branch})
			return
		}
		sp := spans[r.Key]
		sp.Spans++
		if path, _, ok := strings.Cut(r.Text, "\n"); ok && path != "" && !files[r.Key][path] {
			if files[r.Key] == nil {
				files[r.Key] = make(map[string]bool)
			}
			files[r.Key][strings.Clone(path)] = true
		}
		spans[r.Key] = sp
	})
	if !sameGeneration(sm.file, manifestGeneration(sm.dir)) {
		return nil, nil, ErrStatsChanged
	}
	if err != nil {
		return nil, nil, err
	}
	fi, err := os.Stat(records)
	if err != nil || fi.Size() < sm.RecordsSize {
		return nil, nil, fmt.Errorf("%w: missing or truncated records.bin", errCorruptIndex)
	}
	if fi.Size() > sm.RecordsSize {
		return nil, nil, ErrStatsChanged
	}
	for key, paths := range files {
		sp := spans[key]
		sp.Files = slices.Sorted(maps.Keys(paths))
		spans[key] = sp
	}
	return sessions, spans, nil
}
