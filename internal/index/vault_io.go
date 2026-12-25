package index

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func init() {
	vault.RegisterMigrator("index", migrateIndexStore)
}

func canonicalVaultDir(dir string) string {
	return vault.CanonicalDir(dir, ".compactions.gob")
}

func vaultDirForFile(path string) string {
	if path == "" {
		return ""
	}
	clean := filepath.Clean(path)
	if strings.HasSuffix(clean, ".compactions.gob") || strings.HasSuffix(clean, ".compactions.gob.tmp") {
		return canonicalVaultDir(clean)
	}
	d := filepath.Dir(clean)
	for d != "." && d != "/" && d != filepath.Dir(d) {
		base := filepath.Base(d)
		if base == "buckets" || base == "spill" || base == "deferred" {
			d = filepath.Dir(d)
			continue
		}
		if parent := filepath.Dir(d); parent != "." && parent != "/" && parent != d {
			pbase := filepath.Base(parent)
			if pbase == "buckets" || pbase == "spill" || pbase == "deferred" {
				d = filepath.Dir(parent)
				continue
			}
		}
		break
	}
	return canonicalVaultDir(d)
}

func indexDEKForDir(dir string) ([]byte, error) {
	canon := canonicalVaultDir(dir)
	dek, err := vault.CheckUnlocked(canon)
	if err != nil {
		invalidateSnapshot(canon)
		return nil, err
	}
	return dek, nil
}

func indexDEKForFile(path string) ([]byte, error) {
	return indexDEKForDir(vaultDirForFile(path))
}

func writeRawFileAtomic(p string, data []byte) error {
	return atomicfile.Write(p, data, 0o600)
}

func writeRawFileAtomicStat(p string, data []byte) (os.FileInfo, error) {
	if err := atomicfile.Write(p, data, 0o600); err != nil {
		return nil, err
	}
	fi, stErr := os.Stat(p)
	if stErr != nil {
		return nil, nil //nolint:nilerr,nilnil // written; nil caches nothing
	}
	_ = os.SameFile(fi, fi)
	return fi, nil
}

func sealIndexDataForFile(p string, data []byte) ([]byte, error) {
	dek, err := indexDEKForFile(p)
	if err != nil {
		return nil, err
	}
	if len(dek) == 0 {
		return data, nil
	}
	return vault.SealBytes(dek, vault.DomainIndexFile, data)
}

func maybeSealBytes(dek []byte, domain string, raw []byte) ([]byte, error) {
	if vault.IsSealedBytes(raw) {
		return raw, nil
	}
	return vault.SealBytes(dek, domain, raw)
}

func writeSealedAtomicStat(p string, data []byte) (os.FileInfo, error) {
	sealed, err := sealIndexDataForFile(p, data)
	if err != nil {
		return nil, err
	}
	return writeRawFileAtomicStat(p, sealed)
}

func writeRawFileCommitAtomicStat(p string, data []byte) (os.FileInfo, error) {
	tmp := p + ".tmp"
	f, err := openIndexFileWrite(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return nil, err
	}
	if _, wErr := f.Write(data); wErr != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return nil, wErr
	}
	if sErr := syncCommitFile(f); sErr != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return nil, sErr
	}
	if cErr := f.Close(); cErr != nil {
		_ = os.Remove(tmp)
		return nil, cErr
	}
	if rErr := renameWaiting(tmp, p); rErr != nil {
		_ = os.Remove(tmp)
		return nil, rErr
	}
	fi, stErr := os.Stat(p)
	if stErr != nil {
		return nil, nil //nolint:nilerr,nilnil // written; nil caches nothing
	}
	_ = os.SameFile(fi, fi)
	return fi, nil
}

func writeSealedCommitAtomicStat(p string, data []byte) (os.FileInfo, error) {
	sealed, err := sealIndexDataForFile(p, data)
	if err != nil {
		return nil, err
	}
	return writeRawFileCommitAtomicStat(p, sealed)
}

func writeSealedFileAtomic(p string, data []byte) error {
	_, err := writeSealedAtomicStat(p, data)
	return err
}

func writeSealedIndexFile(p string, data []byte) error {
	sealed, err := sealIndexDataForFile(p, data)
	if err != nil {
		return err
	}
	return writeIndexFile(p, sealed)
}

