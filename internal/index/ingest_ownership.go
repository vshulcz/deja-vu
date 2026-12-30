package index

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// keepOrphanFiles marks the deleted transcripts this build still writes from
// as kept in files, and says how many there are.
func keepOrphanFiles(ss []model.Session, orphans *orphanState, files map[string]FileState, progress io.Writer) {
	// A kept file is kept for the sessions this build still writes from it.
	// One whose sessions were all forgotten or excluded above holds no
	// records once it is written, and the next rebuild no longer keeps it
	// (#5521).
	held := map[string]bool{}
	for _, s := range ss {
		held[s.Path] = true
	}
	for p := range orphans.files {
		if !held[p] {
			delete(orphans.files, p)
		}
	}
	for p, st := range orphans.files {
		if !st.Kept && orphans.dated {
			st.KeptAt = time.Now().Unix()
		}
		st.Kept = true
		files[p] = st
	}
	if progress != nil && len(orphans.files) > 0 {
		fmt.Fprintf(progress, "deja: %d transcript%s no longer on disk — still searchable; `deja resume <id> --write-back` puts one back, `deja forget --session <id>` drops one for good\n",
			len(orphans.files), pluralS(len(orphans.files)))
	}
	if progress != nil && orphans.unreadable > 0 {
		fmt.Fprintf(progress, "deja: %d transcript%s no longer on disk and written by an older deja — this build cannot read those records, so they go with this rebuild\n",
			orphans.unreadable, pluralS(orphans.unreadable))
	}
}

// keptTurnsOf maps each turn a deleted transcript holds to that transcript.
func keptTurnsOf(ss []model.Session, orphans orphanState) map[seenK]string {
	// A turn a deleted transcript shares with one on disk stays filed under
	// the deleted one, as the incremental pass files it: under the live copy,
	// the next rebuild no longer found it kept, and a rewrite of that copy
	// took it from the index. Written where the live copy has it, so the
	// session keeps its order.
	keptTurns := map[seenK]string{}
	for _, s := range ss {
		if _, ok := orphans.files[s.Path]; ok {
			for _, msg := range s.Messages {
				if k := seenKey(s.Key(), msg.Role, msg.Time, msg.Text, msg.Branch); keptTurns[k] == "" {
					keptTurns[k] = s.Path
				}
			}
		}
	}
	return keptTurns
}

// rebuildRow folds s into the row the rebuild holds for its key.
func rebuildRow(sessions map[string]SessionMeta, s model.Session, text sessionText, orphans orphanState, cursorOwnerMsgs *map[string][]model.Message) {
	key := s.Key()
	ord := uint32(0)
	own := s
	if old, ok := sessions[key]; ok {
		ord = old.Ord
		if s.Started.IsZero() || (!old.Started.IsZero() && old.Started.Before(s.Started)) {
			s.Started = old.Started
		}
		if old.Updated.After(s.Updated) {
			s.Updated = old.Updated
		}
		if s.Project == "history" && old.Project != "" && old.Project != "history" {
			s.Project = old.Project
		}
		if s.Title == "" {
			s.Title = old.Title
		}
	}
	if ord == 0 {
		ord = nextSessionOrd(sessions)
	}
	prev := sessions[key]
	owns, collided := claimSession(prev, s)
	if !holdsText(s) {
		emptied.Add(1)
	}
	if collided {
		collisions.Add(key)
	}
	if owns {
		row := ownerRow(prev, s, text.row(s), ord, collided)
		if kept, ok := orphans.rows[orphanKey(key, s.Path)]; ok {
			row = withKeptRow(row, kept, orphans.current)
		}
		if s.Harness == "cursor" && isCursorStore(s.Path) && cursorOwnerMsgs != nil {
			if *cursorOwnerMsgs == nil {
				*cursorOwnerMsgs = map[string][]model.Message{}
			}
			(*cursorOwnerMsgs)[key] = s.Messages
		}
		mergeCursorMirrorMeta(&row, prev, s.Messages, collided)
		sessions[key] = row
	} else {
		widenSpan(sessions, key, own)
		if row, ok := sessions[key]; ok {
			var ownerMsgs []model.Message
			if cursorOwnerMsgs != nil {
				ownerMsgs = (*cursorOwnerMsgs)[key]
			}
			mergeCursorMirrorMeta(&row, text.row(own), ownerMsgs, collided)
			sessions[key] = row
		}
	}
	if collided {
		markShared(sessions, key)
	}
	recordCopy(sessions, key, prev, s)
}

