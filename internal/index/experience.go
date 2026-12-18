package index

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const (
	experienceSidecarFile    = "experience.gob"
	experienceSidecarVersion = 11
	experienceWhyMaxRunes    = 140
	experienceCardMaxBytes   = 220
	maxExpSessionMessages    = 1600
	expHeadMessages          = 200
	expTailMessages          = 1400
	maxExpTechScanBytes      = 4096
)

// ExperienceKind distinguishes abandoned approaches, settled decisions, and recurring domain concepts.
type ExperienceKind string

// ExperienceAbandoned, ExperienceSettled, and ExperienceConcept classify durable experience items.
const (
	ExperienceAbandoned ExperienceKind = "abandoned"
	ExperienceSettled   ExperienceKind = "settled"
	ExperienceConcept   ExperienceKind = "concept"
)

// ExperienceItem is a structured engineering lesson or domain term mined
// directly from raw indexed transcripts without relying on manual note files.
type ExperienceItem struct {
	Kind        ExperienceKind `json:"kind"`
	Subject     string         `json:"subject"`
	Display     string         `json:"display,omitempty"`
	Replacement string         `json:"replacement,omitempty"`
	Why         string         `json:"why,omitempty"`
	Files       []string       `json:"files,omitempty"`
	Symbols     []string       `json:"symbols,omitempty"`
	SessionID   string         `json:"session_id,omitempty"`
	ShortID     string         `json:"short_id,omitempty"`
	Project     string         `json:"project,omitempty"`
	Sessions    int            `json:"sessions,omitempty"`
	Updated     time.Time      `json:"updated,omitzero"`
}

// ExperienceQuery selects experience items relevant to a prompt, plan, spawn
// brief, command, web lookup, or proposed edit.
type ExperienceQuery struct {
	Text           string
	FilePath       string
	FilePaths      []string
	AllowFileMatch bool
	AddedText      string
	ExcludeID      string
	Limit          int
}

type experienceSidecar struct {
	Version     int
	Generation  string
	RecordsSize int64
	LogFP       []byte
	Complete    bool
	Sessions    map[string]experienceSessionCache
}

type experienceSessionCache struct {
	UpdatedNano int64
	StartedNano int64
	Ord         uint32
	Words       int
	Path        string
	Project     string
	SessionID   string
	GaveUp      bool
	Skipped     bool
	Touched     []string
	Abandoned   []rawAbandonedExp
	Settled     []rawSettledExp
	Concepts    []rawConceptExp
	Adopted     []string
}

type rawSettledExp struct {
	Subject string
	Display string
	Why     string
	Files   []string
	Symbols []string
}

type rawAbandonedExp struct {
	Subject     string
	Display     string
	Replacement string
	Why         string
	Files       []string
	Symbols     []string
}

type rawConceptExp struct {
	Subject      string
	Display      string
	Why          string
	Files        []string
	Definitional bool
}

// ProjectExperience returns deduplicated abandoned approaches and domain concepts
// mined directly from raw sessions in dir for the requested projects (all allowed
// projects when projects is empty). Persistent results are cached in the
// self-stamped experience.gob sidecar without bumping the core index format.
func ProjectExperience(dir string, projects []string) ([]ExperienceItem, error) {
	items, _, err := ProjectExperienceBounded(dir, projects, true, 0)
	return items, err
}

// ProjectExperienceMode returns active experience items across matching projects.
// When persist is false (for read-only benchmarks or inspection paths), it reads
// any existing sidecar or uses an in-memory cache without writing to dir.
func ProjectExperienceMode(dir string, projects []string, persist bool) ([]ExperienceItem, error) {
	items, _, err := ProjectExperienceBounded(dir, projects, persist, 0)
	return items, err
}

// ExperienceHookStamp returns a cheap stat-based cache stamp covering the
// manifest, sessions table, records log, experience sidecar, and tombstones.
// Returns "" when manifest.gob is absent.
func ExperienceHookStamp(dir string) string {
	if dir == "" {
		dir = DefaultDir()
	}
	mExists, mSize, mMod := statSidecar(filepath.Join(dir, "manifest.gob"))
	if !mExists {
		return ""
	}
	sExists, sSize, sMod := statSidecar(filepath.Join(dir, "sessions.gob"))
	rExists, rSize, rMod := statSidecar(filepath.Join(dir, "records.bin"))
	scExists, scSize, scMod := statSidecar(filepath.Join(dir, experienceSidecarFile))
	gtExists, gtSize, gtMod := statSidecar(tombstonePath())
	mtExists, mtSize, mtMod := statSidecar(tombstoneMirrorPath(dir))
	return fmt.Sprintf(
		"v%d|m:%d@%d|s:%t:%d@%d|r:%t:%d@%d|sc:%t:%d@%d|gt:%t:%d@%d|mt:%t:%d@%d",
		experienceSidecarVersion,
		mSize, mMod,
		sExists, sSize, sMod,
		rExists, rSize, rMod,
		scExists, scSize, scMod,
		gtExists, gtSize, gtMod,
		mtExists, mtSize, mtMod,
	)
}

// ProjectExperienceBounded returns active experience items across matching projects,
// capping synchronous dirty-session mining to the maxDirty newest sessions when
// maxDirty > 0. The boolean reports whether dirty mining was capped instead of
// persisting a complete sidecar.
func ProjectExperienceBounded(dir string, projects []string, persist bool, maxDirty int) ([]ExperienceItem, bool, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil, false, err
	}
	pol, excluded := metaIgnoredOrExcludedLoad()
	cache, capped := loadOrUpdateExperienceCacheMode(dir, m, projects, pol, excluded, persist, maxDirty)

	// Collect allowed sessions grouped by normalized project for chronological
	// supersession and cross-session concept aggregation.
	byProject := map[string][]sessionExpRecord{}
	for key, entry := range cache.Sessions {
		meta, ok := m.Sessions[key]
		if !ok || entry.Skipped || metaIgnoredOrExcluded(pol, excluded, meta) || !pol.Allows(policy.ActivationAuto, meta.Project) {
			continue
		}
		if len(projects) > 0 && !projectMatchesAny(meta.Project, meta.Path, projects) {
			continue
		}
		projKey := strings.ToLower(strings.TrimSpace(meta.Project))
		byProject[projKey] = append(byProject[projKey], sessionExpRecord{meta: meta, cache: entry})
	}

	var out []ExperienceItem
	projKeys := make([]string, 0, len(byProject))
	for k := range byProject {
		projKeys = append(projKeys, k)
	}
	sort.Strings(projKeys)
	for _, pk := range projKeys {
		recs := byProject[pk]
		sort.Slice(recs, func(i, j int) bool {
			return sessionChronologyLess(recs[i].meta, recs[j].meta)
		})
		out = append(out, mergeProjectExperience(recs)...)
	}

	sortExperienceItems(out)
	return out, capped, nil
}

type sessionExpRecord struct {
	meta  SessionMeta
	cache experienceSessionCache
}

func sessionChronologyLess(a, b SessionMeta) bool {
	if !a.Updated.Equal(b.Updated) {
		return a.Updated.Before(b.Updated)
	}
	if !a.Started.Equal(b.Started) {
		return a.Started.Before(b.Started)
	}
	if a.Ord != b.Ord {
		return a.Ord < b.Ord
	}
	return a.ID < b.ID
}

func mergeProjectExperience(recs []sessionExpRecord) []ExperienceItem {
	type abandonedState struct {
		item        ExperienceItem
		abandonedAt int
		count       int
		superseded  bool
		seenSess    map[string]bool
	}
	abandonedBySub := map[string]*abandonedState{}
	type settledState struct {
		item       ExperienceItem
		settledAt  int
		count      int
		superseded bool
		seenSess   map[string]bool
	}
	settledBySub := map[string]*settledState{}

	for idx, rec := range recs {
		adoptedSet := make(map[string]bool, len(rec.cache.Adopted))
		for _, sub := range rec.cache.Adopted {
			adoptedSet[sub] = true
		}
		abandonedInTurn := make(map[string]bool, len(rec.cache.Abandoned))
		for _, ab := range rec.cache.Abandoned {
			abandonedInTurn[ab.Subject] = true
			st, exists := abandonedBySub[ab.Subject]
			if !exists {
				st = &abandonedState{seenSess: map[string]bool{}}
				abandonedBySub[ab.Subject] = st
			}
			st.superseded = false
			st.abandonedAt = idx
			if !st.seenSess[rec.meta.Key()] {
				st.seenSess[rec.meta.Key()] = true
				st.count++
			}
			st.item = ExperienceItem{
				Kind:        ExperienceAbandoned,
				Subject:     ab.Subject,
				Display:     firstNonEmptyStr(ab.Display, st.item.Display, ab.Subject),
				Replacement: firstNonEmptyStr(ab.Replacement, st.item.Replacement),
				Why:         firstNonEmptyStr(ab.Why, st.item.Why),
				Files:       mergeUniqueStrings(st.item.Files, ab.Files, 3),
				Symbols:     mergeUniqueStrings(st.item.Symbols, ab.Symbols, 3),
				SessionID:   rec.meta.ID,
				ShortID:     experienceShortID(rec.meta.ID),
				Project:     rec.meta.Project,
				Sessions:    st.count,
				Updated:     rec.meta.Updated,
			}
			if sst, ok := settledBySub[ab.Subject]; ok && idx >= sst.settledAt {
				sst.superseded = true
			}
		}

		// Temporal belief revision: a strictly later non-GaveUp session that cleanly
		// adopts Subject without re-abandoning it supersedes the earlier warning.
		if !rec.cache.GaveUp {
			for sub := range adoptedSet {
				if abandonedInTurn[sub] {
					continue
				}
				if st, ok := abandonedBySub[sub]; ok && idx > st.abandonedAt {
					st.superseded = true
				}
			}
			for _, se := range rec.cache.Settled {
				if abandonedInTurn[se.Subject] {
					continue
				}
				if ast, ok := abandonedBySub[se.Subject]; ok && idx > ast.abandonedAt {
					ast.superseded = true
				}
				sst, exists := settledBySub[se.Subject]
				if !exists {
					sst = &settledState{seenSess: map[string]bool{}}
					settledBySub[se.Subject] = sst
				}
				sst.superseded = false
				sst.settledAt = idx
				if !sst.seenSess[rec.meta.Key()] {
					sst.seenSess[rec.meta.Key()] = true
					sst.count++
				}
				sst.item = ExperienceItem{
					Kind:      ExperienceSettled,
					Subject:   se.Subject,
					Display:   firstNonEmptyStr(se.Display, sst.item.Display, se.Subject),
					Why:       firstNonEmptyStr(se.Why, sst.item.Why),
					Files:     mergeUniqueStrings(sst.item.Files, se.Files, 3),
					Symbols:   mergeUniqueStrings(sst.item.Symbols, se.Symbols, 3),
					SessionID: rec.meta.ID,
					ShortID:   experienceShortID(rec.meta.ID),
					Project:   rec.meta.Project,
					Sessions:  sst.count,
					Updated:   rec.meta.Updated,
				}
			}
		}
	}

	type conceptAgg struct {
		display      string
		why          string
		definitional bool
		files        []string
		sessionID    string
		project      string
		updated      time.Time
		sessions     map[string]bool
	}
	conceptsBySub := map[string]*conceptAgg{}

	for idx, rec := range recs {
		for _, con := range rec.cache.Concepts {
			if st, wasAb := abandonedBySub[con.Subject]; wasAb && idx <= st.abandonedAt && !con.Definitional {
				continue
			}
			agg, exists := conceptsBySub[con.Subject]
			if !exists {
				agg = &conceptAgg{sessions: map[string]bool{}}
				conceptsBySub[con.Subject] = agg
			}
			agg.sessions[conceptSessionKey(rec.meta)] = true
			if con.Definitional {
				agg.definitional = true
			}
			if agg.display == "" || (con.Definitional && agg.display == con.Subject) {
				agg.display = con.Display
			}
			if len(con.Why) > len(agg.why) || (con.Definitional && con.Why != "") {
				if con.Definitional || agg.why == "" {
					agg.why = con.Why
				}
			}
			agg.files = mergeUniqueStrings(agg.files, con.Files, 3)
			if agg.files == nil && len(rec.cache.Touched) > 0 {
				agg.files = mergeUniqueStrings(agg.files, rec.cache.Touched, 2)
			}
			if !rec.meta.Updated.Before(agg.updated) {
				agg.updated = rec.meta.Updated
				agg.sessionID = rec.meta.ID
				agg.project = rec.meta.Project
			}
		}
	}

	var out []ExperienceItem
	activeAbandoned := map[string]bool{}
	for _, st := range abandonedBySub {
		if st.superseded {
			continue
		}
		activeAbandoned[st.item.Subject] = true
		out = append(out, st.item)
	}
	activeSettled := map[string]bool{}
	for _, sst := range settledBySub {
		if sst.superseded || activeAbandoned[sst.item.Subject] {
			continue
		}
		activeSettled[sst.item.Subject] = true
		out = append(out, sst.item)
	}
	for sub, agg := range conceptsBySub {
		if activeAbandoned[sub] || activeSettled[sub] {
			continue
		}
		// Require either an explicit definition in at least 1 session or
		// organic compound recurrence across 2+ distinct sessions.
		if !agg.definitional && len(agg.sessions) < 2 {
			continue
		}
		if agg.why == "" {
			continue
		}
		out = append(out, ExperienceItem{
			Kind:      ExperienceConcept,
			Subject:   sub,
			Display:   firstNonEmptyStr(agg.display, sub),
			Why:       agg.why,
			Files:     agg.files,
			SessionID: agg.sessionID,
			ShortID:   experienceShortID(agg.sessionID),
			Project:   agg.project,
			Sessions:  len(agg.sessions),
			Updated:   agg.updated,
		})
	}
	return out
}

// conceptSessionKey is what one session counts as when a concept is asked to
// recur. A rewind or a fork copies its source's turns, the opening one with its
// time, so the two share an opening fingerprint: counted by their keys, every
// phrase the conversation said once passed the two-session bar in its copy,
// and "对话记录" cut to 话记录 became a concept that way. Sessions without a
// timed opening keep their own key.
func conceptSessionKey(meta SessionMeta) string {
	if meta.Opening != 0 {
		return "o" + strconv.FormatUint(meta.Opening, 16)
	}
	return meta.Key()
}

func experienceKindRank(kind ExperienceKind) int {
	switch kind {
	case ExperienceAbandoned:
		return 0
	case ExperienceSettled:
		return 1
	case ExperienceConcept:
		return 2
	default:
		return 2
	}
}

func sortExperienceItems(items []ExperienceItem) {
	sort.Slice(items, func(i, j int) bool {
		ri, rj := experienceKindRank(items[i].Kind), experienceKindRank(items[j].Kind)
		if ri != rj {
			return ri < rj
		}
		if !items[i].Updated.Equal(items[j].Updated) {
			return items[i].Updated.After(items[j].Updated)
		}
		if items[i].Sessions != items[j].Sessions {
			return items[i].Sessions > items[j].Sessions
		}
		return items[i].Subject < items[j].Subject
	})
}

var (
	experienceWriteMu      sync.Mutex
	experienceRecordScans  atomic.Int64
	experienceRegexEvals   atomic.Int64
	experienceGlossRedacts atomic.Int64
)

var experienceMemo struct {
	mu             sync.Mutex
	dir            string
	generation     string
	recordsSize    int64
	sidecarExists  bool
	sidecarSize    int64
	sidecarModNano int64
	sessionLen     int
	cache          experienceSidecar
}

var (
	experienceMineHookMu sync.RWMutex
	experienceMineHook   func(key string)
)

func setExperienceMineHook(fn func(string)) func() {
	experienceMineHookMu.Lock()
	prev := experienceMineHook
	experienceMineHook = fn
	experienceMineHookMu.Unlock()
	return func() {
		experienceMineHookMu.Lock()
		experienceMineHook = prev
		experienceMineHookMu.Unlock()
	}
}

func callExperienceMineHook(key string) {
	experienceMineHookMu.RLock()
	fn := experienceMineHook
	experienceMineHookMu.RUnlock()
	if fn != nil {
		fn(key)
	}
}

func extractDirtyExperienceSessions(dir string, m Manifest, dirty map[string]bool, nextSessions map[string]experienceSessionCache) bool {
	if len(dirty) == 0 {
		return true
	}
	atomic.AddInt64(&recordLogScans, 1)
	experienceRecordScans.Add(1)
	tbl := tablesFromManifest(m)
	f, openErr := openRecordFile(filepath.Join(dir, "records.bin"), tbl)
	if openErr != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	fi, fiErr := f.Stat()
	if fiErr != nil {
		return false
	}

	byKey := make(map[string][]int64, len(dirty))
	var start int64
	if ro, roErr := readRecordOffsetsFor(dir, f, dirty); roErr == nil {
		if ro.byKey != nil {
			byKey = ro.byKey
		}
		start = ro.covered
	}
	if start < fi.Size() {
		if _, scanErr := scanRecordOffsets(f, tbl, start, fi.Size(), byKey); scanErr != nil &&
			!errors.Is(scanErr, io.EOF) &&
			!errors.Is(scanErr, io.ErrUnexpectedEOF) &&
			!errors.Is(scanErr, errShortRecord) {
			return false
		}
	}

	spans := make([]remineSpan, 0, len(dirty))
	for k := range dirty {
		offs := slices.DeleteFunc(byKey[k], tbl.isDead)
		if len(offs) == 0 {
			continue
		}
		slices.Sort(offs)
		offs = windowExpOffsets(offs)
		spans = append(spans, remineSpan{key: k, offs: offs})
	}
	slices.SortFunc(spans, func(a, b remineSpan) int {
		return cmp.Or(cmp.Compare(a.offs[0], b.offs[0]), cmp.Compare(a.key, b.key))
	})

	extracted := make([]experienceSessionCache, len(spans))
	var readFailed atomic.Bool
	parallelForRanked(len(spans), func(i int) {
		if readFailed.Load() {
			return
		}
		sp := spans[i]
		meta := m.Sessions[sp.key]
		s := sessionFromMeta(meta)
		if recErr := eachRecordAt(f, sp.offs, tbl, func(r Record) {
			if r.Key != sp.key || foreignPath(r.SourcePath, meta) {
				return
			}
			s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time, Branch: r.Branch})
		}); recErr != nil {
			readFailed.Store(true)
			return
		}
		callExperienceMineHook(sp.key)
		extracted[i] = extractSessionExperience(meta, s)
		spans[i].offs = nil
	})
	if readFailed.Load() {
		return false
	}

	done := make(map[string]bool, len(spans))
	for i, sp := range spans {
		nextSessions[sp.key] = extracted[i]
		done[sp.key] = true
	}
	for k := range dirty {
		if done[k] {
			continue
		}
		meta := m.Sessions[k]
		callExperienceMineHook(k)
		nextSessions[k] = extractSessionExperience(meta, sessionFromMeta(meta))
	}
	return true
}

func invalidateExperienceMemo(dir string) {
	experienceMemo.mu.Lock()
	if dir == "" || experienceMemo.dir == dir {
		experienceMemo.dir = ""
		experienceMemo.cache = experienceSidecar{}
	}
	experienceMemo.mu.Unlock()
}

func statSidecar(path string) (exists bool, size, modNano int64) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, 0, 0
	}
	return true, fi.Size(), fi.ModTime().UnixNano()
}

func sessionIgnoredOrDeja(pol policy.Policy, excluded map[string]bool, meta SessionMeta) bool {
	return meta.Harness == "deja" || metaIgnoredOrExcluded(pol, excluded, meta)
}

func sessionCacheMatchesStamp(c experienceSessionCache, meta SessionMeta) bool {
	return c.UpdatedNano == meta.Updated.UnixNano() && c.Words == meta.Words && c.Path == meta.Path
}

