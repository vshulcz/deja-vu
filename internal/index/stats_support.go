package index

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

// StatsSessionStamp fingerprints the manifest state of one session so derived
// disk caches (such as stats-cache.gob) can skip unchanged sessions and reload
// only added or updated ones.
type StatsSessionStamp struct {
	Ord           uint32
	Updated       int64
	Started       int64
	Counted       int
	Words         int
	LastMsg       uint64
	Opening       uint64
	Title         string
	Project       string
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
		Ord:           meta.Ord,
		Updated:       stampNano(meta.Updated),
		Started:       stampNano(meta.Started),
		Counted:       meta.Counted,
		Words:         meta.Words,
		LastMsg:       meta.LastMsg,
		Opening:       meta.Opening,
		Title:         meta.Title,
		Project:       meta.Project,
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
	if m.RecordsSize > 0 {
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

// StatsManifest holds the visible manifest snapshot and per-session cache
// stamps needed to drive incremental summary caches in cmd/deja.
type StatsManifest struct {
	Generation  string
	RecordsSize int64
	Redacted    int
	Sessions    map[string]SessionMeta
	Stamps      map[string]StatsSessionStamp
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
		Generation:  m.Generation,
		RecordsSize: effectiveRecordsSize(dir, m),
		Redacted:    m.Redacted,
		Sessions:    m.Sessions,
		Stamps:      stamps,
	}, nil
}

// LoadSessionsForKeys loads the full records for keys filtered to o's servable
// roles without applying ignore/exclusion filters, so callers can cache raw
// per-session digests and apply live policy rules at read time.
func LoadSessionsForKeys(dir string, keys []string, o query.Options) ([]model.Session, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	unlock, ok, err := tryLockDir(dir)
	if err != nil {
		return nil, err
	}
	if ok {
		defer unlock()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if !recordsReadable(dir, m) {
		return nil, fmt.Errorf("%w: records.bin size does not match the manifest (crash-truncated or uncommitted tail)", errCorruptIndex)
	}
	metas := make([]SessionMeta, 0, len(keys))
	for _, k := range keys {
		if meta, exists := m.Sessions[k]; exists {
			metas = append(metas, meta)
		}
	}
	if len(metas) == 0 {
		return nil, nil
	}

	roles := servableRoles(o)
	out, err := sessionsForMetasInWindowedTail(dir, m, metas, roles, nil, 0)
	for range sessionRereads {
		if err != nil && !IsCorrupt(err) {
			break
		}
		cur, changed := liveManifest(dir, m)
		if !changed {
			break
		}
		m = cur
		metas = slices.DeleteFunc(slices.Clone(metas), func(meta SessionMeta) bool {
			_, exists := m.Sessions[meta.Key()]
			return !exists
		})
		if sessionReread != nil {
			sessionReread()
		}
		out, err = sessionsForMetasInWindowedTail(dir, m, metas, roles, nil, 0)
	}
	if err != nil {
		return nil, err
	}
	for i := range out {
		orderPromotedNote(&out[i])
	}
	return out, nil
}