// mineRebuildSidecars writes the five sidecars a full build mines from ss.
func mineRebuildSidecars(tmp string, ss []model.Session, m Manifest, keptSource func(key string, s model.Session, msg model.Message) string) (*commandFailAcc, map[string]experienceSessionCache) {
	reportPhase("mining fixes and commands", 5)
	// Five passes over the same sessions, each writing its own file and reading
	// nothing the others write, so they run together rather than one after the
	// other. Profiled on a real store, they were 9.4 s (fixes) and 6.0 s
	// (co-occurrence) of a 51 s build, with the whole machine idle beside them.
	var sidecars sync.WaitGroup
	var failAcc *commandFailAcc
	var expSessions map[string]experienceSessionCache
	cmds := commandSessions(ss, m, keptSource)
	for _, build := range []func(){
		func() { buildCooccur(tmp, ss) },
		func() { buildFixes(tmp, cmds, func(s model.Session) string { return s.Key() }) },
		func() { buildCommands(tmp, cmds) },
		func() { failAcc = buildCommandFails(tmp, "", cmds) },
		func() { buildSessionFacts(tmp, cmds) },
	} {
		sidecars.Go(func() {
			build()
			reportAdvance(1)
		})
	}
	// Receipts and experience cache read the same sessions; no phase of their own.
	sidecars.Go(func() { evidence.Build(tmp, ss, nil) })
	sidecars.Go(func() { expSessions = mineExperienceSessionsLocked(m, ss, nil) })
	sidecars.Wait()
	return failAcc, expSessions
}

// importedSessions preserves sync-imported data across full rebuilds: records
// with SourcePath deja-sync-import exist only in the index, not in any source.
func importedSessions(dir string) (importedState, error) {
	var out importedState
	_, impStatErr := os.Stat(filepath.Join(dir, importedFile))
	if impStatErr != nil && !errors.Is(impStatErr, fs.ErrNotExist) {
		return out, impStatErr
	}
	hasImportedSidecar := impStatErr == nil
	m, err := readManifest(dir)
	if errors.Is(err, fs.ErrNotExist) && !hasImportedSidecar {
		return out, nil
	}
	if err != nil {
		if hasImportedSidecar || errors.Is(err, vault.ErrLocked) || errors.Is(err, vault.ErrKeyUnavailable) || os.IsPermission(err) {
			return out, err
		}
		var core manifestCore
		if readGob(filepath.Join(dir, "manifest.gob"), &core) == nil {
			ing, _ := readIngestState(dir, core)
			exp, _ := readExportState(dir, core)
			_, hasSyncFile := ing.Files[syncImportPath]
			if len(core.ImportedRecords) > 0 || len(exp.ExportWatermarks) > 0 || len(exp.ExportBoundary) > 0 ||
				hasSyncFile || slices.Contains(core.RecordStrings, syncImportPath) {
				return out, err
			}
		}
		return out, nil
	}
	out.watermarks = m.ExportWatermarks
	out.boundary = m.ExportBoundary
	if hasImportedSidecar || len(m.ImportedRecords) > 0 {
		dedupe, rerr := readImportedRecords(dir, m.ImportedRecords)
		if rerr != nil {
			return out, rerr
		}
		out.dedupe = dedupe
	}
	hasSyncImportMeta := false
	for _, meta := range m.Sessions {
		if meta.Path == syncImportPath {
			hasSyncImportMeta = true
			break
		}
	}
	_, hasSyncFile := m.Files[syncImportPath]
	needsRecordScan := hasImportedSidecar || len(m.ImportedRecords) > 0 || hasSyncImportMeta ||
		hasSyncFile || slices.Contains(m.RecordStrings, syncImportPath)
	if !needsRecordScan {
		return out, nil
	}
	by := map[string]*model.Session{}
	scanErr := eachRecordStrict(filepath.Join(dir, "records.bin"), m.RecordsSize, tablesFromManifest(m), func(r Record) error {
		if r.SourcePath != syncImportPath {
			return nil
		}
		s := by[r.Key]
		if s == nil {
			meta, ok := m.Sessions[r.Key]
			if !ok {
				return nil
			}
			cp := sessionFromMeta(meta)
			cp.Path = syncImportPath
			retitleWrappedPaste(&cp)
			s = &cp
			by[r.Key] = s
		}
		s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: carriedText(s.Harness, r.Role, r.Text), Time: r.Time, Branch: r.Branch})
		return nil
	})
	if scanErr != nil {
		return out, scanErr
	}
	for _, sess := range by {
		out.sessions = append(out.sessions, *sess)
	}
	return out, nil
}