func cacheSatisfiesExperienceQuery(cache experienceSidecar, m Manifest, projects []string, pol policy.Policy, excluded map[string]bool) bool {
	if cache.Sessions == nil {
		return false
	}
	if len(projects) == 0 && !cache.Complete {
		return false
	}
	for k, meta := range m.Sessions {
		skip := sessionIgnoredOrDeja(pol, excluded, meta)
		c, ok := cache.Sessions[k]
		if skip {
			if ok && !c.Skipped {
				return false
			}
			if len(projects) == 0 && !ok {
				return false
			}
			continue
		}
		if len(projects) > 0 && !projectMatchesAny(meta.Project, meta.Path, projects) {
			continue
		}
		if !ok || c.Skipped || !sessionCacheMatchesStamp(c, meta) {
			return false
		}
	}
	return true
}

func isCompleteExperienceCache(sessions map[string]experienceSessionCache, metas map[string]SessionMeta, pol policy.Policy, excluded map[string]bool) bool {
	for k, meta := range metas {
		c, ok := sessions[k]
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			if !ok || !c.Skipped {
				return false
			}
			continue
		}
		if !ok || c.Skipped || !sessionCacheMatchesStamp(c, meta) {
			return false
		}
	}
	return true
}

func lookupExperienceMemo(dir string, m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, persist, scExists bool, scSize, scMod int64) (experienceSidecar, bool) {
	if persist && !scExists {
		return experienceSidecar{}, false
	}
	experienceMemo.mu.Lock()
	defer experienceMemo.mu.Unlock()
	if experienceMemo.dir != dir ||
		experienceMemo.generation != m.Generation ||
		experienceMemo.recordsSize != m.RecordsSize ||
		experienceMemo.sessionLen != len(m.Sessions) ||
		experienceMemo.sidecarExists != scExists ||
		(scExists && (experienceMemo.sidecarSize != scSize || experienceMemo.sidecarModNano != scMod)) {
		return experienceSidecar{}, false
	}
	if !cacheSatisfiesExperienceQuery(experienceMemo.cache, m, projects, pol, excluded) {
		return experienceSidecar{}, false
	}
	return experienceMemo.cache, true
}

func reusableMemoSessions(dir string, m Manifest, scExists bool, scSize, scMod int64) map[string]experienceSessionCache {
	experienceMemo.mu.Lock()
	defer experienceMemo.mu.Unlock()
	if experienceMemo.dir != dir ||
		experienceMemo.generation != m.Generation ||
		experienceMemo.recordsSize != m.RecordsSize ||
		experienceMemo.sidecarExists != scExists ||
		(scExists && (experienceMemo.sidecarSize != scSize || experienceMemo.sidecarModNano != scMod)) {
		return nil
	}
	return experienceMemo.cache.Sessions
}

func storeExperienceMemo(dir string, m Manifest, scExists bool, scSize, scMod int64, cache experienceSidecar) {
	experienceMemo.mu.Lock()
	experienceMemo.dir = dir
	experienceMemo.generation = m.Generation
	experienceMemo.recordsSize = m.RecordsSize
	experienceMemo.sidecarExists = scExists
	experienceMemo.sidecarSize = scSize
	experienceMemo.sidecarModNano = scMod
	experienceMemo.sessionLen = len(m.Sessions)
	experienceMemo.cache = cache
	experienceMemo.mu.Unlock()
}

func experienceLogPrefixIs(recordsPath string, size int64, fp []byte) bool {
	if len(fp) != sha256.Size {
		return false
	}
	var want [sha256.Size]byte
	copy(want[:], fp)
	return logPrefixIs(recordsPath, size, want)
}

func readExperienceSidecarState(sidecarPath, recordsPath string, m Manifest, recSize int64) (disk experienceSidecar, diskReusable, diskFresh bool) {
	if readGob(sidecarPath, &disk) != nil || disk.Version != experienceSidecarVersion || disk.Sessions == nil {
		return experienceSidecar{}, false, false
	}
	if disk.Generation != m.Generation || recSize < disk.RecordsSize {
		return disk, false, false
	}
	if disk.RecordsSize > 0 && !experienceLogPrefixIs(recordsPath, disk.RecordsSize, disk.LogFP) {
		return disk, false, false
	}
	diskReusable = true
	diskFresh = m.RecordsSize == disk.RecordsSize && recSize == disk.RecordsSize
	return disk, diskReusable, diskFresh
}

// countDirtyExperienceSessions returns how many sessions matching projects lack a valid cached entry.
func countDirtyExperienceSessions(m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, reusableDisk, reusableMem map[string]experienceSessionCache) int {
	n := 0
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			continue
		}
		if prev, ok := reusableDisk[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			continue
		}
		if prev, ok := reusableMem[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			continue
		}
		if len(projects) == 0 || projectMatchesAny(meta.Project, meta.Path, projects) {
			n++
		}
	}
	return n
}

// capDirtyExperienceKeys keeps only the maxDirty newest dirty session keys ordered by sessionChronologyLess.
func capDirtyExperienceKeys(m Manifest, dirty map[string]bool, maxDirty int) map[string]bool {
	if maxDirty <= 0 || len(dirty) <= maxDirty {
		return dirty
	}
	keys := make([]string, 0, len(dirty))
	for k := range dirty {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		ma, mb := m.Sessions[a], m.Sessions[b]
		if sessionChronologyLess(ma, mb) {
			return 1
		}
		if sessionChronologyLess(mb, ma) {
			return -1
		}
		return cmp.Compare(b, a)
	})
	capped := make(map[string]bool, maxDirty)
	for _, k := range keys[:maxDirty] {
		capped[k] = true
	}
	return capped
}

func loadOrUpdateExperienceCacheMode(dir string, m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, persist bool, maxDirty int) (experienceSidecar, bool) {
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	recordsPath := filepath.Join(dir, "records.bin")

	fi, statErr := os.Stat(recordsPath)
	recSize := int64(0)
	if statErr == nil {
		recSize = fi.Size()
	}
	scExists, scSize, scMod := statSidecar(sidecarPath)

	if memo, ok := lookupExperienceMemo(dir, m, projects, pol, excluded, persist, scExists, scSize, scMod); ok {
		return memo, false
	}

	disk, diskReusable, diskFresh := readExperienceSidecarState(sidecarPath, recordsPath, m, recSize)
	if diskFresh && cacheSatisfiesExperienceQuery(disk, m, projects, pol, excluded) {
		storeExperienceMemo(dir, m, scExists, scSize, scMod, disk)
		return disk, false
	}

	capped := false
	if maxDirty > 0 && persist {
		var reusableDiskPre map[string]experienceSessionCache
		if diskReusable {
			reusableDiskPre = disk.Sessions
		}
		reusableMemPre := reusableMemoSessions(dir, m, scExists, scSize, scMod)
		if countDirtyExperienceSessions(m, projects, pol, excluded, reusableDiskPre, reusableMemPre) > maxDirty {
			// Skip sidecar locking and persistence so cold foreground hooks never block on full-store remine.
			persist = false
			capped = true
		}
	}

	if persist {
		unlockSidecar, sidecarLocked, lockErr := tryLockWriteFile(sidecarPath + ".lock")
		switch {
		case lockErr != nil:
			persist = false
		case !sidecarLocked:
			if disk.Version == experienceSidecarVersion && disk.Sessions != nil {
				return disk, false
			}
			return experienceSidecar{Version: experienceSidecarVersion, Sessions: map[string]experienceSessionCache{}}, false
		default:
			defer unlockSidecar()
			experienceWriteMu.Lock()
			defer experienceWriteMu.Unlock()

			fi, statErr = os.Stat(recordsPath)
			recSize = 0
			if statErr == nil {
				recSize = fi.Size()
			}
			scExists, scSize, scMod = statSidecar(sidecarPath)
			if memo, ok := lookupExperienceMemo(dir, m, projects, pol, excluded, true, scExists, scSize, scMod); ok {
				return memo, false
			}
			disk, diskReusable, diskFresh = readExperienceSidecarState(sidecarPath, recordsPath, m, recSize)
			if diskFresh && cacheSatisfiesExperienceQuery(disk, m, projects, pol, excluded) {
				storeExperienceMemo(dir, m, scExists, scSize, scMod, disk)
				return disk, false
			}
		}
	}
	if !persist {
		if memo, ok := lookupExperienceMemo(dir, m, projects, pol, excluded, false, scExists, scSize, scMod); ok {
			return memo, false
		}
	}

	var reusableDisk map[string]experienceSessionCache
	if diskReusable {
		reusableDisk = disk.Sessions
	}
	var reusableMem map[string]experienceSessionCache
	if !persist {
		reusableMem = reusableMemoSessions(dir, m, scExists, scSize, scMod)
	}

	nextSessions := make(map[string]experienceSessionCache, len(m.Sessions))
	dirty := map[string]bool{}
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			nextSessions[k] = experienceSessionCache{Skipped: true}
			continue
		}
		if prev, ok := reusableDisk[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		if prev, ok := reusableMem[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		if len(projects) == 0 || projectMatchesAny(meta.Project, meta.Path, projects) {
			dirty[k] = true
		}
	}

	if maxDirty > 0 && len(dirty) > maxDirty {
		dirty = capDirtyExperienceKeys(m, dirty, maxDirty)
		capped = true
	}

	if len(dirty) > 0 && !extractDirtyExperienceSessions(dir, m, dirty, nextSessions) {
		// Degrade cleanly if the record log is momentarily missing on empty/in-flight store.
		return experienceSidecar{Version: experienceSidecarVersion, Sessions: nextSessions}, capped
	}

	out := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  m.Generation,
		RecordsSize: m.RecordsSize,
		Complete:    isCompleteExperienceCache(nextSessions, m.Sessions, pol, excluded),
		Sessions:    nextSessions,
	}
	if statErr == nil && m.RecordsSize > 0 && recSize >= m.RecordsSize {
		if fpFile, fpOpenErr := os.Open(recordsPath); fpOpenErr == nil {
			if fp, fpErr := recordLogFingerprint(fpFile, m.RecordsSize); fpErr == nil {
				out.LogFP = append([]byte(nil), fp[:]...)
			}
			_ = fpFile.Close()
		}
	}
	if persist && !capped {
		// Acquire the main index lock only for the atomic write so mining never stalls reads.
		if unlockDir, dirOK, dirErr := tryLockDir(dir); dirErr == nil && dirOK {
			if curM, mErr := readVisibleManifest(dir); mErr == nil && curM.Generation == m.Generation && curM.RecordsSize == m.RecordsSize {
				if writeGobAtomic(sidecarPath, out) == nil {
					scExists, scSize, scMod = statSidecar(sidecarPath)
				}
			}
			unlockDir()
		}
	}
	if !capped {
		storeExperienceMemo(dir, m, scExists, scSize, scMod, out)
	}
	return out, capped
}

func redactSessionForExperience(s model.Session, redactFn func(string) string) model.Session {
	if redactFn == nil || len(s.Messages) == 0 {
		return s
	}
	msgs := make([]model.Message, len(s.Messages))
	copy(msgs, s.Messages)
	for i := range msgs {
		msgs[i].Text = redactFn(msgs[i].Text)
	}
	s.Messages = msgs
	return s
}

func mineExperienceSessionsLocked(m Manifest, ss []model.Session, redactFn func(string) string) map[string]experienceSessionCache {
	pol, excluded := metaIgnoredOrExcludedLoad()
	byKey := make(map[string]model.Session, len(ss))
	for _, s := range ss {
		k := s.Key()
		meta, ok := m.Sessions[k]
		if !ok {
			continue
		}
		if prev, exists := byKey[k]; !exists || (meta.Path != "" && s.Path == meta.Path && prev.Path != meta.Path) {
			byKey[k] = s
		}
	}
	sessions := make(map[string]experienceSessionCache, len(m.Sessions))
	type expWorkItem struct {
		key  string
		meta SessionMeta
	}
	work := make([]expWorkItem, 0, len(m.Sessions))
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			sessions[k] = experienceSessionCache{Skipped: true}
			continue
		}
		work = append(work, expWorkItem{key: k, meta: meta})
	}
	extracted := make([]experienceSessionCache, len(work))
	parallelForRanked(len(work), func(i int) {
		w := work[i]
		s, ok := byKey[w.key]
		if !ok {
			s = sessionFromMeta(w.meta)
		} else {
			s = redactSessionForExperience(s, redactFn)
		}
		extracted[i] = extractSessionExperience(w.meta, s)
	})
	for i, w := range work {
		sessions[w.key] = extracted[i]
	}
	return sessions
}

func writeExperienceSidecarLocked(dir string, m Manifest, sessions map[string]experienceSessionCache, complete bool) {
	if m.SearchOnly || sessions == nil {
		return
	}
	recordsPath := filepath.Join(dir, "records.bin")
	recSize := m.RecordsSize
	if fi, err := os.Stat(recordsPath); err == nil {
		recSize = fi.Size()
	}
	out := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  m.Generation,
		RecordsSize: recSize,
		Complete:    complete,
		Sessions:    sessions,
	}
	if recSize > 0 {
		if f, err := os.Open(recordsPath); err == nil {
			if fp, fpErr := recordLogFingerprint(f, recSize); fpErr == nil {
				out.LogFP = append([]byte(nil), fp[:]...)
			}
			_ = f.Close()
		}
	}
	if writeGobAtomic(filepath.Join(dir, experienceSidecarFile), out) == nil {
		invalidateExperienceMemo(dir)
	}
}

func buildExperienceSidecarLocked(dir string, m Manifest, ss []model.Session, redactFn func(string) string) {
	if m.SearchOnly {
		return
	}
	sessions := mineExperienceSessionsLocked(m, ss, redactFn)
	writeExperienceSidecarLocked(dir, m, sessions, true)
}

func refreshExperienceSidecarLocked(dir string, m Manifest, forceKeys map[string]bool) {
	if m.SearchOnly {
		return
	}
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	var disk experienceSidecar
	if readGob(sidecarPath, &disk) != nil || disk.Version != experienceSidecarVersion || disk.Sessions == nil {
		return
	}
	pol, excluded := metaIgnoredOrExcludedLoad()
	seenProj := make(map[string]bool)
	for _, entry := range disk.Sessions {
		if !entry.Skipped && entry.Project != "" {
			seenProj[strings.ToLower(strings.TrimSpace(entry.Project))] = true
		}
	}
	nextSessions := make(map[string]experienceSessionCache, len(m.Sessions))
	dirty := map[string]bool{}
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			nextSessions[k] = experienceSessionCache{Skipped: true}
			continue
		}
		prev, hasPrev := disk.Sessions[k]
		if hasPrev && !prev.Skipped && !forceKeys[k] && sessionCacheMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		projKey := strings.ToLower(strings.TrimSpace(meta.Project))
		if disk.Complete || hasPrev || (projKey != "" && seenProj[projKey]) {
			dirty[k] = true
		}
	}
	if len(dirty) > 0 && !extractDirtyExperienceSessions(dir, m, dirty, nextSessions) {
		return
	}
	complete := isCompleteExperienceCache(nextSessions, m.Sessions, pol, excluded)
	writeExperienceSidecarLocked(dir, m, nextSessions, complete)
}

func windowExpSlice[T any](xs []T) []T {
	if len(xs) <= maxExpSessionMessages {
		return xs
	}
	out := make([]T, 0, expHeadMessages+expTailMessages)
	out = append(out, xs[:expHeadMessages]...)
	out = append(out, xs[len(xs)-expTailMessages:]...)
	return out
}

func windowExpOffsets(offs []int64) []int64 { return windowExpSlice(offs) }

func windowExpMessages(ms []model.Message) []model.Message { return windowExpSlice(ms) }

func extractSessionExperience(meta SessionMeta, s model.Session) experienceSessionCache {
	touched := cleanProjectFiles(meta.Project, meta.Touched, 4)
	ms := windowExpMessages(s.Messages)
	ctx := newExpSessionCtx(ms)
	abandoned, adopted := extractSessionAbandonedAndAdopted(meta.Project, touched, ms, ctx)
	settled := extractSessionSettled(meta.Project, meta.GaveUp, touched, abandoned, ctx)
	concepts := extractSessionConcepts(touched, ctx)
	if len(abandoned) > 0 && len(concepts) > 0 {
		abandonedSubs := make(map[string]bool, len(abandoned))
		for _, ab := range abandoned {
			abandonedSubs[ab.Subject] = true
		}
		kept := concepts[:0]
		for _, con := range concepts {
			if !con.Definitional && abandonedSubs[con.Subject] {
				continue
			}
			kept = append(kept, con)
		}
		concepts = kept
	}

	return experienceSessionCache{
		UpdatedNano: meta.Updated.UnixNano(),
		StartedNano: meta.Started.UnixNano(),
		Ord:         meta.Ord,
		Words:       meta.Words,
		Path:        meta.Path,
		Project:     meta.Project,
		SessionID:   meta.ID,
		GaveUp:      meta.GaveUp,
		Touched:     touched,
		Abandoned:   abandoned,
		Settled:     settled,
		Concepts:    concepts,
		Adopted:     adopted,
	}
}

