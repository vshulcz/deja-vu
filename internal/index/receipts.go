package index

import (
	"path/filepath"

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

// removeReceipts drops the receipts of ss from the copy of from's receipts
// written into dir. A forgotten session has no record left in the new log for
// updateReceipts to name its keys, so its transcript-derived receipts are
// removed by the keys its old records describe. When they cannot be removed
// the file goes: kept, it would still cover the forgotten session.
func removeReceipts(from, dir string, ss []model.Session) {
	if len(ss) == 0 {
		return
	}
	if !evidence.Remove(from, dir, ss) {
		evidence.Drop(dir)
	}
}

// forgottenSessionsFromRecords is the sessions of keys as the record log in
// dir holds them, every record under each key: receipts are keyed by the
// session's assistant text whichever copy of a shared row wrote it.
func forgottenSessionsFromRecords(dir string, m Manifest, keys map[string]bool) ([]model.Session, error) {
	by := map[string]*model.Session{}
	if err := eachRecordForKeys(filepath.Join(dir, "records.bin"), tablesFromManifest(m), keys, func(r Record) {
		s := by[r.Key]
		if s == nil {
			meta, ok := m.Sessions[r.Key]
			if !ok {
				meta = m.Empty[r.Key]
			}
			cp := sessionFromMeta(meta)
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