// orphanState is what a full rebuild has to carry: sessions whose transcript
// the client has deleted, and the file rows that keep them in the manifest.
type orphanState struct {
	sessions []model.Session
	files    map[string]FileState
	// rows is the row each kept file that owned one held, by orphanKey. The
	// records are not the file: a turn another copy holds too was filed under
	// that copy, and a repeated line was written once. Counted from them, the
	// row of a deleted transcript changed with every rebuild (#5380).
	rows map[string]SessionMeta
	// unreadable counts the ones whose records this build cannot decode. A
	// record-layout bump — version 38 moved the role out of the compressed
	// body — leaves an older store's bytes unreadable here, and a transcript
	// that is gone from disk has nowhere else to come from. Measured against
	// released binaries: a store from 0.19.5 (content version 35) upgrades
	// with its deleted-transcript sessions unrecoverable, and saying so is the
	// difference between a loss and a silent one.
	unreadable int
	// dated is the old manifest's KeptDated: a row first found gone here is
	// dated only when the store before this build dated its own.
	dated bool
	// current is whether this version wrote the old manifest.
	current bool
	// bare are the kept copies whose every turn was filed under another file
	// of the session, by key. They hold no records and stay the session's
	// copies, so a rewrite of the file holding their turns leaves them here.
	bare      map[string][]string
	bareFiles map[string]FileState
	// first is where each file of a session first shows in the old log, by
	// key and path: the order its copies are written in again.
	first map[string]map[string]int
}

func canonicalStoreHarness(path string) string {
	name := harnessForPath(path)
	if store := sources.HarnessForKind(name); store != "" {
		return store
	}
	return name
}

func hasDeletedOrphanInCore(dir, harness string, files map[string]FileState) bool {
	var core manifestCore
	if readGob(filepath.Join(dir, "manifest.gob"), &core) != nil {
		return false
	}
	ing, ierr := readIngestState(dir, core)
	if ierr != nil {
		return true
	}
	for p := range ing.Files {
		if p == syncImportPath {
			continue
		}
		if _, ok := files[p]; ok {
			continue
		}
		if harness != "" && canonicalStoreHarness(p) != harness {
			continue
		}
		if _, statErr := os.Lstat(p); errors.Is(statErr, fs.ErrNotExist) && deletedFromLiveStore(p) {
			return true
		}
	}
	return false
}

func orphanManifestReadErr(dir, harness string, files map[string]FileState, readErr error) error {
	if errors.Is(readErr, vault.ErrLocked) || errors.Is(readErr, vault.ErrKeyUnavailable) || os.IsPermission(readErr) {
		return readErr
	}
	if hasDeletedOrphanInCore(dir, harness, files) {
		return readErr
	}
	return nil
}

