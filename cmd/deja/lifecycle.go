package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const (
	lifecycleRejected   = model.LifecycleRejected
	lifecycleSuperseded = model.LifecycleSuperseded
	lifecycleStale      = model.LifecycleStale
)

func notesFileStamp(path string) string {
	if path == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	stamp := strconv.FormatInt(fi.Size(), 10) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	if d := time.Since(fi.ModTime()); d >= -10*time.Second && d <= 10*time.Second && fi.Size() <= 1<<20 {
		if raw, readErr := os.ReadFile(path); readErr == nil {
			sum := sha256.Sum256(raw)
			stamp += ":" + hex.EncodeToString(sum[:])
		}
	}
	return stamp
}

func notesCacheStamp() string {
	personal := sources.NotesFile()
	return personal + ":" + notesFileStamp(personal)
}

var (
	personalNotesMemoMu    sync.Mutex
	personalNotesMemoStamp string
	personalNotesMemo      []model.Session
)

func clearPersonalNotesMemo() {
	personalNotesMemoMu.Lock()
	personalNotesMemoStamp = ""
	personalNotesMemo = nil
	personalNotesMemoMu.Unlock()
}

func clonePersonalNotes(ss []model.Session) []model.Session {
	if ss == nil {
		return nil
	}
	out := make([]model.Session, len(ss))
	for i, s := range ss {
		s.Messages = slices.Clone(s.Messages)
		out[i] = s
	}
	return out
}

func cachedPersonalNotes() []model.Session {
	if vault.IsLocked("") {
		clearPersonalNotesMemo()
		return nil
	}
	stamp := notesCacheStamp()
	personalNotesMemoMu.Lock()
	if personalNotesMemoStamp == stamp && personalNotesMemo != nil {
		out := clonePersonalNotes(personalNotesMemo)
		personalNotesMemoMu.Unlock()
		return out
	}
	personalNotesMemoMu.Unlock()

	notes, err := sources.ParseNotesFile(sources.NotesFile())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			clearPersonalNotesMemo()
			return nil
		}
		notes = []model.Session{}
	}
	personalNotesMemoMu.Lock()
	personalNotesMemoStamp = stamp
	personalNotesMemo = clonePersonalNotes(notes)
	personalNotesMemoMu.Unlock()
	return clonePersonalNotes(notes)
}

// lifecycleResolver resolves the effective decision lifecycle directly from
// the session's own indexed lifecycle fields.
type lifecycleResolver struct {
	dir    string
	byKey  map[string]index.SessionMeta
	loaded bool
}

func newLifecycleResolver(dir string) *lifecycleResolver {
	return &lifecycleResolver{dir: dir}
}

func (r *lifecycleResolver) load() {
	if r.loaded || r.dir == "" {
		return
	}
	r.loaded = true
	pol := policy.Load()
	metas, err := index.AllMetaShared(r.dir)
	if err != nil {
		return
	}
	for _, m := range metas {
		if m.Lifecycle == "" || !metaVisible(pol, "", m) {
			continue
		}
		if r.byKey == nil {
			r.byKey = make(map[string]index.SessionMeta)
		}
		r.byKey[m.Key()] = m
		if m.OrigID != "" {
			r.byKey[model.SessionKey(m.Harness, m.OrigID)] = m
		}
	}
}

func (r *lifecycleResolver) resolve(s model.Session) (state, note, at string, ok bool) {
	if s.Lifecycle != "" {
		return s.Lifecycle, s.LifecycleNote, s.LifecycleAt, true
	}
	r.load()
	if m, found := r.byKey[s.Key()]; found && m.Lifecycle != "" {
		return m.Lifecycle, m.LifecycleNote, m.LifecycleAt, true
	}
	if s.OrigID != "" {
		if m, found := r.byKey[s.OrigKey()]; found && m.Lifecycle != "" {
			return m.Lifecycle, m.LifecycleNote, m.LifecycleAt, true
		}
	}
	return "", "", "", false
}