var (
	// EN: "<verb> <old> [to/with/for <new>]"
	reExpPivotENForward = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])(?:dropped|drop|abandoned|abandon|ditched|ditch|avoid|skip|reverted|revert|removed|remove|replaced|replace|(?:switched|migrated|moved)(?:\s+away)?\s+from|don't\s+use|do\s+not\s+use|no\s+longer\s+use|instead\s+of(?:\s+using)?)\s+(?:the\s+|using\s+)?(` + expTokenExpr + `)(?:\s+(?:with|to|in\s+favor\s+of|into|for|and\s+(?:switched|moved|migrated|went)\s+to)\s+(?:the\s+)?(` + expTokenExpr + `))?`)
	// EN: "<verb> <new> instead of <old>"
	reExpPivotENInstead = regexp.MustCompile(`(?i)\b(?:use|using|switched\s+to|switch\s+to|migrated\s+to|migrate\s+to|moved\s+to|prefer|chose|pick(?:ed)?)\s+(?:the\s+)?(` + expTokenExpr + `)(?:\s+v[0-9.]+)?\s+instead\s+of(?:\s+using)?\s+(?:the\s+)?(` + expTokenExpr + `)`)
	// RU: "отказались от / заменили / вместо / не используем <old> [и перешли на / на / в пользу <new>]"
	reExpPivotRUForward = regexp.MustCompile(`(?i)(?:отказались\s+от|убрали|убираем|не\s+используем|не\s+используй(?:те)?|не\s+тащи(?:ть)?|не\s+ставь|заменили|замени(?:ть)?|перешли\s+с|мигрировали\s+с|вместо)\s+(?:пакета\s+|библиотеки\s+)?(` + expTokenExpr + `)(?:\s*(?:и\s+(?:перешли|переходим)\s+на|на|в\s+пользу|используем|бер[её]м)\s+(` + expTokenExpr + `))?`)
	// RU: "перешли на / используем <new> вместо <old>"
	reExpPivotRUInstead = regexp.MustCompile(`(?i)(?:используем|перешли\s+на|бер[её]м|выбрали|лучше\s+взять)\s+(` + expTokenExpr + `)\s+вместо\s+(` + expTokenExpr + `)`)

	// ZH (matched after cjkfold.String): 放弃使用/弃用/不要用 <old> [，改用/换成 <new>], 用 <new> 替代/代替 <old>, 将 <old> 替换为 <new>.
	reExpPivotZHForward = regexp.MustCompile(`(?:不再使用|不要再使用|不再用|不要使用|不要用|别用|放弃使用|放弃了?|弃用了?|停用了?|移除了?|删除了?)\s*(` + zhPivotArgExpr + `)(?:\s*[,，、；;]?\s*(?:改用|换成|改为|切换为|切换到|转为|而用|用)\s*(` + zhPivotArgExpr + `)(?:[,，。；;、\s]|因为|由于|$)|(?:\s*[,，。；;、]|$))`)
	reExpPivotZHInstead = regexp.MustCompile(`(?:改用|使用|用)\s*(` + zhPivotArgExpr + `)\s*(?:来?(?:替代|代替|取代)|而非|而不是)\s*(` + zhPivotArgExpr + `)(?:[,，。；;、\s]|因为|由于|$)`)
	reExpPivotZHReplace = regexp.MustCompile(`(?:将|把)\s*(` + zhPivotArgExpr + `)\s*(?:替换为|换成|改为|切换为|切换到)\s*(` + zhPivotArgExpr + `)(?:[,，。；;、\s]|因为|由于|$)`)

	// JA: <old>をやめて/を使わずに [<new>に切り替える], <old>から<new>に移行, <old>の代わりに<new>を使う.
	reExpPivotJAForward = regexp.MustCompile(`(` + jaNounExpr + `)\s*(?:をやめて|を廃止して|は使わず(?:に)?|を使わず(?:に)?|を使わないで)(?:\s*(` + jaNounExpr + `)\s*(?:に切り替え|に変更|に移行|へ移行|を使う|を使った|にした|にする|を採用))?`)
	reExpPivotJAFromTo  = regexp.MustCompile(`(` + jaNounExpr + `)から\s*(` + jaNounExpr + `)\s*(?:に切り替え|に変更|に移行|へ移行)`)
	reExpPivotJAInstead = regexp.MustCompile(`(` + jaNounExpr + `)\s*(?:の代わりに|ではなく(?:て)?)\s*(?:[,、\s]*)?(` + jaNounExpr + `)\s*(?:を使う|を使った|にした|にする|に切り替え|へ移行|に移行|を採用)`)

	// KO: <old>을/를 버리고/사용하지 않고 [<new>로 전환], <old>에서 <new>로 전환, <old> 대신 <new> 사용.
	reExpPivotKOForward = regexp.MustCompile(`(` + koTokenExpr + `)\s*(?:을|를)?\s*(?:버리고|제거하고|포기하고|사용하지\s*않고|쓰지\s*않고|중단하고)(?:\s*(` + koTokenExpr + `)\s*(?:으로|로|을|를)?\s*(?:전환|교체|변경|마이그레이션|사용|채택|선택))?`)
	reExpPivotKOFromTo  = regexp.MustCompile(`(` + koTokenExpr + `)에서\s+(` + koTokenExpr + `)\s*(?:으로|로)\s*(?:전환|교체|마이그레이션)`)
	reExpPivotKOInstead = regexp.MustCompile(`(` + koTokenExpr + `)\s*(?:대신에?|말고)\s*(` + koTokenExpr + `)\s*(?:을|를)?\s*(?:사용|쓰자|쓰기|선택|도입|적용|채택)`)

	// Adoption statements in a later session for temporal belief revision.
	reExpAdopt   = regexp.MustCompile(`(?i)(?:\bswitched\s+(?:back\s+)?to|\badopted|\badopt|\bmigrated\s+(?:back\s+)?to|\bre-?enabled|\busing|\buse|\bперешли\s+на|\bвернули|\bиспользуем)\s+(?:the\s+)?(` + expTokenExpr + `)\b`)
	reExpAdoptZH = regexp.MustCompile(`(?:重新启用了?|改回了?|切回了?|重新采用|换回了?|使用了|采用)\s*(` + zhPivotArgExpr + `)(?:[,，。；;、\s]|因为|由于|$)`)
	reExpAdoptJA = regexp.MustCompile(`(` + jaNounExpr + `)\s*(?:を再導入|に戻した|に戻す|を採用した|を採用する|を使うことにした)`)
	reExpAdoptKO = regexp.MustCompile(`(` + koTokenExpr + `)\s*(?:을|를)?\s*(?:재도입|복원|다시\s*사용|채택|사용하기로)`)

	// Definitional concept frames across EN, RU, ZH, JA, KO.
	reExpDefEN       = regexp.MustCompile(`(?i)(?:^|\s)(` + expDefTokenExpr + `)\s+(?:is\s+(?:the|our|an?)|means|refers\s+to|represents|tracks|guards|stores|enforces)\s+(.+)`)
	reExpDefRU       = regexp.MustCompile(`(?:^|\s)(` + expDefTokenExpr + `)\s+(?:—\s*это|-\s*это|это|означает|отвечает\s+за|хранит|гарантирует)\s+(.+)`)
	reExpDefZH       = regexp.MustCompile(`(?:^|[\s，、。：「『【])(` + expDefTokenExpr + `|[\p{Han}]{2,8})\s*(?:指的是|是指|定义为|定义是|就是|是一种|是一个|负责|用来|用于)\s*(.{5,})`)
	reExpDefZHStrict = regexp.MustCompile(`(?:^|[\s，、。：「『【])(` + expDefTokenExpr + `)\s*是\s*(.{5,})`)
	reExpDefJA       = regexp.MustCompile(`(?:^|[\s、。「『【])(` + jaNounExpr + `)\s*とは\s*(.{5,})|(?:^|[\s、。「『【])(` + expDefTokenExpr + `)\s*は\s*(.{6,})`)
	reExpDefKO       = regexp.MustCompile(`(?:^|[\s,.「『【])(` + expDefTokenExpr + `|[\p{Hangul}A-Za-z0-9_\-]{2,16})(?:이란|란)\s+(.{5,})|(?:^|[\s,.「『【])(` + expDefTokenExpr + `)\s*(?:은|는)\s+(.{5,})`)

	reExpWhyClause = regexp.MustCompile(`(?i)\b(?:because|since|due\s+to|as)\s+(.+)|(?:из-за|потому\s+что|так\s+как|чтобы)\s+(.+)|(?:因为|由于|原因是)\s*(.+)|(?:なぜなら|ため)\s*(.+)|때문\S*\s*(.*)`)
	reExpReasonHit = regexp.MustCompile(`(?i)\b(deadlock\w*|panic\w*|race\w*|conflict\w*|eviction\w*|overhead|crash\w*|fail\w*|timeout\w*|oom|incompatib\w*|broken|broke)\b|(?:дедлок|паник|гонк|конфликт|утечк|падает|упал|ошибк|таймаут|сломал)|(?:死锁|竞态|崩溃|超时|冲突|溢出|失败|卡死|报错)|(?:デッドロック|競合|パニック|タイムアウト|クラッシュ|失敗|エラー)|(?:데드락|경합|패닉|타임아웃|크래시|실패|오류|충돌)`)
	reExpSuccess   = regexp.MustCompile(`(?i)\b(passed|ok\b|0\s+failed|success|succeeded)\b|(?:прошли|успешно|все\s+тесты\s+прошли)|(?:通过|成功|パス|通った|통과|성공)`)

	// Explicit settled engineering decisions across EN, RU, ZH, JA, KO.
	reExpSettleEN = regexp.MustCompile(`(?i)\b(?:settled\s+on|standardized\s+on|standardised\s+on|committed\s+to|locked\s+in|decided\s+on|switched\s+to|went\s+with|stick(?:ing)?\s+with|stay(?:ing)?\s+with|chose|always\s+use)\s+(?:using\s+|the\s+)?(` + expTokenExpr + `)`)
	reExpSettleRU = regexp.MustCompile(`(?i)(?:остановились\s+на|зафиксировали|утвердили|приняли\s+за\s+стандарт|стандартизировали(?:\s+на)?|перешли\s+на|оставляем|оста[её]мся\s+на|выбрали|делаем\s+через|всегда\s+используем)\s+(?:использование\s+|пакет\s+|библиотеку\s+)?(` + expTokenExpr + `)`)
	reExpSettleZH = regexp.MustCompile(`(?:最终选定|正式选定|确定采用|定型为|统一采用|最终采用|敲定(?:使用|采用)?|选定了?)\s*(` + zhPivotArgExpr + `)(?:\s*(?:作为|做为|为|方案|[,，。；;、\s]|因为|由于|$))`)
	reExpSettleJA = regexp.MustCompile(`(?:検討の結果|最終的に|結論として|正式に|標準として)\s*[、,]?\s*(` + jaNounExpr + `)\s*(?:に決定(?:した|しました)?|で確定(?:した|しました)?|を採用(?:した|しました|することにした)?|に統一(?:した|しました)?|を選定(?:した|しました)?)|(` + jaNounExpr + `)\s*(?:に正式決定(?:した|しました)?|で最終確定(?:した|しました)?|に標準化(?:した|しました)?)`)
	reExpSettleKO = regexp.MustCompile(`(?:결론적으로|최종적으로|검토\s*끝에|표준으로)\s*[,，]?\s*(` + koTokenExpr + `)\s*(?:으로|로|을|를)?\s*(?:확정\S*|최종\s*(?:선택|채택)\S*|결정\S*|표준화\S*|채택\S*)|(` + koTokenExpr + `)\s*(?:으로|로)\s*최종\s*확정\S*`)

	reExpSettleWhyPrefix     = regexp.MustCompile(`(?i)\b(?:because|since|due\s+to|so\s+that|to\s+(?:avoid|prevent|eliminate|keep|reduce))\s+(.+)|(?:потому\s+что|так\s+как|из-за|поскольку|чтобы)\s+(.+)|(?:因为|由于|原因是|原因在于|为了)\s*(.+)|(?:理由は|なぜなら|というのは)\s*[,、：:]?\s*(.+)|(?:왜냐하면|이유는)\s*[,:]?\s*(.+)`)
	reExpSettleWhyNextPrefix = regexp.MustCompile(`(?i)^\s*(?:because|since|due\s+to|this\s+(?:avoids|prevents|keeps|eliminates)|потому\s+что|так\s+как|из-за|поскольку|因为|由于|原因是|原因在于|理由は|なぜなら|というのは|왜냐하면|이유는)\s*[,，、：:]?\s*(.+)`)
	reExpSettleWhyJAPost     = regexp.MustCompile(`(.{4,}(?:ため(?:だ|です)?|ので))$`)
	reExpSettleWhyKOPost     = regexp.MustCompile(`(.{4,}(?:기\s*때문\S*|위해서\S*))$`)
)

const (
	expTokenExpr       = `[` + "`" + `"'«「『【]?[A-Za-zА-Яа-яЁё0-9_\@\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ](?:[A-Za-zА-Яа-яЁё0-9_\-@./:\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ]*[A-Za-zА-Яа-яЁё0-9_\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ])?[` + "`" + `"'»」』】]?`
	expQuotedTokenExpr = `[` + "`" + `"'«「『【][A-Za-zА-Яа-яЁё0-9_\-@./:\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ]{2,}[` + "`" + `"'»」』】]`
	expDefTokenExpr    = `(?:` + expQuotedTokenExpr + `|[A-Za-zА-Яа-яЁё][A-Za-zА-Яа-яЁё0-9\-]*_[A-Za-zА-Яа-яЁё0-9_\-]+|[A-Za-zА-Яа-яЁё]+[a-zа-яё][A-ZА-ЯЁ][A-Za-zА-Яа-яЁё0-9]*)`
	zhPivotArgExpr     = expQuotedTokenExpr + `|[^\s,，。；;、()（）「」『』【】]{2,20}?`
	jaNounExpr         = `(?:` + expQuotedTokenExpr + `|[A-Za-z0-9_\@][A-Za-z0-9_\-@./:]*[A-Za-z0-9_]|[\p{Han}\p{Katakana}ーｰ]{2,16})`
	koTokenExpr        = `(?:` + expQuotedTokenExpr + `|[A-Za-z0-9_\@\p{Hangul}][A-Za-z0-9_\-@./:\p{Hangul}]*[A-Za-z0-9_\p{Hangul}])`
)

func firstNonEmptyCapture(m []string) string {
	for i := 1; i < len(m); i++ {
		if tr := strings.TrimSpace(m[i]); tr != "" {
			return tr
		}
	}
	return ""
}

func isValidSettledWhy(raw string) string {
	clean := cleanExpGloss(raw)
	if clean == "" {
		return ""
	}
	if len(clean) >= 10 || (hasUnspacedScript(clean) && utf8.RuneCountInString(clean) >= 3) {
		return clean
	}
	return ""
}

func extractSettledReason(es, nextEs *expSentence) string {
	tryWhy := func(re *regexp.Regexp, s string) string {
		experienceRegexEvals.Add(1)
		if m := re.FindStringSubmatch(s); len(m) >= 2 {
			if clean := isValidSettledWhy(firstNonEmptyCapture(m)); clean != "" {
				return clean
			}
		}
		return ""
	}
	if clean := tryWhy(reExpSettleWhyPrefix, es.raw); clean != "" {
		return clean
	}
	if es.scripts&expScriptHan != 0 {
		if clean := tryWhy(reExpSettleWhyPrefix, es.folded); clean != "" {
			return clean
		}
	}
	if nextEs == nil {
		return ""
	}
	if clean := tryWhy(reExpSettleWhyNextPrefix, nextEs.raw); clean != "" {
		return clean
	}
	if nextEs.scripts&expScriptHan != 0 {
		if clean := tryWhy(reExpSettleWhyNextPrefix, nextEs.folded); clean != "" {
			return clean
		}
	}
	if nextEs.scripts&expScriptKana != 0 {
		if clean := tryWhy(reExpSettleWhyJAPost, nextEs.raw); clean != "" {
			return clean
		}
	}
	if nextEs.scripts&expScriptHangul != 0 {
		if clean := tryWhy(reExpSettleWhyKOPost, nextEs.raw); clean != "" {
			return clean
		}
	}
	return ""
}

type expSettleSpec struct {
	re       *regexp.Regexp
	script   uint8
	triggers []string
	onFold   bool
	lowGate  bool
	trim     func(string) string
}

var (
	expSettleTriggersEN = []string{"settled", "standardi", "committed", "locked", "decided", "switched to", "went with", "stick", "stay", "chose", "always use"}
	expSettleTriggersRU = []string{"остановились", "зафиксировали", "утвердили", "приняли", "стандартизировали", "перешли на", "оставляем", "остаемся", "остаёмся", "выбрали", "делаем через", "всегда используем"}
	expSettleTriggersZH = []string{"选定", "采用", "定型为", "敲定"}
	expSettleTriggersJA = []string{"決定", "確定", "を採用", "に統一", "を選定", "に標準化"}
	expSettleTriggersKO = []string{"확정", "선택", "채택", "결정", "표준화"}

	expSettleSpecs = []expSettleSpec{
		{re: reExpSettleEN, script: expScriptASCII, triggers: expSettleTriggersEN, lowGate: true},
		{re: reExpSettleRU, script: expScriptCyrillic, triggers: expSettleTriggersRU, lowGate: true},
		{re: reExpSettleZH, script: expScriptHan, triggers: expSettleTriggersZH, onFold: true, trim: trimZHParticle},
		{re: reExpSettleJA, script: expScriptKana, triggers: expSettleTriggersJA, trim: trimJapaneseParticle},
		{re: reExpSettleKO, script: expScriptHangul, triggers: expSettleTriggersKO, trim: trimKoreanParticle},
	}
)

func sentenceMatchesSettleSpec(es *expSentence, sp expSettleSpec) bool {
	if es.scripts&sp.script == 0 {
		return false
	}
	gateText := es.raw
	if sp.onFold {
		gateText = es.folded
	} else if sp.lowGate {
		gateText = es.lowFold
	}
	return containsAnySubstr(gateText, sp.triggers)
}

func hasSettledTriggerInMsg(pm expProseMsg) bool {
	for _, sp := range expSettleSpecs {
		if pm.scriptMask&sp.script == 0 {
			continue
		}
		for i := range pm.sents {
			if sentenceMatchesSettleSpec(&pm.sents[i], sp) {
				return true
			}
		}
	}
	return false
}

func collectSettledCandidatesFromSentence(es *expSentence) []string {
	var candidates []string
	for _, sp := range expSettleSpecs {
		if !sentenceMatchesSettleSpec(es, sp) {
			continue
		}
		target := es.raw
		if sp.onFold {
			target = es.folded
		}
		experienceRegexEvals.Add(1)
		for _, mat := range sp.re.FindAllStringSubmatch(target, -1) {
			cand := firstNonEmptyCapture(mat)
			if sp.trim != nil {
				cand = sp.trim(cand)
			}
			if cand != "" {
				candidates = append(candidates, cand)
			}
		}
	}
	return candidates
}

func upsertSettledExp(settled map[string]rawSettledExp, abandonedSubs map[string]bool, ctx *expSessionCtx, project string, touched []string, rawDisp, why string) {
	dispClean := cleanExpToken(rawDisp)
	dispQuoted := hasQuoteDelimiters(rawDisp)
	if !isPivotCandidateToken(dispClean, dispQuoted) {
		return
	}
	sub := normalizeExpSubject(dispClean)
	if sub == "" || abandonedSubs[sub] || isProjectSelfSubject(project, sub) {
		return
	}
	if isUnquotedPlainProseWord(dispClean, dispQuoted) && !ctx.hasSessionTech(sub) {
		return
	}
	cur := settled[sub]
	cur.Subject = sub
	if cur.Display == "" || (hasMixedOrUpper(dispClean) && !hasMixedOrUpper(cur.Display)) {
		cur.Display = dispClean
	}
	if len(why) > len(cur.Why) {
		cur.Why = why
	}
	cur.Files = mergeUniqueStrings(cur.Files, touched, 3)
	settled[sub] = cur
}

func extractSessionSettled(project string, gaveUp bool, touched []string, abandoned []rawAbandonedExp, ctx *expSessionCtx) []rawSettledExp {
	if gaveUp || len(ctx.ms) == 0 {
		return nil
	}
	abandonedSubs := make(map[string]bool, len(abandoned)*2)
	for _, ab := range abandoned {
		abandonedSubs[ab.Subject] = true
		if replSub := normalizeExpSubject(ab.Replacement); replSub != "" {
			abandonedSubs[replSub] = true
		}
	}
	settled := map[string]rawSettledExp{}

	for _, pm := range ctx.proseMsgs() {
		if !hasSettledTriggerInMsg(pm) {
			continue
		}
		if len(touched) == 0 && !ctx.hasPassingVerifyNear(max(0, pm.idx-3), 7) {
			continue
		}
		for si := range pm.sents {
			es := &pm.sents[si]
			if strings.HasSuffix(es.raw, "?") || strings.HasSuffix(es.raw, "？") {
				continue
			}
			candidates := collectSettledCandidatesFromSentence(es)
			if len(candidates) == 0 {
				continue
			}
			var nextEs *expSentence
			if es.nextInLine {
				nextEs = &pm.sents[si+1]
			}
			why := extractSettledReason(es, nextEs)
			if why == "" {
				continue
			}
			for _, cand := range candidates {
				upsertSettledExp(settled, abandonedSubs, ctx, project, touched, cand, why)
			}
		}
	}
	if len(settled) == 0 {
		return nil
	}
	keys := make([]string, 0, len(settled))
	for k := range settled {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]rawSettledExp, 0, len(keys))
	for _, k := range keys {
		out = append(out, settled[k])
	}
	return out
}

type editSpanEntry struct {
	msgIdx int
	path   string
	tokens []string
}