// orphanedSessions preserves sessions the client's own housekeeping deleted.
// The incremental pass keeps them by never re-reading the file (#2970); a full
// rebuild reads the sources and writes what it read, so it wrote the store
// without them — 6 of 8 sessions gone on a store where the transcripts had
// been cleaned up, and a rebuild runs on a content-version bump, a changed
// exclude list and a damaged index, not only on `deja index --rebuild` (#3529).
//
// The rule is the incremental pass's: a file gone while the store directory
// around it is still there is the cleanup, and a tree gone whole is an
// uninstall or a disk that is not mounted, which is dropped as before.
func orphanedSessions(dir, harness string, files map[string]FileState) (orphanState, error) {
	out := orphanState{files: map[string]FileState{}, rows: map[string]SessionMeta{}}
	m, err := readManifest(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, orphanManifestReadErr(dir, harness, files, err)
	}
	out.dated = m.KeptDated
	out.current = m.Version == version
	want := map[string]bool{}
	var present map[string]bool
	moved := map[string]bool{}
	for _, op := range detectRenamedFiles(m.Files, files) {
		moved[op] = true
	}
	var cb4 *codeBuddyIDE4Listed
	for _, p := range sortedKeys(m.Files) {
		if p == syncImportPath {
			continue // importedSessions carries these
		}
		if _, ok := files[p]; ok {
			continue
		}
		if harness != "" && canonicalStoreHarness(p) != harness {
			continue
		}
		if _, statErr := os.Lstat(p); statErr == nil {
			continue // on disk after all, just not in this pass's set
		}
		// Renamed or moved to another folder: read from where it is now,
		// as the incremental pass follows it.
		if moved[p] {
			continue
		}
		if !deletedFromLiveStore(p) {
			continue
		}
		if cb4 == nil {
			cb4 = listedCodeBuddyIDE4(files)
		}
		if cb4.conversionWentAway(p) || cb4.copyListed(p) {
			continue
		}
		// Moved with its directory, not deleted: the session is read from
		// where it is now (#4195).
		if d := goneSessionDir(p); d != "" {
			if present == nil {
				present = sessionDirsUnder(files)
			}
			if present[filepath.Base(d)] {
				continue
			}
		}
		want[p] = true
	}
	if len(want) == 0 {
		return out, nil
	}
	by := map[string]*model.Session{}
	seen := map[string]bool{}
	spans := map[string]bool{}
	// Only the sessions of a kept file can be ordered by it.
	out.first = map[string]map[string]int{}
	for key, meta := range m.Sessions {
		for _, p := range sessionFiles(meta) {
			if want[p] {
				out.first[key] = map[string]int{}
				break
			}
		}
	}
	n := 0
	collect := func(r Record) {
		n++
		if seenAt, ok := out.first[r.Key]; ok {
			if _, ok := seenAt[r.SourcePath]; !ok {
				seenAt[r.SourcePath] = n
			}
		}
		if !want[r.SourcePath] {
			return
		}
		seen[r.SourcePath] = true
		// Only a path that still has records: `deja forget` drops the records
		// and leaves the row, and carrying that row put a transcript deja no
		// longer holds back into doctor's "still searchable" count.
		out.files[r.SourcePath] = m.Files[r.SourcePath]
		// One session per file: two kept files under one id are two copies,
		// as they were while on disk (#5380). The one that owns the row is the
		// row; another spans its own records, since the row's span would hand
		// it the owner's.
		at := orphanKey(r.Key, r.SourcePath)
		s := by[at]
		if s == nil {
			meta, ok := m.Sessions[r.Key]
			if !ok {
				return
			}
			cp := sessionFromMeta(meta)
			cp.Path = r.SourcePath
			retitleWrappedPaste(&cp)
			if meta.Path == r.SourcePath {
				out.rows[at] = meta
			}
			// A row one file holds spans that file, as it did when the file
			// was read; beside copies, a file spans its own records.
			alone := meta.Path == r.SourcePath && len(meta.Copies) == 0 && !meta.Shared
			if !alone {
				cp.Started, cp.Updated = time.Time{}, time.Time{}
				spans[at] = true
			}
			s = &cp
			by[at] = s
		}
		s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: carriedText(s.Harness, r.Role, r.Text), Time: r.Time, Branch: r.Branch})
		if spans[at] {
			s.Started, s.Updated = widerSpan(s.Started, s.Updated, r.Time, r.Time)
		}
	}
	if m.Version >= version {
		scanErr := eachRecordStrict(filepath.Join(dir, "records.bin"), m.RecordsSize, tablesFromManifest(m), func(r Record) error {
			collect(r)
			return nil
		})
		if scanErr != nil {
			return out, scanErr
		}
	} else {
		rerr := eachRecord(filepath.Join(dir, "records.bin"), tablesFromManifest(m), collect)
		if rerr != nil && (errors.Is(rerr, vault.ErrLocked) || errors.Is(rerr, vault.ErrKeyUnavailable) || os.IsPermission(rerr)) {
			return out, rerr
		}
	}
	for _, key := range sortedKeys(by) {
		out.sessions = append(out.sessions, *by[key])
	}
	heldBy := keysByFile(m.Sessions)
	for _, p := range sortedKeys(want) {
		if seen[p] {
			continue
		}
		if keys := heldBy[p]; len(keys) > 0 {
			if out.bare == nil {
				out.bare, out.bareFiles = map[string][]string{}, map[string]FileState{}
			}
			for _, key := range keys {
				out.bare[key] = append(out.bare[key], p)
			}
			out.bareFiles[p] = m.Files[p]
			continue
		}
		out.unreadable++
	}
	return out, nil
}