// attachLifecycles marks hits whose decision was later rejected, superseded or
// left to go stale.
//
// deja recorded this already: `deja promote <id> --state rejected` writes the
// state and the correction, and prints that the note "now outranks the raw
// transcript in recall". Measured, it did not — the correction only surfaced
// when its own wording matched the query, so asking about a reverted decision
// returned the transcript that made it, reading like current truth. The state
// belongs to the session; ranking was never going to carry it.
func attachLifecycles(dir string, hits []search.Hit) {
	if len(hits) == 0 {
		return
	}
	// An empty local table is not "nothing to attach": a note that arrived by
	// sync carries its state in the index, because the states themselves live
	// in the other machine's notes.jsonl and never travel (#975).
	r := newLifecycleResolver(dir)
	for i := range hits {
		h := &hits[i]
		state, note, at, ok := r.resolve(h.Session)
		if !ok || state == "" {
			continue
		}
		h.Lifecycle, h.LifecycleNote, h.LifecycleAt = state, note, at
	}
}

// lifecycleLine is what a reader — human or model — is told about a hit whose
// decision did not hold. The wording says what happened rather than naming the
// state, because "superseded" means nothing to someone who has not read our
// docs, and the model has to act on it without asking.
func lifecycleLine(h search.Hit) string {
	if h.Lifecycle == "" || h.Lifecycle == model.LifecycleAccepted {
		return ""
	}
	var b strings.Builder
	switch h.Lifecycle {
	case "rejected":
		b.WriteString("[this was tried and rejected")
	case "superseded":
		b.WriteString("[a later decision replaced this")
	case "stale":
		b.WriteString("[marked stale — may no longer hold")
	default:
		b.WriteString("[" + recallListingLine(h.Lifecycle))
	}
	if h.LifecycleAt != "" {
		fmt.Fprintf(&b, ", %s", h.LifecycleAt)
	}
	b.WriteString("]")
	if h.LifecycleNote != "" {
		// The note is free text the writer chose, and it travels between
		// machines with the session. On its own line above the snippets, a
		// note spanning several lines prints a "2. [claude] …" header and a
		// "- …" snippet that no session in the store produced — the forgery
		// #1080 fixed for imported project names, here on the note channel.
		b.WriteString(" " + search.SafeNote(recallListingLine(h.LifecycleNote)))
	}
	return b.String()
}

// demoteRejected moves the attempts a person marked rejected below the ones
// they did not, and drops the "earlier attempt" label from a hit whose newer
// rival is one of them.
//
// rejected is the strongest statement someone can make about a piece of their
// own history, and it used to move nothing: the wrong answer stayed first
// while the decision that replaced it was labelled as superseded *by* the
// rejected one, so an agent reading top-down got the wrong answer with a
// recommendation attached (#684).
//
// Only rejected demotes. superseded and stale say "this was true once", which
// is still the best record of how the current answer was reached; rejected
// says "this did not work".
func demoteRejected(hits []search.Hit) int {
	var rejected []search.Hit
	for _, h := range hits {
		if h.Lifecycle == lifecycleRejected {
			rejected = append(rejected, h)
		}
	}
	if len(rejected) == 0 {
		return 0
	}
	for i := range hits {
		h := &hits[i]
		if h.Superseded == "" || h.Lifecycle == lifecycleRejected {
			continue
		}
		// The label carries a date, not an identity, so the rival is the
		// rejected hit in the same project stamped that day.
		for _, r := range rejected {
			if r.Session.Project == h.Session.Project && r.Session.Updated.Local().Format("2006-01-02") == h.Superseded {
				h.Superseded = ""
				break
			}
		}
	}
	before := make([]string, len(hits))
	for i, h := range hits {
		before[i] = h.Session.Key()
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].Lifecycle != lifecycleRejected && hits[j].Lifecycle == lifecycleRejected
	})
	moved := 0
	for i, h := range hits {
		if before[i] != h.Session.Key() {
			moved++
		}
	}
	return moved
}

// demotedNote is the line that says the order was changed, and by whom.
//
// Read top-down, an older session above a newer one with no explanation is
// what a broken ranking looks like; the reason sat four lines further down,
// attached to the result that moved (#694). deja narrates the other times it
// changes what it returns — word forms, ignored terms, the trust policy — and
// a reordering the reader themselves caused is the same kind of fact.
func demotedNote(hits []search.Hit, moved int) string {
	if moved == 0 {
		return ""
	}
	seen := map[string]bool{}
	n, elsewhere := 0, 0
	for _, h := range hits {
		if h.Lifecycle != lifecycleRejected {
			continue
		}
		key := h.Session.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		n++
		// "you marked" is wrong for a decision another machine took back: the
		// state travelled with the note, the judgement was not this reader's
		// (#975).
		if h.Session.IsImported() {
			elsewhere++
		}
	}
	// Reordering the whole result set and then paging it can leave a page with
	// no rejected hit on it; "0 sessions you marked rejected" is not a fact
	// worth spending a line on.
	if n == 0 {
		return ""
	}
	if elsewhere == n {
		return fmt.Sprintf("%d session%s marked rejected on the machine %s came from %s below the rest", n, pluralS(n), theyOrIt(n), verbWere2(n))
	}
	return fmt.Sprintf("%d session%s you marked rejected %s below the rest", n, pluralS(n), verbWere2(n))
}

