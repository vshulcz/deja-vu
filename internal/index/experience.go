package index

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/policy"
)

const (
	experienceSidecarFile = "experience.gob"
	// 18 streams the sessions as records after a header (experience_sidecar_io.go)
	// so a scoped query retains only its own projects (#6861).
	experienceSidecarVersion = 18
	experienceWhyMaxRunes    = 140
	experienceCardMaxBytes   = 220
	maxExpSessionMessages    = 1600
	expHeadMessages          = 200
	expTailMessages          = 1400
	maxExpTechScanBytes      = 4096

	// experienceHookScope is part of the hook stamp because the hook keeps
	// the items it already picked for a set of project names. Those picked
	// under the old basename rule can hold another project's concepts
	// (#2333), and an upgrade must not serve them. Bump it whenever the rule
	// that picks a session's project changes.
	experienceHookScope = 2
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
	SessionKeys []string       `json:"-"`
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
	return experienceStamp(dir, true)
}

// ExperienceStoreStamp returns the same stat-based cache stamp as
// ExperienceHookStamp without the experience sidecar, so callers can detect
// whether the underlying store changed while mining ran.
// Returns "" when manifest.gob is absent.
func ExperienceStoreStamp(dir string) string {
	return experienceStamp(dir, false)
}

func experienceStamp(dir string, includeSidecar bool) string {
	if dir == "" {
		dir = DefaultDir()
	}
	mExists, mSize, mMod := statSidecar(filepath.Join(dir, "manifest.gob"))
	if !mExists {
		return ""
	}
	var sSize, sMod int64
	sfi, sErr := statSessionsFile(dir)
	sExists := sErr == nil
	if sExists {
		sSize, sMod = sfi.Size(), sfi.ModTime().UnixNano()
	}
	rExists, rSize, rMod := statSidecar(filepath.Join(dir, "records.bin"))
	gtExists, gtSize, gtMod := statSidecar(tombstonePath())
	mtExists, mtSize, mtMod := statSidecar(tombstoneMirrorPath(dir))
	if !includeSidecar {
		return fmt.Sprintf(
			"scope%d|v%d|m:%d@%d|s:%t:%d@%d|r:%t:%d@%d|gt:%t:%d@%d|mt:%t:%d@%d",
			experienceHookScope, experienceSidecarVersion,
			mSize, mMod,
			sExists, sSize, sMod,
			rExists, rSize, rMod,
			gtExists, gtSize, gtMod,
			mtExists, mtSize, mtMod,
		)
	}
	scExists, scSize, scMod := statSidecar(filepath.Join(dir, experienceSidecarFile))
	return fmt.Sprintf(
		"scope%d|v%d|m:%d@%d|s:%t:%d@%d|r:%t:%d@%d|sc:%t:%d@%d|gt:%t:%d@%d|mt:%t:%d@%d",
		experienceHookScope, experienceSidecarVersion,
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
	byProj, capped, err := projectExperienceByProject(dir, projects, persist, maxDirty, time.Time{}, nil)
	if err != nil {
		return nil, false, err
	}
	var out []ExperienceItem
	projKeys := make([]string, 0, len(byProj))
	for k := range byProj {
		projKeys = append(projKeys, k)
	}
	sort.Strings(projKeys)
	for _, pk := range projKeys {
		out = append(out, byProj[pk]...)
	}
	sortExperienceItems(out)
	return out, capped, nil
}

// ProjectExperienceByProjectSince mines all eligible sessions for projects in a
// single unbounded read-only pass, filtering sessions by cutoff and keep before
// merging each project's experience items.
func ProjectExperienceByProjectSince(dir string, projects []string, cutoff time.Time, keep func(SessionMeta) bool) (map[string][]ExperienceItem, error) {
	byProj, _, err := projectExperienceByProject(dir, projects, false, 0, cutoff, keep)
	return byProj, err
}

func projectExperienceByProject(dir string, projects []string, persist bool, maxDirty int, cutoff time.Time, keep func(SessionMeta) bool) (map[string][]ExperienceItem, bool, error) {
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
		if !cutoff.IsZero() && meta.Updated.Before(cutoff) {
			continue
		}
		if keep != nil && !keep(meta) {
			continue
		}
		if len(projects) > 0 && !projectMatchesAny(meta.Project, meta.Path, projects) {
			continue
		}
		projKey := strings.ToLower(strings.TrimSpace(meta.Project))
		byProject[projKey] = append(byProject[projKey], sessionExpRecord{meta: meta, cache: entry})
	}

	out := make(map[string][]ExperienceItem, len(byProject))
	for pk, recs := range byProject {
		sort.Slice(recs, func(i, j int) bool {
			return sessionChronologyLess(recs[i].meta, recs[j].meta)
		})
		items := mergeProjectExperience(recs)
		sortExperienceItems(items)
		out[pk] = items
	}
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

type expAbandonedState struct {
	item        ExperienceItem
	abandonedAt int
	count       int
	superseded  bool
	seenSess    map[string]bool
}

type expConceptAgg struct {
	display      string
	why          string
	definitional bool
	files        []string
	sessionID    string
	project      string
	updated      time.Time
	sessions     map[string]bool
}

func collectExpConcepts(recs []sessionExpRecord, abandonedBySub map[string]*expAbandonedState) map[string]*expConceptAgg {
	conceptsBySub := map[string]*expConceptAgg{}
	for idx, rec := range recs {
		for _, con := range rec.cache.Concepts {
			if st, wasAb := abandonedBySub[con.Subject]; wasAb && idx <= st.abandonedAt && !con.Definitional {
				continue
			}
			agg, exists := conceptsBySub[con.Subject]
			if !exists {
				agg = &expConceptAgg{sessions: map[string]bool{}}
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
	return conceptsBySub
}

func sortedTrueKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k, ok := range m {
		if ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func mergeProjectExperience(recs []sessionExpRecord) []ExperienceItem {
	abandonedBySub := map[string]*expAbandonedState{}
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
				st = &expAbandonedState{seenSess: map[string]bool{}}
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

	conceptsBySub := collectExpConcepts(recs, abandonedBySub)

	var out []ExperienceItem
	activeAbandoned := map[string]bool{}
	for _, st := range abandonedBySub {
		if st.superseded {
			continue
		}
		st.item.SessionKeys = sortedTrueKeys(st.seenSess)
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