func readIndexBytes(p string) ([]byte, error) {
	dek, err := indexDEKForFile(p)
	if err != nil {
		return nil, err
	}
	f, err := openIndexFileRaw(p)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	if vault.IsSealedBytes(raw) {
		if len(dek) == 0 {
			return nil, vault.ErrKeyUnavailable
		}
		return vault.OpenBytes(dek, vault.DomainIndexFile, raw)
	}
	if len(dek) > 0 {
		return nil, fmt.Errorf("vault: unsealed index file %s", filepath.Base(p))
	}
	return raw, nil
}

// indexBlobFile wraps either a raw *os.File (zero-copy when the vault is
// disabled) or a decrypted in-memory buffer paired with captured os.FileInfo
// so os.SameFile inode identity checks continue to match without keeping the
// file handle open.
type indexBlobFile struct {
	f      *os.File
	fi     os.FileInfo
	r      *bytes.Reader
	plain  []byte
	sealed bool
}

func openIndexBlobFile(p string) (*indexBlobFile, error) {
	dek, err := indexDEKForFile(p)
	if err != nil {
		return nil, err
	}
	f, err := openIndexFileRaw(p)
	if err != nil {
		return nil, err
	}
	if len(dek) == 0 {
		var head [5]byte
		n, _ := f.ReadAt(head[:], 0)
		if n == len(head) && vault.IsSealedBytes(head[:]) {
			_ = f.Close()
			return nil, vault.ErrKeyUnavailable
		}
		return &indexBlobFile{f: f}, nil
	}
	fi, statErr := f.Stat()
	if statErr == nil {
		_ = os.SameFile(fi, fi)
	}
	raw, readErr := io.ReadAll(f)
	_ = f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if statErr != nil {
		return nil, statErr
	}
	if !vault.IsSealedBytes(raw) {
		return nil, fmt.Errorf("vault: unsealed index file %s", filepath.Base(p))
	}
	plain, err := vault.OpenBytes(dek, vault.DomainIndexFile, raw)
	if err != nil {
		return nil, err
	}
	return &indexBlobFile{
		fi:     fi,
		r:      bytes.NewReader(plain),
		plain:  plain,
		sealed: true,
	}, nil
}

func (b *indexBlobFile) Read(p []byte) (int, error) {
	if b.sealed {
		return b.r.Read(p)
	}
	return b.f.Read(p)
}

func (b *indexBlobFile) ReadAt(p []byte, off int64) (int, error) {
	if b.sealed {
		return b.r.ReadAt(p, off)
	}
	return b.f.ReadAt(p, off)
}

func (b *indexBlobFile) Seek(offset int64, whence int) (int64, error) {
	if b.sealed {
		return b.r.Seek(offset, whence)
	}
	return b.f.Seek(offset, whence)
}

func (b *indexBlobFile) Stat() (os.FileInfo, error) {
	if b.fi != nil {
		return b.fi, nil
	}
	return b.f.Stat()
}

func (b *indexBlobFile) PlainSize() (int64, error) {
	if b.sealed {
		return int64(len(b.plain)), nil
	}
	fi, err := b.f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func (b *indexBlobFile) Close() error {
	clear(b.plain)
	b.plain = nil
	b.r = nil
	if b.f != nil {
		return b.f.Close()
	}
	return nil
}

func isTempIndexArtifact(name string) bool {
	return strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".tmp-")
}

func isVaultInfraFile(name string) bool {
	if isTempIndexArtifact(name) || strings.HasSuffix(name, ".lock") {
		return true
	}
	switch name {
	case "vault.json", ".usage.jsonl", "vault.usage.jsonl", "tombstones", appendPendingFile, tailPendingFile, scrubPendingFile, keepFreshStampFile, indexOwnerMarker:
		return true
	}
	return false
}

func sealCompactionSidecar(canon string, dek []byte) error {
	sc := compactionSidecarPath(canon)
	raw, err := os.ReadFile(sc)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if vault.IsSealedBytes(raw) {
		return nil
	}
	sealed, err := vault.SealBytes(dek, vault.DomainIndexFile, raw)
	if err != nil {
		return err
	}
	return writeRawFileAtomic(sc, sealed)
}

func remapMigratedManifest(core *manifestCore, offsetMap map[int64]int64, oldLogSize, newLogSize, deadDelta int64) {
	if len(core.DeadRecords) > 0 {
		remappedDead := make([]int64, 0, len(core.DeadRecords))
		for _, oldOff := range core.DeadRecords {
			if newOff, exists := offsetMap[oldOff]; exists {
				remappedDead = append(remappedDead, newOff)
			}
		}
		core.DeadRecords = remappedDead
	}
	if core.DeadBytes+deadDelta >= 0 {
		core.DeadBytes += deadDelta
	}
	if core.RecordsSize <= 0 {
		return
	}
	if core.RecordsSize < oldLogSize {
		if newOff, exists := offsetMap[core.RecordsSize]; exists {
			core.RecordsSize = newOff
			return
		}
	}
	core.RecordsSize = newLogSize
}

