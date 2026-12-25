package index

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// experienceSidecarMagic prefixes the streamed experience sidecar written
// since experienceSidecarVersion 18. A reader checks it before decoding so a
// whole-gob sidecar from an older version is rejected without being decoded.
const experienceSidecarMagic = "deja-experience-v18\x00"

// experienceSidecarHeader is the first gob value in a streamed sidecar. The
// sessions follow it as Count experienceSessionRecord values, so a reader can
// decide per record whether to keep the decoded session instead of holding
// the whole map (#6861).
type experienceSidecarHeader struct {
	Version     int
	Generation  string
	RecordsSize int64
	LogFP       []byte
	Complete    bool
	Count       int
}

// experienceSessionRecord is one map entry of an experienceSidecar as it is
// stored in a streamed sidecar.
type experienceSessionRecord struct {
	Key   string
	Entry experienceSessionCache
}

// encodeExperienceSidecar writes sc as the magic, the header, and one
// experienceSessionRecord per session in sorted key order, all through one
// gob stream. Keys are sorted so the same sidecar always encodes the same
// way.
func encodeExperienceSidecar(w io.Writer, sc experienceSidecar) error {
	if _, err := io.WriteString(w, experienceSidecarMagic); err != nil {
		return err
	}
	enc := gob.NewEncoder(w)
	hdr := experienceSidecarHeader{
		Version:     sc.Version,
		Generation:  sc.Generation,
		RecordsSize: sc.RecordsSize,
		LogFP:       sc.LogFP,
		Complete:    sc.Complete,
		Count:       len(sc.Sessions),
	}
	if err := enc.Encode(&hdr); err != nil {
		return err
	}
	keys := make([]string, 0, len(sc.Sessions))
	for k := range sc.Sessions {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		rec := experienceSessionRecord{Key: k, Entry: sc.Sessions[k]}
		if err := enc.Encode(&rec); err != nil {
			return err
		}
	}
	return nil
}

// experienceSidecarReader streams the sessions of a sidecar after its header.
type experienceSidecarReader struct {
	f      *indexBlobFile
	dec    *gob.Decoder
	name   string
	header experienceSidecarHeader
}

// openExperienceSidecar opens p, reads the magic and header, and leaves the
// decoder positioned at the first session record. Callers that only need to
// check the header can close the reader without reading any record.
func openExperienceSidecar(p string) (*experienceSidecarReader, error) {
	f, err := openIndexBlobFile(p)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(p)
	fail := func(err error) (*experienceSidecarReader, error) {
		_ = f.Close()
		return nil, err
	}
	magic := make([]byte, len(experienceSidecarMagic))
	if _, err := io.ReadFull(f, magic); err != nil {
		return fail(fmt.Errorf("read %s: %w", name, err))
	}
	if string(magic) != experienceSidecarMagic {
		return fail(fmt.Errorf("read %s: not a streamed experience sidecar", name))
	}
	r := &experienceSidecarReader{f: f, name: name, dec: gob.NewDecoder(f)}
	if err := r.dec.Decode(&r.header); err != nil {
		return fail(fmt.Errorf("read %s: %w", name, err))
	}
	if r.header.Count < 0 {
		return fail(fmt.Errorf("read %s: negative session count", name))
	}
	return r, nil
}

func (r *experienceSidecarReader) Close() { _ = r.f.Close() }

// readSessions decodes every session record after the header, retaining only
// those keep accepts (a nil keep retains every session). Records the filter
// rejects are decoded one at a time and dropped, so a caller that asked for
// one project never holds every other project's cache (#6861).
func (r *experienceSidecarReader) readSessions(keep func(key string) bool) (experienceSidecar, error) {
	hdr := r.header
	out := experienceSidecar{
		Version:     hdr.Version,
		Generation:  hdr.Generation,
		RecordsSize: hdr.RecordsSize,
		LogFP:       hdr.LogFP,
		Complete:    hdr.Complete,
		Sessions:    make(map[string]experienceSessionCache),
	}
	for range hdr.Count {
		// Decode into a fresh record: gob reuses a target's slice storage, so a
		// kept entry decoded into a reused variable would be overwritten by the
		// next record.
		var rec experienceSessionRecord
		if err := r.dec.Decode(&rec); err != nil {
			return experienceSidecar{}, fmt.Errorf("read %s: %w", r.name, err)
		}
		if keep != nil && !keep(rec.Key) {
			continue
		}
		out.Sessions[rec.Key] = rec.Entry
	}
	return out, nil
}

// readExperienceSidecar decodes the streamed sidecar at p. When keep is
// non-nil, only sessions whose key keep accepts are retained in Sessions.
func readExperienceSidecar(p string, keep func(key string) bool) (experienceSidecar, error) {
	r, err := openExperienceSidecar(p)
	if err != nil {
		return experienceSidecar{}, err
	}
	defer r.Close()
	return r.readSessions(keep)
}

// writeExperienceSidecarAtomic writes sc in the streamed sidecar format,
// sealing it when the index vault is enabled, and swaps it into place. It
// follows writeGobAtomic's durability: the plain file is written to a sibling
// temp file and fsynced before the rename.
func writeExperienceSidecarAtomic(p string, sc experienceSidecar) error {
	dek, err := indexDEKForFile(p)
	if err != nil {
		return err
	}
	if len(dek) > 0 {
		var buf bytes.Buffer
		if encErr := encodeExperienceSidecar(&buf, sc); encErr != nil {
			return encErr
		}
		_, err = writeSealedCommitAtomicStat(p, buf.Bytes())
		return err
	}
	tmp := p + ".tmp"
	f, err := openIndexFileWrite(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if err = encodeExperienceSidecar(f, sc); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = syncCommitFile(f); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = renameWaiting(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
