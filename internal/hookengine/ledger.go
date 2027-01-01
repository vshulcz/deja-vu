package hookengine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func init() {
	vault.RegisterMigrator("hookengine", migrateLedgerSidecar)
}

func migrateLedgerSidecar(indexDir string, dek []byte) error {
	if len(dek) == 0 || strings.TrimSpace(indexDir) == "" {
		return nil
	}
	path := indexDir + ".hookseen"
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var out []string
	changed := false
	for line := range strings.SplitSeq(string(b), "\n") {
		if line == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, vault.NoteLinePrefix) {
			if _, err := vault.OpenLine(dek, vault.DomainSidecar, trimmed); err == nil {
				out = append(out, trimmed)
				continue
			}
		}
		sealed, err := vault.SealLine(dek, vault.DomainSidecar, []byte(line))
		if err != nil {
			return err
		}
		out = append(out, sealed)
		changed = true
	}
	if !changed {
		return nil
	}
	body := ""
	if len(out) > 0 {
		body = strings.Join(out, "\n") + "\n"
	}
	return atomicfile.Write(path, []byte(body), 0o600)
}

func ledgerDEK(path string) ([]byte, error) {
	return vault.CheckUnlocked(strings.TrimSuffix(path, ".hookseen"))
}

type ledgerEntry struct {
	raw   string
	plain string
}

func decodeLedgerEntries(dek, b []byte) ([]ledgerEntry, bool) {
	if len(dek) == 0 {
		if bytes.Contains(b, []byte(vault.NoteLinePrefix)) {
			return nil, false
		}
		var out []ledgerEntry
		for line := range strings.SplitSeq(string(b), "\n") {
			if line == "" {
				continue
			}
			out = append(out, ledgerEntry{raw: line, plain: line})
		}
		return out, true
	}
	var out []ledgerEntry
	for line := range strings.SplitSeq(string(b), "\n") {
		if line == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, vault.NoteLinePrefix) {
			plain, err := vault.OpenLine(dek, vault.DomainSidecar, trimmed)
			if err != nil {
				continue
			}
			out = append(out, ledgerEntry{raw: trimmed, plain: string(plain)})
			continue
		}
		out = append(out, ledgerEntry{raw: line, plain: line})
	}
	return out, true
}

func encodeLedgerLine(dek []byte, plain string) (string, error) {
	if len(dek) == 0 {
		return plain, nil
	}
	return vault.SealLine(dek, vault.DomainSidecar, []byte(plain))
}

// Key prefixes and limits shared across hook dedupe ledgers.
const (
	SessionStartKeyPrefix    = "start:"
	OnceDigestPrefix         = "once:"
	AgyDigestPrefix          = "agy:"
	AgyCompactPrefix         = "agy-compact:"
	SpawnReaderPrefix        = "task:"
	DigestSeenPrefix         = "digest:"
	OnceDigestMarker         = "once-digest"
	CompactionMarksKept      = 1000
	DefaultLedgerRotateBytes = 1 << 20

	ledgerTailLines = 4000
)

var ledgerLockRegistry sync.Map

func ledgerMutexFor(lockPath string) *sync.Mutex {
	key := filepath.Clean(lockPath)
	if v, ok := ledgerLockRegistry.Load(key); ok {
		if mu, ok := v.(*sync.Mutex); ok {
			return mu
		}
	}
	actual, _ := ledgerLockRegistry.LoadOrStore(key, &sync.Mutex{})
	if mu, ok := actual.(*sync.Mutex); ok {
		return mu
	}
	return &sync.Mutex{}
}

// SeenKey maps whitespace and control characters to underscores so an arbitrary
// session identifier stays one whitespace-separated field in .hookseen.
func SeenKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return '_'
		}
		return r
	}, s)
}

// IsSeenField reports whether s is non-empty and safe to store verbatim as a
// single whitespace-separated field in .hookseen.
func IsSeenField(s string) bool {
	return s != "" && SeenKey(s) == s
}

