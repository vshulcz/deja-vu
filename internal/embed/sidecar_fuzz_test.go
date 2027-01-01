package embed

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/vault"
)

func buildSidecarBytes(ver, dim uint16, model, gen string, count, covered uint64, tail []byte) []byte {
	return buildSidecarBytesEnc(ver, byte(sidecarEncodingFloat32), dim, model, gen, count, covered, tail)
}

func buildSidecarBytesEnc(ver uint16, enc byte, dim uint16, model, gen string, count, covered uint64, tail []byte) []byte {
	var b []byte
	b = append(b, magic[:]...)
	b = binary.LittleEndian.AppendUint16(b, ver)
	if ver >= sidecarVersionV4 {
		b = append(b, enc)
	}
	b = binary.LittleEndian.AppendUint16(b, dim)
	b = appendSidecarString(b, model)
	b = appendSidecarString(b, gen)
	b = binary.LittleEndian.AppendUint64(b, count)
	b = binary.LittleEndian.AppendUint64(b, covered)
	return append(b, tail...)
}

func appendSidecarString(dst []byte, s string) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(s))) //nolint:gosec // test strings are tiny
	return append(dst, s...)
}

func buildSidecarVector(ver uint16, offset, ident uint64, key string, vals []float32) []byte {
	var dst []byte
	dst = binary.LittleEndian.AppendUint64(dst, offset)
	if ver >= 2 {
		dst = binary.LittleEndian.AppendUint64(dst, ident)
	}
	dst = appendSidecarString(dst, key)
	for _, v := range vals {
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(v))
	}
	return dst
}

func writeSidecarFixture(tb testing.TB, raw []byte) string {
	tb.Helper()
	path := Path(filepath.Join(tb.TempDir(), "index.db"))
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		tb.Fatal(err)
	}
	return path
}

func measureAllocs(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	if after.TotalAlloc < before.TotalAlloc {
		return 0
	}
	return after.TotalAlloc - before.TotalAlloc
}

