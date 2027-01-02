package index

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

const fixRawVersion = 4

type fixRawDisk struct {
	Version     int
	Pairs       []FixPair
	Redacted    bool
	FixesDigest string
}

func fixesFileDigest(dir string) string {
	b, err := os.ReadFile(fixesPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "absent"
		}
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func invalidateFixesCache() {
	invalidateAllFixes()
}

// writeFixTables writes the raw pairs and the table judged from them, and
// removes both when there are none, as a full build would not write them.
// Atomic, unlike buildFixes: this runs after carrySidecars has copied the live
// tables into the build directory, and the swap ships whatever is there. A
// truncating write that failed partway would ship an undecodable file, which
// ReadFixes reports as no pairs at all — silence until the next full rebuild.
func writeFixTables(dir string, raw []FixPair) {
	writeFixTablesState(dir, raw, false)
}

func writeFixTablesState(dir string, raw []FixPair, preRedacted bool) {
	invalidateFixesFor(dir)
	defer invalidateFixesFor(dir)
	if len(raw) == 0 {
		_ = os.Remove(fixRawPath(dir))
		_ = os.Remove(fixesPath(dir))
		return
	}
	if !preRedacted {
		scrubbed := make([]FixPair, 0, len(raw))
		for _, p := range raw {
			rp, _ := redactFixPair(p)
			scrubbed = append(scrubbed, rp)
		}
		raw = scrubbed
	}
	if kept := judgeFixes(raw); len(kept) > 0 {
		_ = writeGobAtomic(fixesPath(dir), kept)
	} else {
		_ = os.Remove(fixesPath(dir))
	}
	_ = writeGobAtomic(fixRawPath(dir), fixRawDisk{
		Version:     fixRawVersion,
		Pairs:       raw,
		Redacted:    true,
		FixesDigest: fixesFileDigest(dir),
	})
}

// wholeSessionsForFixes returns the sessions in tails whose pairs can have
// changed, read whole from the index in dir, and their keys. A pair runs from
// an error to the remedy after it, so mined from a tail alone an error before
// the tail and its remedy in it were never paired, and a later repeat of the
// error moves the pair. Only a tail that brings a tool record can change them,
// or one of a shared id, whose file can take the row from the copy it named.
// On a read error the tails are mined as they are.
func wholeSessionsForFixes(dir string, m Manifest, tails []model.Session) ([]model.Session, map[string]bool) {
	keys := map[string]bool{}
	for _, s := range tails {
		if m.Sessions[s.Key()].Shared {
			keys[s.Key()] = true
			continue
		}
		for _, msg := range s.Messages {
			if msg.Role != "user" && msg.Role != "assistant" {
				keys[s.Key()] = true
				break
			}
		}
	}
	if len(keys) == 0 {
		return nil, keys
	}
	out, err := rowSessionsFromRecords(dir, m, keys)
	if err != nil {
		return tails, map[string]bool{}
	}
	return out, keys
}

// rowSessionsFromRecords is the sessions of keys as the record log in dir
// holds them, each the copy its row names, in key order.
func rowSessionsFromRecords(dir string, m Manifest, keys map[string]bool) ([]model.Session, error) {
	by := map[string]*model.Session{}
	if err := eachRecordForKeys(filepath.Join(dir, "records.bin"), tablesFromManifest(m), keys, func(r Record) {
		// The row's copy, as a build mines it (see commandSessions).
		if foreignPath(r.SourcePath, m.Sessions[r.Key]) {
			return
		}
		s := by[r.Key]
		if s == nil {
			cp := sessionFromMeta(m.Sessions[r.Key])
			s = &cp
			by[r.Key] = s
		}
		s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time})
	}); err != nil {
		return nil, err
	}
	out := make([]model.Session, 0, len(by))
	for _, k := range sortedKeys(by) {
		out = append(out, *by[k])
	}
	return out, nil
}

