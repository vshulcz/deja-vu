package index

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/cliarg"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// ForgetOptions selects what Forget drops; DryRun counts without dropping.
// DeferRebuild writes tombstones without rebuilding the index immediately.
type ForgetOptions struct {
	Session      string
	Sessions     []string
	Project      string
	Projects     []string
	Before       time.Time
	DryRun       bool
	DeferRebuild bool
	// Validate, when non-nil, runs under the index lock after matching and
	// before any mutation (unindexed or indexed). Returning an error aborts
	// Forget without writing tombstones or rebuilding.
	Validate func(ForgetResult) error
}

// ProjectWants returns resolved project scope candidates when populated, or the
// raw Project flag otherwise.
func (o ForgetOptions) ProjectWants() []string {
	if len(o.Projects) > 0 {
		return o.Projects
	}
	if strings.TrimSpace(o.Project) != "" {
		return []string{o.Project}
	}
	return nil
}

func (o ForgetOptions) sessionSelectors() []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(o.Session)
	for _, s := range o.Sessions {
		add(s)
	}
	return out
}

// ForgetResult counts what Forget dropped.
type ForgetResult struct {
	Sessions int
	// Attached is how many of Sessions are sub-agent runs kept in a matched
	// session's own file and forgotten with it, not matches of the selector.
	Attached   int
	Messages   int
	Tombstones int
	// Keys of the sessions that matched, harness:id. The caller needs them to
	// clean up what lives outside the index — the titles promoted notes
	// borrowed from these sessions (#666, #690).
	Keys []string
	// Notes is how many of Sessions were the user's own writing rather than raw
	// transcripts, so one combined number does not read as "four
	// conversations" when half of it is theirs.
	Notes int
	// Peers names the hosts a forgotten session was already pushed to, and
	// Exported reports the same for unnamed directory exports. Forgetting
	// removes the local copy and keeps the session out of later pushes, but it
	// cannot reach a machine that already has it — and saying nothing read as
	// "it is gone everywhere" (#788).
	Peers    []string
	Exported bool
	// Copies are sessions left alone that open with a copy of a matched one's
	// turns: a fork, or the source a forgotten fork copied. Claude Code writes
	// the copied lines under the fork's own id, so the text forgotten here is
	// still in them. Named rather than taken, since the fork's own work would
	// go with it.
	Copies []string
	// Unindexed is set when no index was built yet: the sessions were matched
	// in their stores, nothing was dropped, and the tombstones keep them out
	// of the first build.
	Unindexed bool
	// Deferred is set when DeferRebuild was requested: tombstones were written
	// without rebuilding the index.
	Deferred bool
	// MatchedBySelector maps each session selector in ForgetOptions to the
	// session keys it matched.
	MatchedBySelector map[string][]string
	// Shared counts matched manifest rows that hold more than one conversation.
	Shared int
}