// keepCopyOrder puts the copies of a session that has a kept file in the
// order the old log held them, for the records and what is mined from them.
// A transcript rewritten and moved in one pass is no rename: the pass keeps
// the old file's records where they were and appends the new file's, while
// the rebuild wrote every file on disk before the kept ones, so the session
// read back in another order and its facts, fixes and friction texts differed
// from the pass's. A file the log never held goes last, as a pass appends it.
func keepCopyOrder(ss []model.Session, orphans orphanState) {
	if len(orphans.files) == 0 {
		return
	}
	kept := map[string]bool{}
	for _, s := range ss {
		if _, ok := orphans.files[s.Path]; ok {
			kept[s.Key()] = true
		}
	}
	slots := map[string][]int{}
	for i, s := range ss {
		if key := s.Key(); kept[key] {
			slots[key] = append(slots[key], i)
		}
	}
	for key, at := range slots {
		if len(at) < 2 {
			continue
		}
		first := orphans.first[key]
		pos := func(s model.Session) int {
			if n, ok := first[s.Path]; ok {
				return n
			}
			return math.MaxInt
		}
		group := make([]model.Session, len(at))
		for j, i := range at {
			group[j] = ss[i]
		}
		sort.SliceStable(group, func(a, b int) bool { return pos(group[a]) < pos(group[b]) })
		for j, i := range at {
			ss[i] = group[j]
		}
	}
}

// orphanKey names a kept file's session: its row's key and the file.
func orphanKey(key, path string) string { return key + "\x00" + path }

// vanishedFromStores returns the sessions a database-backed store held at the
// last build and no longer hands back, for a store that is still on disk. One
// file there holds every session, so the file-level carry in orphanedSessions
// never sees a single one of them go: the file is still there. The incremental
// pass reads such a store from a cursor and keeps what it had; a rebuild reads
// it whole and, without this, kept only what is in it now.
//
// A store is database-backed when the last build stamped its LastUpdated —
// setStoreLastUpdated does that for those alone. fresh is what this build
// already has, sources and carries both, keyed as harness:id.
func vanishedFromStores(dir, harness string, files map[string]FileState, fresh []model.Session, dead map[string]bool) ([]model.Session, error) {
	m, err := readManifest(dir)
	if err != nil {
		return nil, nil //nolint:nilerr // no index to carry from
	}
	stores := map[string]bool{}
	for p, st := range m.Files {
		// An aider history is a file and still one store of many sessions: a
		// session that left it — the file deleted and started again — is kept
		// by the incremental pass, and a rebuild has to keep it too (#4332).
		if st.LastUpdated <= 0 && harnessForPath(p) != "aider" {
			continue
		}
		if _, ok := files[p]; !ok {
			continue // gone whole: orphanedSessions answers for that
		}
		if harness != "" {
			name := harnessForPath(p)
			if store := sources.HarnessForKind(name); store != "" {
				name = store
			}
			if name != harness {
				continue
			}
		}
		stores[p] = true
	}
	// headlessKindFloor is the manifest version that started recording KindHeadless.
	const headlessKindFloor = 120
	out, err := carryFromStores(dir, m, stores, fresh, dead)
	if err != nil {
		return nil, err
	}
	// When upgrading from a pre-v120 manifest under DEJA_INCLUDE_HEADLESS=0,
	// untagged OpenCode rows still present in opencode.db were skipped by the
	// headless switch rather than deleted from the store.
	if !sources.HeadlessOff() || m.Version >= headlessKindFloor {
		return out, nil
	}
	kept := out[:0]
	for _, s := range out {
		if s.Harness == "opencode" && s.Kind == "" && !sources.OpencodeStoreLacks("opencode", s.ID) {
			continue
		}
		kept = append(kept, s)
	}
	return kept, nil
}

// unreadStoresCarry returns what the last build held from the stores this
// pass could not read: a read that failed or was given up for making no
// progress. Read whole, a rebuild wrote only what it read, so a Hermes store
// that stalled took every session it held out of the index (#5517). A store
// skipped is unread, not emptied; its file row is left out, so the next pass
// reads it again.
func unreadStoresCarry(dir, harness string, unread map[string]bool, fresh []model.Session, dead map[string]bool) ([]model.Session, error) {
	if len(unread) == 0 {
		return nil, nil
	}
	m, err := readManifest(dir)
	if err != nil {
		return nil, nil //nolint:nilerr // no index to carry from
	}
	stores := map[string]bool{}
	for p := range unread {
		if _, ok := m.Files[p]; !ok {
			continue
		}
		// Gone since the walk: orphanedSessions answers for that.
		if !sources.IsHermesPGStore(p) {
			if _, err := os.Lstat(p); err != nil {
				continue
			}
		}
		if harness != "" {
			name := harnessForPath(p)
			if store := sources.HarnessForKind(name); store != "" {
				name = store
			}
			if name != harness {
				continue
			}
		}
		stores[p] = true
	}
	return carryFromStores(dir, m, stores, fresh, dead)
}