// fixSessionsForPass is what a replacing pass mines fixes from: the sessions
// it read again, as commandSessions gives them. A shared id's row is read back
// from the record log in tmp instead, whose manifest is m: the pass may have
// read only the copy the row does not name, or none, when the row's file was
// removed and the index keeps its turns, or a copy took the row from another
// (#5504).
func fixSessionsForPass(tmp string, old, m Manifest, replacements []model.Session, replaced map[string]bool) ([]model.Session, map[string]bool) {
	fromLog := map[string]bool{}
	for k, meta := range m.Sessions {
		was, ok := old.Sessions[k]
		if replaced[k] && (meta.Shared || was.Shared) || !replaced[k] && ok && was.Path != meta.Path {
			fromLog[k] = true
		}
	}
	if len(fromLog) == 0 {
		return commandSessions(replacements, m, nil), replaced
	}
	rows, err := rowSessionsFromRecords(tmp, m, fromLog)
	if err != nil {
		return commandSessions(replacements, m, nil), replaced
	}
	var read []model.Session
	for _, s := range replacements {
		if !fromLog[s.Key()] {
			read = append(read, s)
		}
	}
	keys := maps.Clone(replaced)
	for k := range fromLog {
		keys[k] = true
	}
	return append(commandSessions(read, m, nil), rows...), keys
}

// readFixRaw loads the raw pairs. An index built before them has only the
// served table, whose rows stand in for them: one sighting each, which is all
// the incremental path ever counted. ok is false when neither can be read.
func readFixRaw(dir string) (pairs []FixPair, ok bool) {
	pairs, _, ok = readFixRawState(dir)
	return pairs, ok
}

func readFixRawState(dir string) (pairs []FixPair, redacted bool, ok bool) {
	var disk fixRawDisk
	if err := readGob(fixRawPath(dir), &disk); err == nil {
		if disk.Version == fixRawVersion {
			clean := disk.Redacted && disk.FixesDigest != "" && disk.FixesDigest == fixesFileDigest(dir)
			return disk.Pairs, clean, true
		}
		return nil, false, false
	}
	if _, err := os.Stat(fixRawPath(dir)); err == nil {
		return nil, false, false
	}
	served, torn := readFixesChecked(dir)
	return served, false, !torn
}

// sessionKeys is the set of session keys m holds.
func sessionKeys(m Manifest) map[string]bool {
	keys := make(map[string]bool, len(m.Sessions))
	for k := range m.Sessions {
		keys[k] = true
	}
	return keys
}

// readFixesChecked is ReadFixes that tells a missing table from a torn one:
// torn is a file that is there and will not decode.
func readFixesChecked(dir string) (pairs []FixPair, torn bool) {
	if err := readGob(fixesPath(dir), &pairs); err != nil {
		_, statErr := os.Stat(fixesPath(dir))
		return nil, statErr == nil
	}
	return pairs, false
}

type remineSpan struct {
	key  string
	offs []int64
}

var remineSessionHook func([]model.Message)

func remineRecordOffsets(dir string, f *os.File, size int64, tbl *recordTables) (map[string][]int64, error) {
	byKey := map[string][]int64{}
	var start int64
	if ro, err := readRecordOffsetsFor(dir, f, nil); err == nil {
		if ro.byKey != nil {
			byKey = ro.byKey
		}
		start = ro.covered
	}
	if start < size {
		if _, err := scanRecordOffsets(f, tbl, start, size, byKey); err != nil &&
			!errors.Is(err, io.EOF) &&
			!errors.Is(err, io.ErrUnexpectedEOF) &&
			!errors.Is(err, errShortRecord) {
			return nil, err
		}
	}
	return byKey, nil
}

func remineSpans(dir string, f *os.File, size int64, m Manifest, tbl *recordTables) ([]remineSpan, error) {
	byKey, err := remineRecordOffsets(dir, f, size, tbl)
	if err != nil {
		return nil, err
	}
	spans := make([]remineSpan, 0, len(byKey))
	for k, offs := range byKey {
		if _, ok := m.Sessions[k]; !ok || len(offs) == 0 {
			continue
		}
		slices.Sort(offs)
		spans = append(spans, remineSpan{key: k, offs: offs})
	}
	slices.SortFunc(spans, func(a, b remineSpan) int {
		return cmp.Or(cmp.Compare(a.offs[0], b.offs[0]), cmp.Compare(a.key, b.key))
	})
	return spans, nil
}