// copiesOf is the sessions outside matched that open on a matched session's
// first turn, or that a harness marked as its fork.
func copiesOf(m Manifest, matched map[string]bool) []string {
	openings := map[uint64]bool{}
	ids := map[string]bool{}
	for key := range matched {
		meta, ok := m.Sessions[key]
		if !ok {
			continue
		}
		ids[meta.ID] = true
		if meta.Opening != 0 {
			openings[meta.Opening] = true
		}
	}
	var out []string
	for key, meta := range m.Sessions {
		if matched[key] {
			continue
		}
		if (meta.Opening != 0 && openings[meta.Opening]) || (meta.Kind == "fork" && ids[meta.Parent]) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// pushedTo reports where records from the matched sessions have already gone.
// A watermark at or past a session's earliest record means that session was in
// a push: watermarks are keyed by peer and by the source file, and a session's
// Path is that source.
func pushedTo(m Manifest, matched map[string]bool) ([]string, bool) {
	if len(m.ExportWatermarks) == 0 {
		return nil, false
	}
	peers := map[string]bool{}
	unnamed := false
	for key := range matched {
		meta, ok := m.Sessions[key]
		if !ok {
			continue
		}
		from := meta.Started
		if from.IsZero() {
			from = meta.Updated
		}
		for wk, wm := range m.ExportWatermarks {
			peer, source, named := strings.Cut(wk, "\x00")
			if !named {
				peer, source = "", wk
			}
			if source != meta.Path && source != key {
				continue
			}
			if from.IsZero() || wm < from.UnixNano() {
				continue
			}
			if peer == "" {
				unnamed = true
			} else {
				peers[peer] = true
			}
		}
	}
	out := make([]string, 0, len(peers))
	for p := range peers {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, unnamed
}

// PushedTo reports where one session's records have already gone: named peers
// and whether an unnamed directory export carried it. forget says this when it
// drops a session (#788); taking a decision back is the same moment for the
// same reason, and promote said nothing (#898).
func PushedTo(dir, harness, id string) ([]string, bool) {
	if dir == "" {
		dir = DefaultDir()
	}
	m, err := readManifest(dir)
	if err != nil {
		return nil, false
	}
	key := harness + ":" + id
	if _, ok := m.Sessions[key]; !ok {
		return nil, false
	}
	return pushedTo(m, map[string]bool{key: true})
}

func privacyDir() string { return sources.ConfigDir() }

func tombstonePath() string { return filepath.Join(privacyDir(), "tombstones") }

// tombstoneMirrorPath is the second copy, kept beside the index the record
// protects. One file in ~/.config is a single point of failure for the one
// operation people use on things they specifically do not want kept: a wiped
// config directory, a machine migration or a changed XDG_CONFIG_HOME and the
// next rebuild resurrects them from source history that is still on disk.
func tombstoneMirrorPath(dir string) string {
	if dir == "" {
		dir = DefaultDir()
	}
	return filepath.Join(dir, "tombstones")
}

// readTombstones merges both copies: whichever survived is authoritative,
// because a tombstone can only ever be removed deliberately through unforget.
func readTombstones() map[string]bool {
	return readTombstonesAt("")
}

// readTombstonesAt merges the config tombstones with dir's mirror copy.
func readTombstonesAt(dir string) map[string]bool {
	out := readTombstoneFile(tombstonePath())
	for key := range readTombstoneFile(tombstoneMirrorPath(dir)) {
		out[key] = true
	}
	return out
}

func readTombstoneFile(path string) map[string]bool {
	out := map[string]bool{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if v := strings.TrimSpace(s.Text()); v != "" && !strings.HasPrefix(v, "#") {
			out[v] = true
		}
	}
	return out
}

func writeTombstoneFile(path string, keys []string) error {
	if err := atomicfile.MkdirSharedAll(filepath.Dir(path)); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, key := range keys {
		fmt.Fprintln(&buf, key)
	}
	// Tombstones are privacy policy, not cache: a crash mid-write must never
	// truncate the set and let a later rebuild resurrect forgotten sessions.
	return atomicfile.WriteSync(path, buf.Bytes(), 0o600)
}

func writeTombstones(set map[string]bool) error {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if err := writeTombstoneFile(tombstonePath(), keys); err != nil {
		return err
	}
	// The mirror is best effort: an index directory that cannot be written
	// is a problem the caller already has, and failing here would leave the
	// forget half-done after the authoritative copy is already on disk.
	_ = writeTombstoneMirror(keys)
	invalidateTombstoneSnapshots()
	return nil
}

// appendTombstones adds keys to the set on disk without reading or rewriting
// what is already there. Forget only ever grows the set, and the full rewrite
// was the whole cost of the command on a machine with a large history (#1029).
func appendTombstones(keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	if err := os.MkdirAll(privacyDir(), 0o700); err != nil {
		return err
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	for _, key := range keys {
		buf.WriteString(key)
		buf.WriteByte('\n')
	}
	// O_RDWR because the append has to read the last byte: a process killed
	// between a key and its newline leaves the file ending mid-line, and the
	// next key appended onto that line loses both. Losing the interrupted key
	// is the accepted cost of writing without a lock; losing the forget after
	// it is not (#2195).
	f, err := os.OpenFile(tombstonePath(), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if atomicfile.EndsMidLine(f) {
		if _, err = f.Write([]byte{'\n'}); err != nil {
			_ = f.Close()
			return err
		}
	}
	if _, err = f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	err = f.Close()
	invalidateTombstoneSnapshots()
	return err
}

func writeTombstoneMirror(keys []string) error {
	return writeTombstoneMirrorAt("", keys)
}

func writeTombstoneMirrorAt(dir string, keys []string) error {
	err := writeTombstoneFile(tombstoneMirrorPath(dir), keys)
	invalidateTombstoneSnapshots()
	return err
}

func hasTombstones(dir string) bool {
	if _, err := os.Stat(tombstonePath()); err == nil {
		return true
	}
	if _, err := os.Stat(tombstoneMirrorPath(dir)); err == nil {
		return true
	}
	return false
}

// hasDeferredTombstones reports whether any tombstone file on disk suppresses a
// session or compaction packet still present in manifest m.
func hasDeferredTombstones(dir string, m Manifest) bool {
	if !hasTombstones(dir) {
		return false
	}
	dead := readTombstonesAt(dir)
	if len(dead) == 0 {
		return false
	}
	for _, meta := range m.Sessions {
		if isTombstonedMeta(meta, dead) {
			return true
		}
	}
	for _, cs := range m.Compactions {
		if dead[cs.Key()] {
			return true
		}
	}
	return false
}

func filterTombstoned(ss []model.Session) []model.Session {
	return filterTombstonedSet(ss, readTombstones())
}

func filterTombstonedSet(ss []model.Session, dead map[string]bool) []model.Session {
	if len(dead) == 0 {
		return ss
	}
	out := make([]model.Session, 0, len(ss))
	for _, s := range ss {
		if dead[s.Key()] || s.FormerID != "" && dead[s.FormerKey()] || s.OrigID != "" && dead[s.OrigKey()] {
			continue
		}
		// A run kept in a forgotten session's own file goes with it (#5216).
		if s.InParentFile() && dead[s.ParentKey()] {
			continue
		}
		out = append(out, s)
	}
	return out
}

func isTombstonedMeta(meta SessionMeta, dead map[string]bool) bool {
	if len(dead) == 0 {
		return false
	}
	if dead[meta.Key()] {
		return true
	}
	if meta.OrigID != "" && dead[meta.OrigKey()] {
		return true
	}
	return meta.InParentFile() && dead[meta.ParentKey()]
}

func withoutTombstonedSessions(dir string, m Manifest) Manifest {
	dead := readTombstonesAt(dir)
	if len(dead) == 0 || len(m.Sessions) == 0 {
		return m
	}
	anyDead := false
	for _, meta := range m.Sessions {
		if isTombstonedMeta(meta, dead) {
			anyDead = true
			break
		}
	}
	if !anyDead {
		return m
	}
	filtered := make(map[string]SessionMeta, len(m.Sessions))
	for k, meta := range m.Sessions {
		if isTombstonedMeta(meta, dead) {
			continue
		}
		filtered[k] = meta
	}
	m.Sessions = filtered
	return m
}

func sessionMatches(meta SessionMeta, o ForgetOptions) bool {
	_, ok := matchingSelectors(meta, o, o.sessionSelectors(), nil)
	return ok
}

func matchingSelectors(meta SessionMeta, o ForgetOptions, sels []string, exact map[string]bool) ([]string, bool) {
	wants := o.ProjectWants()
	if len(wants) > 0 && !query.ProjectAnyMatches(meta.Project, meta.From, wants) {
		return nil, false
	}
	if !o.Before.IsZero() && !meta.Updated.Before(o.Before) {
		return nil, false
	}
	if len(sels) == 0 {
		return nil, len(wants) > 0 || !o.Before.IsZero()
	}
	var matched []string
	for _, sel := range sels {
		if exact[sel] {
			if meta.ID == sel {
				matched = append(matched, sel)
			}
			continue
		}
		if selectorMatches(meta, sel) {
			matched = append(matched, sel)
		}
	}
	return matched, len(matched) > 0
}

// SelectorMatches is selectorMatches for callers outside the package: the CLI
// has to tell what a lifted tombstone actually brought back from what it could
// not (#967).
func SelectorMatches(meta SessionMeta, sel string) bool { return selectorMatches(meta, sel) }

// selectorMatches reports whether a session answers to what someone typed or
// pasted. Beyond the id prefix and the elided form (#855), that includes the
// `harness:id` shape deja prints itself — in `forget --list`, in the undo line
// beside it, and in promote's receipts — which `show` refused and
// `forget --session` accepted while matching nothing (#921).
func selectorMatches(meta SessionMeta, sel string) bool {
	if selectorMatchesID(meta.ID, sel) || selectorMatchesOrigID(meta, sel) {
		return true
	}
	harness, id := splitSelector(sel)
	if harness == "" || !strings.EqualFold(meta.Harness, harness) {
		return false
	}
	return selectorMatchesID(meta.ID, id) || selectorMatchesOrigID(meta, id)
}

func selectorMatchesID(have, sel string) bool {
	return strings.HasPrefix(have, sel) || idMatchesElided(have, sel)
}

// selectorMatchesOrigID takes the id a session had where it was recorded. A
// sync rewrites the id, so the one the reader knows — the one the other machine
// prints, the one a note promoted from it carries — named nothing here, and the
// session could only be forgotten by an id nobody chose (#2843).
//
// The whole id, not a prefix of it: the local id is what a reader resolves
// against, and a prefix of the original is a guess about a session this machine
// never named that way.
func selectorMatchesOrigID(meta SessionMeta, sel string) bool {
	return meta.OrigID != "" && meta.OrigID == sel
}

// splitSelector takes the `harness:` off a pasted selector. The whole string is
// always tried first, so an id that happens to carry a colon keeps working;
// this only widens what matches.
func splitSelector(sel string) (harness, id string) {
	return cliarg.SplitSelector(sel)
}

// PastedSelector strips what a paste carries around an id: surrounding
// whitespace and one wrapping pair of quotes or backticks. An id copied out of
// a chat arrives dressed like that, and every reading command refused it
// (#921).
func PastedSelector(raw string) string {
	return cliarg.CleanSelector(raw)
}

// Forget tombstones the sessions o selects and compacts the index without
// them. An index that can be compacted from its own records is rewritten in
// place without re-reading the stores; one that cannot (a legacy format, a
// damaged record log) is rebuilt from its sources.
func Forget(dir string, o ForgetOptions) (ForgetResult, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return ForgetResult{}, err
	}
	defer unlock()
	m, err := readManifest(dir)
	compactionOnly := false
	// Messages per session when there is no index to count records in.
	var unindexed map[string]int
	if err != nil {
		var ok bool
		if m, ok = compactionOnlyManifest(dir); ok {
			compactionOnly = true
		} else if errors.Is(err, fs.ErrNotExist) && !HasManifest(dir) {
			// Never built: the sessions are still only in their stores, and a
			// forget here failed as an unmounted disk and wrote nothing, so the
			// first `deja index` took the session in (#5057).
			m, unindexed = storeManifest()
		} else {
			return ForgetResult{}, err
		}
	}
	dead := readTombstonesAt(dir)
	matched := map[string]bool{}
	result := ForgetResult{MatchedBySelector: map[string][]string{}}
	rows, exact := forgetRows(m, o)
	added := matchForget(rows, m.Sessions, o, exact, dead, matched, &result)
	// A sub-agent run kept in its parent's own file is part of that
	// transcript: Copilot CLI writes a task's records into the parent's log,
	// and before they were read as a session of their own they went with it
	// (#5216). It takes no tombstone of its own. The parent's covers it, and
	// the runs the log gains later, and unforgetting the parent brings the run
	// back with it.
	for key, meta := range m.Sessions {
		if matched[key] || !meta.InParentFile() || !matched[meta.ParentKey()] {
			continue
		}
		matched[key] = true
		result.Sessions++
		result.Attached++
		result.Keys = append(result.Keys, key)
	}
	// A compaction packet is retained transcript-derived state, not a
	// searchable SessionMeta row. It still answers to the same privacy
	// selectors: otherwise a session that compacted before its transcript was
	// indexed could survive `deja forget` in manifest.gob.
	sidecar, sidecarErr := readCompactionSidecar(dir)
	if sidecarErr != nil {
		return ForgetResult{}, sidecarErr
	}
	mergedCompactions := mergeCompactionMaps(m.Compactions, sidecar)
	sels := o.sessionSelectors()
	compactionSels := map[string][]string{}
	for _, state := range mergedCompactions {
		matchedSels, ok := matchingSelectors(SessionMeta{ID: state.SessionID, Harness: state.Harness, Project: state.Project, Updated: state.CapturedAt}, o, sels, exact)
		if !ok {
			continue
		}
		k := state.Key()
		compactionSels[k] = append(compactionSels[k], matchedSels...)
	}
	for _, key := range removeMatchingCompactions(&Manifest{Compactions: mergedCompactions}, o, exact) {
		if matched[key] {
			continue
		}
		matched[key] = true
		result.Sessions++
		result.Keys = append(result.Keys, key)
		for _, sel := range compactionSels[key] {
			result.MatchedBySelector[sel] = append(result.MatchedBySelector[sel], key)
		}
		if !dead[key] {
			result.Tombstones++
			if !o.DryRun {
				added = append(added, key)
			}
		}
		if !o.DryRun {
			dead[key] = true
		}
	}
	for sel, keys := range result.MatchedBySelector {
		slices.Sort(keys)
		result.MatchedBySelector[sel] = slices.Compact(keys)
	}
	result.Unindexed = unindexed != nil
	if result.Sessions == 0 {
		return result, nil
	}
	sort.Strings(result.Keys)
	for key := range matched {
		if meta, ok := m.Sessions[key]; ok && meta.Shared {
			result.Shared++
		}
	}
	if o.Validate != nil {
		if validateErr := o.Validate(result); validateErr != nil {
			return result, validateErr
		}
	}
	if unindexed != nil {
		// Nothing to drop and nothing to rebuild: the tombstones alone keep
		// these sessions out of the first build. No mirror either, since there
		// is no index for it to sit beside yet.
		for _, key := range result.Keys {
			result.Messages += unindexed[key]
		}
		if o.DryRun {
			return result, nil
		}
		return result, appendTombstones(added)
	}
	result.Peers, result.Exported = pushedTo(m, matched)
	result.Copies = copiesOf(m, matched)
	// Count the messages on the dry run too. It is the same single pass over
	// records, and without it `--dry-run` answers "0 messages" to the only
	// question it exists to answer: how much am I about to lose.
	// A note forgotten here is forgotten as text, not as a day: the peer who
	// still holds it sends it under their own bucket id, which was a key this
	// index had never seen — and deja announced the line the reader had just
	// deleted (#985). The content key is the one #977 already dedupes on.
	contentKeys := forgetContentKeys(dir, m, matched, &result)
	if o.DryRun {
		return result, nil
	}
	for _, k := range contentKeys {
		if !dead[k] {
			added = append(added, k)
		}
		dead[k] = true
	}
	// Persist tombstones before the rebuild: a crash between the two must
	// leave sessions forgotten, not resurrect them on the next index pass.
	// Appending the new keys rather than rewriting the whole set: the set only
	// grows here, and rewriting it cost 4.9 s of a 6.6 s forget once a machine
	// had forgotten a million note lines (#1029). A torn append loses the keys
	// it was in the middle of writing, which is the same outcome as crashing a
	// moment earlier; unforget, which removes keys, still rewrites in full.
	if tombErr := appendTombstones(added); tombErr != nil {
		return result, tombErr
	}
	// Persist the removal before the rebuild. The rebuild intentionally carries
	// compactions through an index swap, so leaving the packet in the old core
	// would faithfully resurrect the state this command just removed.
	if removed := removeMatchingCompactions(&m, o, exact); len(removed) > 0 {
		hasCore := !compactionOnly
		if !hasCore {
			_, statErr := os.Stat(filepath.Join(dir, "manifest.gob"))
			hasCore = statErr == nil
		}
		if hasCore {
			if manifestErr := writeManifestOnly(dir, m); manifestErr != nil {
				return result, manifestErr
			}
			invalidateManifestCache(dir)
		}
	}
	if cleanupErr := forgetCompactionSidecar(dir, o, exact); cleanupErr != nil {
		return result, cleanupErr
	}
	if compactionOnly || o.DeferRebuild {
		// When compactionOnly or DeferRebuild is set, there is no rebuild to
		// recreate the index-local mirror below, so persist the mirror now.
		keys := make([]string, 0, len(dead))
		for key := range dead {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if mirrorErr := writeTombstoneMirrorAt(dir, keys); mirrorErr != nil {
			return result, mirrorErr
		}
		if o.DeferRebuild && !compactionOnly {
			result.Deferred = true
		}
		return result, nil
	}
	// Rewrite the index from its own records, dropping the forgotten sessions
	// in one pass, rather than re-reading every raw transcript from its
	// source. A store that is not in a state that can be compacted safely
	// (another format, a damaged log, a scoped or partial build) falls back to
	// the full rebuild.
	compacted, err := compactForgotten(dir, dead)
	if err != nil {
		return result, err
	}
	if !compacted {
		if rebuildErr := rebuildWithTombstones(dir, "", "", currentFiles(""), nil, dead); rebuildErr != nil {
			return result, rebuildErr
		}
	}
	// After the rebuild, not before: rebuilding recreates the index directory
	// and takes the mirror with it, which is how the second copy silently
	// failed to exist the first time this was written.
	keys := make([]string, 0, len(dead))
	for key := range dead {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	_ = writeTombstoneMirrorAt(dir, keys)
	return result, nil
}

// forgetRows is the rows a forget selector is matched against and the set of
// session ids that matched a selector exactly.
func forgetRows(m Manifest, o ForgetOptions) (map[string]SessionMeta, map[string]bool) {
	rows := m.Sessions
	if len(m.Empty) > 0 {
		rows = maps.Clone(m.Sessions)
		for key, meta := range m.Empty {
			if _, listed := rows[key]; !listed {
				rows[key] = meta
			}
		}
	}
	exact := map[string]bool{}
	for _, sel := range o.sessionSelectors() {
		found := false
		for _, meta := range rows {
			if meta.ID == sel {
				exact[sel] = true
				found = true
				break
			}
		}
		if !found {
			for _, state := range m.Compactions {
				if state.SessionID == sel {
					exact[sel] = true
					break
				}
			}
		}
	}
	return rows, exact
}

// matchForget marks the rows o selects in matched and counts them into result.
// Unless o is a dry run each is tombstoned in dead, and the keys new to dead
// come back.
func matchForget(rows, sessions map[string]SessionMeta, o ForgetOptions, exact map[string]bool, dead, matched map[string]bool, result *ForgetResult) []string {
	var added []string
	sels := o.sessionSelectors()
	for key, meta := range rows {
		matchedSels, ok := matchingSelectors(meta, o, sels, exact)
		if !ok {
			continue
		}
		matched[key] = true
		result.Sessions++
		result.Keys = append(result.Keys, key)
		// A run kept in its parent's own log, matched along with the parent,
		// is covered by the parent's tombstone (#5216): one of its own would
		// outlive an unforget of the parent.
		if meta.InParentFile() {
			if pm, ok := sessions[meta.ParentKey()]; ok {
				if _, parentOK := matchingSelectors(pm, o, sels, exact); parentOK {
					result.Attached++
					continue
				}
			}
		}
		for _, sel := range matchedSels {
			if result.MatchedBySelector != nil {
				result.MatchedBySelector[sel] = append(result.MatchedBySelector[sel], key)
			}
		}
		if meta.Harness == model.NotesHarness {
			result.Notes++
		}
		if !dead[key] {
			result.Tombstones++
			if !o.DryRun {
				added = append(added, key)
			}
		}
		if !o.DryRun {
			dead[key] = true
		}
	}
	return added
}

// forgetContentKeys counts the matched sessions' messages into result and
// returns the content keys of the day notes among them.
func forgetContentKeys(dir string, m Manifest, matched map[string]bool, result *ForgetResult) []string {
	var contentKeys []string
	recs, err := ReadRecordsForKeys(dir, matched)
	if err != nil {
		return nil
	}
	for _, r := range recs {
		if !matched[r.Record.Key] {
			continue
		}
		result.Messages++
		meta, ok := m.Sessions[r.Record.Key]
		if !ok || meta.Harness != "deja" {
			continue
		}
		sessID, project := meta.ID, meta.Project
		if meta.OrigID != "" {
			sessID = meta.OrigID
			project = strings.TrimPrefix(project, importedProjectPrefix)
		}
		if !strings.HasPrefix(sessID, "deja-20") {
			continue
		}
		key := dayBucketKey(SyncRecord{Harness: "deja", SessionID: sessID, Project: project,
			Role: r.Record.Role, Time: r.Record.Time}, recordContentHash(r.Record.Text, r.Record.Branch))
		if key != "" {
			contentKeys = append(contentKeys, r.Record.Key+"\x00"+key)
		}
	}
	return contentKeys
}

// storeManifest stands in for the manifest of an index never built: the
// sessions the stores hold now, filtered the way a build filters them, with
// the message count of each.
func storeManifest() (Manifest, map[string]int) {
	m := Manifest{Sessions: map[string]SessionMeta{}}
	counts := map[string]int{}
	for _, s := range sources.FilterSessions(loadProgress("", nil)) {
		key := s.Key()
		m.Sessions[key] = SessionMeta{ID: s.ID, Harness: s.Harness, Project: s.Project, Path: s.Path, Started: s.Started, Updated: s.Updated}
		counts[key] += len(s.Messages)
	}
	return m, counts
}

func readRecordsForForget(dir string) []OffsetRecord {
	r, err := ReadRecords(dir)
	if err != nil {
		return nil
	}
	return r
}

// Tombstones lists the forgotten harness:id keys, sorted.
func Tombstones() []string {
	set := readTombstones()
	out := make([]string, 0, len(set))
	for key := range set {
		// Content keys hang off the session they were recorded with; the list
		// is what someone reads and unforgets by name.
		if strings.Contains(key, "\x00") {
			continue
		}
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// Tombstoned reports whether one exact harness:id has been forgotten here.
func Tombstoned(key string) bool { return readTombstones()[key] }

// TombstonesMatching lists the forgotten keys a selector would restore, in the
// order `forget --list` prints them.
func TombstonesMatching(prefix string) []string {
	var out []string
	for key := range readTombstones() {
		if strings.Contains(key, "\x00") {
			continue
		}
		if tombstoneMatches(key, prefix) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// TombstoneMatches counts the forgotten sessions a selector would bring back,
// without touching anything. The undo has to be able to refuse the way forget
// does: one word restored three sessions and said so afterwards (#961).
func TombstoneMatches(prefix string) int {
	n := 0
	for key := range readTombstones() {
		// Content keys ride along with their session and are lifted with it;
		// counting them told the reader one note was two sessions.
		if strings.Contains(key, "\x00") {
			continue
		}
		if tombstoneMatches(key, prefix) {
			n++
		}
	}
	return n
}

// tombstoneMatches is the selector Unforget applies, factored out so the count
// and the action cannot drift apart.
func tombstoneMatches(key, prefix string) bool {
	if prefix == "" {
		return false
	}
	harness, id, hasKeyHarness := strings.Cut(key, ":")
	if !hasKeyHarness {
		return selectorMatchesID(key, prefix)
	}
	// Same widening as the forget selector: an id-prefix, an elided id copied
	// off a result line (#855), or the original id a synced session came with
	// (#2843). Checked before splitting a harness prefix so bare ids containing
	// ':' (such as openclaw's agent:main:...) still match, while a bare "c"
	// cannot resurrect every claude/codex/cursor session at once.
	if selectorMatchesID(id, prefix) || id == ImportedSessionID(harness, prefix) {
		return true
	}
	// Harness-scoped form (`claude:abc`, `claude:orig`, `claude:ab…yz`,
	// `Claude:abc`, or `cursor:` for every tombstone under that harness).
	if h, rest, hasColon := strings.Cut(prefix, ":"); hasColon && h != "" && strings.EqualFold(harness, h) {
		return rest == "" || selectorMatchesID(id, rest) || id == ImportedSessionID(harness, rest)
	}
	return false
}

// UnforgetOptions configures UnforgetWithOptions.
type UnforgetOptions struct {
	AllMatches bool
	DryRun     bool
	Progress   io.Writer
	Validate   func(keys []string) error
}

// UnforgetResult reports what UnforgetWithOptions matched or lifted.
type UnforgetResult struct {
	Lifted int
	Keys   []string
}

// Unforget lifts tombstones and reports how many it lifted. The count is not
// bookkeeping: the command printed nothing at all, so "restored one session"
// and "that prefix matched nothing" looked identical (#672).
//
// Unforget lifts the tombstones matching prefix and rebuilds so the sessions
// come back. The rebuild runs first and the reduced tombstone set is persisted
// only once it succeeds: interrupted the other way round, the tombstone that
// would let a retry work was already gone while the index had not been rebuilt
// yet, and nothing on the machine could say the session was missing (#810).
// A crash in the remaining window leaves the session present but still listed
// by `forget --list`, which is visible and fixed by running unforget again.
func Unforget(dir, prefix string, progress io.Writer) (int, error) {
	res, err := UnforgetWithOptions(dir, prefix, UnforgetOptions{
		AllMatches: true,
		Progress:   progress,
	})
	return res.Lifted, err
}

// UnforgetWithOptions validates and lifts matching tombstones under the index lock.
func UnforgetWithOptions(dir, prefix string, o UnforgetOptions) (UnforgetResult, error) {
	// The set is read under the lock, the way Forget reads it. Read before
	// locking, two unforgets of different sessions each got the whole set,
	// dropped their own key from their own copy, and wrote it back in turn:
	// both said "restored 1 session" and only the last one's session came
	// back, the other's tombstone reappeared out of the loser's stale copy.
	if dir == "" {
		dir = DefaultDir()
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return UnforgetResult{}, err
	}
	defer unlock()
	set := readTombstonesAt(dir)
	var keys []string
	for key := range set {
		if strings.Contains(key, "\x00") {
			continue
		}
		if tombstoneMatches(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	if o.Validate != nil {
		if err := o.Validate(keys); err != nil {
			return UnforgetResult{Keys: keys}, err
		}
	}
	if !o.AllMatches && len(keys) > 1 {
		return UnforgetResult{Keys: keys}, fmt.Errorf("%q matches %d tombstones", prefix, len(keys))
	}
	if o.DryRun || len(keys) == 0 {
		return UnforgetResult{Keys: keys}, nil
	}
	for key := range set {
		session, _, hasContent := strings.Cut(key, "\x00")
		if hasContent {
			// Bringing a note back has to bring back the copies a peer may
			// still send, or the next import would drop them silently.
			if tombstoneMatches(session, prefix) {
				delete(set, key)
			}
			continue
		}
		if tombstoneMatches(key, prefix) {
			delete(set, key)
		}
	}
	lifted := len(keys)
	// The transcript on disk has not changed since it was indexed, so an
	// incremental pass would skip it and the session would stay invisible
	// (#672) — hence a full rebuild, with the lifted tombstones already gone
	// from the set this pass applies.
	if err := rebuildWithTombstones(dir, "", "", currentFiles(""), o.Progress, set); err != nil {
		return UnforgetResult{Keys: keys}, err
	}
	if err := writeTombstones(set); err != nil {
		return UnforgetResult{Lifted: lifted, Keys: keys}, err
	}
	remaining := make([]string, 0, len(set))
	for key := range set {
		remaining = append(remaining, key)
	}
	sort.Strings(remaining)
	_ = writeTombstoneMirrorAt(dir, remaining)
	return UnforgetResult{Lifted: lifted, Keys: keys}, nil
}

// RedactionReport is Redactions.
func RedactionReport(dir string) (RedactionStats, error) { return Redactions(dir) }