func TestReadFileRejectsCorruptLengths(t *testing.T) {
	// 12-byte file: magic(4) + ver(2) + dim(2) + modelLen(4 = 0xffffffff).
	var fourGiBModel []byte
	fourGiBModel = append(fourGiBModel, magic[:]...)
	fourGiBModel = binary.LittleEndian.AppendUint16(fourGiBModel, sidecarVersion)
	fourGiBModel = binary.LittleEndian.AppendUint16(fourGiBModel, 2)
	fourGiBModel = binary.LittleEndian.AppendUint32(fourGiBModel, math.MaxUint32)

	// 12-byte file with 16 MiB model string length (safe to run without the fix).
	var sixteenMiBModel []byte
	sixteenMiBModel = append(sixteenMiBModel, magic[:]...)
	sixteenMiBModel = binary.LittleEndian.AppendUint16(sixteenMiBModel, sidecarVersion)
	sixteenMiBModel = binary.LittleEndian.AppendUint16(sixteenMiBModel, 2)
	sixteenMiBModel = binary.LittleEndian.AppendUint32(sixteenMiBModel, 16<<20)

	// Short file where generation length exceeds remaining bytes.
	var genOverFile []byte
	genOverFile = append(genOverFile, magic[:]...)
	genOverFile = binary.LittleEndian.AppendUint16(genOverFile, sidecarVersion)
	genOverFile = binary.LittleEndian.AppendUint16(genOverFile, 2)
	genOverFile = appendSidecarString(genOverFile, "m")
	genOverFile = binary.LittleEndian.AppendUint32(genOverFile, 1000)

	// 32-byte header claiming 10,000,000 vectors (~560 MB slice before fix).
	tenMillionCount := buildSidecarBytes(sidecarVersion, 2, "", "", 10_000_000, 10_000_000, nil)

	// 32-byte v1 header claiming 50,000 vectors (~2.8 MB slice before fix).
	v1CountOverFile := buildSidecarBytes(1, 2, "", "", 50_000, 50_000, nil)

	// Header count/dim caps and uint64 overflow cases.
	countOverCap := buildSidecarBytes(sidecarVersion, 2, "", "", 10_000_001, 0, nil)
	countMaxU64 := buildSidecarBytes(sidecarVersion, 16_384, "", "", math.MaxUint64, 0, nil)
	dimOverCap := buildSidecarBytes(sidecarVersion, 16_385, "", "", 1, 0, nil)

	// 1-byte-short v1 and v2 vector payloads (exact boundary check).
	v1OneByteShort := buildSidecarBytes(1, 2, "", "", 1, 1, make([]byte, 19))
	v2OneByteShort := buildSidecarBytes(2, 2, "", "", 1, 1, make([]byte, 27))

	// Covered count exceeding math.MaxInt.
	coveredOverflow := buildSidecarBytes(sidecarVersion, 2, "", "", 0, math.MaxUint64, nil)

	// Vector entry with a 4 GiB key length inside a minimal entry body.
	var badKeyTail []byte
	badKeyTail = binary.LittleEndian.AppendUint64(badKeyTail, 0)
	badKeyTail = binary.LittleEndian.AppendUint64(badKeyTail, 1)
	badKeyTail = binary.LittleEndian.AppendUint32(badKeyTail, math.MaxUint32)
	badKeyTail = append(badKeyTail, make([]byte, 8)...)
	badKey := buildSidecarBytes(sidecarVersion, 2, "", "", 1, 1, badKeyTail)

	// Vector entry whose long key leaves fewer than 4*dim bytes for Values.
	var truncValuesTail []byte
	truncValuesTail = binary.LittleEndian.AppendUint64(truncValuesTail, 0)
	truncValuesTail = binary.LittleEndian.AppendUint64(truncValuesTail, 1)
	truncValuesTail = appendSidecarString(truncValuesTail, strings.Repeat("k", 256))
	// dim=64 needs 256 bytes of float32; pad only 20 bytes so header count fits
	// (20 + 256 = 276 <= 16 + 4 + 256 + 20 = 296), but after reading the 256-byte
	// key only 20 bytes remain for the 256-byte Values slice.
	truncValuesTail = append(truncValuesTail, make([]byte, 20)...)
	truncValues := buildSidecarBytes(sidecarVersion, 64, "", "", 1, 1, truncValuesTail)

	cases := []struct {
		name    string
		raw     []byte
		wantErr string
	}{
		{name: "model_len_4gib_12b", raw: fourGiBModel, wantErr: "string exceeds bounds"},
		{name: "model_len_16mib_12b", raw: sixteenMiBModel, wantErr: "string exceeds bounds"},
		{name: "gen_len_exceeds_file", raw: genOverFile, wantErr: "string exceeds bounds"},
		{name: "count_10m_32b", raw: tenMillionCount, wantErr: "count exceeds file size"},
		{name: "v1_count_50k_32b", raw: v1CountOverFile, wantErr: "count exceeds file size"},
		{name: "v1_one_byte_short", raw: v1OneByteShort, wantErr: "count exceeds file size"},
		{name: "v2_one_byte_short", raw: v2OneByteShort, wantErr: "count exceeds file size"},
		{name: "count_over_cap", raw: countOverCap, wantErr: "invalid vector sidecar dimensions"},
		{name: "count_overflow_max_uint64", raw: countMaxU64, wantErr: "invalid vector sidecar dimensions"},
		{name: "dim_over_cap", raw: dimOverCap, wantErr: "invalid vector sidecar dimensions"},
		{name: "covered_overflow", raw: coveredOverflow, wantErr: "covered count"},
		{name: "vector_key_len_4gib", raw: badKey, wantErr: "string exceeds bounds"},
		{name: "vector_values_truncated_after_key", raw: truncValues, wantErr: "unexpected EOF"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeSidecarFixture(t, tc.raw)
			var readErr error
			allocBytes := measureAllocs(func() {
				_, readErr = readFile(path)
			})
			if readErr == nil || !strings.Contains(readErr.Error(), tc.wantErr) {
				t.Fatalf("readFile() err = %v, want error containing %q", readErr, tc.wantErr)
			}
			if allocBytes >= 1<<20 {
				t.Fatalf("readFile() allocated %d bytes on %d-byte corrupt file, want < 1 MiB", allocBytes, len(tc.raw))
			}
		})
	}
}

func TestReadFileValidVersionsRoundTrip(t *testing.T) {
	cases := []struct {
		name      string
		ver       uint16
		wantIdent uint64
	}{
		{name: "v1", ver: 1, wantIdent: 0},
		{name: "v2", ver: 2, wantIdent: 42},
		{name: "v3", ver: 3, wantIdent: 42},
		{name: "v4-float32", ver: sidecarVersionV4, wantIdent: 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tail := buildSidecarVector(tc.ver, 128, 42, "claude:s1", []float32{0.5, -0.25})
			raw := buildSidecarBytes(tc.ver, 2, "nomic", "g1+10", 1, 1, tail)
			path := writeSidecarFixture(t, raw)

			got, err := readFile(path)
			if err != nil {
				t.Fatalf("readFile(%s) = %v", tc.name, err)
			}
			if got.Version != tc.ver || got.Dim != 2 || got.Model != "nomic" || got.Generation != "g1+10" || got.Covered != 1 {
				t.Fatalf("unexpected header: %+v", got)
			}
			if len(got.Vectors) != 1 || got.Vectors[0].Key != "claude:s1" || got.Vectors[0].Offset != 128 {
				t.Fatalf("unexpected vectors: %+v", got.Vectors)
			}
			if got.Vectors[0].Ident != tc.wantIdent {
				t.Fatalf("%s ident = %d, want %d", tc.name, got.Vectors[0].Ident, tc.wantIdent)
			}
		})
	}
}

