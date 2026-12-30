package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sync/atomic"
)

const (
	sessionsIdxFile       = "sessions_idx.bin"
	sessionsIdxMagic      = "DJSIDX01"
	sessionsIdxVersion    = uint32(1)
	sessionsIdxHeaderSize = 64
	sessionsIdxCRCSize    = 4
	sessionsIdxMinSize    = sessionsIdxHeaderSize + sessionsIdxCRCSize

	sessionsIdxFlagHasOrigID  = uint32(1 << 0)
	sessionsIdxFlagHasRevokes = uint32(1 << 1)

	sessionsIdxRowShared = uint8(1 << 0)
	sessionsIdxRowNoText = uint8(1 << 1)
)

var (
	sessionsIdxCRC32Table = crc32.MakeTable(crc32.Castagnoli)

	sessionsFullDecodes atomic.Int64
	sessionsIdxDecodes  atomic.Int64
	sessionsKeyDecodes  atomic.Int64
)

// encodeSessionsIdx builds the compact companion index for sessions.bin.
// sessionsBytes must be the exact output of encodeSessionsBin(sessions); its
// trailing SHA-256 digest binds the sidecar to that exact catalog generation
// so readers can validate without hashing the full sessions.bin file.
func encodeSessionsIdx(sessions map[string]SessionMeta, sessionsBytes []byte) ([]byte, error) {
	if len(sessionsBytes) < sessionsBinMinSize {
		return nil, fmt.Errorf("sessions.bin buffer too small for sidecar (%d bytes)", len(sessionsBytes))
	}
	keys := slices.Sorted(maps.Keys(sessions))
	cntU32, ok := intToU32(len(keys))
	if !ok {
		return nil, fmt.Errorf("sessions index count overflows uint32: %d", len(keys))
	}
	sessionsSize, ok := intToU64(len(sessionsBytes))
	if !ok {
		return nil, errors.New("sessions.bin length overflows uint64")
	}

	var flags uint32
	buf := make([]byte, sessionsIdxHeaderSize, sessionsIdxHeaderSize+len(keys)*64+sessionsIdxCRCSize)
	prevPath := ""
	for _, k := range keys {
		meta := sessions[k]
		if meta.OrigID != "" {
			flags |= sessionsIdxFlagHasOrigID
		}
		if len(meta.Revokes) > 0 {
			flags |= sessionsIdxFlagHasRevokes
		}
		buf = appendStr(buf, meta.ID)
		buf = appendStr(buf, meta.Harness)
		buf = appendStr(buf, meta.Project)
		buf = appendPrefixStr(buf, prevPath, meta.Path)
		prevPath = meta.Path
		buf = appendStr(buf, meta.From)
		buf = appendStr(buf, meta.OrigID)
		buf = appendStr(buf, meta.Kind)
		buf = appendStr(buf, meta.Parent)
		var err error
		if buf, err = appendTime(buf, meta.Updated); err != nil {
			return nil, err
		}
		if buf, err = appendTime(buf, meta.Started); err != nil {
			return nil, err
		}
		buf = binary.AppendUvarint(buf, uint64(meta.Ord))
		buf = binary.AppendVarint(buf, int64(meta.Counted))
		buf = binary.AppendVarint(buf, int64(meta.Words))
		var rflags uint8
		if meta.Shared {
			rflags |= sessionsIdxRowShared
		}
		if meta.NoText {
			rflags |= sessionsIdxRowNoText
		}
		buf = append(buf, rflags)
	}

	copy(buf[0:8], sessionsIdxMagic)
	binary.LittleEndian.PutUint32(buf[8:12], sessionsIdxVersion)
	binary.LittleEndian.PutUint32(buf[12:16], cntU32)
	binary.LittleEndian.PutUint32(buf[16:20], flags)
	binary.LittleEndian.PutUint64(buf[24:32], sessionsSize)
	copy(buf[32:64], sessionsBytes[len(sessionsBytes)-sessionsBinHashSize:])
	binary.LittleEndian.PutUint32(buf[20:24], sessionsIdxHeaderCRC(buf[:sessionsIdxHeaderSize]))

	crc := crc32.Checksum(buf, sessionsIdxCRC32Table)
	buf = binary.LittleEndian.AppendUint32(buf, crc)
	return buf, nil
}

