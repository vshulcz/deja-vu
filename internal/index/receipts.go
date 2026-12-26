package index

import (
	"path/filepath"
	"slices"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
)

// updateReceipts brings the receipts an incremental pass carries from the
// live index in from up to date in dir, for the sessions of keys, read whole
// from the record log in dir, whose manifest is m. Until it did, a session
// that arrived after the last full build had none, and recall fell back to
// the unchecked lines for it until the next rebuild.
//
// When the sessions cannot be read the receipts go: kept, the file would
// cover them with what it held before the change.
func updateReceipts(from, dir string, m Manifest, keys map[string]bool) {
	if m.SearchOnly {
		return
	}
	var ss []model.Session
	var err error
	if len(keys) > 0 {
		ss, err = rowSessionsFromRecords(dir, m, keys)
	}
	if err != nil || !evidence.Update(from, dir, ss, nil) {
		evidence.Drop(dir)
	}
}

// receiptKeyBatch is how many sessions rebuildReceipts reads from the log at
// once: enough to keep the receipt workers busy, few enough that a store's
// messages are never all held in memory.
const receiptKeyBatch = 64

// receiptCopy names one parsed copy of a session. A full build parses every
// file as a session of its own, so two transcripts sharing an id (#699) are
// two sessions, each with its own turn boundaries and its own commands.
type receiptCopy struct{ key, path string }

// rebuildReceipts writes dir's receipts anew from its record log, for every
// session in m, the way a full build writes them from the parsed sessions. A
// pass that rewrites the index without reading transcripts (forget's
// compaction) has no parsed sessions to carry receipts forward from, and a
// receipt carried from before outlives the session it was built for — or the
// transcript version it described.
//
// One session is rebuilt per (session key, record SourcePath), not per key:
// a shared row's copies each have the Path the full build parsed them from
// (which evidence.Spawned reads), and keeping their records apart keeps one
// copy's command from backing the other's answer. The copies are yielded in
// sorted key then sorted source path order, matching the sorted file order a
// full build parses them in, so a key whose assistant openings collide holds
// the same receipt on both paths. Stored text goes through carriedText as
// the rebuild's record reconstructions do, so a prompt an older reader left
// in Claude Code's paste wrapper gets the same rules receipt. A turn the
// record log stored once under the copy read first is in that copy alone;
// the later copy's receipts are derived from the turns its own records hold,
// as they were filed. Sessions that yield no receipts (harness "deja", no
// messages) write none.
//
// When the records cannot be read or the receipts cannot be written the file
// goes: a missing receipts file is safe, a stale one is not.
func rebuildReceipts(dir string, m Manifest) {
	if m.SearchOnly {
		return
	}
	keys := make([]string, 0, len(m.Sessions))
	for k := range m.Sessions {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	t := tablesFromManifest(m)
	each := func(yield func(model.Session) bool) error {
		for lo := 0; lo < len(keys); lo += receiptKeyBatch {
			hi := min(len(keys), lo+receiptKeyBatch)
			want := make(map[string]bool, hi-lo)
			for _, k := range keys[lo:hi] {
				want[k] = true
			}
			by := map[receiptCopy]*model.Session{}
			paths := map[string][]string{}
			if err := eachRecordForKeys(filepath.Join(dir, "records.bin"), t, want, func(r Record) {
				// want is built from m.Sessions, so every record handed here names one.
				meta := m.Sessions[r.Key]
				at := receiptCopy{key: r.Key, path: r.SourcePath}
				s := by[at]
				if s == nil {
					cp := sessionFromMeta(meta)
					cp.Path = r.SourcePath
					s = &cp
					by[at] = s
					paths[r.Key] = append(paths[r.Key], r.SourcePath)
				}
				s.Messages = append(s.Messages, model.Message{
					Role: r.Role, Text: carriedText(meta.Harness, r.Role, r.Text), Time: r.Time, Branch: r.Branch,
				})
			}); err != nil {
				return err
			}
			for _, k := range keys[lo:hi] {
				ps := paths[k]
				slices.Sort(ps)
				for _, p := range ps {
					if s := by[receiptCopy{key: k, path: p}]; s != nil {
						_ = yield(*s)
					}
				}
			}
		}
		return nil
	}
	if !evidence.BuildFrom(dir, each, func(text string) string { r, _, _ := indexedText(text); return r }) {
		evidence.Drop(dir)
	}
}