// remineFixes mines the pair table of the store in dir one session at a time so
// peak heap stays bounded by active worker sessions rather than the whole log.
func remineFixes(dir string) {
	m, err := readManifest(dir)
	if err != nil {
		return
	}
	tbl := tablesFromManifest(m)
	f, err := openIndexFile(filepath.Join(dir, "records.bin"))
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return
	}
	spans, err := remineSpans(dir, f, fi.Size(), m, tbl)
	if err != nil {
		return
	}

	perSession := make([][]FixPair, len(spans))
	var readFailed atomic.Bool
	parallelForRanked(len(spans), func(i int) {
		if readFailed.Load() {
			return
		}
		sp := spans[i]
		meta := m.Sessions[sp.key]
		var msgs []model.Message
		if err := eachRecordAt(f, sp.offs, tbl, func(r Record) {
			if r.Key != sp.key || foreignPath(r.SourcePath, meta) {
				return
			}
			msgs = append(msgs, model.Message{Role: r.Role, Text: r.Text, Time: r.Time})
		}); err != nil {
			readFailed.Store(true)
			return
		}
		if remineSessionHook != nil {
			remineSessionHook(msgs)
		}
		if len(msgs) > 0 {
			perSession[i] = fixPairsIn(msgs, sp.key, meta.Project)
		}
		spans[i].offs = nil
	})
	if readFailed.Load() {
		return
	}

	total := 0
	for _, ps := range perSession {
		total += len(ps)
	}
	all := make([]FixPair, 0, total)
	for i, ps := range perSession {
		all = append(all, ps...)
		perSession[i] = nil
	}
	writeFixTables(dir, all)
}

// ReadFixes loads the mined pairs. An index built before they existed simply
// has none.
func ReadFixes(dir string) []FixPair {
	if dir == "" {
		dir = DefaultDir()
	}
	if err := ensureVaultUnlocked(dir); err != nil {
		return nil
	}
	p := fixesPath(dir)
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	norm := normSnapshotDir(dir)
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	if snap.fixesOK && sameGeneration(snap.fixesFI, fi) {
		snapshots.touchLocked(norm)
		cached := snap.fixesPairs
		snapshots.mu.Unlock()
		return filterVisibleFixes(dir, cached)
	}
	wantEpoch := snap.epoch
	snapshots.mu.Unlock()
	var out []FixPair
	if err := readGob(p, &out); err != nil {
		return nil
	}
	storeFixesAtEpoch(dir, wantEpoch, fi, out)
	return filterVisibleFixes(dir, out)
}