// sessionsIdxHeaderCRC covers every header field except the CRC slot (bytes
// 20..24) so O(1) header reads reject flipped flag bits without scanning the
// full sidecar file.
func sessionsIdxHeaderCRC(hdr []byte) uint32 {
	c := crc32.Update(0, sessionsIdxCRC32Table, hdr[0:20])
	return crc32.Update(c, sessionsIdxCRC32Table, hdr[24:sessionsIdxHeaderSize])
}

func appendPrefixStr(dst []byte, prev, cur string) []byte {
	n := commonPrefixLen(prev, cur)
	u, _ := intToU64(n)
	dst = binary.AppendUvarint(dst, u)
	return appendStr(dst, cur[n:])
}

func commonPrefixLen(a, b string) int {
	limit := min(len(a), len(b))
	i := 0
	for i < limit && a[i] == b[i] {
		i++
	}
	return i
}

func (r *binReader) prefixStr(prev string) (string, error) {
	rawPrefix, err := r.uvar()
	if err != nil {
		return "", err
	}
	pLen, ok := u64ToInt(rawPrefix)
	if !ok || pLen > len(prev) {
		return "", errors.New("prefix length out of bounds")
	}
	suffix, err := r.str()
	if err != nil {
		return "", err
	}
	if pLen == 0 {
		return suffix, nil
	}
	if suffix == "" {
		return prev[:pLen], nil
	}
	return prev[:pLen] + suffix, nil
}

func readSessionsBinTail(dir string) (size int64, tail [sessionsBinHashSize]byte, err error) {
	f, err := openIndexBlobFile(filepath.Join(dir, "sessions.bin"))
	if err != nil {
		return 0, tail, err
	}
	defer func() { _ = f.Close() }()
	size, err = f.PlainSize()
	if err != nil {
		return 0, tail, err
	}
	if size < sessionsBinMinSize {
		return 0, tail, fmt.Errorf("%w: sessions.bin truncated (%d bytes)", errCorruptIndex, size)
	}
	if _, err = f.ReadAt(tail[:], size-sessionsBinHashSize); err != nil {
		return 0, tail, fmt.Errorf("%w: sessions.bin trailer: %w", errCorruptIndex, err)
	}
	return size, tail, nil
}

func parseSessionsIdxHeader(hdr []byte, wantSize int64, wantTail [sessionsBinHashSize]byte) (count int, flags uint32, err error) {
	if len(hdr) < sessionsIdxHeaderSize {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin header too small", errCorruptIndex)
	}
	if string(hdr[0:8]) != sessionsIdxMagic {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin bad magic", errCorruptIndex)
	}
	if ver := binary.LittleEndian.Uint32(hdr[8:12]); ver != sessionsIdxVersion {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin version %d", errCorruptIndex, ver)
	}
	wantHdrCRC := sessionsIdxHeaderCRC(hdr[:sessionsIdxHeaderSize])
	if gotHdrCRC := binary.LittleEndian.Uint32(hdr[20:24]); gotHdrCRC != wantHdrCRC {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin header checksum mismatch", errCorruptIndex)
	}
	rawSize := binary.LittleEndian.Uint64(hdr[24:32])
	gotSize, ok := u64ToInt64(rawSize)
	if !ok || gotSize != wantSize {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin size mismatch (%d != %d)", errCorruptIndex, rawSize, wantSize)
	}
	if !bytes.Equal(hdr[32:64], wantTail[:]) {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin digest mismatch", errCorruptIndex)
	}
	cntU32 := binary.LittleEndian.Uint32(hdr[12:16])
	n, ok := u32ToInt(cntU32)
	if !ok {
		return 0, 0, fmt.Errorf("%w: sessions_idx.bin count overflows int", errCorruptIndex)
	}
	return n, binary.LittleEndian.Uint32(hdr[16:20]), nil
}