func extractSessionAbandonedAndAdopted(project string, touched []string, ms []model.Message, ctx *expSessionCtx) ([]rawAbandonedExp, []string) {
	abandoned := map[string]rawAbandonedExp{}
	adopted := map[string]bool{}
	var edits []editSpanEntry

	addAbandoned := func(disp, repl, why string, files, syms []string, confirmed bool) {
		dispClean := cleanExpToken(disp)
		sub := normalizeExpSubject(dispClean)
		dispQuoted := hasQuoteDelimiters(disp)
		if sub == "" || isProjectSelfSubject(project, sub) || !isPivotCandidateToken(dispClean, dispQuoted) {
			return
		}
		replClean := cleanExpToken(repl)
		replQuoted := hasQuoteDelimiters(repl)
		replSub := normalizeExpSubject(replClean)
		if replSub == sub || isProjectSelfSubject(project, replSub) || !isPivotCandidateToken(replClean, replQuoted) {
			replClean = ""
		}
		if isUnquotedPlainProseWord(dispClean, dispQuoted) && !confirmed && !ctx.hasSessionTech(sub) {
			replSub := normalizeExpSubject(replClean)
			if replClean == "" || (isUnquotedPlainProseWord(replClean, replQuoted) && !ctx.hasSessionTech(replSub)) {
				return
			}
		}
		whyClean := cleanExpGloss(why)
		if whyClean == "" {
			whyClean = dispClean
		}
		cur := abandoned[sub]
		cur.Subject = sub
		if cur.Display == "" || (hasMixedOrUpper(dispClean) && !hasMixedOrUpper(cur.Display)) {
			cur.Display = dispClean
		}
		if cur.Replacement == "" && replClean != "" {
			cur.Replacement = replClean
		}
		if len(whyClean) > len(cur.Why) {
			cur.Why = whyClean
		}
		cur.Files = mergeUniqueStrings(cur.Files, files, 3)
		cur.Symbols = mergeUniqueStrings(cur.Symbols, syms, 3)
		abandoned[sub] = cur
	}
	addProseAbandoned := func(disp, repl, why string, files, syms []string) {
		addAbandoned(disp, repl, why, files, syms, false)
	}
	addConfirmedAbandoned := func(disp, repl, why string, files, syms []string) {
		addAbandoned(disp, repl, why, files, syms, true)
	}

	// Pass 1: Collect edit spans and check prose pivot / adoption frames.
	for idx, m := range ms {
		if m.Role != roleEdit {
			continue
		}
		p, body, ok := strings.Cut(m.Text, "\n")
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		edits = append(edits, editSpanEntry{
			msgIdx: idx,
			path:   cleanExpFilePath(project, p),
			tokens: extractEditCodeIdentifiers(body),
		})
	}
	for _, pm := range ctx.proseMsgs() {
		for i := range pm.sents {
			es := &pm.sents[i]
			matchedForward := extractPivotsFromSentence(es.raw, es.folded, es.lowFold, es.scripts, ms, pm.idx, touched, addProseAbandoned)
			extractAdoptionsFromSentence(es.raw, es.folded, es.lowFold, es.scripts, matchedForward, ctx, pm.idx, adopted)
		}
	}

	// Pass 2: Edit reversals after failing test/build output (e.g. RwLock -> Mutex).
	extractEditReversalAbandonments(edits, ms, ctx, addConfirmedAbandoned)

	// Pass 3: Package-manager install -> remove/uninstall sequences & clean installs.
	extractCommandPackageHistory(ms, touched, abandoned, adopted, ctx, addConfirmedAbandoned)

	// Fold unqualified subjects extracted from code diffs into a qualified
	// sibling (e.g. "rwlock" -> "std::sync::rwlock") so sibling namespaces like
	// tokio::sync::RwLock do not false-match on the bare leaf token.
	qualKeys := make([]string, 0, len(abandoned))
	bareKeys := make([]string, 0, len(abandoned))
	for sub := range abandoned {
		if strings.ContainsAny(sub, ":./") {
			qualKeys = append(qualKeys, sub)
		} else {
			bareKeys = append(bareKeys, sub)
		}
	}
	sort.Strings(qualKeys)
	for _, sub := range bareKeys {
		bare := abandoned[sub]
		for _, qSub := range qualKeys {
			if strings.HasSuffix(qSub, "::"+sub) || strings.HasSuffix(qSub, "."+sub) || strings.HasSuffix(qSub, "/"+sub) {
				qual := abandoned[qSub]
				qual.Files = mergeUniqueStrings(qual.Files, bare.Files, 3)
				qual.Symbols = mergeUniqueStrings(qual.Symbols, bare.Symbols, 3)
				if qual.Why == "" || qual.Why == qual.Display {
					qual.Why = bare.Why
				}
				abandoned[qSub] = qual
				delete(abandoned, sub)
				break
			}
		}
	}

	outAbandoned := make([]rawAbandonedExp, 0, len(abandoned))
	for _, ab := range abandoned {
		outAbandoned = append(outAbandoned, ab)
	}
	sort.Slice(outAbandoned, func(i, j int) bool { return outAbandoned[i].Subject < outAbandoned[j].Subject })

	outAdopted := make([]string, 0, len(adopted))
	for sub := range adopted {
		if _, wasAbandoned := abandoned[sub]; !wasAbandoned {
			outAdopted = append(outAdopted, sub)
		}
	}
	sort.Strings(outAdopted)
	return outAbandoned, outAdopted
}

func extractEditReversalAbandonments(edits []editSpanEntry, ms []model.Message, ctx *expSessionCtx, addConfirmedAbandoned func(disp, repl, why string, files, syms []string)) {
	for eIdx, ed := range edits {
		// Find closest prior edit on the same normalized file path to compute
		// which identifiers changed between edits.
		var prevOldSet map[string]bool
		for prevIdx := eIdx - 1; prevIdx >= 0; prevIdx-- {
			if edits[prevIdx].path == ed.path {
				prevOldSet = toLowerSet(edits[prevIdx].tokens)
				break
			}
		}

		failIdx, failLine := findNearestFailureBefore(ms, ed.msgIdx, 6)
		pivotCtxIdx, pivotText := findNearestPivotProse(ms, ed.msgIdx, 4, 3, failIdx >= 0)
		if failIdx < 0 && pivotCtxIdx < 0 {
			continue
		}

		var failTokSet map[string]bool
		if failIdx >= 0 && failLine != "" {
			failTokSet = extractWholeExpTokens(strings.ToLower(cjkfold.String(failLine)))
		}
		allowCandidate := func(tok string) bool {
			if !isEditReversalIdentifier(tok) {
				return false
			}
			sub := normalizeExpSubject(tok)
			if isUnquotedPlainProseWord(tok, false) && (ctx == nil || !ctx.hasSessionTech(sub)) {
				if prevOldSet == nil || failIdx < 0 || !failTokSet[sub] {
					return false
				}
			}
			return true
		}

		var candidates []string
		for _, tok := range ed.tokens {
			low := strings.ToLower(tok)
			if prevOldSet != nil && prevOldSet[low] {
				continue
			}
			if !allowCandidate(tok) {
				continue
			}
			candidates = append(candidates, tok)
		}
		if len(candidates) == 0 && prevOldSet != nil {
			// Fallback to edit tokens mentioned explicitly in nearby failure/prose.
			for _, tok := range ed.tokens {
				if allowCandidate(tok) {
					candidates = append(candidates, tok)
				}
			}
		}
		bestDisp, bestRepl, bestWhy := pickRemovedIdentifierFromEdit(candidates, prevOldSet != nil, failLine, pivotText)
		if bestDisp == "" {
			continue
		}
		var files []string
		if ed.path != "" {
			files = []string{ed.path}
		}
		addConfirmedAbandoned(bestDisp, bestRepl, bestWhy, files, []string{bestDisp})
	}
}

// IsNonHumanArtifact filters harness-injected reminders or giant pastes quickly.
func IsNonHumanArtifact(text string) bool {
	if len(text) > 16*1024 {
		return true
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "<system-reminder>") ||
		strings.HasPrefix(trimmed, "<SYSTEM_MESSAGE>") ||
		strings.HasPrefix(trimmed, "[deja]") ||
		strings.HasPrefix(trimmed, "<deja-recall>") ||
		strings.HasPrefix(trimmed, "deja: [experience]") {
		return true
	}
	// Approval rationales describe permission, not engineering decisions.
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"risk_level"`) {
		var verdict struct {
			RiskLevel         string `json:"risk_level"`
			UserAuthorization string `json:"user_authorization"`
			Outcome           string `json:"outcome"`
			Rationale         string `json:"rationale"`
		}
		return json.Unmarshal([]byte(trimmed), &verdict) == nil &&
			verdict.RiskLevel != "" && verdict.UserAuthorization != "" &&
			(verdict.Outcome == "allow" || verdict.Outcome == "deny") && verdict.Rationale != ""
	}
	return false
}

const (
	expScriptASCII uint8 = 1 << iota
	expScriptCyrillic
	expScriptHan
	expScriptKana
	expScriptHangul
	expScriptUnspaced = expScriptHan | expScriptKana | expScriptHangul
)

func firstNonASCII(s string) int {
	i := 0
	for ; i+64 <= len(s); i += 64 {
		b := s[i : i+64]
		or := b[0] | b[1] | b[2] | b[3] | b[4] | b[5] | b[6] | b[7] |
			b[8] | b[9] | b[10] | b[11] | b[12] | b[13] | b[14] | b[15] |
			b[16] | b[17] | b[18] | b[19] | b[20] | b[21] | b[22] | b[23] |
			b[24] | b[25] | b[26] | b[27] | b[28] | b[29] | b[30] | b[31] |
			b[32] | b[33] | b[34] | b[35] | b[36] | b[37] | b[38] | b[39] |
			b[40] | b[41] | b[42] | b[43] | b[44] | b[45] | b[46] | b[47] |
			b[48] | b[49] | b[50] | b[51] | b[52] | b[53] | b[54] | b[55] |
			b[56] | b[57] | b[58] | b[59] | b[60] | b[61] | b[62] | b[63]
		if or&0x80 != 0 {
			for j := range 64 {
				if b[j] >= 0x80 {
					return i + j
				}
			}
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= 0x80 {
			return i
		}
	}
	return -1
}

// hasExpASCIILetter uses 8-byte SWAR so pure-ASCII scans avoid per-byte branches under -covermode=atomic.
func hasExpASCIILetter(s string) bool {
	const (
		ones80 = 0x8080808080808080
		mask7f = 0x7f7f7f7f7f7f7f7f
		lowBit = 0x2020202020202020
		addLo  = 0x1f1f1f1f1f1f1f1f
		addHi  = 0x0505050505050505
	)
	i := 0
	for ; i+8 <= len(s); i += 8 {
		b := s[i : i+8]
		x := uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
			uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
		ascii := ^x & ones80
		y := (x & mask7f) | lowBit
		if (y+addLo)&^(y+addHi)&ascii != 0 {
			return true
		}
	}
	for ; i < len(s); i++ {
		if (s[i]|0x20)-'a' < 26 {
			return true
		}
	}
	return false
}

func expScriptMaskAt(s string, nonASCIIIdx int) uint8 {
	if nonASCIIIdx < 0 {
		if hasExpASCIILetter(s) {
			return expScriptASCII
		}
		return 0
	}
	var mask uint8
	if nonASCIIIdx > 0 && hasExpASCIILetter(s[:nonASCIIIdx]) {
		mask |= expScriptASCII
	}
	for i := nonASCIIIdx; i < len(s); {
		if s[i] < 0x80 {
			next := firstNonASCII(s[i:])
			if next < 0 {
				if mask&expScriptASCII == 0 && hasExpASCIILetter(s[i:]) {
					mask |= expScriptASCII
				}
				break
			}
			if next > 0 && mask&expScriptASCII == 0 && hasExpASCIILetter(s[i:i+next]) {
				mask |= expScriptASCII
			}
			i += next
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			mask |= expScriptCyrillic
		case unicode.Is(unicode.Han, r):
			mask |= expScriptHan
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || r == 'ー' || r == 'ｰ':
			mask |= expScriptKana
		case unicode.Is(unicode.Hangul, r):
			mask |= expScriptHangul
		}
		i += size
	}
	return mask
}

func expScriptMask(s string) uint8 {
	return expScriptMaskAt(s, firstNonASCII(s))
}

func foldIfHan(s string, mask uint8) string {
	if mask&expScriptHan == 0 {
		return s
	}
	return cjkfold.String(s)
}

func containsAnySubstr(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsWordBoundedSubstr(s string, subs []string) bool {
	for _, sub := range subs {
		for off := 0; ; {
			idx := strings.Index(s[off:], sub)
			if idx < 0 {
				break
			}
			pos := off + idx
			if pos == 0 || !isASCIIWordByte(s[pos-1]) {
				return true
			}
			off = pos + 1
		}
	}
	return false
}

func containsASCIIWord(s, word string) bool {
	for off := 0; ; {
		idx := strings.Index(s[off:], word)
		if idx < 0 {
			return false
		}
		pos := off + idx
		end := pos + len(word)
		if (pos == 0 || !isASCIIWordByte(s[pos-1])) && (end == len(s) || !isASCIIWordByte(s[end])) {
			return true
		}
		off = pos + 1
	}
}

func hasExpQuoteCharAt(s string, asciiOnly bool) bool {
	if asciiOnly {
		return strings.ContainsAny(s, "`\"'")
	}
	return strings.ContainsAny(s, "`\"'«「『【")
}

func hasExpQuoteChar(s string) bool {
	return hasExpQuoteCharAt(s, firstNonASCII(s) < 0)
}

type expPivotSpec struct {
	re        *regexp.Regexp
	script    uint8
	triggers  []string
	onFold    bool
	lowGate   bool
	wordBound bool
	forward   bool
	swap      bool
	trim      func(string) string
}

var expPivotSpecs = []expPivotSpec{
	{
		re:        reExpPivotENForward,
		script:    expScriptASCII,
		triggers:  []string{"drop", "abandon", "ditch", "avoid", "skip", "revert", "remov", "replac", "switch", "migrat", "moved", "don't", "not", "longer", "instead"},
		lowGate:   true,
		wordBound: true,
		forward:   true,
	},
	{
		re:        reExpPivotENInstead,
		script:    expScriptASCII,
		triggers:  []string{"instead"},
		lowGate:   true,
		wordBound: true,
		swap:      true,
	},
	{
		re:       reExpPivotRUForward,
		script:   expScriptCyrillic,
		triggers: []string{"отказались", "убрал", "убира", "использу", "тащи", "ставь", "замен", "перешли", "мигрировали", "вместо"},
		lowGate:  true,
		forward:  true,
	},
	{
		re:       reExpPivotRUInstead,
		script:   expScriptCyrillic,
		triggers: []string{"вместо"},
		lowGate:  true,
		swap:     true,
	},
	{
		re:       reExpPivotZHForward,
		script:   expScriptHan,
		triggers: []string{"不再", "不要", "别用", "放弃", "弃用", "停用", "移除", "删除"},
		onFold:   true,
		forward:  true,
		trim:     trimZHParticle,
	},
	{
		re:       reExpPivotZHInstead,
		script:   expScriptHan,
		triggers: []string{"替代", "代替", "取代", "而非", "而不是"},
		onFold:   true,
		swap:     true,
		trim:     trimZHParticle,
	},
	{
		re:       reExpPivotZHReplace,
		script:   expScriptHan,
		triggers: []string{"替换为", "换成", "改为", "切换为", "切换到"},
		onFold:   true,
		forward:  true,
		trim:     trimZHParticle,
	},
	{
		re:       reExpPivotJAForward,
		script:   expScriptKana,
		triggers: []string{"をやめて", "を廃止して", "使わず", "使わないで"},
		forward:  true,
		trim:     trimJapaneseParticle,
	},
	{
		re:       reExpPivotJAFromTo,
		script:   expScriptKana,
		triggers: []string{"から"},
		trim:     trimJapaneseParticle,
	},
	{
		re:       reExpPivotJAInstead,
		script:   expScriptKana,
		triggers: []string{"の代わりに", "ではなく"},
		trim:     trimJapaneseParticle,
	},
	{
		re:       reExpPivotKOForward,
		script:   expScriptHangul,
		triggers: []string{"버리고", "제거하고", "포기하고", "않고", "중단하고"},
		forward:  true,
		trim:     trimKoreanParticle,
	},
	{
		re:       reExpPivotKOFromTo,
		script:   expScriptHangul,
		triggers: []string{"에서"},
		trim:     trimKoreanParticle,
	},
	{
		re:       reExpPivotKOInstead,
		script:   expScriptHangul,
		triggers: []string{"대신", "말고"},
		trim:     trimKoreanParticle,
	},
}

func matchesPivotGate(sp expPivotSpec, sent, folded, low string) bool {
	gateText := sent
	if sp.onFold {
		gateText = folded
	} else if sp.lowGate {
		gateText = low
	}
	if sp.wordBound {
		return containsWordBoundedSubstr(gateText, sp.triggers)
	}
	return containsAnySubstr(gateText, sp.triggers)
}

func matchExpPivots(sent, folded, low string, scripts uint8, fn func(forward bool, disp, repl string) bool) {
	for _, sp := range expPivotSpecs {
		if scripts&sp.script == 0 {
			continue
		}
		if !matchesPivotGate(sp, sent, folded, low) {
			continue
		}
		target := sent
		if sp.onFold {
			target = folded
		}
		experienceRegexEvals.Add(1)
		m := sp.re.FindStringSubmatch(target)
		if len(m) == 0 {
			continue
		}
		var disp, repl string
		if sp.swap {
			if len(m) < 3 {
				continue
			}
			disp, repl = m[2], m[1]
		} else {
			if len(m) < 2 || (!sp.forward && len(m) < 3) {
				continue
			}
			disp, repl = m[1], optSubmatch(m, 2)
		}
		// A bare 把/将 X 改为 Y can just assign a field. Require a reason for Chinese labels.
		if sp.re == reExpPivotZHReplace && strings.Contains(m[0], "改为") && hasUnspacedScript(disp) && !reExpWhyClause.MatchString(folded) {
			continue
		}
		if sp.trim != nil {
			disp = sp.trim(disp)
			repl = sp.trim(repl)
		}
		if !fn(sp.forward, disp, repl) {
			return
		}
	}
}

var calloutEmojiPrefixes = []string{
	"✅", "❌", "⚠", "☑", "✔", "✘", "🔥", "💡", "🚀", "🎯", "✨", "⭐",
}