// carryFromStores returns the sessions the manifest m holds from stores that
// fresh does not, rebuilt from their records. A log that cannot be read is an
// error when it holds a session only the index has: the rebuild would write
// the index without it, and no store can hand it back. With nothing to lose
// the rebuild goes on, since it is what repairs such a log.
func carryFromStores(dir string, m Manifest, stores map[string]bool, fresh []model.Session, dead map[string]bool) ([]model.Session, error) {
	if len(stores) == 0 {
		return nil, nil
	}
	have := make(map[string]bool, len(fresh))
	for _, s := range fresh {
		have[s.Key()] = true
	}
	// An OpenCode-schema session records its project directory as its path,
	// not the database (#2033), so the path alone carried none of them and a
	// rebuild dropped what the incremental pass keeps (#4447). The harness
	// names the store there, as sessionInStore has it.
	schemaDB := map[string]bool{}
	for h, db := range opencodeSchemaDBs {
		if stores[db()] {
			schemaDB[h] = true
		}
	}
	inStore := func(key, path string) bool {
		if stores[path] {
			return true
		}
		h, _, _ := strings.Cut(key, ":")
		return schemaDB[h] && inOpencodeSchemaDB(h, path)
	}
	headlessOff := sources.HeadlessOff()
	by := map[string]*model.Session{}
	collect := func(r Record) {
		if have[r.Key] || !inStore(r.Key, r.SourcePath) {
			return
		}
		s := by[r.Key]
		if s == nil {
			meta, ok := m.Sessions[r.Key]
			if !ok || (headlessOff && meta.IsHeadless()) {
				return
			}
			cp := sessionFromMeta(meta)
			cp.Path = r.SourcePath
			retitleWrappedPaste(&cp)
			s = &cp
			by[r.Key] = s
		}
		s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time, Branch: r.Branch})
	}
	logPath := filepath.Join(dir, "records.bin")
	var scanErr error
	if m.Version >= version {
		scanErr = eachRecordStrict(logPath, m.RecordsSize, tablesFromManifest(m), func(r Record) error {
			collect(r)
			return nil
		})
	} else if err := eachRecord(logPath, tablesFromManifest(m), collect); errors.Is(err, vault.ErrLocked) || errors.Is(err, vault.ErrKeyUnavailable) || os.IsPermission(err) {
		// An older log is read as far as it goes, as orphanedSessions does.
		scanErr = err
	}
	// An aider session the file still holds under another id — the ordinal
	// ids before #4332 — has not left it, and carrying it would index it twice.
	started := aiderStarts(fresh)
	if scanErr != nil {
		var lost []model.Session
		for key, meta := range m.Sessions {
			if have[key] || (by[key] == nil && !inStore(key, meta.Path)) || (headlessOff && meta.IsHeadless()) {
				continue
			}
			if meta.Harness == "aider" && started[aiderStart(meta.Path, meta.Started)] {
				continue
			}
			lost = append(lost, sessionFromMeta(meta))
		}
		if len(filterTombstonedSet(sources.FilterSessions(lost), dead)) > 0 {
			return nil, scanErr
		}
	}
	out := make([]model.Session, 0, len(by))
	for _, key := range sortedKeys(by) {
		s := by[key]
		if s.Harness == "aider" && started[aiderStart(s.Path, s.Started)] {
			continue
		}
		out = append(out, *s)
	}
	return out, nil
}

// widenSpan takes the span of a file that shares key's id and does not own
// its row into that row. The owner merges the earlier files' span in when it
// is read second, so without this the row's Started and Updated followed the
// file names' order, where an update takes every file's span (#4253).
func widenSpan(sessions map[string]SessionMeta, key string, s model.Session) {
	meta, ok := sessions[key]
	if !ok {
		return
	}
	meta.Started, meta.Updated = widerSpan(meta.Started, meta.Updated, s.Started, s.Updated)
	meta.SharedStarted, meta.SharedUpdated = widerSpan(meta.SharedStarted, meta.SharedUpdated, s.Started, s.Updated)
	sessions[key] = meta
}