func readSessionsIdxHeader(dir string) (flags uint32, err error) {
	size, tail, err := readSessionsBinTail(dir)
	if err != nil {
		return 0, err
	}
	f, err := openIndexBlobFile(filepath.Join(dir, sessionsIdxFile))
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	idxSize, err := f.PlainSize()
	if err != nil {
		return 0, err
	}
	if idxSize < sessionsIdxMinSize {
		return 0, fmt.Errorf("%w: sessions_idx.bin truncated (%d bytes)", errCorruptIndex, idxSize)
	}
	var hdr [sessionsIdxHeaderSize]byte
	if _, err = io.ReadFull(f, hdr[:]); err != nil {
		return 0, fmt.Errorf("%w: sessions_idx.bin header: %w", errCorruptIndex, err)
	}
	_, flags, err = parseSessionsIdxHeader(hdr[:], size, tail)
	return flags, err
}

func readSessionsIdx(dir string) (map[string]SessionMeta, uint32, error) {
	size, tail, err := readSessionsBinTail(dir)
	if err != nil {
		return nil, 0, err
	}
	data, err := readIndexBytes(filepath.Join(dir, sessionsIdxFile))
	if err != nil {
		return nil, 0, err
	}
	if len(data) < sessionsIdxMinSize {
		return nil, 0, fmt.Errorf("%w: sessions_idx.bin truncated (%d bytes)", errCorruptIndex, len(data))
	}
	bodyLen := len(data) - sessionsIdxCRCSize
	wantCRC := binary.LittleEndian.Uint32(data[bodyLen:])
	if crc32.Checksum(data[:bodyLen], sessionsIdxCRC32Table) != wantCRC {
		return nil, 0, fmt.Errorf("%w: sessions_idx.bin checksum mismatch", errCorruptIndex)
	}
	n, flags, err := parseSessionsIdxHeader(data[:sessionsIdxHeaderSize], size, tail)
	if err != nil {
		return nil, 0, err
	}
	sessionsIdxDecodes.Add(1)
	r := &binReader{b: data[sessionsIdxHeaderSize:bodyLen]}
	out := make(map[string]SessionMeta, n)
	var prevKey, prevPath string
	for i := range n {
		var meta SessionMeta
		if meta.ID, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d id: %w", errCorruptIndex, i, err)
		}
		if meta.Harness, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d harness: %w", errCorruptIndex, i, err)
		}
		if meta.Project, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d project: %w", errCorruptIndex, i, err)
		}
		if meta.Path, err = r.prefixStr(prevPath); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d path: %w", errCorruptIndex, i, err)
		}
		prevPath = meta.Path
		if meta.From, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d from: %w", errCorruptIndex, i, err)
		}
		if meta.OrigID, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d orig_id: %w", errCorruptIndex, i, err)
		}
		if meta.Kind, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d kind: %w", errCorruptIndex, i, err)
		}
		if meta.Parent, err = r.str(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d parent: %w", errCorruptIndex, i, err)
		}
		if meta.Updated, err = r.timeVal(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d updated: %w", errCorruptIndex, i, err)
		}
		if meta.Started, err = r.timeVal(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d started: %w", errCorruptIndex, i, err)
		}
		if meta.Ord, err = r.u32(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d ord: %w", errCorruptIndex, i, err)
		}
		if meta.Counted, err = r.intVal(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d counted: %w", errCorruptIndex, i, err)
		}
		if meta.Words, err = r.intVal(); err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d words: %w", errCorruptIndex, i, err)
		}
		rflags, err := r.u8()
		if err != nil {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin row %d flags: %w", errCorruptIndex, i, err)
		}
		meta.Shared = rflags&sessionsIdxRowShared != 0
		meta.NoText = rflags&sessionsIdxRowNoText != 0
		key := meta.Key()
		if i > 0 && key <= prevKey {
			return nil, 0, fmt.Errorf("%w: sessions_idx.bin unsorted key %q", errCorruptIndex, key)
		}
		prevKey = key
		out[key] = meta
	}
	if len(r.b) != 0 {
		return nil, 0, fmt.Errorf("%w: sessions_idx.bin trailing %d bytes", errCorruptIndex, len(r.b))
	}
	return out, flags, nil
}