func isCalloutOrTestimonialSentence(sent, lowFold string) bool {
	s := strings.TrimSpace(sent)
	low := strings.TrimSpace(lowFold)
	for {
		trimmed := false
		for _, pfx := range []string{"- ", "* ", "+ ", "> "} {
			if rest, ok := strings.CutPrefix(s, pfx); ok {
				s = strings.TrimSpace(rest)
				low = strings.TrimSpace(strings.TrimPrefix(low, pfx))
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	for _, em := range calloutEmojiPrefixes {
		if strings.HasPrefix(s, em) {
			return true
		}
	}
	return strings.HasPrefix(low, "i switched from ") && strings.Contains(low, "lost all context")
}

func extractPivotsFromSentence(sent, folded, lowFold string, scripts uint8, ms []model.Message, msgIdx int, touched []string, add func(disp, repl, why string, files, syms []string)) bool {
	if isCalloutOrTestimonialSentence(sent, lowFold) {
		return false
	}
	matchedForward := false
	matchExpPivots(sent, folded, lowFold, scripts, func(forward bool, disp, repl string) bool {
		if forward {
			matchedForward = true
		}
		add(disp, repl, extractPivotReason(sent, ms, msgIdx, disp), touched, nil)
		return true
	})
	return matchedForward
}

func extractPivotReason(sent string, ms []model.Message, msgIdx int, rawTok string) string {
	folded := foldIfHan(sent, expScriptMask(sent))
	experienceRegexEvals.Add(1)
	if m := reExpWhyClause.FindStringSubmatch(folded); len(m) >= 2 {
		for idx := 1; idx < len(m); idx++ {
			reason := strings.TrimSpace(m[idx])
			if reason == "" {
				continue
			}
			if len(reason) >= 12 || (hasUnspacedScript(reason) && utf8.RuneCountInString(reason) >= 2) {
				return reason
			}
		}
	}
	sub := normalizeExpSubject(rawTok)
	for j := msgIdx - 1; j >= 0 && j >= msgIdx-5; j-- {
		if isFailureCandidateToolOutput(ms, j) && commandFailed(ms[j].Text) {
			if line := firstMeaningfulFailLine(ms[j].Text, sub); line != "" {
				return line
			}
		}
	}
	return sent
}

func hasENRUAdoptTrigger(lowFold string, scripts uint8) bool {
	if scripts&expScriptASCII != 0 && (containsWordBoundedSubstr(lowFold, []string{
		"switch", "adopt", "migrat", "re-enabl", "reenabl", "using",
	}) || containsASCIIWord(lowFold, "use")) {
		return true
	}
	return scripts&expScriptCyrillic != 0 && containsAnySubstr(lowFold, []string{
		"перешли", "вернули", "используем",
	})
}

func extractAdoptionsFromSentence(sent, folded, lowFold string, scripts uint8, matchedForward bool, ctx *expSessionCtx, msgIdx int, adopted map[string]bool) {
	if matchedForward {
		return
	}
	wantENRU := hasENRUAdoptTrigger(lowFold, scripts)
	wantZH := scripts&expScriptHan != 0 && containsAnySubstr(folded, []string{
		"重新启用", "改回", "切回", "重新采用", "换回", "使用了", "采用",
	})
	wantJA := scripts&expScriptKana != 0 && containsAnySubstr(sent, []string{
		"を再導入", "に戻した", "に戻す", "を採用", "を使うことにした",
	})
	wantKO := scripts&expScriptHangul != 0 && containsAnySubstr(sent, []string{
		"재도입", "복원", "사용", "채택",
	})
	if !wantENRU && !wantZH && !wantJA && !wantKO {
		return
	}
	var cands []string
	collect := func(raw string) {
		sub := normalizeExpSubject(raw)
		if sub == "" || !isPivotCandidateToken(cleanExpToken(raw), hasQuoteDelimiters(raw)) {
			return
		}
		cands = append(cands, sub)
	}
	if wantENRU {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdopt.FindAllStringSubmatch(sent, 4) {
			collect(m[1])
		}
	}
	if wantZH {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdoptZH.FindAllStringSubmatch(folded, 4) {
			collect(trimZHParticle(m[1]))
		}
	}
	if wantJA {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdoptJA.FindAllStringSubmatch(sent, 4) {
			collect(trimJapaneseParticle(m[1]))
		}
	}
	if wantKO {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdoptKO.FindAllStringSubmatch(sent, 4) {
			collect(trimKoreanParticle(m[1]))
		}
	}
	if len(cands) == 0 {
		return
	}
	verified := containsAnySubstr(lowFold, []string{
		"verified", "pass", "прошли", "успешно", "通过", "成功", "パス", "通った", "통과", "성공",
	}) || ctx.hasPassingVerifyNear(msgIdx, 4)
	if !verified {
		return
	}
	for _, sub := range cands {
		adopted[sub] = true
	}
}

func extractCommandPackageHistory(ms []model.Message, touched []string, abandoned map[string]rawAbandonedExp, adopted map[string]bool, ctx *expSessionCtx, add func(disp, repl, why string, files, syms []string)) {
	type pkgInstall struct {
		sub    string
		disp   string
		cmdIdx int
		failed bool
	}
	installed := []pkgInstall{}
	removed := map[string]bool{}

	for i, m := range ms {
		if m.Role != roleCommand {
			continue
		}
		// Inspect following tool-output for failure or success.
		failed := false
		failLine := ""
		passed := false
		for j := i + 1; j < len(ms) && j <= i+2; j++ {
			if ms[j].Role == roleCommand || ms[j].Role == "user" {
				break
			}
			if ms[j].Role == roleToolOutput {
				if commandFailed(ms[j].Text) {
					failed = true
					failLine = firstMeaningfulFailLine(ms[j].Text, "")
				} else if isPassingVerifyOutput(ms[j].Text) {
					passed = true
				}
			}
		}

		for _, seg := range splitShellChainSegments(m.Text) {
			verb, pkgs := parsePackageManagerCmd(seg)
			switch verb {
			case "install":
				for _, p := range pkgs {
					sub := normalizeExpSubject(p)
					if sub == "" || !isPivotCandidateToken(p, false) {
						continue
					}
					installed = append(installed, pkgInstall{sub: sub, disp: p, cmdIdx: i, failed: failed})
					if !failed && (passed || ctx.hasPassingVerifyNear(i, 4)) && !removed[sub] {
						adopted[sub] = true
					}
				}
			case "remove":
				for _, p := range pkgs {
					sub := normalizeExpSubject(p)
					if sub == "" || !isPivotCandidateToken(p, false) {
						continue
					}
					removed[sub] = true
					delete(adopted, sub)
					var repl string
					for _, seg2 := range splitShellChainSegments(m.Text) {
						if v2, p2 := parsePackageManagerCmd(seg2); v2 == "install" && len(p2) > 0 {
							repl = p2[0]
							break
						}
					}
					why := failLine
					if why == "" {
						why = firstSessionFailureReason(ms, sub, i)
					}
					if _, exists := abandoned[sub]; !exists || repl != "" {
						add(p, repl, why, touched, nil)
					}
				}
			}
		}
	}
	_ = installed
}

func firstSessionFailureReason(ms []model.Message, sub string, beforeIdx int) string {
	for j := beforeIdx - 1; j >= 0 && j >= beforeIdx-6; j-- {
		if isFailureCandidateToolOutput(ms, j) && commandFailed(ms[j].Text) {
			if line := firstMeaningfulFailLine(ms[j].Text, sub); line != "" {
				return line
			}
		}
	}
	return "removed after verification failure"
}

func splitShellChainSegments(cmd string) []string {
	cmd = strings.ReplaceAll(cmd, "&&", "\n")
	cmd = strings.ReplaceAll(cmd, ";", "\n")
	return strings.Split(cmd, "\n")
}

func parsePackageManagerCmd(seg string) (verb string, pkgs []string) {
	fields := strings.Fields(seg)
	if len(fields) < 3 {
		return "", nil
	}
	idx := 0
	if fields[0] == "uv" && len(fields) >= 4 && fields[1] == "pip" {
		idx = 1
	}
	mgr := strings.ToLower(filepath.Base(fields[idx]))
	act := strings.ToLower(fields[idx+1])

	argStart := idx + 2
	switch mgr {
	case "go":
		if act != "get" {
			return "", nil
		}
		verb = "install"
	case "npm", "pip", "pip3":
		switch act {
		case "install", "i", "add":
			verb = "install"
		case "uninstall", "remove", "rm":
			verb = "remove"
		default:
			return "", nil
		}
	case "pnpm", "yarn", "bun", "uv", "poetry", "cargo", "bundle":
		switch act {
		case "add", "install":
			verb = "install"
		case "remove", "rm", "uninstall":
			verb = "remove"
		default:
			return "", nil
		}
	case "gem":
		switch act {
		case "install":
			verb = "install"
		case "uninstall":
			verb = "remove"
		default:
			return "", nil
		}
	case "composer":
		switch act {
		case "require":
			verb = "install"
		case "remove":
			verb = "remove"
		default:
			return "", nil
		}
	case "dotnet":
		switch act {
		case "add", "remove":
			if argStart < len(fields) && strings.EqualFold(fields[argStart], "package") {
				argStart++
			}
			if argStart >= len(fields) {
				return "", nil
			}
			if act == "add" {
				verb = "install"
			} else {
				verb = "remove"
			}
		default:
			return "", nil
		}
	default:
		return "", nil
	}
	for _, tok := range fields[argStart:] {
		if strings.HasPrefix(tok, "-") || strings.ContainsAny(tok, "|><$") {
			continue
		}
		tok = strings.TrimRight(tok, ",;")
		// Strip version constraints like pkg@1.2.3 or pkg==1.2.3 while preserving @scope/pkg.
		if at := strings.LastIndexByte(tok, '@'); at > 0 && !strings.Contains(tok[at:], "/") {
			tok = tok[:at]
		}
		if eq := strings.IndexAny(tok, "=<>!"); eq > 0 {
			tok = tok[:eq]
		}
		if tok != "" {
			pkgs = append(pkgs, tok)
		}
	}
	return verb, pkgs
}

func canImproveConceptWhy(cur rawConceptExp, gloss string, asciiOnly, definitional bool) bool {
	if gloss == "" {
		return false
	}
	if cur.Why == "" || (definitional && !cur.Definitional) {
		return true
	}
	if len(cur.Why) >= experienceWhyMaxRunes && asciiOnly {
		return false
	}
	return true
}

func extractSessionConcepts(touched []string, ctx *expSessionCtx) []rawConceptExp {
	bySub := map[string]rawConceptExp{}
	var lastRawGloss, lastCleanWhy string
	cleanGloss := func(gloss string) string {
		if gloss == lastRawGloss {
			return lastCleanWhy
		}
		lastRawGloss = gloss
		lastCleanWhy = cleanExpGloss(gloss)
		return lastCleanWhy
	}
	addConcept := func(rawTok, gloss string, asciiOnly, definitional bool) {
		disp := cleanExpToken(rawTok)
		sub := normalizeExpSubject(disp)
		if sub == "" || !isValidConceptToken(disp, definitional || hasQuoteDelimiters(rawTok)) {
			return
		}
		cur := bySub[sub]
		var why string
		if canImproveConceptWhy(cur, gloss, asciiOnly, definitional) {
			why = cleanGloss(gloss)
		}
		cur.Subject = sub
		if cur.Display == "" || (definitional && cur.Display == cur.Subject) {
			cur.Display = disp
		}
		if definitional {
			cur.Definitional = true
		}
		if why != "" && (cur.Why == "" || (definitional && !cur.Definitional) || len(why) > len(cur.Why)) {
			cur.Why = why
		}
		cur.Files = mergeUniqueStrings(cur.Files, touched, 3)
		bySub[sub] = cur
	}

	seenNonDef := map[string]bool{}
	for _, pm := range ctx.proseMsgs() {
		for i := range pm.sents {
			es := &pm.sents[i]
			if isConceptFillerExpSentence(es) {
				continue
			}
			extractDefinitionalConceptsFromSentence(es, addConcept)
			if seenNonDef[es.raw] {
				continue
			}
			seenNonDef[es.raw] = true

			minRunes := 25
			if es.unspaced {
				minRunes = 10
			}
			if es.runes < minRunes {
				continue
			}
			// Capture recurring compound technical/domain identifiers for cross-session promotion.
			for _, tok := range extractConceptCandidatesFromSentence(es) {
				addConcept(tok, es.raw, es.asciiOnly, false)
			}
		}
	}

	out := make([]rawConceptExp, 0, len(bySub))
	for _, c := range bySub {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subject < out[j].Subject })
	return out
}

func extractDefinitionalConceptsFromSentence(es *expSentence, addConcept func(rawTok, gloss string, asciiOnly, definitional bool)) {
	if es.scripts&expScriptASCII != 0 && containsAnySubstr(es.lowFold, []string{" is", "\tis", "\nis", "means", "refers", "represents", "tracks", "guards", "stores", "enforces"}) {
		experienceRegexEvals.Add(1)
		if match := reExpDefEN.FindStringSubmatch(es.raw); len(match) >= 3 && match[1] != "" {
			addConcept(match[1], es.raw, es.asciiOnly, true)
		}
	}
	if es.scripts&expScriptCyrillic != 0 && containsAnySubstr(es.raw, []string{"это", "означает", "отвечает", "хранит", "гарантирует"}) {
		experienceRegexEvals.Add(1)
		if match := reExpDefRU.FindStringSubmatch(es.raw); len(match) >= 3 && match[1] != "" {
			addConcept(match[1], es.raw, es.asciiOnly, true)
		}
	}
	if es.scripts&expScriptKana != 0 && strings.Contains(es.raw, "は") {
		experienceRegexEvals.Add(1)
		if match := reExpDefJA.FindStringSubmatch(es.raw); len(match) >= 3 {
			if tok := trimJapaneseParticle(firstNonEmptyStr(optSubmatch(match, 1), optSubmatch(match, 3))); tok != "" {
				addConcept(tok, es.raw, es.asciiOnly, true)
			}
		}
	}
	if es.scripts&expScriptHangul != 0 && containsAnySubstr(es.raw, []string{"란", "은", "는"}) {
		experienceRegexEvals.Add(1)
		if match := reExpDefKO.FindStringSubmatch(es.raw); len(match) >= 3 {
			if tok := trimKoreanParticle(firstNonEmptyStr(optSubmatch(match, 1), optSubmatch(match, 3))); tok != "" {
				addConcept(tok, es.raw, es.asciiOnly, true)
			}
		}
	}
	if es.scripts&expScriptHan != 0 {
		if containsAnySubstr(es.folded, []string{"指的是", "是指", "定义为", "定义是", "就是", "是一种", "是一个", "负责", "用来", "用于"}) {
			experienceRegexEvals.Add(1)
			if match := reExpDefZH.FindStringSubmatch(es.folded); len(match) >= 3 {
				addConcept(trimZHParticle(match[1]), es.raw, es.asciiOnly, true)
			}
		}
		if strings.Contains(es.folded, "是") {
			experienceRegexEvals.Add(1)
			if match := reExpDefZHStrict.FindStringSubmatch(es.folded); len(match) >= 3 {
				addConcept(trimZHParticle(match[1]), es.raw, es.asciiOnly, true)
			}
		}
	}
}

var reExpViewerNumberedLine = regexp.MustCompile(`^\s*\d+(?::\s|\s*→\s?|\|\s)`)

func findNearestFailureBefore(ms []model.Message, editIdx, window int) (int, string) {
	for j := editIdx - 1; j >= 0 && j >= editIdx-window; j-- {
		if !isFailureCandidateToolOutput(ms, j) {
			continue
		}
		txt := ms[j].Text
		if commandFailed(txt) || (!isPassingVerifyOutput(txt) && reExpReasonHit.MatchString(txt)) {
			if line := firstMeaningfulFailLine(txt, ""); line != "" {
				return j, line
			}
		}
	}
	return -1, ""
}

func isFailureCandidateToolOutput(ms []model.Message, j int) bool {
	if j < 0 || j >= len(ms) || ms[j].Role != roleToolOutput {
		return false
	}
	return !precededByViewerOrInspectionCmd(ms, j) && !looksLikeViewerToolOutput(ms[j].Text)
}

func precededByViewerOrInspectionCmd(ms []model.Message, j int) bool {
	steps := 0
	for k := j - 1; k >= 0 && steps < 4; k-- {
		steps++
		switch ms[k].Role {
		case roleToolOutput:
			continue
		case roleCommand:
			cmd := strings.TrimSpace(ms[k].Text)
			return cmd != "" && (ViewerCommand(cmd) || InspectionCommand(cmd))
		default:
			return false
		}
	}
	return false
}

func looksLikeViewerToolOutput(text string) bool {
	if text == "" {
		return false
	}
	numbered := 0
	checked := 0
	sawMeta := true
	for line := range strings.SplitSeq(text, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" {
			continue
		}
		if sawMeta {
			if strings.HasPrefix(tr, "Showing lines ") {
				return true
			}
			if !strings.HasPrefix(tr, "Created At:") && !strings.HasPrefix(tr, "Completed At:") {
				sawMeta = false
			}
		}
		if reExpViewerNumberedLine.MatchString(line) {
			numbered++
			if numbered >= 2 {
				return true
			}
		}
		checked++
		if checked >= 25 {
			break
		}
	}
	return false
}

var expStrongPivotMarkers = []string{
	"switching to ", "switch to ", "switched to ",
	"moved to ", "migrated to ", "replaced with ", "replaced by ",
	"перешли на ", "переключились на ", "заменили на ",
	"改用", "切换到", "改为", "->", "→",
}

func containsAnyFoldedMarker(foldedLower, raw string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(foldedLower, m) || strings.Contains(raw, m) {
			return true
		}
	}
	return false
}

func findNearestPivotProse(ms []model.Message, editIdx, back, fwd int, allowReasonOnly bool) (int, string) {
	start := max(0, editIdx-back)
	end := min(len(ms)-1, editIdx+fwd)
	for j := start; j <= end; j++ {
		if (ms[j].Role == "assistant" || ms[j].Role == "user") && !IsNonHumanArtifact(ms[j].Text) {
			txt := stripToolTelemetryLines(ms[j].Text)
			if strings.TrimSpace(txt) == "" {
				continue
			}
			scripts := expScriptMask(txt)
			folded := foldIfHan(txt, scripts)
			low := folded
			if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
				low = strings.ToLower(folded)
			}
			if containsAnyFoldedMarker(low, txt, expStrongPivotMarkers) {
				return j, txt
			}
			hit := false
			matchExpPivots(txt, folded, low, scripts, func(_ bool, _, _ string) bool {
				hit = true
				return false
			})
			// Reason tokens alone (e.g. "eviction", "timeout") can appear in domain prose
			// without a failure or pivot marker, so require a nearby failure when hit is false.
			if hit || (allowReasonOnly && reExpReasonHit.MatchString(folded)) {
				return j, txt
			}
		}
	}
	return -1, ""
}

type expSentence struct {
	raw        string
	folded     string
	lowFold    string
	nonASCII   int
	scripts    uint8
	unspaced   bool
	runes      int
	lowRunes   int
	asciiOnly  bool
	nextInLine bool
}

type expProseMsg struct {
	idx        int
	scriptMask uint8
	sents      []expSentence
}

func makeExpSentence(raw string, nextInLine bool) expSentence {
	nonASCII := firstNonASCII(raw)
	asciiOnly := nonASCII < 0
	scripts := expScriptMaskAt(raw, nonASCII)
	folded := foldIfHan(raw, scripts)
	lowFold := folded
	if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
		lowFold = strings.ToLower(folded)
	}
	var runes, lowRunes int
	var unspaced bool
	if asciiOnly {
		runes = len(raw)
		lowRunes = len(lowFold)
	} else {
		runes = utf8.RuneCountInString(raw)
		lowRunes = utf8.RuneCountInString(lowFold)
		unspaced = hasUnspacedScriptAt(raw, nonASCII)
	}
	return expSentence{
		raw:        raw,
		folded:     folded,
		lowFold:    lowFold,
		nonASCII:   nonASCII,
		scripts:    scripts,
		unspaced:   unspaced,
		runes:      runes,
		lowRunes:   lowRunes,
		asciiOnly:  asciiOnly,
		nextInLine: nextInLine,
	}
}

type expSessionCtx struct {
	ms           []model.Message
	tech         map[string]bool
	techBuilt    bool
	verifyStates []uint8
	prose        []expProseMsg
	proseBuilt   bool
}

func newExpSessionCtx(ms []model.Message) *expSessionCtx {
	return &expSessionCtx{ms: ms}
}

func (c *expSessionCtx) proseMsgs() []expProseMsg {
	if c.proseBuilt {
		return c.prose
	}
	c.proseBuilt = true
	for idx, m := range c.ms {
		if (m.Role != "user" && m.Role != "assistant") || IsNonHumanArtifact(m.Text) {
			continue
		}
		var pm expProseMsg
		pm.idx = idx
		for _, line := range nonCodeLines(m.Text) {
			lineSents := splitExpSentences(line)
			for si, raw := range lineSents {
				es := makeExpSentence(raw, si+1 < len(lineSents))
				pm.scriptMask |= es.scripts
				pm.sents = append(pm.sents, es)
			}
		}
		if len(pm.sents) > 0 {
			c.prose = append(c.prose, pm)
		}
	}
	return c.prose
}

func (c *expSessionCtx) hasSessionTech(sub string) bool {
	if !c.techBuilt {
		c.tech = collectSessionTechTokens(c.ms)
		c.techBuilt = true
	}
	return c.tech[sub]
}

func (c *expSessionCtx) hasPassingVerifyNear(fromIdx, window int) bool {
	if len(c.ms) == 0 {
		return false
	}
	end := min(len(c.ms)-1, fromIdx+window)
	start := max(0, fromIdx)
	if start > end {
		return false
	}
	if c.verifyStates == nil {
		c.verifyStates = make([]uint8, len(c.ms))
	}
	for j := start; j <= end; j++ {
		if c.ms[j].Role != roleToolOutput {
			continue
		}
		if c.verifyStates[j] == 0 {
			if isPassingVerifyOutput(c.ms[j].Text) {
				c.verifyStates[j] = 2
			} else {
				c.verifyStates[j] = 1
			}
		}
		if c.verifyStates[j] == 2 {
			return true
		}
	}
	return false
}

func isPassingVerifyOutput(txt string) bool {
	if txt == "" {
		return false
	}
	scripts := expScriptMask(txt)
	if scripts&(expScriptASCII|expScriptCyrillic|expScriptHan|expScriptKana|expScriptHangul) == 0 {
		return false
	}
	folded := foldIfHan(txt, scripts)
	var low string
	if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
		low = strings.ToLower(folded)
	}
	matchedTrigger := (scripts&expScriptASCII != 0 && containsAnySubstr(low, []string{"passed", "ok", "failed", "success", "succeeded"})) ||
		(scripts&expScriptCyrillic != 0 && containsAnySubstr(low, []string{"прошли", "успешно"})) ||
		(scripts&expScriptHan != 0 && containsAnySubstr(folded, []string{"通过", "成功"})) ||
		(scripts&expScriptKana != 0 && containsAnySubstr(txt, []string{"パス", "通った"})) ||
		(scripts&expScriptHangul != 0 && containsAnySubstr(txt, []string{"통과", "성공"}))
	if !matchedTrigger || commandFailed(txt) {
		return false
	}
	experienceRegexEvals.Add(1)
	return reExpSuccess.MatchString(folded)
}