// IsPrefixedKey reports whether key carries a reserved deja ledger prefix.
func IsPrefixedKey(key string) bool {
	for _, p := range []string{SessionStartKeyPrefix, OnceDigestPrefix, AgyDigestPrefix, AgyCompactPrefix} {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// OnceDigestKey returns the ledger key used for one-shot session markers.
func OnceDigestKey(sessionID string) string {
	return OnceDigestPrefix + sessionID
}

// AgyDigestKey returns the ledger key storing per-conversation Antigravity
// prompt dedupe markers.
func AgyDigestKey(conversationID string) string {
	return AgyDigestPrefix + conversationID
}

// AgyCompactKey returns the ledger key storing Antigravity checkpoint markers.
func AgyCompactKey(conversationID string) string {
	return AgyCompactPrefix + conversationID
}

// ShortHash returns a deterministic FNV-1a 64-bit hex fingerprint for dedupe
// tokens.
func ShortHash(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return strconv.FormatUint(h.Sum64(), 16)
}

// BlockFingerprint hashes whitespace-normalized recall text for session-level
// duplicate suppression.
func BlockFingerprint(body string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(body), " ")))
	return hex.EncodeToString(sum[:8])
}

// AskKey returns the order-independent question dedupe token for search terms.
func AskKey(terms []string) string {
	sorted := slices.Clone(terms)
	slices.Sort(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, " ")))
	return "ask:" + hex.EncodeToString(sum[:8])
}

// SeenLines is a snapshot of lines read from a .hookseen dedupe ledger.
type SeenLines []string

// Injected returns the set of tokens recorded against sid.
func (sl SeenLines) Injected(sid string) map[string]bool {
	out := map[string]bool{}
	if sid == "" {
		return out
	}
	key := SeenKey(sid)
	for _, line := range sl {
		parts := strings.Fields(line)
		if len(parts) >= 2 && parts[0] == key {
			out[parts[1]] = true
		}
	}
	return out
}

// Recent returns up to window most recently recorded tokens for sid.
func (sl SeenLines) Recent(sid string, window int) map[string]bool {
	out := map[string]bool{}
	if sid == "" || window <= 0 {
		return out
	}
	key := SeenKey(sid)
	kept := 0
	for i := len(sl) - 1; i >= 0 && kept < window; i-- {
		parts := strings.Fields(sl[i])
		if len(parts) < 2 || parts[0] != key {
			continue
		}
		kept++
		out[parts[1]] = true
	}
	return out
}

// RecentInProject returns up to window most recently recorded tokens for
// project across sessions.
func (sl SeenLines) RecentInProject(project string, window int) map[string]bool {
	out := map[string]bool{}
	if project == "" || window <= 0 {
		return out
	}
	kept := 0
	for i := len(sl) - 1; i >= 0 && kept < window; i-- {
		parts := strings.Fields(sl[i])
		if len(parts) < 4 || parts[3] != project {
			continue
		}
		kept++
		out[parts[1]] = true
	}
	return out
}

// Asked reports whether sid asked key within window relative to now.
func (sl SeenLines) Asked(sid, key string, window time.Duration) bool {
	return sl.AskedWithin(sid, key, time.Now().UTC(), window)
}

// AskedWithin reports whether sid asked key within window relative to ref.
func (sl SeenLines) AskedWithin(sid, key string, ref time.Time, window time.Duration) bool {
	if sid == "" || key == "" || window <= 0 {
		return false
	}
	want := SeenKey(sid)
	cutoff := ref.UTC().Add(-window)
	for _, s := range slices.Backward(sl) {
		parts := strings.Fields(s)
		if len(parts) < 3 || parts[0] != want || parts[1] != key {
			continue
		}
		t, err := time.Parse(time.RFC3339, parts[2])
		if err != nil {
			return false
		}
		return t.After(cutoff)
	}
	return false
}

// Ledger manages locked transactions and atomic rewrites on a .hookseen file.
type Ledger struct {
	path        string
	lockPath    string
	rotateBytes int64
	now         func() time.Time
}

// NewLedger returns a Ledger managing the .hookseen sidecar beside indexDir.
func NewLedger(indexDir string) *Ledger {
	if strings.TrimSpace(indexDir) == "" {
		return &Ledger{
			rotateBytes: DefaultLedgerRotateBytes,
			now:         func() time.Time { return time.Now().UTC() },
		}
	}
	return &Ledger{
		path:        indexDir + ".hookseen",
		lockPath:    indexDir + ".hookseen.lock",
		rotateBytes: DefaultLedgerRotateBytes,
		now:         func() time.Time { return time.Now().UTC() },
	}
}