func migrateIndexSubdir(name, src, dst string, dek []byte) error {
	switch name {
	case "deferred":
		return migrateSealedTree(src, dst, dek, vault.DomainSidecar)
	case "spill":
		return migrateSpillTree(src, dst, dek)
	default:
		return migrateSealedTree(src, dst, dek, vault.DomainIndexFile)
	}
}

func migrateIndexTopEntries(canon, stageDir string, dek []byte) error {
	entries, err := os.ReadDir(canon)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if name == "manifest.gob" || name == "records.bin" || name == "buckets" ||
			name == recordOffsetsFile || name == frictionTextsFile || name == keepFreshStampFile || isTempIndexArtifact(name) {
			continue
		}
		src := filepath.Join(canon, name)
		dst := filepath.Join(stageDir, name)
		if e.IsDir() {
			if dirErr := migrateIndexSubdir(name, src, dst, dek); dirErr != nil {
				return dirErr
			}
			continue
		}
		raw, rErr := os.ReadFile(src)
		if rErr != nil {
			return rErr
		}
		out := raw
		if !isVaultInfraFile(name) {
			sealed, sErr := maybeSealBytes(dek, vault.DomainIndexFile, raw)
			if sErr != nil {
				return sErr
			}
			out = sealed
		}
		if wErr := writeRawFileAtomic(dst, out); wErr != nil {
			return wErr
		}
	}
	return nil
}

func migrateIndexStore(dir string, dek []byte) error {
	canon := canonicalVaultDir(dir)
	if canon == "" {
		return nil
	}
	if err := sealCompactionSidecar(canon, dek); err != nil {
		return err
	}

	fi, err := os.Stat(canon)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("vault: index path %s is not a directory", canon)
	}

	unlock, err := lockDir(canon)
	if err != nil {
		return err
	}
	defer unlock()

	manifestPath := filepath.Join(canon, "manifest.gob")
	mRaw, mErr := os.ReadFile(manifestPath)
	if mErr == nil && vault.IsSealedBytes(mRaw) {
		return sweepUnsealedDirFiles(canon, dek)
	}
	if errors.Is(mErr, fs.ErrNotExist) {
		if _, rErr := os.Stat(recordsPath(canon)); rErr == nil {
			return errors.New("vault: cannot migrate records.bin without manifest.gob")
		}
		return sweepUnsealedDirFiles(canon, dek)
	}
	if mErr != nil {
		return mErr
	}

	var core manifestCore
	if decErr := gob.NewDecoder(bytes.NewReader(mRaw)).Decode(&core); decErr != nil {
		return fmt.Errorf("vault: decode manifest for migration: %w", decErr)
	}

	stageDir := canon + ".vaultmig"
	if rmErr := removeOwnedStagingDir(stageDir); rmErr != nil {
		return rmErr
	}
	ok := false
	defer func() {
		if !ok {
			_ = removeOwnedStagingDir(stageDir)
		}
	}()
	if mkErr := mkdirIndexAll(stageDir); mkErr != nil {
		return mkErr
	}
	if stErr := stampIndexOwner(stageDir); stErr != nil {
		return stErr
	}

	rc, err := vault.NewRecordCipher(dek)
	if err != nil {
		return err
	}

	offsetMap, oldLogSize, newLogSize, deadDelta, err := migrateRecordsLog(
		recordsPath(canon),
		recordsPath(stageDir),
		rc,
		core.DeadRecords,
	)
	if err != nil {
		return err
	}
	remapMigratedManifest(&core, offsetMap, oldLogSize, newLogSize, deadDelta)

	if bErr := migrateBucketsDir(filepath.Join(canon, "buckets"), filepath.Join(stageDir, "buckets"), dek, offsetMap); bErr != nil {
		return bErr
	}
	if tErr := migrateIndexTopEntries(canon, stageDir, dek); tErr != nil {
		return tErr
	}

	var coreBuf bytes.Buffer
	if encErr := gob.NewEncoder(&coreBuf).Encode(core); encErr != nil {
		return encErr
	}
	sealedManifest, err := vault.SealBytes(dek, vault.DomainIndexFile, coreBuf.Bytes())
	if err != nil {
		return err
	}
	if wErr := writeRawFileAtomic(filepath.Join(stageDir, "manifest.gob"), sealedManifest); wErr != nil {
		return wErr
	}

	ensureSharedIndexPerms(stageDir)
	if swErr := swapIndexDir(canon, stageDir); swErr != nil {
		return swErr
	}
	ok = true
	ensureSharedIndexPerms(canon)
	invalidateSnapshot(canon)

	if m, rErr := readManifest(canon); rErr == nil {
		_ = writeRecordOffsets(canon, tablesFromManifest(m), m.RecordsSize)
		_ = writeFrictionTexts(canon, m, m.RecordsSize)
	}
	return nil
}