func scoreEditReversalCandidate(tok, failFoldLow, pivotFoldLow string) int {
	return scoreEditReversalCandidateTokens(tok, extractWholeExpTokens(failFoldLow), extractWholeExpTokens(pivotFoldLow))
}

func scoreEditReversalCandidateTokens(tok string, failTokens, pivotTokens map[string]bool) int {
	sc := 0
	low := strings.ToLower(cjkfold.String(tok))
	if pivotTokens[low] {
		sc += 12
	}
	if failTokens[low] {
		sc += 10
	}
	if strings.ContainsAny(tok, ":./") {
		sc += 8
	}
	if strings.ContainsAny(tok, "_-") {
		sc += 6
	}
	if hasCamelTransition(tok) || hasMixedOrUpper(tok) {
		sc += 5
	}
	if hasAnyDigit(tok) {
		sc += 3
	}
	if !strings.ContainsAny(tok, ":./_-") && !hasMixedOrUpper(tok) && !hasAnyDigit(tok) && utf8.RuneCountInString(tok) <= 4 {
		sc -= 5
	}
	return sc
}

func extractPivotReplacementCands(sent string) []string {
	var cands []string
	add := func(cand string) {
		clean := cleanExpToken(cand)
		if clean == "" {
			return
		}
		if isPivotCandidateToken(clean, hasQuoteDelimiters(cand)) {
			cands = append(cands, clean)
		}
	}
	scripts := expScriptMask(sent)
	folded := foldIfHan(sent, scripts)
	low := folded
	if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
		low = strings.ToLower(folded)
	}
	matchExpPivots(sent, folded, low, scripts, func(_ bool, _, repl string) bool {
		if repl != "" {
			add(repl)
		}
		return true
	})
	for _, marker := range append(append([]string(nil), expStrongPivotMarkers...), "используем ") {
		if idx := strings.Index(low, marker); idx >= 0 {
			add(extractFirstTechToken(folded[idx+len(marker):]))
		}
	}
	if idx := strings.Index(low, "instead of "); idx >= 0 {
		add(extractFirstTechToken(folded[:idx]))
	}
	return cands
}

func collectPivotReplacements(pivotText string) map[string]bool {
	out := map[string]bool{}
	if pivotText == "" {
		return out
	}
	for _, sent := range splitExpSentences(pivotText) {
		for _, cand := range extractPivotReplacementCands(sent) {
			out[strings.ToLower(cjkfold.String(cand))] = true
		}
	}
	return out
}

func pickRemovedIdentifierFromEdit(candidates []string, hasPriorEdit bool, failLine, pivotText string) (disp, repl, why string) {
	failFoldLow := strings.ToLower(cjkfold.String(failLine))
	pivotFoldLow := strings.ToLower(cjkfold.String(pivotText))
	failTokens := extractWholeExpTokens(failFoldLow)
	pivotTokens := extractWholeExpTokens(pivotFoldLow)
	replTargets := collectPivotReplacements(pivotText)

	// Prefer the highest-scoring candidate explicitly named in the nearby failure or causal pivot prose,
	// excluding explicit replacement targets unless confirmed in failure output.
	bestScore := -1 << 30
	for _, c := range candidates {
		lowC := strings.ToLower(cjkfold.String(c))
		if replTargets[lowC] && !failTokens[lowC] {
			continue
		}
		if !failTokens[lowC] && !pivotTokens[lowC] {
			continue
		}
		sc := scoreEditReversalCandidateTokens(c, failTokens, pivotTokens)
		if sc > bestScore {
			bestScore = sc
			disp = c
		}
	}
	// A switch can name only the replacement after a failed edit.
	if disp == "" && hasPriorEdit && len(candidates) == 1 && failLine != "" && len(replTargets) == 1 {
		if !replTargets[strings.ToLower(cjkfold.String(candidates[0]))] {
			disp = candidates[0]
		}
	}
	if disp == "" {
		return "", "", ""
	}

	// Extract replacement target if assistant/user named one across EN/RU/ZH/JA/KO or arrows.
	lowDisp := strings.ToLower(cjkfold.String(disp))
	pivotMentionsDisp := pivotTokens[lowDisp]
	carried := !pivotMentionsDisp
	for _, sent := range splitExpSentences(pivotText) {
		folded := cjkfold.String(sent)
		low := strings.ToLower(folded)
		mentionsDisp := hasWholeTokenIn(low, lowDisp)
		if mentionsDisp {
			carried = true
		}
		if repl == "" && carried {
			hasOtherExplicitOld := false
			scripts := expScriptMask(sent)
			matchExpPivots(sent, folded, low, scripts, func(_ bool, oldTok, _ string) bool {
				cleanOld := cleanExpToken(oldTok)
				if cleanOld != "" && !strings.EqualFold(cleanOld, disp) {
					hasOtherExplicitOld = true
				}
				return !hasOtherExplicitOld
			})
			if !hasOtherExplicitOld {
				for _, cand := range extractPivotReplacementCands(sent) {
					if !strings.EqualFold(cand, disp) {
						repl = cand
						break
					}
				}
			}
		}
		if why == "" && (mentionsDisp || (carried && reExpReasonHit.MatchString(folded))) {
			why = sent
		}
		if mentionsDisp {
			continue
		}
		if pivotMentionsDisp {
			carried = false
		}
	}
	if why == "" {
		why = failLine
	}
	return disp, repl, why
}

func extractFirstTechToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// First check explicit whitespace-delimited fields (fast path for spaced prose).
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，。；;、()（）", r)
	})
	for _, raw := range fields {
		tok := cleanExpToken(raw)
		if isPivotCandidateToken(tok, hasQuoteDelimiters(raw)) {
			return tok
		}
	}
	return ""
}

// MatchExperience filters and ranks items relevant to q using whole-token
// matching (avoiding substring false positives such as "bull" -> "bullmq"),
// cross-script Traditional/Simplified folding, and optional file-scoped recall.
func MatchExperience(items []ExperienceItem, q ExperienceQuery) []ExperienceItem {
	if len(items) == 0 {
		return nil
	}
	foldedText := cjkfold.String(q.Text)
	foldedAdded := cjkfold.String(q.AddedText)
	textTokens := extractWholeExpTokens(foldedText)
	addedTokens := extractWholeExpTokens(foldedAdded)
	queryFiles := collectQueryFiles(q.FilePath, q.FilePaths)
	excludeShort := ""
	if q.ExcludeID != "" {
		excludeShort = experienceShortID(q.ExcludeID)
	}

	type scored struct {
		item  ExperienceItem
		score int
	}
	var hits []scored
	for _, it := range items {
		if q.ExcludeID != "" && (it.SessionID == q.ExcludeID || (it.ShortID != "" && it.ShortID == excludeShort)) {
			continue
		}
		inText := matchesSubjectTokens(it.Subject, foldedText, textTokens)
		inAdded := matchesSubjectTokens(it.Subject, foldedAdded, addedTokens)
		fileMatch := itemMatchesAnyQueryFile(it.Files, queryFiles)
		pureFileMatch := q.AllowFileMatch && fileMatch && (it.Kind == ExperienceAbandoned || it.Kind == ExperienceSettled)
		if !inText && !inAdded && !pureFileMatch {
			continue
		}
		var sc int
		if !inText && !inAdded && pureFileMatch {
			if it.Kind == ExperienceSettled {
				sc = 28 + it.Sessions
			} else {
				sc = 35 + it.Sessions
			}
		} else {
			sc = 20 + it.Sessions
			switch it.Kind {
			case ExperienceAbandoned:
				sc = 50 + it.Sessions
				if inAdded && fileMatch {
					sc += 50
				} else if inAdded || fileMatch {
					sc += 25
				}
			case ExperienceSettled:
				sc = 35 + it.Sessions
				if inAdded && fileMatch {
					sc += 35
				} else if inAdded || fileMatch {
					sc += 20
				}
			case ExperienceConcept:
				if fileMatch {
					sc += 20
				}
			default:
				if fileMatch {
					sc += 20
				}
			}
		}
		hits = append(hits, scored{item: it, score: sc})
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if !hits[i].item.Updated.Equal(hits[j].item.Updated) {
			return hits[i].item.Updated.After(hits[j].item.Updated)
		}
		return hits[i].item.Subject < hits[j].item.Subject
	})

	limit := q.Limit
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]ExperienceItem, len(hits))
	for i := range hits {
		out[i] = hits[i].item
	}
	return out
}

// FormatExperienceCard renders one compact single-line experience card capped
// cleanly within experienceCardMaxBytes with session provenance preserved.
func FormatExperienceCard(it ExperienceItem) string {
	disp := firstNonEmptyStr(it.Display, it.Subject)
	var header string
	switch it.Kind {
	case ExperienceAbandoned:
		if it.Replacement != "" {
			header = "[experience] abandoned " + disp + " -> " + it.Replacement + ": "
		} else {
			header = "[experience] abandoned " + disp + ": "
		}
	case ExperienceSettled:
		header = "[experience] settled " + disp + ": "
	case ExperienceConcept:
		fallthrough
	default:
		if len(it.Files) > 0 {
			header = "[experience] concept " + disp + " (" + filepath.Base(it.Files[0]) + "): "
		} else {
			header = "[experience] concept " + disp + ": "
		}
	}
	prov := ""
	if it.ShortID != "" {
		prov = " (deja:" + it.ShortID + ")"
	}
	why := strings.TrimSpace(it.Why)
	budget := max(experienceCardMaxBytes-len(header)-len(prov), 16)
	if len(why) > budget {
		why = clipBytesEllipsis(why, budget)
	}
	return header + why + prov
}

func clipBytesEllipsis(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return ""
	}
	target := maxBytes - 3
	for len(s) > target {
		_, sz := utf8.DecodeLastRuneInString(s)
		if sz <= 0 {
			break
		}
		s = s[:len(s)-sz]
	}
	return strings.TrimRight(s, " ,;:-") + "..."
}

func matchesSubjectTokens(sub, rawText string, tokSet map[string]bool) bool {
	if sub == "" || rawText == "" {
		return false
	}
	subFold := strings.ToLower(cjkfold.String(sub))
	if tokSet[subFold] {
		return true
	}
	// Scripts without inter-word spacing (CJK) match by folded rune-aligned containment.
	if hasUnspacedScript(subFold) && utf8.RuneCountInString(subFold) >= 2 &&
		strings.Contains(strings.ToLower(cjkfold.String(rawText)), subFold) {
		return true
	}
	return false
}

func isExpIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '@' || r == '/' || r == ':'
}

func extractWholeExpTokens(s string) map[string]bool {
	out := map[string]bool{}
	if s == "" {
		return out
	}
	runes := []rune(foldIfHan(s, expScriptMask(s)))
	n := len(runes)
	for i := 0; i < n; {
		if !isExpIdentRune(runes[i]) {
			i++
			continue
		}
		startUnspaced := cjkfold.Unspaced(runes[i])
		j := i + 1
		for j < n && isExpIdentRune(runes[j]) && cjkfold.Unspaced(runes[j]) == startUnspaced {
			j++
		}
		rawTok := string(runes[i:j])
		i = j
		// CLI flags like --lock must never match code identifiers like lock/rwlock.
		if strings.HasPrefix(rawTok, "-") {
			continue
		}
		cleaned := strings.Trim(rawTok, ".-_/:")
		if cleaned == "" {
			continue
		}
		lowClean := strings.ToLower(cleaned)
		out[lowClean] = true
		addExpandedWholeExpTokens(rawTok, lowClean, out)
		addDottedWholeTokens(lowClean, out)
	}
	return out
}

func addExpandedWholeExpTokens(rawTok, lowClean string, out map[string]bool) {
	if strings.Contains(lowClean, "::") {
		parts := strings.Split(lowClean, "::")
		for pi := range parts {
			for pj := pi + 2; pj <= len(parts); pj++ {
				if seg := strings.Join(parts[pi:pj], "::"); seg != "" {
					out[seg] = true
				}
			}
		}
	}
	// Split qualified namespace/scoped tokens (std::sync::RwLock or @scope/pkg)
	// and domain-qualified module/import paths (github.com/org/pkg/v5,
	// gopkg.in/yaml.v3) without exploding filesystem path directory stems
	// (internal/index/foo.go).
	switch {
	case strings.Contains(lowClean, "::"):
		for _, part := range strings.FieldsFunc(lowClean, func(r rune) bool { return r == ':' }) {
			part = strings.Trim(part, ".-_")
			if len(part) >= 2 {
				out[part] = true
			}
		}
	case strings.HasPrefix(lowClean, "@") && strings.Count(lowClean, "/") == 1:
		for part := range strings.SplitSeq(lowClean, "/") {
			part = strings.Trim(part, ".-_")
			if len(part) >= 2 {
				out[part] = true
			}
		}
	case !strings.HasPrefix(rawTok, "/") && !strings.HasPrefix(rawTok, "."):
		addModulePathWholeTokens(lowClean, out)
	}
}

func addModulePathWholeTokens(lowClean string, out map[string]bool) {
	modPath := strings.TrimPrefix(lowClean, "https://")
	modPath = strings.TrimPrefix(modPath, "http://")
	if firstSeg, rest, ok := strings.Cut(modPath, "/"); ok && isDomainHostSegment(firstSeg) {
		for seg := range strings.SplitSeq(rest, "/") {
			if at := strings.IndexByte(seg, '@'); at > 0 {
				seg = seg[:at]
			}
			seg = strings.Trim(seg, ".-_")
			if seg == "" {
				continue
			}
			stem, bareMajor := trimModuleMajorSuffix(seg)
			if bareMajor {
				continue
			}
			if len(seg) >= 2 {
				out[seg] = true
			}
			if len(stem) >= 2 {
				out[stem] = true
			}
		}
		return
	}
	if !strings.Contains(lowClean, "/") {
		if at := strings.IndexByte(lowClean, '@'); at > 0 {
			base := strings.Trim(lowClean[:at], ".-_:")
			if len(base) >= 2 {
				out[base] = true
			}
		}
	}
}

func addDottedWholeTokens(lowClean string, out map[string]bool) {
	if strings.Contains(lowClean, "/") || !strings.Contains(lowClean, ".") {
		return
	}
	dotIdx := strings.LastIndexByte(lowClean, '.')
	if dotIdx <= 0 || isLikelyFileExtension(lowClean[dotIdx+1:]) {
		return
	}
	parts := strings.Split(lowClean, ".")
	for pi := range parts {
		for pj := pi + 2; pj <= len(parts); pj++ {
			if seg := strings.Join(parts[pi:pj], "."); seg != "" {
				out[seg] = true
			}
		}
		part := strings.Trim(parts[pi], ".-_:/")
		if len(part) >= 2 {
			out[part] = true
		}
	}
}

func isDomainHostSegment(seg string) bool {
	dot := strings.LastIndexByte(seg, '.')
	if dot <= 0 || dot >= len(seg)-1 {
		return false
	}
	tld := seg[dot+1:]
	if len(tld) < 2 || isLikelyFileExtension(tld) {
		return false
	}
	for i := range len(tld) {
		if tld[i] < 'a' || tld[i] > 'z' {
			return false
		}
	}
	return true
}

func isModuleMajorVersionSeg(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	for i := 1; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return true
}

func trimModuleMajorSuffix(seg string) (stem string, isBareMajor bool) {
	if isModuleMajorVersionSeg(seg) {
		return "", true
	}
	if dot := strings.LastIndexByte(seg, '.'); dot > 0 && dot < len(seg)-1 {
		if isModuleMajorVersionSeg(seg[dot+1:]) {
			return strings.Trim(seg[:dot], ".-_"), false
		}
	}
	return "", false
}

func isLikelyFileExtension(ext string) bool {
	switch ext {
	case "go", "rs", "py", "ts", "tsx", "js", "jsx", "mjs", "cjs",
		"rb", "java", "kt", "swift", "c", "cc", "cpp", "h", "hpp",
		"cs", "php", "sql", "sh", "zsh", "bash", "md", "txt", "log",
		"json", "yaml", "yml", "toml", "xml", "html", "css", "scss",
		"lock", "sum", "mod":
		return true
	}
	return false
}

func hasWholeTokenIn(lowerText, lowerTok string) bool {
	return extractWholeExpTokens(lowerText)[lowerTok]
}

func extractCodeIdentifiers(code string) []string {
	var out []string
	seen := map[string]bool{}
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := cur.String()
		cur.Reset()
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	for _, r := range code {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func isHostWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}

func isLowerHostByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-'
}