func TestReadFileEncryptedRejectsCorruptBounds(t *testing.T) {
	vault.ClearCache()
	t.Cleanup(vault.ClearCache)
	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = oldIter })

	tmp := t.TempDir()
	idxDir := filepath.Join(tmp, "idx.db")
	if err := os.MkdirAll(idxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "sidecar-bounds-pass")
	if _, err := vault.Init(idxDir, "sidecar-bounds-pass", 0); err != nil {
		t.Fatal(err)
	}
	dek, err := vault.CheckUnlocked(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(dek)

	payloads := []struct {
		name    string
		plain   []byte
		wantErr string
	}{
		{
			name: "encrypted_4gib_model",
			plain: func() []byte {
				var b []byte
				b = append(b, magic[:]...)
				b = binary.LittleEndian.AppendUint16(b, sidecarVersion)
				b = binary.LittleEndian.AppendUint16(b, 2)
				return binary.LittleEndian.AppendUint32(b, math.MaxUint32)
			}(),
			wantErr: "string exceeds bounds",
		},
		{
			name:    "encrypted_10m_count",
			plain:   buildSidecarBytes(sidecarVersion, 2, "", "", 10_000_000, 10_000_000, nil),
			wantErr: "count exceeds file size",
		},
	}

	for _, tc := range payloads {
		t.Run(tc.name, func(t *testing.T) {
			var enc bytes.Buffer
			sw, swErr := vault.NewStreamWriter(&enc, dek, vault.DomainEmbed)
			if swErr != nil {
				t.Fatal(swErr)
			}
			if _, wErr := sw.Write(tc.plain); wErr != nil {
				t.Fatal(wErr)
			}
			if cErr := sw.Close(); cErr != nil {
				t.Fatal(cErr)
			}
			path := Path(idxDir)
			if wErr := os.WriteFile(path, enc.Bytes(), 0o600); wErr != nil {
				t.Fatal(wErr)
			}
			var rErr error
			allocBytes := measureAllocs(func() {
				_, rErr = readFile(path)
			})
			if rErr == nil || !strings.Contains(rErr.Error(), tc.wantErr) {
				t.Fatalf("readFile(encrypted %s) = %v, want error containing %q", tc.name, rErr, tc.wantErr)
			}
			if allocBytes >= 1<<20 {
				t.Fatalf("readFile(encrypted %s) allocated %d bytes, want < 1 MiB", tc.name, allocBytes)
			}
		})
	}
}

func FuzzReadSidecar(f *testing.F) {
	f.Add(buildSidecarBytes(sidecarVersion, 2, "m", "g+1", 0, 0, nil))
	f.Add(buildSidecarBytes(sidecarVersion, 2, "m", "g+1", 1, 1,
		buildSidecarVector(sidecarVersion, 0, 7, "claude:a", []float32{1, 0})))
	f.Add(buildSidecarBytes(1, 2, "m", "g+1", 1, 1,
		buildSidecarVector(1, 0, 0, "claude:a", []float32{1, 0})))
	f.Add(buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingFloat32), 2, "m", "g+1", 1, 1,
		buildSidecarVector(sidecarVersionV4, 0, 7, "claude:a", []float32{1, 0})))
	{
		var int8Tail []byte
		int8Tail = binary.LittleEndian.AppendUint64(int8Tail, 0)
		int8Tail = binary.LittleEndian.AppendUint64(int8Tail, 7)
		int8Tail = appendSidecarString(int8Tail, "claude:a")
		int8Tail = binary.LittleEndian.AppendUint32(int8Tail, math.Float32bits(0.5))
		int8Tail = append(int8Tail, 127, 0x81)
		f.Add(buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingInt8), 2, "m", "g+1", 1, 1, int8Tail))
	}

	var badStr []byte
	badStr = append(badStr, magic[:]...)
	badStr = binary.LittleEndian.AppendUint16(badStr, sidecarVersion)
	badStr = binary.LittleEndian.AppendUint16(badStr, 2)
	badStr = binary.LittleEndian.AppendUint32(badStr, math.MaxUint32)
	f.Add(badStr)
	f.Add(buildSidecarBytes(sidecarVersion, 2, "", "", 10_000_000, 10_000_000, nil))

	dir := f.TempDir()
	path := Path(filepath.Join(dir, "fuzz.db"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		car, err := readFile(path)
		if err != nil {
			return
		}
		if car.Version < 1 || car.Version > sidecarVersionV4 {
			t.Fatalf("unexpected version %d", car.Version)
		}
		if car.Dim < 0 || car.Dim > 16_384 {
			t.Fatalf("unexpected dim %d", car.Dim)
		}
		if len(car.Vectors) > 10_000_000 || car.Covered < 0 {
			t.Fatalf("unexpected counts vectors=%d covered=%d", len(car.Vectors), car.Covered)
		}
		for i, v := range car.Vectors {
			if car.Version >= sidecarVersionV4 && car.encoding == sidecarEncodingInt8 {
				if len(v.q) != car.Dim || v.Values != nil {
					t.Fatalf("vector %d compact len=%d values=%d, want int8 dim %d", i, len(v.q), len(v.Values), car.Dim)
				}
			} else if len(v.Values) != car.Dim {
				t.Fatalf("vector %d len=%d, want dim %d", i, len(v.Values), car.Dim)
			}
		}
	})
}