// Lock acquires the in-process mutex and cross-process advisory lock for the
// ledger, returning an unlocked SeenTx handle valid until release is called.
// Callers must invoke methods on the returned SeenTx while locked rather than
// calling lock-acquiring methods on Ledger, which would self-deadlock.
func (l *Ledger) Lock() (tx *SeenTx, release func(), contended bool) {
	if l == nil || l.path == "" {
		return &SeenTx{ledger: l}, func() {}, false
	}
	mu := ledgerMutexFor(l.lockPath)
	inProcContended := !mu.TryLock()
	if inProcContended {
		mu.Lock()
	}
	_ = atomicfile.MkdirSharedAll(filepath.Dir(l.lockPath))
	advRelease, ok, busy := atomicfile.TakeAdvisoryLock(l.lockPath, false)
	if !ok && busy {
		inProcContended = true
		for attempt := 0; attempt < 12 && !ok && busy; attempt++ {
			time.Sleep(2 * time.Millisecond)
			advRelease, ok, busy = atomicfile.TakeAdvisoryLock(l.lockPath, false)
		}
	}
	contended = inProcContended || !ok
	var once sync.Once
	tx = &SeenTx{ledger: l, owned: ok}
	release = func() {
		once.Do(func() {
			if advRelease != nil {
				advRelease()
			}
			mu.Unlock()
		})
	}
	return tx, release, contended
}

// Read returns a snapshot of the ledger lines, or nil when unreadable.
func (l *Ledger) Read() SeenLines {
	if l == nil || l.path == "" {
		return nil
	}
	dek, err := ledgerDEK(l.path)
	if err != nil {
		return nil
	}
	if len(dek) == 32 {
		defer clear(dek)
	}
	b, err := os.ReadFile(l.path)
	if err != nil {
		return nil
	}
	entries, ok := decodeLedgerEntries(dek, b)
	if !ok {
		return nil
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.plain
	}
	return SeenLines(out)
}

// RecordIDs locks the ledger and appends sid -> id tokens.
func (l *Ledger) RecordIDs(sid string, ids ...string) {
	tx, release, _ := l.Lock()
	defer release()
	tx.RecordIDs(sid, ids...)
}

// RecordForProject locks the ledger and appends sid -> id entries stamped with
// UTC timestamp and optional project name.
func (l *Ledger) RecordForProject(sid, project string, ids ...string) {
	tx, release, _ := l.Lock()
	defer release()
	tx.RecordForProject(sid, project, ids...)
}

// ForgetSessions locks the ledger and removes entries for the given session
// identifiers while preserving compaction delivery marks.
func (l *Ledger) ForgetSessions(sids ...string) {
	tx, release, _ := l.Lock()
	defer release()
	tx.ForgetSessions(sids...)
}

// ClaimOnce locks the ledger, checks whether token is already recorded under
// key, and if not records it and returns true.
func (l *Ledger) ClaimOnce(key, token string) bool {
	tx, release, _ := l.Lock()
	defer release()
	return tx.ClaimOnce(key, token)
}

// ForgetCheckpoint locks the ledger, claims the checkpoint marker once for
// conversationID, and forgets all prior conversation rows in one rewrite.
func (l *Ledger) ForgetCheckpoint(conversationID, marker string) bool {
	tx, release, _ := l.Lock()
	defer release()
	return tx.ForgetCheckpoint(conversationID, marker)
}

// SeenTx operates on the ledger inside an active Lock() transaction.
type SeenTx struct {
	ledger *Ledger
	owned  bool
}

// Owned reports whether the transaction holds the cross-process advisory lock.
func (tx *SeenTx) Owned() bool {
	return tx != nil && tx.owned
}

// Load reads the current ledger snapshot under the active transaction.
func (tx *SeenTx) Load() SeenLines {
	if tx == nil || tx.ledger == nil {
		return nil
	}
	return tx.ledger.Read()
}

// RecordIDs appends sid -> id tokens under the active transaction.
func (tx *SeenTx) RecordIDs(sid string, ids ...string) {
	tx.appendRecords(sid, "", "", ids)
}

