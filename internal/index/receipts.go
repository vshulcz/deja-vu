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

// rebuildReceipts writes dir's receipts anew from its record log, for every
// session in m, the way a full build writes them from the parsed sessions. A
// pass that rewrites the index without reading transcripts (forget's
// compaction) has no parsed sessions to carry receipts forward from, and a
// receipt carried from before outlives the session it was built for — or the
// transcript version it described. Every session reads all its records,
// whichever copy of a shared row wrote them, as evidence.Build sees every
// parsed copy; sessions that yield no receipts (harness "deja", no messages)
// write none.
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
			by := map[string]*model.Session{}
			if err := eachRecordForKeys(filepath.Join(dir, "records.bin"), t, want, func(r Record) {
				meta, ok := m.Sessions[r.Key]
				if !ok {
					return
				}
				s := by[r.Key]
				if s == nil {
					cp := sessionFromMeta(meta)
					s = &cp
					by[r.Key] = s
				}
				s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time})
			}); err != nil {
				return err
			}
			for _, k := range keys[lo:hi] {
				if s, ok := by[k]; ok && !yield(*s) {
					return nil
				}
			}
		}
		return nil
	}
	if !evidence.BuildFrom(dir, each, func(text string) string { r, _, _ := indexedText(text); return r }) {
		evidence.Drop(dir)
	}
}