func sweepUnsealedDirFiles(canon string, dek []byte) error {
	for _, derived := range []string{recordOffsetsFile, frictionTextsFile} {
		p := filepath.Join(canon, derived)
		if raw, err := os.ReadFile(p); err == nil && !vault.IsSealedBytes(raw) {
			_ = os.Remove(p)
		}
	}
	entries, err := os.ReadDir(canon)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if isVaultInfraFile(name) || name == "manifest.gob" || name == "records.bin" ||
			name == recordOffsetsFile || name == frictionTextsFile {
			continue
		}
		p := filepath.Join(canon, name)
		if e.IsDir() {
			if sErr := migrateIndexSubdir(name, p, p, dek); sErr != nil {
				return sErr
			}
			continue
		}
		if sErr := sealFileInPlace(p, dek, vault.DomainIndexFile); sErr != nil {
			return sErr
		}
	}
	return nil
}

func sealFileInPlace(p string, dek []byte, domain string) error {
	raw, err := os.ReadFile(p)
	if err != nil || vault.IsSealedBytes(raw) {
		return err
	}
	sealed, err := vault.SealBytes(dek, domain, raw)
	if err != nil {
		return err
	}
	return writeRawFileAtomic(p, sealed)
}

func migrateSealedTree(srcDir, dstDir string, dek []byte, domain string) error {
	entries, err := os.ReadDir(srcDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if mkErr := mkdirIndexAll(dstDir); mkErr != nil {
		return mkErr
	}
	for _, e := range entries {
		name := e.Name()
		if isTempIndexArtifact(name) {
			continue
		}
		src := filepath.Join(srcDir, name)
		dst := filepath.Join(dstDir, name)
		if e.IsDir() {
			if dirErr := migrateSealedTree(src, dst, dek, domain); dirErr != nil {
				return dirErr
			}
			continue
		}
		raw, rErr := os.ReadFile(src)
		if rErr != nil {
			return rErr
		}
		if src == dst && vault.IsSealedBytes(raw) {
			continue
		}
		var sErr error
		raw, sErr = maybeSealBytes(dek, domain, raw)
		if sErr != nil {
			return sErr
		}
		if wErr := writeRawFileAtomic(dst, raw); wErr != nil {
			return wErr
		}
	}
	return nil
}

func migrateSpillTree(srcDir, dstDir string, dek []byte) error {
	entries, err := os.ReadDir(srcDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if mkErr := mkdirIndexAll(dstDir); mkErr != nil {
		return mkErr
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || isTempIndexArtifact(name) {
			continue
		}
		if sErr := sealSpillFileAtomic(filepath.Join(srcDir, name), filepath.Join(dstDir, name), dek); sErr != nil {
			return sErr
		}
	}
	return nil
}

func sealSpillFileAtomic(src, dst string, dek []byte) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if len(raw) >= 4 && vault.IsStreamHeader(raw[:4]) {
		if src == dst {
			return nil
		}
		return writeRawFileAtomic(dst, raw)
	}
	var buf bytes.Buffer
	sw, err := vault.NewStreamWriter(&buf, dek, vault.DomainSpill)
	if err != nil {
		return err
	}
	if _, wErr := sw.Write(raw); wErr != nil {
		_ = sw.Close()
		return wErr
	}
	if cErr := sw.Close(); cErr != nil {
		return cErr
	}
	return writeRawFileAtomic(dst, buf.Bytes())
}

func migrateRecordsLog(srcPath, dstPath string, rc *vault.RecordCipher, dead []int64) (map[int64]int64, int64, int64, int64, error) {
	offsetMap := map[int64]int64{}
	src, err := os.Open(srcPath)
	if errors.Is(err, fs.ErrNotExist) {
		return offsetMap, 0, 0, 0, nil
	}
	if err != nil {
		return nil, 0, 0, 0, err
	}
	defer func() { _ = src.Close() }()

	dst, err := openIndexFileWrite(dstPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = dst.Close()
			_ = os.Remove(dstPath)
		}
	}()

	deadSet := make(map[int64]bool, len(dead))
	for _, off := range dead {
		deadSet[off] = true
	}

	var oldOff, newOff, deadDelta int64
	var hdr [4]byte
	for {
		if _, rErr := io.ReadFull(src, hdr[:]); rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			return nil, 0, 0, 0, rErr
		}
		size := binary.LittleEndian.Uint32(hdr[:])
		if size > maxRecordSize {
			return nil, 0, 0, 0, fmt.Errorf("%w: record length %d exceeds cap", errCorruptIndex, size)
		}
		payload := make([]byte, size)
		if _, rErr := io.ReadFull(src, payload); rErr != nil {
			return nil, 0, 0, 0, rErr
		}
		prefixLen, ok := recordHeaderPrefixLen(payload)
		if !ok || prefixLen >= len(payload) {
			return nil, 0, 0, 0, errShortRecord
		}
		flag := payload[prefixLen]
		body := payload[prefixLen+1:]

		var outPayload []byte
		switch {
		case flag&recordSealed != 0:
			outPayload = payload
		case flag == recordRaw && !slices.ContainsFunc(body, func(c byte) bool { return c != 0 }):
			// Already-scrubbed dead slots carry no data; keep zeroed bytes as-is.
			outPayload = payload
		case flag == recordRaw || flag == recordDeflated:
			sealedBody, sErr := rc.Seal(flag, body)
			if sErr != nil {
				return nil, 0, 0, 0, sErr
			}
			outPayload = slices.Concat(payload[:prefixLen:prefixLen], []byte{flag | recordSealed}, sealedBody)
		default:
			return nil, 0, 0, 0, fmt.Errorf("vault: unknown record flag %d at offset %d", flag, oldOff)
		}

		if len(outPayload) > 1<<31 {
			return nil, 0, 0, 0, errors.New("record too large")
		}
		var outHdr [4]byte
		binary.LittleEndian.PutUint32(outHdr[:], uint32(len(outPayload))) //nolint:gosec // checked < 1<<31 above
		if _, wErr := dst.Write(outHdr[:]); wErr != nil {
			return nil, 0, 0, 0, wErr
		}
		if _, wErr := dst.Write(outPayload); wErr != nil {
			return nil, 0, 0, 0, wErr
		}

		offsetMap[oldOff] = newOff
		if deadSet[oldOff] {
			deadDelta += int64(4+len(outPayload)) - int64(4+int(size))
		}
		oldOff += int64(4) + int64(size)
		newOff += int64(4) + int64(len(outPayload))
	}

	if sErr := dst.Sync(); sErr != nil {
		return nil, 0, 0, 0, sErr
	}
	if cErr := dst.Close(); cErr != nil {
		return nil, 0, 0, 0, cErr
	}
	cleanup = false
	return offsetMap, oldOff, newOff, deadDelta, nil
}