// RecordForProject appends timestamped (and optionally project-scoped) entries
// for sid -> ids under the active transaction.
func (tx *SeenTx) RecordForProject(sid, project string, ids ...string) {
	if tx == nil || tx.ledger == nil {
		return
	}
	stamp := tx.ledger.now().UTC().Format(time.RFC3339)
	tx.appendRecords(sid, stamp, project, ids)
}

func (tx *SeenTx) appendRecords(sid, stamp, project string, ids []string) bool {
	if tx == nil || !tx.owned || tx.ledger == nil || tx.ledger.path == "" || sid == "" {
		return false
	}
	p := tx.ledger.path
	dek, err := ledgerDEK(p)
	if err != nil {
		return false
	}
	if len(dek) == 32 {
		defer clear(dek)
	}
	if tx.ledger.rotateBytes > 0 {
		if fi, stErr := os.Stat(p); stErr == nil && fi.Size() > tx.ledger.rotateBytes {
			RotateFile(p, sid)
		}
	}
	f, err := atomicfile.OpenSharedFile(p, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if atomicfile.EndsMidLine(f) {
		_, _ = f.WriteString("\n")
	}
	sKey := SeenKey(sid)
	var buf, lineBuf strings.Builder
	for _, id := range ids {
		if !IsSeenField(id) {
			continue
		}
		lineBuf.Reset()
		lineBuf.WriteString(sKey)
		lineBuf.WriteByte(' ')
		lineBuf.WriteString(id)
		if stamp != "" {
			lineBuf.WriteByte(' ')
			lineBuf.WriteString(stamp)
			if project != "" {
				lineBuf.WriteByte(' ')
				lineBuf.WriteString(project)
			}
		}
		encoded, encErr := encodeLedgerLine(dek, lineBuf.String())
		if encErr != nil {
			return false
		}
		buf.WriteString(encoded)
		buf.WriteByte('\n')
	}
	if buf.Len() == 0 {
		return false
	}
	_, err = f.WriteString(buf.String())
	return err == nil
}

// ForgetSessions removes rows for each non-empty session identifier (plus its
// start:/once: companion keys when unprefixed) in a single atomic rewrite,
// preserving compaction delivery marks.
func (tx *SeenTx) ForgetSessions(sids ...string) {
	tx.rewriteOmitting(sids, nil, false)
}

// ClaimOnce checks under the active lock whether token is already recorded for
// key, recording it if absent.
func (tx *SeenTx) ClaimOnce(key, token string) bool {
	if tx == nil || !tx.owned || tx.ledger == nil || tx.ledger.path == "" {
		return false
	}
	if strings.TrimSpace(key) == "" || !IsSeenField(token) {
		return false
	}
	if tx.Load().Injected(key)[token] {
		return false
	}
	return tx.appendRecords(key, "", "", []string{token})
}

// ForgetCheckpoint records an idempotent compaction marker for conversationID
// and clears its prior prompt/digest/start rows in a single atomic rewrite.
func (tx *SeenTx) ForgetCheckpoint(conversationID, marker string) bool {
	if tx == nil || !tx.owned || tx.ledger == nil || tx.ledger.path == "" {
		return false
	}
	if strings.TrimSpace(conversationID) == "" || strings.TrimSpace(marker) == "" {
		return false
	}
	key := AgyCompactKey(conversationID)
	priorCheckpoints := len(tx.Load().Injected(key))
	token := "checkpoint:" + ShortHash(marker)
	if tx.Load().Injected(key)[token] {
		return false
	}
	checkpointLine := SeenKey(key) + " " + token
	return tx.rewriteOmitting([]string{conversationID, AgyDigestKey(conversationID)}, []string{checkpointLine}, priorCheckpoints >= 1)
}

func isDurableAcrossCompaction(tok string, keepDisclaimer bool) bool {
	for _, prefix := range []string{
		"compaction:",
		"plan:note:",
		"plan:dec:",
		"plan:exp:",
		"plan:cmd:",
		"midrefresh:body:",
		"midrefresh:rules:",
		"midrefresh:failbody:",
		"midrefresh:failrules:",
		"midrefresh:failgoal:",
		"midrefresh:thrash:",
		"agy-once:",
		"tool:",
		"filerule:",
		"filehist:",
		"blk:",
		"radar:",
		"exp:",
		"coord:",
		"fix:",
		"prompt:rc:",
		"prompt:lt:",
	} {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return keepDisclaimer && (tok == "frame:disclaimer:v1" || tok == "frame:disclaimer-rule:v1")
}

func (tx *SeenTx) rewriteOmitting(sids, appendLines []string, keepDisclaimer bool) bool {
	if tx == nil || !tx.owned || tx.ledger == nil || tx.ledger.path == "" {
		return false
	}
	p := tx.ledger.path
	dek, err := ledgerDEK(p)
	if err != nil {
		return false
	}
	if len(dek) == 32 {
		defer clear(dek)
	}
	keys := make(map[string]bool)
	for _, sid := range sids {
		if sid == "" {
			continue
		}
		key := SeenKey(sid)
		keys[key] = true
		if !IsPrefixedKey(key) {
			keys[SeenKey(SessionStartKeyPrefix+sid)] = true
			keys[SeenKey(OnceDigestKey(sid))] = true
		}
	}
	if len(keys) == 0 && len(appendLines) == 0 {
		return false
	}
	sealAll := func(lines []string) ([]string, error) {
		if len(dek) == 0 || len(lines) == 0 {
			return lines, nil
		}
		sealed := make([]string, 0, len(lines))
		for _, ln := range lines {
			s, encErr := encodeLedgerLine(dek, ln)
			if encErr != nil {
				return nil, encErr
			}
			sealed = append(sealed, s)
		}
		return sealed, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) && len(appendLines) > 0 {
			if sealed, serr := sealAll(appendLines); serr == nil {
				return atomicfile.Write(p, []byte(strings.Join(sealed, "\n")+"\n"), 0o600) == nil
			}
		}
		return false
	}
	entries, ok := decodeLedgerEntries(dek, b)
	if !ok {
		return false
	}
	var kept []string
	for _, e := range entries {
		if parts := strings.Fields(e.plain); len(parts) >= 2 && keys[parts[0]] && !isDurableAcrossCompaction(parts[1], keepDisclaimer) {
			continue
		}
		kept = append(kept, e.raw)
	}
	sealedAppend, serr := sealAll(appendLines)
	if serr != nil {
		return false
	}
	kept = append(kept, sealedAppend...)
	out := ""
	if len(kept) > 0 {
		out = strings.Join(kept, "\n") + "\n"
	}
	return atomicfile.Write(p, []byte(out), 0o600) == nil
}

// RotateFile shrinks the ledger at path to sid's lines, compaction delivery
// marks, and the recent tail.
func RotateFile(path, sid string) {
	dek, err := ledgerDEK(path)
	if err != nil {
		return
	}
	if len(dek) == 32 {
		defer clear(dek)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	entries, ok := decodeLedgerEntries(dek, b)
	if !ok {
		return
	}
	start := 0
	if len(entries) > ledgerTailLines {
		start = len(entries) - ledgerTailLines
	}
	var keep, mine, packets []string
	prefix := SeenKey(sid) + " "
	for i, e := range entries {
		switch {
		case i >= start:
			keep = append(keep, e.raw)
		case strings.HasPrefix(e.plain, prefix):
			mine = append(mine, e.raw)
		case compactionMark(e.plain):
			packets = append(packets, e.raw)
		}
	}
	if len(mine) > ledgerTailLines {
		mine = mine[len(mine)-ledgerTailLines:]
	}
	if len(packets) > CompactionMarksKept {
		packets = packets[len(packets)-CompactionMarksKept:]
	}
	outLines := slices.Concat(packets, mine, keep)
	if len(dek) == 32 {
		for i, ln := range outLines {
			if !strings.HasPrefix(strings.TrimSpace(ln), vault.NoteLinePrefix) {
				if sealed, err := encodeLedgerLine(dek, ln); err == nil {
					outLines[i] = sealed
				}
			}
		}
	}
	body := ""
	if len(outLines) > 0 {
		body = strings.Join(outLines, "\n") + "\n"
	}
	_ = atomicfile.Write(path, []byte(body), 0o600)
}

func compactionMark(line string) bool {
	parts := strings.Fields(line)
	return len(parts) >= 2 && strings.HasPrefix(parts[1], "compaction")
}