func filterVisibleFixes(dir string, fixes []FixPair) []FixPair {
	visible := filterTombstonedFixes(dir, fixes)
	if len(visible) == 0 {
		return visible
	}
	isIgnored := fixIgnoreGate(dir)
	var out []FixPair
	for i, p := range visible {
		if isIgnored(p) {
			if out == nil {
				out = make([]FixPair, i, len(visible)-1)
				copy(out, visible[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, p)
		}
	}
	if out == nil {
		return visible
	}
	return out
}

func filterTombstonedFixes(dir string, fixes []FixPair) []FixPair {
	if len(fixes) == 0 || !hasTombstones(dir) {
		return slices.Clone(fixes)
	}
	dead := readTombstonesAt(dir)
	if len(dead) == 0 {
		return slices.Clone(fixes)
	}
	raw, rawErr := readManifestCached(dir)
	var out []FixPair
	for i, p := range fixes {
		drop := false
		if p.Key != "" {
			if dead[p.Key] {
				drop = true
			} else if rawErr == nil {
				if meta, ok := raw.Sessions[p.Key]; ok && isTombstonedMeta(meta, dead) {
					drop = true
				}
			}
		}
		if drop {
			if out == nil {
				out = make([]FixPair, i, len(fixes)-1)
				copy(out, fixes[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, p)
		}
	}
	if out == nil {
		return slices.Clone(fixes)
	}
	return out
}

// fixSignaturesFor is the set of error signatures the text asks about.
//
// Ordinarily every line is hashed the way it was at ingest. The fallback is for
// a line deja stored and could not read back: the shell-position rule (#3445)
// recognises `zsh:1: no matches found: …` and stores the normalised line
// without the marker, so the stored line is not friction on its own — and 106
// of the 1,310 error lines on a real store are that shape. `deja fix` then
// answered "nothing recorded for that line" and suggested, as the closest it
// held, the very line it had just been given.
func fixSignaturesFor(dir, text string) map[uint64]bool {
	sigs := map[uint64]bool{}
	want := map[string]bool{}
	for raw := range strings.SplitSeq(text, "\n") {
		if line, ok := FrictionLine(raw); ok {
			sigs[frictionHash(line)] = true
			// `go test` separates `FAIL` and the package path with a tab,
			// which SafeLine flattens to a space when `deja friction` or
			// `deja fix`'s own hint prints the line.
			if rest, ok := strings.CutPrefix(line, "FAIL "); ok {
				sigs[frictionHash("FAIL\t"+strings.TrimSpace(rest))] = true
			}
		}
		if l := strings.Join(strings.Fields(strings.ToLower(raw)), " "); l != "" {
			want[l] = true
		}
	}
	if len(want) == 0 {
		return sigs
	}
	for _, p := range ReadFixes(dir) {
		if want[strings.Join(strings.Fields(strings.ToLower(p.Error)), " ")] {
			sigs[p.Sig] = true
		}
	}
	return sigs
}

func fixIgnoreGate(dir string) func(FixPair) bool {
	var (
		loaded      bool
		m           Manifest
		pol         policy.Policy
		excluded    map[string]bool
		exclProject sources.Excluder
		touched     map[string]bool
	)
	return func(p FixPair) bool {
		if !loaded {
			if dir == "" {
				dir = DefaultDir()
			}
			m, _ = readVisibleManifest(dir)
			pol = policy.Load()
			excluded = excludedHarnesses()
			exclProject = sources.NewExcluder()
			loaded = true
		}
		if exclProject.Match(p.Project) {
			return true
		}
		if p.Edit != "" && pol.Ignored(p.Edit, p.Project) {
			return true
		}
		if p.Key != "" {
			if meta, ok := m.Sessions[p.Key]; ok {
				return metaIgnoredOrExcluded(pol, excluded, meta)
			}
		}
		if touched == nil {
			touched = ProjectsTouchedByIgnore(dir)
		}
		return touched[p.Project]
	}
}

// FixesFor returns the commands that followed this error before, newest first.
// The text can be a whole pasted stack trace: every line is tried, so the
// caller does not have to know which one carries the signature. allow, when
// non-nil, gates each pair by its project — the caller applies its trust
// policy here, since this package sits below policy.
func FixesFor(dir, text string, limit int, allow func(project string) bool) []FixPair {
	return FixesForCommand(dir, "", text, limit, allow)
}

// FixesForCommand is FixesFor for a failure whose command is known. A pair
// that matches only on what the shell said about the command line (a parse
// error, a program it could not find that this command does not run) is kept
// only when its command is this one, or this one corrected: the shell's
// complaint is the same for any command that trips it, and the next command
// of another session that tripped it is that session's work.
func FixesForCommand(dir, command, text string, limit int, allow func(project string) bool) []FixPair {
	if IsInlineOrBareSyntaxFailure(command, text) {
		return nil
	}
	if limit <= 0 {
		limit = 3
	}
	sigs := fixSignaturesFor(dir, text)
	if len(sigs) == 0 {
		return nil
	}
	shell := shellOnlySigs(text, command, sigs)
	timeoutOnly := timeoutOnlySigs(text, sigs)
	var out, alsoOut, held, alsoHeld []FixPair
	for _, p := range ReadFixes(dir) {
		if !p.answers(sigs) {
			continue
		}
		if len(shell) > 0 && !p.answers(without(sigs, shell)) && !sameFailingCommand(p, command) {
			continue
		}
		if len(timeoutOnly) > 0 && !p.answers(without(sigs, timeoutOnly)) && !sameFailingCommand(p, command) {
			continue
		}
		if nonServableFixPair(p) {
			continue
		}
		if !sigs[p.Sig] && (p.Repaired || p.Substitute) && !repairedAlsoAnswers(p, text, command) {
			continue
		}
		// One session doing something after an error is not evidence that it
		// worked; it is half of it. Held back, not thrown away: a caller that
		// says so when it speaks can have them once the confirmed pairs are
		// exhausted, which is most of the time — measured over 1057 real
		// failures on one machine, 112 had a confirmed pair and 373 more had
		// only this.
		if p.Candidate {
			if sigs[p.Sig] {
				held = append(held, p)
			} else {
				alsoHeld = append(alsoHeld, p)
			}
			continue
		}
		if allow != nil && !allow(p.Project) {
			continue
		}
		if sigs[p.Sig] {
			out = append(out, p)
			if len(out) >= limit {
				break
			}
		} else {
			alsoOut = append(alsoOut, p)
		}
	}
	for _, p := range alsoOut {
		if len(out) >= limit {
			break
		}
		out = append(out, p)
	}
	// Confirmed first, always. What is held goes behind them and only when
	// nothing was confirmed, so a pair two sessions agree on is never displaced
	// by a single sighting.
	if len(out) == 0 {
		for _, p := range append(held, alsoHeld...) {
			if allow != nil && !allow(p.Project) {
				continue
			}
			out = append(out, p)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// repairedAlsoAnswers reports whether a Repaired or Substitute pair can answer
// a query that matched only p.Also (not p.Sig).
//
// A repaired test run (`go test -run TestX -v ./pkg`) or shell/env rewrite
// (`timeout` dropped, glob quoted) entered the table on one sighting for p.Sig
// and must not answer a generic secondary line like `FAIL\tpkg` on its own. A
// real action remedy that shares a distinctive term with the matched secondary
// line (such as pip's second refusal line naming the same package as a mirror
// install) or matches the caller's failing command still answers.
func repairedAlsoAnswers(p FixPair, text, command string) bool {
	if sameFailingCommand(p, command) {
		return true
	}
	if p.Command == "" || isShellOrEnvError(p.Error) || investigationCommand(p.Command) || VerifyCommand(p.Command) {
		return false
	}
	for raw := range strings.SplitSeq(text, "\n") {
		line, ok := FrictionLine(raw)
		if !ok {
			continue
		}
		matched := slices.Contains(p.Also, frictionHash(line))
		if !matched {
			if rest, ok := strings.CutPrefix(line, "FAIL "); ok {
				matched = slices.Contains(p.Also, frictionHash("FAIL\t"+strings.TrimSpace(rest)))
			}
		}
		if matched && !namedTestFailure(line) && sharesTerm(line, p.Command) {
			return true
		}
	}
	return false
}

// remedyIsTheFailure drops a pair whose remedy is the command that produced
// the error. A repaired pair keeps the failing command beside the corrected
// one, and when the two are the same command the line reads "ran next: X /
// after this failed: X" — deja telling an agent to run again what just failed,
// which is a loop rather than a remedy. The two strings are not equal:
// a stored command carries its exit status, so the comparison is on the
// command alone. In real-world stores, 1 of the 7 served pairs that carry
// a failing command (#3720).
func remedyIsTheFailure(p FixPair) bool {
	if p.Failed == "" || p.Command == "" {
		return false
	}
	return normalizeCommand(p.Failed) == normalizeCommand(p.Command)
}

// IsViewerFixPair reports whether a stored pair originated from viewer stdout
// (`rg`, `grep`, `cat`, `git diff`, etc.) or grep/source noise rather than a
// real command or test failure. Shell-level invocation failures stay eligible.
func IsViewerFixPair(p FixPair) bool {
	if p.Failed != "" && !isShellOrEnvError(p.Error) && ViewerCommand(normalizeCommand(p.Failed)) {
		return true
	}
	trimmed := trimEnvelopeLabel(strings.TrimSpace(p.Error))
	if looksLikeGrepContextLine(trimmed) {
		return true
	}
	norm := normalizeFriction(trimmed)
	if namedTestFailure(norm) {
		return false
	}
	return looksLikeGrepContextLine(norm) || looksLikeSource(norm)
}

// remedyIsIrreversible drops a pair whose remedy cannot be taken back: a merge,
// a deleted branch, a force push, a hard reset, a dropped stash, a recursive
// delete, a change to a cluster, a database emptied or migrated backwards. What
// a session did next after an error is often just the next step of its own work,
// and when that step is one of these it gets handed to an agent at the moment it
// is stuck. Over 396 real hints, 27 were such commands and 24 of them had
// nothing to do with the error.
func remedyIsIrreversible(cmd string) bool {
	for _, seg := range strings.FieldsFunc(normalizeCommand(cmd), func(r rune) bool {
		return r == ';' || r == '|' || r == '&' || r == '\n'
	}) {
		w := strings.Fields(seg)
		has := func(words ...string) bool {
			for _, x := range words {
				if slices.Contains(w, x) {
					return true
				}
			}
			return false
		}
		for len(w) > 0 && (strings.Contains(w[0], "=") || w[0] == "rtk" || w[0] == "sudo") {
			w = w[1:]
		}
		if len(w) < 2 {
			continue
		}
		sub := ""
		for _, y := range w[1:] {
			if !strings.HasPrefix(y, "-") {
				sub = y
				break
			}
		}
		switch w[0] {
		case "git":
			switch sub {
			case "push":
				if has("--delete", "-d", "--force", "-f", "--force-with-lease", "--mirror") {
					return true
				}
			case "branch":
				if has("-D", "-d", "--delete") {
					return true
				}
			case "reset":
				if has("--hard") {
					return true
				}
			case "stash":
				if has("drop", "clear") {
					return true
				}
			case "clean":
				return true
			}
		case "gh":
			if has("merge", "delete", "--admin", "--delete-branch") {
				return true
			}
		case "rm":
			if has("-rf", "-fr", "-r", "-R", "--recursive") {
				return true
			}
		case "kubectl", "helm":
			if has("delete", "apply", "patch", "scale", "drain", "rollout", "uninstall", "upgrade", "install") {
				return true
			}
			// Anything at all against a production namespace.
			for _, y := range w {
				if strings.Contains(y, "prod") {
					return true
				}
			}
		default:
			if dropsDatabaseState(w) {
				return true
			}
		}
	}
	return false
}

// dropsDatabaseState reports a migration run backwards or a database emptied
// through Django, Alembic or Flask-Migrate, whatever runs the tool: `python`,
// `uv run` and `docker compose exec web` all put it further along the line.
func dropsDatabaseState(w []string) bool {
	for i, x := range w {
		args := w[i+1:]
		switch filepath.Base(x) {
		case "manage.py":
			return len(args) > 0 && (args[0] == "flush" || args[0] == "reset_db" ||
				args[0] == "migrate" && slices.Contains(args, "zero"))
		case "alembic":
			if slices.Contains(args, "downgrade") {
				return true
			}
		case "flask":
			return slices.Contains(args, "db") && slices.Contains(args, "downgrade")
		}
	}
	return false
}

// FixCandidateSeen reports whether deja is holding an unconfirmed sighting for
// this error: something WAS run after it once, which is not yet evidence that
// it worked. The command that says "nothing ran after that error" asks first,
// so it does not deny holding what it is holding (#2282).
func FixCandidateSeen(dir, text string, allow func(project string) bool) bool {
	if IsInlineOrBareSyntaxFailure("", text) {
		return false
	}
	sigs := fixSignaturesFor(dir, text)
	if len(sigs) == 0 {
		return false
	}
	for _, p := range ReadFixes(dir) {
		if !p.answers(sigs) || !p.Candidate {
			continue
		}
		// A sighting FixesFor would drop is not one a second session can
		// promote into an answer, so it is not "waiting for a second sighting".
		if nonServableFixPair(p) {
			continue
		}
		if !sigs[p.Sig] && (p.Repaired || p.Substitute) && !repairedAlsoAnswers(p, text, "") {
			continue
		}
		if allow != nil && !allow(p.Project) {
			continue
		}
		return true
	}
	return false
}

// FixWithheldAsIrreversible reports whether something did run after this error
// and every such remedy was a command FixesFor refuses to hand over — a merge,
// a force push, a deletion. The empty answer said "no session ran a command
// after that error", which is false exactly then: the store holds the pair and
// deja chose not to show it.
func FixWithheldAsIrreversible(dir, text string, allow func(project string) bool) bool {
	if IsInlineOrBareSyntaxFailure("", text) {
		return false
	}
	sigs := fixSignaturesFor(dir, text)
	if len(sigs) == 0 {
		return false
	}
	for _, p := range ReadFixes(dir) {
		if !p.answers(sigs) || !remedyIsIrreversible(p.Command) {
			continue
		}
		if allow != nil && !allow(p.Project) {
			continue
		}
		return true
	}
	return false
}

// CanSuggestError requires a confirmed, usable remedy before a partial match
// can suggest this error line. Exact lookups can also show unconfirmed pairs.
func (p FixPair) CanSuggestError() bool {
	return p.Error != "" && !p.Candidate && !nonServableFixPair(p)
}

// nonServableFixPair reports whether p is a remedy FixesFor and
// FixCandidateSeen must never surface: the failure echoed back, an
// irreversible command, an abandonment or VCS workflow command that did not
// itself repair or substitute the failing command, a non-source edit path,
// or a viewer command.
func nonServableFixPair(p FixPair) bool {
	return IsInlineOrBareSyntaxFailure(p.Failed, p.Error) ||
		remedyIsTheFailure(p) ||
		remedyIsIrreversible(p.Command) ||
		(!p.Repaired && !p.Substitute && isAbandonmentOrWorkflowCmd(p.Command)) ||
		(p.Edit != "" && !looksLikeEditedPath(p.Edit)) ||
		IsViewerFixPair(p)
}

// RecurringFix retains one citation per session, newest occurrence first.
type RecurringFix struct {
	Pair     FixPair
	Sessions []SessionMeta
}

// RecurringFixes groups raw sightings because the served table keeps only one
// row per fix, even across projects. Apply eligibility before confirmation.
func RecurringFixes(dir string, cutoff time.Time, eligible func(SessionMeta) bool) []RecurringFix {
	if dir == "" {
		dir = DefaultDir()
	}
	// readFixRaw falls back to the served table for legacy index updates.
	if _, err := os.Stat(fixRawPath(dir)); err != nil {
		return nil
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil
	}
	raw, ok := readFixRaw(dir)
	if !ok {
		return nil
	}
	pol, excluded := metaIgnoredOrExcludedLoad()
	exclProject := sources.NewExcluder()
	type identity struct{ project, fix string }
	type group struct {
		RecurringFix
		seen map[string]bool
	}
	groups := map[identity]*group{}
	// Date undated tool rows before sorting so the newest session leads each group.
	for i := range raw {
		if raw[i].When.IsZero() {
			raw[i].When = m.Sessions[raw[i].Key].Updated
		}
	}
	slices.SortStableFunc(raw, func(a, b FixPair) int {
		return cmp.Or(b.When.Compare(a.When), strings.Compare(a.Key, b.Key),
			cmp.Compare(a.Sig, b.Sig), strings.Compare(a.Command, b.Command))
	})
	var ordered []*group
	for _, p := range raw {
		if p.When.Before(cutoff) || p.Candidate || p.Edit != "" || BareCommand(p.Command) == "" {
			continue
		}
		meta, ok := m.Sessions[p.Key]
		if !ok || metaIgnoredOrExcluded(pol, excluded, meta) || exclProject.Match(meta.Project) || (eligible != nil && !eligible(meta)) {
			continue
		}
		// At the two-session threshold these are the same confirmation
		// conditions as judgeFixes, without its global cap and deduplication.
		if nonServableFixPair(p) || (!selfEvidentPair(p) && !repetitionConfirms(p)) {
			continue
		}
		id := identity{meta.Project, fixKey(p)}
		g := groups[id]
		if g == nil {
			g = &group{seen: map[string]bool{}}
			g.Pair = p
			groups[id] = g
			ordered = append(ordered, g)
		}
		if g.Pair.Failed == "" {
			g.Pair.Failed = p.Failed
		}
		if !g.seen[p.Key] {
			g.seen[p.Key] = true
			g.Sessions = append(g.Sessions, meta)
		}
	}
	var out []RecurringFix
	for _, g := range ordered {
		if len(g.Sessions) >= 2 {
			out = append(out, g.RecurringFix)
		}
	}
	return out
}