func recordHeaderPrefixLen(payload []byte) (int, bool) {
	pos := 0
	for range 3 {
		_, n := binary.Uvarint(payload[pos:])
		if n <= 0 {
			return 0, false
		}
		pos += n
	}
	return pos, true
}

func migrateBucketsDir(srcDir, dstDir string, dek []byte, offsetMap map[int64]int64) error {
	entries, err := os.ReadDir(srcDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := mkdirIndexAll(dstDir); err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || isTempIndexArtifact(name) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			return err
		}
		dst := filepath.Join(dstDir, name)
		if !isPostingsFile(name) {
			sealed, sErr := maybeSealBytes(dek, vault.DomainIndexFile, raw)
			if sErr != nil {
				return sErr
			}
			if wErr := writeRawFileAtomic(dst, sealed); wErr != nil {
				return wErr
			}
			continue
		}
		plain := raw
		if vault.IsSealedBytes(raw) {
			var oErr error
			plain, oErr = vault.OpenBytes(dek, vault.DomainIndexFile, raw)
			if oErr != nil {
				return oErr
			}
		}
		data, err := decodeBucketBytes(plain)
		if err != nil {
			return err
		}
		for tok, posts := range data {
			for i := range posts {
				if newOff, exists := offsetMap[posts[i].Off]; exists {
					posts[i].Off = newOff
				}
			}
			data[tok] = posts
		}
		reencoded := encodeBucketBytes(data)
		sealed, sErr := vault.SealBytes(dek, vault.DomainIndexFile, reencoded)
		if sErr != nil {
			return sErr
		}
		if wErr := writeRawFileAtomic(dst, sealed); wErr != nil {
			return wErr
		}
	}
	return nil
}