func verbWere2(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// theyOrIt keeps the sentence about other machines readable for one and many.
func theyOrIt(n int) string {
	if n == 1 {
		return "it"
	}
	return "they"
}

// attachBlameLifecycles is attachLifecycles for blame, which carries its own
// hit type: blame answers "who decided this", and it answered with the
// accepted line of a decision that had been taken back (#1017).
func attachBlameLifecycles(dir string, hits []search.BlameHit, target search.BlameTarget) {
	if len(hits) == 0 {
		return
	}
	r := newLifecycleResolver(dir)
	for i := range hits {
		h := &hits[i]
		state, note, at, ok := r.resolve(h.Session)
		if !ok {
			continue
		}
		// Accepted too, since #2514. This started as a warning about a decision
		// that had been taken back, and the result was a tool that spoke up
		// about a decision no longer standing and stayed silent about the one
		// that does — on a file whose whole history is that decision, the row
		// carrying the answer read as the oldest and least relevant.
		//
		// Scope an accepted note on a raw session to the file being blamed: a
		// marathon session that touched a hundred files and promoted one note
		// about the repository description otherwise claims that note as the
		// standing decision of every file it touched (#3451).
		if state == model.LifecycleAccepted && note != "" && target.FullPath != "" && !mentionsFile(target.FullPath, note) {
			continue
		}
		h.Lifecycle, h.LifecycleNote, h.LifecycleAt = state, note, at
	}
}

func isExpSubjectByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func experienceSubjectMatchesQuery(qLow string, tokens []string, subject string) bool {
	sub := strings.ToLower(strings.TrimSpace(subject))
	if len(sub) < 3 {
		return false
	}
	for _, t := range tokens {
		if len(t) >= 3 && strings.EqualFold(t, sub) {
			return true
		}
	}
	for off := 0; off < len(qLow); {
		idx := strings.Index(qLow[off:], sub)
		if idx < 0 {
			break
		}
		start := off + idx
		end := start + len(sub)
		leftOK := start == 0 || !isExpSubjectByte(qLow[start-1])
		rightOK := end == len(qLow) || !isExpSubjectByte(qLow[end])
		if leftOK && rightOK {
			return true
		}
		off = start + 1
	}
	return false
}

func textMentionsExperienceSubject(text, subject string) bool {
	if text == "" {
		return false
	}
	return experienceSubjectMatchesQuery(strings.ToLower(text), query.Tokens(text), subject)
}

func hitMentionsExperienceSubject(h search.Hit, subject string) bool {
	if textMentionsExperienceSubject(h.Session.Title, subject) {
		return true
	}
	for _, sn := range h.Snippets {
		if textMentionsExperienceSubject(sn, subject) {
			return true
		}
	}
	for _, m := range h.Session.Messages {
		if textMentionsExperienceSubject(m.Text, subject) {
			return true
		}
	}
	for _, p := range h.Session.Touched {
		if textMentionsExperienceSubject(p, subject) || textMentionsExperienceSubject(filepath.Base(p), subject) {
			return true
		}
	}
	return false
}

// applyExperienceSupersession annotates and stably demotes hits whose queried
// subject was later abandoned in a newer session of the same project. It does
// not change demoted counts reserved for user-marked rejections.
func collectProjectSupersessionItems(dir, qLow string, tokens, projs []string, hits []search.Hit) map[string][]index.ExperienceItem {
	byProj := make(map[string][]index.ExperienceItem, len(projs))
	for _, proj := range projs {
		items, _, err := index.ProjectExperienceBounded(dir, []string{proj}, false, 12)
		if err != nil {
			continue
		}
		pk := strings.ToLower(proj)
		for _, it := range items {
			if it.Kind != index.ExperienceAbandoned || it.Updated.IsZero() || isUnanchoredSingleSessionAbandoned(it) {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(it.Project), proj) {
				continue
			}
			matched := experienceSubjectMatchesQuery(qLow, tokens, it.Subject)
			if !matched && strings.TrimSpace(it.Replacement) != "" {
				if experienceSubjectMatchesQuery(qLow, tokens, it.Replacement) {
					matched = true
				} else {
					for _, h := range hits {
						if strings.EqualFold(strings.TrimSpace(h.Session.Project), proj) && hitMentionsExperienceSubject(h, it.Subject) {
							matched = true
							break
						}
					}
				}
			}
			if !matched {
				continue
			}
			byProj[pk] = append(byProj[pk], it)
		}
		if list := byProj[pk]; len(list) > 1 {
			sort.SliceStable(list, func(i, j int) bool {
				return list[i].Updated.After(list[j].Updated)
			})
		}
	}
	return byProj
}

func matchSupersedingExperience(h search.Hit, items []index.ExperienceItem) (index.ExperienceItem, bool) {
	for j := range items {
		it := items[j]
		if !it.Updated.After(h.Session.Updated.Add(time.Minute)) {
			continue
		}
		if h.Session.ID == it.SessionID || slices.Contains(it.SessionKeys, h.Session.Key()) {
			continue
		}
		if !hitMentionsExperienceSubject(h, it.Subject) {
			continue
		}
		return it, true
	}
	return index.ExperienceItem{}, false
}

func applyExperienceSupersession(dir, q string, hits []search.Hit) {
	if len(hits) == 0 || strings.TrimSpace(q) == "" {
		return
	}
	tokens := query.Tokens(q)
	qLow := strings.ToLower(q)
	if len(tokens) == 0 && len(strings.TrimSpace(qLow)) < 3 {
		return
	}
	var projs []string
	seenProj := map[string]bool{}
	for _, h := range hits {
		p := strings.TrimSpace(h.Session.Project)
		if p == "" {
			continue
		}
		pk := strings.ToLower(p)
		if seenProj[pk] {
			continue
		}
		seenProj[pk] = true
		projs = append(projs, p)
		if len(projs) == 4 {
			break
		}
	}
	if len(projs) == 0 {
		return
	}
	byProj := collectProjectSupersessionItems(dir, qLow, tokens, projs, hits)
	if len(byProj) == 0 {
		return
	}
	pivoted := make([]bool, len(hits))
	anyPivoted := false
	for i := range hits {
		h := &hits[i]
		if h.Lifecycle != "" {
			continue
		}
		items := byProj[strings.ToLower(strings.TrimSpace(h.Session.Project))]
		if len(items) == 0 {
			continue
		}
		it, ok := matchSupersedingExperience(*h, items)
		if !ok {
			continue
		}
		h.Lifecycle = lifecycleSuperseded
		h.LifecycleAt = it.Updated.Local().Format("2006-01-02")
		label := it.Display
		if label == "" {
			label = it.Subject
		}
		note := "replaced " + label
		if it.Replacement != "" {
			note += " with " + it.Replacement
		}
		if it.Why != "" {
			note += " — " + it.Why
		}
		if it.ShortID != "" {
			note += " (deja:" + it.ShortID + ")"
		}
		h.LifecycleNote = note
		pivoted[i] = true
		anyPivoted = true
	}
	if !anyPivoted {
		return
	}
	type markedHit struct {
		hit     search.Hit
		pivoted bool
	}
	for i := 0; i < len(hits); {
		rej := hits[i].Lifecycle == lifecycleRejected
		strict := hits[i].Strict
		j := i + 1
		for j < len(hits) && (hits[j].Lifecycle == lifecycleRejected) == rej && hits[j].Strict == strict {
			j++
		}
		if j-i > 1 {
			marks := make([]markedHit, j-i)
			hasPiv, hasClean := false, false
			for k := i; k < j; k++ {
				marks[k-i] = markedHit{hit: hits[k], pivoted: pivoted[k]}
				if pivoted[k] {
					hasPiv = true
				} else {
					hasClean = true
				}
			}
			if hasPiv && hasClean {
				sort.SliceStable(marks, func(a, b int) bool {
					return !marks[a].pivoted && marks[b].pivoted
				})
				for k := range marks {
					hits[i+k] = marks[k].hit
				}
			}
		}
		i = j
	}
}