func stripDomainHostPrefixes(s string) string {
	if !strings.Contains(s, "/") || !strings.Contains(s, ".") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if i > 0 && isHostWordByte(s[i-1]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		rest := s[i:]
		if len(rest) >= 8 && strings.EqualFold(rest[:8], "https://") {
			i += 8
			continue
		}
		if len(rest) >= 7 && strings.EqualFold(rest[:7], "http://") {
			i += 7
			continue
		}
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			seg := rest[:slash]
			validHost := !strings.Contains(seg, "_")
			for k := 0; k < len(seg) && validHost; k++ {
				if !isLowerHostByte(seg[k]) {
					validHost = false
				}
			}
			if validHost && isDomainHostSegment(seg) && slash+1 < len(rest) && isHostWordByte(rest[slash+1]) {
				i += slash + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func stripEditComments(code string) string {
	var b strings.Builder
	b.Grow(len(code))
	for line := range strings.SplitSeq(code, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "//") || strings.HasPrefix(tr, "/*") || strings.HasPrefix(tr, "* ") || tr == "*" || strings.HasPrefix(tr, "*/") {
			continue
		}
		if strings.HasPrefix(tr, "#") && !strings.HasPrefix(tr, "#[") && !strings.HasPrefix(tr, "#include") && !strings.HasPrefix(tr, "#define") && !strings.HasPrefix(tr, "#pragma") {
			continue
		}
		if idx := strings.Index(line, "//"); idx >= 0 && (idx == 0 || line[idx-1] != ':') {
			line = line[:idx]
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

func extractEditCodeIdentifiers(code string) []string {
	return extractCodeIdentifiers(stripDomainHostPrefixes(stripEditComments(code)))
}

func isExpASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func expQuoteSpanSpec(s string, i int) (openLen int, closeStr string, maxRunes int, ok bool) {
	switch s[i] {
	case '`':
		return 1, "`", 64, true
	case '"':
		return 1, `"`, 48, true
	case '\'':
		if i > 0 && i+1 < len(s) && isExpASCIIAlnum(s[i-1]) && isExpASCIIAlnum(s[i+1]) {
			return 0, "", 0, false
		}
		return 1, "'", 48, true
	}
	r, rLen := utf8.DecodeRuneInString(s[i:])
	switch r {
	case '«':
		return rLen, "»", 48, true
	case '「':
		return rLen, "」", 48, true
	case '『':
		return rLen, "』", 48, true
	case '【':
		return rLen, "】", 48, true
	}
	return 0, "", 0, false
}

func forEachQuotedSpan(s string, maxSpans int, fn func(string)) {
	emitted := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 && b != '`' && b != '"' && b != '\'' {
			i++
			continue
		}
		openLen, closeStr, maxRunes, ok := expQuoteSpanSpec(s, i)
		if !ok {
			if b < 0x80 {
				i++
			} else {
				_, w := utf8.DecodeRuneInString(s[i:])
				i += w
			}
			continue
		}
		start := i + openLen
		j := start
		runes := 0
		matched := false
		for j < len(s) {
			if s[j] == '\n' {
				break
			}
			if strings.HasPrefix(s[j:], closeStr) {
				if runes >= 2 {
					inner := strings.TrimSpace(s[start:j])
					if inner != "" && !strings.ContainsAny(inner, " \t") {
						fn(inner)
						emitted++
						if maxSpans > 0 && emitted >= maxSpans {
							return
						}
					}
				}
				i = j + len(closeStr)
				matched = true
				break
			}
			runes++
			if runes > maxRunes {
				break
			}
			_, w := utf8.DecodeRuneInString(s[j:])
			j += w
		}
		if !matched {
			i += openLen
		}
	}
}

func extractConceptCandidates(sent string) []string {
	es := makeExpSentence(sent, false)
	return extractConceptCandidatesFromSentence(&es)
}

const (
	expASCIIConceptTriggers = "_ABCDEFGHIJKLMNOPQRSTUVWXYZ`\"'"
	expASCIIWhitespace      = " \t\n\v\f\r"
)

func appendQuotedConceptCandidates(s string, add func(string)) {
	forEachQuotedSpan(s, 0, func(inner string) {
		tok := cleanExpToken(inner)
		if isCompoundConceptToken(tok, true) {
			add(tok)
		}
	})
}

func extractASCIIConceptCandidates(s string, firstHit int) []string {
	var out []string
	seen := map[string]bool{}
	add := func(tok string) {
		sub := normalizeExpSubject(tok)
		if sub != "" && !seen[sub] {
			seen[sub] = true
			out = append(out, tok)
		}
	}

	// 1. Explicitly delimited tokens (`foo`, "BarBaz") anywhere in sentence.
	if strings.ContainsAny(s[firstHit:], "`\"'") {
		appendQuotedConceptCandidates(s, add)
	}

	// 2. Jump directly between ASCII trigger characters without per-word iterator overhead.
	seenRaw := map[string]bool{}
	for pos, hit := 0, firstHit; pos < len(s); {
		wordStart := pos
		if ws := strings.LastIndexAny(s[pos:hit], expASCIIWhitespace); ws >= 0 {
			wordStart = pos + ws + 1
		}
		wordEnd := len(s)
		if ws := strings.IndexAny(s[hit+1:], expASCIIWhitespace); ws >= 0 {
			wordEnd = hit + 1 + ws
		}
		raw := s[wordStart:wordEnd]
		if !seenRaw[raw] {
			seenRaw[raw] = true
			quoted := strings.ContainsAny(raw, "`\"'")
			tok := cleanExpToken(raw)
			if tok != "" && isCompoundConceptToken(tok, quoted) {
				add(tok)
			}
		}
		pos = wordEnd + 1
		if pos >= len(s) {
			break
		}
		rel := strings.IndexAny(s[pos:], expASCIIConceptTriggers)
		if rel < 0 {
			break
		}
		hit = pos + rel
	}
	return out
}

func extractConceptCandidatesFromSentence(es *expSentence) []string {
	if es.asciiOnly {
		firstHit := strings.IndexAny(es.raw, expASCIIConceptTriggers)
		if firstHit < 0 {
			return nil
		}
		return extractASCIIConceptCandidates(es.raw, firstHit)
	}

	var out []string
	seen := map[string]bool{}
	add := func(tok string) {
		sub := normalizeExpSubject(tok)
		if sub != "" && !seen[sub] {
			seen[sub] = true
			out = append(out, tok)
		}
	}

	// 1. Explicitly delimited tokens (`foo`, 「分片鎖」, etc.) anywhere in sentence, even unspaced.
	if hasExpQuoteCharAt(es.raw, false) {
		appendQuotedConceptCandidates(es.raw, add)
	}

	// 2. Spaced fields and ASCII/mixed compound identifiers (snake_case, CamelCase).
	seenRaw := map[string]bool{}
	for raw := range strings.FieldsSeq(es.raw) {
		if seenRaw[raw] {
			continue
		}
		seenRaw[raw] = true
		quoted := hasQuoteDelimiters(raw)
		tok := cleanExpToken(raw)
		if tok != "" && isCompoundConceptToken(tok, quoted) {
			add(tok)
		}
		// Split mixed CJK+ASCII tokens without whitespace (e.g. "TokenBucketの...").
		if hasUnspacedScript(raw) {
			var cur strings.Builder
			for _, r := range raw {
				if !cjkfold.Unspaced(r) && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
					cur.WriteRune(r)
				} else if cur.Len() > 0 {
					part := cleanExpToken(cur.String())
					cur.Reset()
					if isCompoundConceptToken(part, false) {
						add(part)
					}
				}
			}
			if cur.Len() > 0 {
				part := cleanExpToken(cur.String())
				if isCompoundConceptToken(part, false) {
					add(part)
				}
			}
		}
	}

	// 3. Unspaced CJK domain compounds: technical n-grams + contiguous Han/Katakana content runs.
	if es.unspaced {
		for _, comp := range query.CJKTechnicalCompounds(es.raw) {
			if isCompoundConceptToken(comp, false) {
				add(comp)
			}
		}
		for _, run := range extractUnspacedCJKContentRuns(es.raw) {
			if isCompoundConceptToken(run, false) {
				add(run)
			}
		}
	}
	return out
}

// zhRunBoundary are the Han runes a content run is cut at: particles and
// pronouns that never sit inside a term. The run used to be cut at every rune
// of the function class, and half of that class is the inside of a word as
// often as not — 对 in 对话, 会 in 会话, 由 in 路由, 并 in 并发, 则 in 规则 — so
// 对话记录 came out as 话记录 and was kept as a concept. 在 and 就 stay out for
// the same reason: 在线, 存在, 就绪.
var zhRunBoundary = map[rune]bool{
	'的': true, '了': true, '吗': true, '呢': true, '吧': true, '啊': true,
	'呀': true, '嘛': true, '是': true, '我': true, '你': true, '他': true,
	'她': true, '它': true, '们': true, '这': true, '那': true, '么': true,
	'什': true, '哪': true, '怎': true, '把': true, '被': true, '让': true,
	'和': true, '与': true, '或': true, '也': true, '都': true, '很': true,
	// 个 and 些 sit inside 个人 and 有些, but in speech they are the tail of
	// 这个, 那个, 一些: left in, 那个问题 came out as 个问题.
	'个': true, '些': true,
}

func extractUnspacedCJKContentRuns(sent string) []string {
	var out []string
	var buf []rune
	flush := func() {
		n := len(buf)
		if n >= 3 && n <= 8 {
			s := string(buf)
			if folded := cjkfold.String(s); !query.CJKFunctionBigram(folded) && !zhFramingSubject(folded) {
				out = append(out, s)
			}
		}
		buf = buf[:0]
	}
	for _, r := range sent {
		if unicode.In(r, unicode.Han, unicode.Katakana) || r == 'ー' || r == 'ｰ' {
			if unicode.Is(unicode.Han, r) && zhRunBoundary[cjkfold.Rune(r)] {
				flush()
				continue
			}
			buf = append(buf, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func isEditReversalIdentifier(tok string) bool {
	if !isPivotCandidateToken(tok, false) {
		return false
	}
	low := strings.ToLower(tok)
	switch low {
	case "if", "else", "elif", "for", "while", "loop", "break", "continue",
		"return", "yield", "defer", "go", "func", "fn", "def", "class",
		"struct", "enum", "trait", "impl", "interface", "type", "var", "let",
		"const", "pub", "mut", "ref", "static", "extern", "async", "await",
		"import", "from", "export", "package", "module", "crate", "self",
		"this", "super", "true", "false", "null", "none", "nil", "void",
		"try", "catch", "finally", "raise", "throw", "throws", "except",
		"with", "as", "in", "is", "not", "and", "or", "match", "switch",
		"case", "default", "new", "delete", "typeof", "sizeof", "range",
		"select", "chan", "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "float", "float32",
		"float64", "str", "string", "bool", "byte", "rune", "char",
		"placeholder", "todo", "fixme", "xxx", "stub", "dummy",
		"add", "get", "set", "put", "run", "len", "cap", "err", "out",
		"msg", "key", "val", "idx", "buf", "min", "max", "now", "old",
		"raw", "sub", "tok", "txt", "res", "req", "opt", "cfg", "dir",
		"cmd", "arg", "args", "log", "fmt", "time", "read", "write",
		"open", "close", "copy", "make", "append", "remove", "update",
		"create", "check", "build", "parse", "print", "split", "join",
		"trim", "sort", "find", "list", "show", "load", "save", "send",
		"call", "stop", "start", "wait", "skip", "drop", "keep", "move",
		"repair":
		return false
	}
	return true
}

func isPivotCandidateToken(tok string, quoted bool) bool {
	if tok == "" || strings.HasPrefix(tok, "-") || strings.Contains(tok, "://") {
		return false
	}
	if strings.Contains(tok, ":") && !strings.Contains(tok, "::") {
		return false
	}
	if strings.Count(tok, "/") > 1 || (strings.Contains(tok, "/") && !strings.HasPrefix(tok, "@")) {
		return false
	}
	runes := utf8.RuneCountInString(tok)
	if hasUnspacedScript(tok) {
		if runes < 2 || runes > 32 {
			return false
		}
		folded := cjkfold.String(tok)
		if query.CJKFunctionBigram(folded) || isAllHiragana(folded) {
			return false
		}
		return true
	}
	if runes < 3 || runes > 48 {
		return false
	}
	// Reject pure integers, versions, measurements, or hex hashes.
	if isDigitsOrHex(tok) || isNumericOrVersionToken(tok) || reMeasurementToken.MatchString(tok) {
		return false
	}
	if isUnquotedHyphenatedGerund(tok, quoted) {
		return false
	}
	low := strings.ToLower(tok)
	if expSyntaxStopwords[low] || query.IsStopWord(low) {
		return false
	}
	if !quoted && !strings.ContainsAny(tok, "_-.@:") && !hasMixedOrUpper(tok) && !hasAnyDigit(tok) && runes < 4 {
		return false
	}
	return true
}

func isUnquotedHyphenatedGerund(tok string, quoted bool) bool {
	if quoted || !strings.Contains(tok, "-") {
		return false
	}
	parts := strings.Split(tok, "-")
	if len(parts) < 2 {
		return false
	}
	for pi, p := range parts {
		if p == "" {
			return false
		}
		for ci := range len(p) {
			b := p[ci]
			if b >= 'a' && b <= 'z' {
				continue
			}
			if pi == 0 && ci == 0 && b >= 'A' && b <= 'Z' {
				continue
			}
			return false
		}
	}
	last := strings.ToLower(parts[len(parts)-1])
	if len(last) < 6 || !strings.HasSuffix(last, "ing") {
		return false
	}
	switch last {
	case "string", "spring", "keyring":
		return false
	}
	first := strings.ToLower(parts[0])
	switch first {
	case "go", "py", "python", "js", "ts", "rs", "rust", "rb", "ruby",
		"java", "commons", "apache", "spring", "aws", "gcp", "azure",
		"otel", "opentelemetry", "eslint", "babel", "vite", "rollup",
		"webpack", "postcss", "remark", "rehype", "shadcn", "radix":
		return false
	}
	return true
}

func isUnquotedPlainProseWord(tok string, quoted bool) bool {
	if quoted || tok == "" || hasUnspacedScript(tok) {
		return false
	}
	if strings.ContainsAny(tok, "_-.@:/") || hasMixedOrUpper(tok) || hasAnyDigit(tok) {
		return false
	}
	return true
}

func isValidConceptToken(tok string, quoted bool) bool {
	if !isPivotCandidateToken(tok, quoted) {
		return false
	}
	low := strings.ToLower(tok)
	if strings.HasPrefix(low, "test_") || strings.HasSuffix(low, "_test") || strings.HasPrefix(low, "mock_") {
		return false
	}
	return isCompoundConceptToken(tok, quoted)
}

func isCompoundConceptToken(tok string, quoted bool) bool {
	low := strings.ToLower(tok)
	if strings.HasPrefix(low, "test_") || strings.HasPrefix(low, "mock_") {
		return false
	}
	if hasUnspacedScript(tok) {
		runes := utf8.RuneCountInString(tok)
		folded := cjkfold.String(tok)
		if query.CJKFunctionBigram(folded) || isAllHiragana(folded) {
			return false
		}
		if quoted {
			return runes >= 2
		}
		// An unquoted Han token that opens on a particle or a measure word was
		// cut out of a phrase, whichever path cut it: "5 个问题里" splits on
		// its space into 个问题里, which no content-run rule ever saw.
		if first, _ := utf8.DecodeRuneInString(folded); zhRunBoundary[first] || zhFramingSubject(folded) {
			return false
		}
		// Allow unquoted recurring Han/Katakana compounds >= 3 runes (not bare Hangul prose words).
		hasHanOrKata := false
		for _, r := range tok {
			if unicode.In(r, unicode.Han, unicode.Katakana) || r == 'ー' || r == 'ｰ' {
				hasHanOrKata = true
				break
			}
		}
		return hasHanOrKata && runes >= 3 && runes <= 8
	}
	if idx := strings.IndexByte(tok, '_'); idx > 0 && idx < len(tok)-1 {
		return !expSyntaxStopwords[low] && !query.IsStopWord(low)
	}
	if strings.IndexByte(tok, '-') > 0 {
		return quoted
	}
	if hasCamelTransition(tok) {
		return !expSyntaxStopwords[low] && !query.IsStopWord(low)
	}
	return false
}

func normalizeExpSubject(raw string) string {
	tok := cleanExpToken(raw)
	if tok == "" {
		return ""
	}
	if firstNonASCII(tok) >= 0 {
		tok = cjkfold.String(tok)
	}
	return strings.ToLower(tok)
}

func cleanExpToken(raw string) string {
	s := strings.TrimSpace(raw)
	for len(s) > 0 {
		trimmed := strings.Trim(s, "`\"'«»「」『』【】()[]{}.,;:!?。，、；：！？")
		if trimmed == s {
			break
		}
		s = trimmed
	}
	return s
}

func hasQuoteDelimiters(raw string) bool {
	if raw == "" {
		return false
	}
	return strings.ContainsAny(raw, "`\"'«»「」『』【】")
}

func hasMixedOrUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

func hasAnyDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func hasCamelTransition(s string) bool {
	seenLower := false
	for _, r := range s {
		if unicode.IsLower(r) {
			seenLower = true
		} else if unicode.IsUpper(r) && seenLower {
			return true
		}
	}
	return false
}

func hasUnspacedScriptAt(s string, nonASCIIIdx int) bool {
	if nonASCIIIdx < 0 {
		return false
	}
	for i := nonASCIIIdx; i < len(s); {
		if s[i] < 0x80 {
			next := firstNonASCII(s[i:])
			if next < 0 {
				return false
			}
			i += next
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if cjkfold.Unspaced(r) {
			return true
		}
		i += size
	}
	return false
}

func hasUnspacedScript(s string) bool {
	return hasUnspacedScriptAt(s, firstNonASCII(s))
}

func isAllHiragana(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.Is(unicode.Hiragana, r) {
			return false
		}
	}
	return true
}

func isDigitsOrHex(s string) bool {
	digits := 0
	hexes := 0
	total := 0
	for _, r := range s {
		total++
		if unicode.IsDigit(r) {
			digits++
		}
		if unicode.IsDigit(r) || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			hexes++
		}
	}
	return digits == total || (total >= 7 && hexes == total)
}

func isNumericOrVersionToken(s string) bool {
	if s == "" {
		return false
	}
	if (s[0] == 'v' || s[0] == 'V') && len(s) > 1 {
		s = s[1:]
	}
	hasDigit := false
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			hasDigit = true
		case r == '.' || r == '_' || r == '-' || r == '%':
		default:
			return false
		}
	}
	return hasDigit
}

func isProjectSelfSubject(project, sub string) bool {
	if project == "" || sub == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(strings.TrimRight(project, "/\\")))
	if base == "" || base == "." || base == "/" {
		return false
	}
	subLow := strings.ToLower(sub)
	if subLow == base {
		return true
	}
	if len(subLow) >= 3 && !strings.ContainsAny(subLow, "-_./:") {
		if strings.HasPrefix(base, subLow+"-") || strings.HasPrefix(base, subLow+"_") {
			return true
		}
	}
	return false
}

func isHexCommitPrefixToken(tok string) bool {
	if len(tok) < 7 {
		return false
	}
	hasDigit := false
	for i := range len(tok) {
		c := tok[i]
		isDigit := c >= '0' && c <= '9'
		isHexAlpha := (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isDigit && !isHexAlpha {
			return false
		}
		if isDigit {
			hasDigit = true
		}
	}
	return hasDigit
}

func stripLeadingListAndHash(s string) string {
	s = strings.TrimSpace(s)
	// Strip leading ordinal markers such as "3. " or "12) " without eating semver like "3.0.1".
	i := 0
	for i < len(s) && i < 3 && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		s = strings.TrimSpace(s[i+1:])
	}
	// Strip a leading short commit/session hex hash such as "a8c1d224f0 ".
	if sp := strings.IndexByte(s, ' '); sp > 0 {
		head := strings.TrimRight(s[:sp], ":,/")
		if isHexCommitPrefixToken(head) {
			s = strings.TrimSpace(s[sp+1:])
		}
	}
	return s
}

func cleanExpGloss(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "-•*> ")
	s = stripLeadingListAndHash(s)
	experienceGlossRedacts.Add(1)
	s, _ = redact.Text(s)
	s = redact.SafeForDisplay(s)
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > experienceWhyMaxRunes {
		s = strings.TrimRight(string(runes[:experienceWhyMaxRunes-3]), " ,;:-") + "..."
	}
	return strings.TrimSpace(s)
}

func isConceptFillerSentence(sent string) bool {
	es := makeExpSentence(strings.TrimSpace(sent), false)
	return isConceptFillerExpSentence(&es)
}

func isConceptFillerExpSentence(es *expSentence) bool {
	if es.lowFold == "" {
		return true
	}
	minRunes := 14
	if es.unspaced {
		minRunes = 8
	}
	if es.lowRunes < minRunes {
		return true
	}
	if es.scripts&expScriptASCII != 0 {
		for _, prefix := range []string{
			"sounds good", "looks good", "got it", "makes sense", "no problem", "thank you",
			"let's ", "let me ", "i will ", "i'll ", "done!", "done.", "everything passes", "all tests pass",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptCyrillic != 0 {
		for _, prefix := range []string{
			"давай ", "хорошо", "готово", "понял", "отлично", "супер", "сделаю", "сейчас проверю",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptHan != 0 {
		for _, prefix := range []string{
			"好的", "没问题", "明白了", "收到", "我看一下", "全部通过", "测试通过", "了解",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptKana != 0 {
		for _, prefix := range []string{
			"わかりました", "なるほど", "やってみます", "テスト通",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptHangul != 0 {
		for _, prefix := range []string{
			"알겠습니다", "좋아요", "해볼게요", "확인해", "완료",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	return false
}

func stripToolTelemetryLines(text string) string {
	return evidence.StripTelemetryFromText(text)
}

func nonCodeLines(text string) []string {
	var out []string
	inFence := false
	for line := range strings.SplitSeq(text, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "```") {
			inFence = !inFence
			continue
		}
		if inFence || tr == "" || strings.HasPrefix(tr, "|") {
			continue
		}
		cleaned := strings.TrimSpace(evidence.StripTelemetryFromLine(tr))
		if cleaned == "" {
			continue
		}
		out = append(out, cleaned)
	}
	return out
}

func splitExpSentences(line string) []string {
	nonASCII := firstNonASCII(line)
	delimChars := ".!;`。！？；"
	if nonASCII < 0 {
		if !strings.ContainsAny(line, ".!;") {
			if tail := strings.TrimSpace(line); tail != "" {
				return []string{tail}
			}
			return nil
		}
		delimChars = ".!;`"
	}

	var out []string
	inTick := false
	start := 0
	for i := 0; i < len(line); {
		if inTick {
			idx := strings.IndexByte(line[i:], '`')
			if idx < 0 {
				break
			}
			inTick = false
			i += idx + 1
			continue
		}
		idx := strings.IndexAny(line[i:], delimChars)
		if idx < 0 {
			break
		}
		pos := i + idx
		b := line[pos]
		if b == '`' {
			inTick = true
			i = pos + 1
			continue
		}
		if b < 0x80 {
			nextIdx := pos + 1
			if nextIdx == len(line) || line[nextIdx] == ' ' {
				if seg := strings.TrimSpace(line[start:nextIdx]); seg != "" {
					out = append(out, seg)
				}
				if nextIdx < len(line) && line[nextIdx] == ' ' {
					nextIdx++
				}
				start = nextIdx
			}
			i = nextIdx
			continue
		}
		_, sz := utf8.DecodeRuneInString(line[pos:])
		nextIdx := pos + sz
		if seg := strings.TrimSpace(line[start:nextIdx]); seg != "" {
			out = append(out, seg)
		}
		for nextIdx < len(line) && line[nextIdx] == ' ' {
			nextIdx++
		}
		start = nextIdx
		i = nextIdx
	}
	if tail := strings.TrimSpace(line[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

var (
	reExpFileLineComment = regexp.MustCompile(`^(?:[A-Za-z0-9_.\\/-]+:\d+(?::\d+)?|\d+):\s*(?://|/\*|#|\*|--)`)
	reExpGitOnelineLog   = regexp.MustCompile(`(?i)^[0-9a-f]{7,40}\s+(?:feat|fix|chore|docs|refactor|test|perf|ci|build|style|revert|merge|bump|wip|drop|add|update)\b`)
)

func isPassingTestOutputLine(tr string) bool {
	return strings.HasPrefix(tr, "✔") || strings.HasPrefix(tr, "✓") ||
		strings.HasPrefix(tr, "--- PASS:") || strings.HasPrefix(tr, "PASS:") ||
		tr == "PASS" || strings.HasPrefix(tr, "ok \t") || strings.HasPrefix(tr, "ok  ")
}

func isNonErrorOutputLine(tr string) bool {
	if isPassingTestOutputLine(tr) {
		return true
	}
	if strings.HasPrefix(tr, "--- FAIL:") || strings.HasPrefix(tr, "FAIL:") || strings.HasPrefix(tr, "FAIL\t") {
		return false
	}
	return looksLikeSource(tr) || reExpFileLineComment.MatchString(tr) || reExpGitOnelineLog.MatchString(tr)
}

func firstMeaningfulFailLine(out, subject string) string {
	var firstNonEmpty string
	for line := range strings.SplitSeq(out, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" {
			continue
		}
		tr, _ = redact.Text(tr)
		if isNonErrorOutputLine(tr) {
			continue
		}
		if firstNonEmpty == "" {
			firstNonEmpty = tr
		}
		low := strings.ToLower(tr)
		if (subject != "" && strings.Contains(low, subject)) || reExpReasonHit.MatchString(low) || strings.HasPrefix(low, "fail") || strings.HasPrefix(low, "--- fail:") || strings.Contains(low, "error") {
			return tr
		}
	}
	return firstNonEmpty
}

func cleanExpFilePath(project, raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p, _ = redact.Text(p)
	p = sources.CollapseWorktreePath(filepath.ToSlash(p))
	p = filepath.ToSlash(filepath.Clean(p))
	if project != "" {
		marker := "/" + strings.ToLower(filepath.Base(project)) + "/"
		low := strings.ToLower(p)
		if idx := strings.Index(low, marker); idx >= 0 {
			rel := strings.TrimLeft(p[idx+len(marker):], "/")
			if rel != "" {
				return rel
			}
		}
	}
	return p
}

func cleanProjectFiles(project string, files []string, maxFiles int) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range files {
		cp := cleanExpFilePath(project, f)
		if cp == "" || seen[cp] {
			continue
		}
		seen[cp] = true
		out = append(out, cp)
		if maxFiles > 0 && len(out) >= maxFiles {
			break
		}
	}
	return out
}

func itemMatchesFile(itemFiles []string, queryPath string) bool {
	qLow := strings.ToLower(filepath.ToSlash(filepath.Clean(queryPath)))
	for _, f := range itemFiles {
		fLow := strings.ToLower(filepath.ToSlash(filepath.Clean(f)))
		if fLow == "" {
			continue
		}
		if fLow == qLow || strings.HasSuffix(qLow, "/"+fLow) || strings.HasSuffix(fLow, "/"+qLow) {
			return true
		}
	}
	return false
}

func projectMatchesAny(metaProject, metaPath string, want []string) bool {
	for _, w := range want {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		if strings.EqualFold(metaProject, w) || strings.EqualFold(filepath.Base(metaProject), filepath.Base(w)) {
			return true
		}
		if metaPath != "" {
			d := projectDistance(metaProject, w)
			if d == 0 || (d == 1 && !isHomeOrContainerProject(metaProject)) {
				return true
			}
		}
	}
	return false
}

func isHomeOrContainerProject(metaProject string) bool {
	p := strings.TrimSpace(filepath.ToSlash(metaProject))
	p = strings.TrimPrefix(p, model.ImportedPrefix)
	p = strings.TrimPrefix(p, model.RepoOriginPrefix)
	p = strings.Trim(p, "/")
	if p == "" || RecapProjectIsHome(p) {
		return true
	}

	base := strings.ToLower(filepath.Base(p))
	switch base {
	case "users", "home", "root",
		"projects", "project",
		"goprojects", "go-projects",
		"repos", "repositories",
		"workspace", "workspaces",
		"work", "dev", "development",
		"code", "coding", "src", "source", "sources",
		"git", "github", "gitlab", "bitbucket",
		"desktop", "documents", "downloads", "tmp", "temp":
		return true
	}
	return false
}

func experienceShortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func mergeUniqueStrings(dst, src []string, limit int) []string {
	seen := make(map[string]bool, len(dst))
	for _, d := range dst {
		seen[d] = true
	}
	for _, s := range src {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		dst = append(dst, s)
		if limit > 0 && len(dst) >= limit {
			break
		}
	}
	return dst
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func optSubmatch(m []string, idx int) string {
	if idx >= 0 && idx < len(m) {
		return m[idx]
	}
	return ""
}

func toLowerSet(xs []string) map[string]bool {
	out := make(map[string]bool, len(xs))
	for _, x := range xs {
		out[strings.ToLower(x)] = true
	}
	return out
}

func clipExpUTF8Prefix(s string, maxBytes int) string {
	return utf8cut.Bytes(s, maxBytes)
}

func collectModulePathTechTokens(rawPkg string, out map[string]bool) {
	modPath := strings.ToLower(cleanExpToken(rawPkg))
	if modPath == "" {
		return
	}
	modPath = strings.TrimPrefix(modPath, "https://")
	modPath = strings.TrimPrefix(modPath, "http://")
	if firstSeg, rest, ok := strings.Cut(modPath, "/"); ok && isDomainHostSegment(firstSeg) {
		out[strings.Split(modPath, "@")[0]] = true
		for seg := range strings.SplitSeq(rest, "/") {
			if at := strings.IndexByte(seg, '@'); at > 0 {
				seg = seg[:at]
			}
			seg = strings.Trim(seg, ".-_")
			if seg == "" {
				continue
			}
			stem, bareMajor := trimModuleMajorSuffix(seg)
			if bareMajor {
				continue
			}
			if len(seg) >= 2 && !expSyntaxStopwords[seg] && !query.IsStopWord(seg) {
				out[seg] = true
			}
			if len(stem) >= 2 && !expSyntaxStopwords[stem] && !query.IsStopWord(stem) {
				out[stem] = true
			}
		}
		return
	}
	if strings.HasPrefix(modPath, "@") && strings.Count(modPath, "/") == 1 {
		basePkg := modPath
		if at := strings.LastIndexByte(basePkg, '@'); at > 0 {
			basePkg = basePkg[:at]
		}
		out[basePkg] = true
		if _, leaf, ok := strings.Cut(basePkg, "/"); ok && len(leaf) >= 2 {
			out[leaf] = true
		}
		return
	}
	if at := strings.IndexByte(modPath, '@'); at > 0 {
		modPath = strings.Trim(modPath[:at], ".-_:")
	}
	if len(modPath) >= 2 && !expSyntaxStopwords[modPath] && !query.IsStopWord(modPath) {
		out[modPath] = true
	}
}

func collectSessionTechTokens(ms []model.Message) map[string]bool {
	out := map[string]bool{}
	addTok := func(raw string) {
		clean := cleanExpToken(raw)
		if clean == "" {
			return
		}
		if sub := normalizeExpSubject(clean); sub != "" {
			out[sub] = true
		}
	}
	addQuotedTech := func(s string) {
		if !hasExpQuoteChar(s) {
			return
		}
		forEachQuotedSpan(s, 32, func(inner string) {
			clean := cleanExpToken(inner)
			low := strings.ToLower(clean)
			if clean == "" || expSyntaxStopwords[low] || query.IsStopWord(low) {
				return
			}
			addTok(clean)
			for tok := range extractWholeExpTokens(clean) {
				if !expSyntaxStopwords[tok] && !query.IsStopWord(tok) {
					out[tok] = true
				}
			}
		})
	}
	for _, m := range ms {
		txt := clipExpUTF8Prefix(m.Text, maxExpTechScanBytes)
		switch m.Role {
		case roleCommand, roleEdit:
			if m.Role == roleCommand {
				for _, seg := range splitShellChainSegments(txt) {
					if _, pkgs := parsePackageManagerCmd(seg); len(pkgs) > 0 {
						for _, p := range pkgs {
							addTok(p)
							collectModulePathTechTokens(p, out)
						}
					}
				}
			}
			for tok := range extractWholeExpTokens(txt) {
				if isTechnicalOutputToken(tok) {
					out[tok] = true
				}
			}
			for _, tok := range extractCodeIdentifiers(txt) {
				if isTechnicalOutputToken(tok) {
					addTok(tok)
				}
			}
			addQuotedTech(txt)
		case roleToolOutput:
			for tok := range extractWholeExpTokens(txt) {
				if isTechnicalOutputToken(tok) {
					out[tok] = true
				}
			}
			for _, tok := range extractCodeIdentifiers(txt) {
				if isTechnicalOutputToken(tok) {
					addTok(tok)
				}
			}
			addQuotedTech(txt)
		case "user", "assistant":
			if IsNonHumanArtifact(txt) {
				continue
			}
			addQuotedTech(txt)
		}
	}
	return out
}

func isTechnicalOutputToken(raw string) bool {
	tok := cleanExpToken(raw)
	if tok == "" || isUnquotedPlainProseWord(tok, false) {
		return false
	}
	low := strings.ToLower(tok)
	return !expSyntaxStopwords[low] && !query.IsStopWord(low)
}

type queryFileRef struct {
	norm     string
	hasSlash bool
}

func collectQueryFiles(primary string, extra []string) []queryFileRef {
	seen := map[string]bool{}
	var out []queryFileRef
	add := func(raw string) {
		norm := cleanExpFilePath("", raw)
		if norm == "" || norm == "." || norm == ".." {
			return
		}
		low := strings.ToLower(norm)
		if seen[low] || isGenericProjectManifest(low) {
			return
		}
		seen[low] = true
		out = append(out, queryFileRef{
			norm:     norm,
			hasSlash: strings.Contains(norm, "/"),
		})
	}
	if primary != "" {
		add(primary)
	}
	for _, p := range extra {
		add(p)
	}
	return out
}

func itemMatchesAnyQueryFile(itemFiles []string, refs []queryFileRef) bool {
	if len(itemFiles) == 0 || len(refs) == 0 {
		return false
	}
	for _, ref := range refs {
		if !ref.hasSlash && isGenericBareEntryFile(ref.norm) {
			qLow := strings.ToLower(filepath.ToSlash(filepath.Clean(ref.norm)))
			for _, f := range itemFiles {
				if strings.ToLower(filepath.ToSlash(filepath.Clean(f))) == qLow {
					return true
				}
			}
			continue
		}
		if itemMatchesFile(itemFiles, ref.norm) {
			return true
		}
	}
	return false
}

func isGenericProjectManifest(norm string) bool {
	base := strings.ToLower(filepath.Base(norm))
	switch base {
	case "go.mod", "go.sum", "go.work",
		"cargo.toml", "cargo.lock",
		"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb",
		"pyproject.toml", "requirements.txt", "poetry.lock", "uv.lock", "setup.py", "setup.cfg",
		"gemfile", "gemfile.lock", "composer.json", "composer.lock",
		"makefile", "dockerfile", "cmakelists.txt",
		"readme.md", "agents.md", "claude.md", "gemini.md", ".gitignore":
		return true
	}
	return false
}

func isGenericBareEntryFile(norm string) bool {
	base := strings.ToLower(filepath.Base(norm))
	switch base {
	case "main.go", "main.rs", "main.py", "main.ts", "main.js",
		"index.ts", "index.tsx", "index.js", "index.jsx",
		"lib.rs", "mod.rs", "__init__.py", "app.py", "app.ts",
		"utils.go", "helpers.go", "types.go", "config.go":
		return true
	}
	return false
}

func trimZHParticle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || hasQuoteDelimiters(s) {
		return s
	}
	for _, suf := range []string{"了", "的", "吧", "啊", "呢"} {
		if trimmed, ok := strings.CutSuffix(s, suf); ok {
			if utf8.RuneCountInString(trimmed) >= 2 {
				s = trimmed
			}
		}
	}
	switch s {
	case "这个", "那个", "这样", "那样", "这种", "那种", "它们", "他们", "这些", "那些":
		return ""
	}
	if zhFramingSubject(cjkfold.String(s)) {
		return ""
	}
	return s
}

// zhSubjectOpeners are what a clause opens with when it has no subject of its
// own: a pronoun, a modal, a hedge or a connective. The definition pattern takes
// the two to eight Han runes before 就是 / 是一个 / 用来 / 负责, and in speech
// those runes are as often 我们可以, 这其实, 你应该 or 不需要 as a term — and
// each was promoted to a concept and matched, by substring, every later prompt
// that said the same everyday words. Single runes stand only for the pronouns;
// 过, 还, 再 and 只 open real terms (过滤器, 还原, 再平衡, 只读).
var zhSubjectOpeners = []string{
	"我们", "你们", "他们", "她们", "咱们", "我", "你", "他", "她", "它", "这", "那",
	"其实", "应该", "可以", "可能", "需要", "不需要", "不用", "不要", "想要", "想知道",
	"就是", "所以", "但是", "如果", "因为", "然后", "而且", "一个", "一些", "有些",
	"什么", "怎么", "为什么", "是否", "已经", "现在", "刚才", "之前", "具体",
}

// zhSubjectClosers end a run that the pattern cut in the middle of an adverb
// phrase: 这其实就 is 这其实 plus the 就 of 就是.
var zhSubjectClosers = []string{"就", "也", "都", "还", "才", "又"}

// zhFramingSubject reports whether a Han subject is framing rather than a term:
// it opens with one of the openers, closes with one of the closers, or says
// how often (过一遍, 看一下).
func zhFramingSubject(s string) bool {
	for _, p := range zhSubjectOpeners {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	for _, c := range zhSubjectClosers {
		if strings.HasSuffix(s, c) {
			return true
		}
	}
	return strings.Contains(s, "一遍") || strings.Contains(s, "一下") || strings.Contains(s, "一次")
}

func trimJapaneseParticle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || hasQuoteDelimiters(s) {
		return s
	}
	runes := []rune(s)
	for len(runes) >= 3 && unicode.Is(unicode.Hiragana, runes[len(runes)-1]) {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

func trimKoreanParticle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || hasQuoteDelimiters(s) {
		return s
	}
	for _, suf := range []string{"에서", "으로", "을", "를", "은", "는"} {
		if prefix, ok := strings.CutSuffix(s, suf); ok {
			if prefix != "" && (!isPureHangul(prefix) || utf8.RuneCountInString(prefix) >= 2) {
				return prefix
			}
		}
	}
	for _, suf := range []string{"이", "가", "로", "와", "과", "의"} {
		if prefix, ok := strings.CutSuffix(s, suf); ok {
			if prefix != "" {
				last, _ := utf8.DecodeLastRuneInString(prefix)
				if !unicode.Is(unicode.Hangul, last) {
					return prefix
				}
			}
		}
	}
	return s
}

func isPureHangul(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.Is(unicode.Hangul, r) {
			return false
		}
	}
	return true
}

// reMeasurementToken matches number+unit tokens such as 120ms, 402k, or 1600B.
var reMeasurementToken = regexp.MustCompile(`(?i)^\d+(?:\.\d+)?(?:%|b|k|x|px|pt|em|rem|ms|us|ns|s|sec|secs|min|mins|h|hr|hrs|kb|mb|gb|tb|kib|mib|gib|fps|rpm|ops|qps|rps|hz|khz|mhz|ghz)$`)

// expSyntaxStopwords holds language-syntax and ultra-generic noise words
// excluded regardless of script/domain (no domain-specific noun blacklists).
var expSyntaxStopwords = map[string]bool{
	"byte": true, "bytes": true, "token": true, "tokens": true, "second": true, "seconds": true,
	"millisecond": true, "milliseconds": true, "minute": true, "minutes": true, "hour": true, "hours": true,
	"limit": true, "limits": true, "chunk": true, "chunks": true,
	"the": true, "and": true, "for": true, "with": true, "this": true, "that": true,
	"from": true, "into": true, "over": true, "under": true, "use": true, "using": true,
	"used": true, "instead": true, "when": true, "where": true, "what": true, "which": true,
	"code": true, "test": true, "tests": true, "file": true, "files": true, "error": true,
	"errors": true, "warn": true, "warning": true, "line": true, "lines": true,
	"function": true, "method": true, "struct": true, "class": true, "interface": true,
	"package": true, "module": true, "config": true, "result": true, "output": true,
	"input": true, "value": true, "values": true, "true": true, "false": true,
	"null": true, "none": true, "nil": true, "string": true, "bool": true, "err": true,
	"ctx": true, "req": true, "res": true, "main": true, "init": true, "todo": true,
	"fixme": true, "done": true, "pass": true, "fail": true, "failed": true, "passes": true,
	"sounds": true, "good": true, "okay": true, "sure": true, "fine": true, "please": true,
	"thanks": true, "test_helper": true, "stdout": true, "stderr": true,
	"worktree": true, "worktrees": true, "dead": true, "session": true, "sessions": true,
	"text": true, "branch": true, "branches": true, "commit": true, "commits": true,
	"agent": true, "agents": true, "repo": true, "repos": true, "path": true, "paths": true,
	"note": true, "notes": true, "item": true, "items": true, "word": true, "words": true,
	"step": true, "steps": true, "case": true, "cases": true, "task": true, "tasks": true,
	"tool": true, "tools": true, "log": true, "logs": true, "docs": true,
	"command": true, "commands": true, "stats": true,
	"check": true, "checks": true, "repair": true, "repairs": true,
	"name": true, "names": true, "conclusion": true, "conclusions": true,
	"record": true, "records": true, "index": true, "indexes": true, "indices": true,
	"nothing": true, "everything": true, "something": true, "anything": true,
	"empty": true, "full": true, "status": true, "summary": true, "summaries": true,
	"title": true, "titles": true, "body": true, "header": true, "headers": true,
	"footer": true, "format": true, "formats": true, "schema": true, "field": true,
	"fields": true, "column": true, "columns": true, "entry": true, "entries": true,
	"data": true, "info": true, "meta": true, "metadata": true, "detail": true,
	"details": true, "option": true, "options": true, "setting": true, "settings": true,
	"param": true, "params": true, "default": true, "defaults": true, "total": true,
	"count": true, "size": true, "version": true, "mode": true, "kind": true,
	"type": true, "types": true, "list": true, "lists": true,
	"next": true, "previous": true, "other": true, "same": true, "different": true,
	"every": true, "each": true, "either": true, "neither": true, "both": true,
	"all": true, "any": true, "some": true, "most": true, "many": true,
	"few": true, "more": true, "less": true, "only": true, "first": true, "last": true,
	"another": true, "several": true, "various": true, "certain": true, "entire": true,
	"whole": true, "single": true, "multiple": true, "earlier": true, "older": true,
	"newer": true, "stale": true, "unused": true, "extra": true, "redundant": true, "duplicate": true,
	"internal": true,
	"давай":    true, "хорошо": true, "ладно": true, "тест": true, "тесты": true,
	"файл": true, "файлы": true, "ошибка": true, "ошибки": true, "результат": true,
	"код": true, "метод": true, "класс": true, "строка": true, "значение": true,
	"далее": true, "дальше": true, "проверим": true, "сделаем": true, "можно": true,
	"нужно": true, "просто": true, "будет": true, "было": true, "это": true,
	"сессия": true, "сессии": true, "ветка": true, "ветки": true, "текст": true,
	"задача": true, "задачи": true, "шаг": true, "шаги": true, "путь": true, "логи": true,
}
