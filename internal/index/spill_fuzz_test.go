package index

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

func openSpillFixture(tb testing.TB, raw []byte) *os.File {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "000.spill")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		tb.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = f.Close() })
	return f
}

func measureSpillAllocs(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	if after.TotalAlloc < before.TotalAlloc {
		return 0
	}
	return after.TotalAlloc - before.TotalAlloc
}

func TestReadSpillRejectsCorruptLengths(t *testing.T) {
	// 10-byte uvarint encoding math.MaxUint64: triggers makeslice panic before fix.
	maxU64Tok := binary.AppendUvarint(nil, math.MaxUint64)

	// 16 MiB token length in a 4-byte file: triggers 16 MiB alloc before fix.
	sixteenMiBTok := binary.AppendUvarint(nil, 16<<20)

	// Small token length larger than the 2 remaining bytes.
	overFileTok := append(binary.AppendUvarint(nil, 500), "ab"...)

	// Valid token followed by math.MaxUint64 posting count.
	var maxU64Count []byte
	maxU64Count = binary.AppendUvarint(maxU64Count, 2)
	maxU64Count = append(maxU64Count, "ta"...)
	maxU64Count = binary.AppendUvarint(maxU64Count, math.MaxUint64)

	// Valid token followed by count=10 with only 4 bytes left (needs >= 20).
	var overFileCount []byte
	overFileCount = binary.AppendUvarint(overFileCount, 2)
	overFileCount = append(overFileCount, "ta"...)
	overFileCount = binary.AppendUvarint(overFileCount, 10)
	overFileCount = append(overFileCount, 0, 0, 0, 0)

	cases := []struct {
		name    string
		raw     []byte
		wantErr string
	}{
		{name: "max_uint64_token_10b", raw: maxU64Tok, wantErr: "spill token length"},
		{name: "token_len_16mib", raw: sixteenMiBTok, wantErr: "spill token length"},
		{name: "token_len_exceeds_file", raw: overFileTok, wantErr: "spill token length"},
		{name: "max_uint64_postings", raw: maxU64Count, wantErr: "spill posting count"},
		{name: "postings_exceed_file", raw: overFileCount, wantErr: "spill posting count"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := openSpillFixture(t, tc.raw)
			var readErr error
			allocBytes := measureSpillAllocs(func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("readSpill panicked: %v", r)
					}
				}()
				_, readErr = readSpill(f)
			})
			if readErr == nil || !strings.Contains(readErr.Error(), tc.wantErr) {
				t.Fatalf("readSpill() err = %v, want error containing %q", readErr, tc.wantErr)
			}
			if allocBytes >= 1<<20 {
				t.Fatalf("readSpill() allocated %d bytes on %d-byte corrupt shard, want < 1 MiB", allocBytes, len(tc.raw))
			}
		})
	}
}

func TestReadSpillRoundTripAndEncryptedCorruptBounds(t *testing.T) {
	// Round-trip via spillGroups.encode -> readSpill.
	g := newSpillGroups()
	g.add([]byte("talpha"), 10, 3, false)
	g.add([]byte("talpha"), 42, 1, true)
	g.add([]byte("tbeta"), 100, 7, false)
	seen := map[string]bool{}
	var combined []byte
	for _, buf := range g.encode(seen) {
		combined = append(combined, buf...)
	}
	f := openSpillFixture(t, combined)
	got, err := readSpill(f)
	if err != nil {
		t.Fatalf("readSpill round-trip = %v", err)
	}
	if len(got["talpha"]) != 2 || got["talpha"][1] != (posting{Off: 42, Sid: 1, Tool: true}) {
		t.Fatalf("unexpected talpha postings: %+v", got["talpha"])
	}
	if len(got["tbeta"]) != 1 || got["tbeta"][0] != (posting{Off: 100, Sid: 7, Tool: false}) {
		t.Fatalf("unexpected tbeta postings: %+v", got["tbeta"])
	}

	// Encrypted spill shard with math.MaxUint64 token length must fail closed without panicking.
	vault.ClearCache()
	t.Cleanup(vault.ClearCache)
	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = oldIter })

	tmp := t.TempDir()
	idxDir := filepath.Join(tmp, "idx.db")
	spillDir := filepath.Join(idxDir, "spill")
	if mkErr := os.MkdirAll(spillDir, 0o700); mkErr != nil {
		t.Fatal(mkErr)
	}
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "spill-bounds-pass")
	if _, iErr := vault.Init(idxDir, "spill-bounds-pass", 0); iErr != nil {
		t.Fatal(iErr)
	}
	dek, dErr := vault.CheckUnlocked(idxDir)
	if dErr != nil {
		t.Fatal(dErr)
	}
	defer clear(dek)

	var enc bytes.Buffer
	sw, swErr := vault.NewStreamWriter(&enc, dek, vault.DomainSpill)
	if swErr != nil {
		t.Fatal(swErr)
	}
	if _, wErr := sw.Write(binary.AppendUvarint(nil, math.MaxUint64)); wErr != nil {
		t.Fatal(wErr)
	}
	if cErr := sw.Close(); cErr != nil {
		t.Fatal(cErr)
	}
	encPath := filepath.Join(spillDir, "000.spill")
	if wErr := os.WriteFile(encPath, enc.Bytes(), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	ef, oErr := os.Open(encPath)
	if oErr != nil {
		t.Fatal(oErr)
	}
	defer func() { _ = ef.Close() }()
	_, rErr := readSpill(ef)
	if rErr == nil || !strings.Contains(rErr.Error(), "spill token length") {
		t.Fatalf("readSpill(encrypted corrupt) = %v, want spill token length error", rErr)
	}
}

func FuzzReadSpill(f *testing.F) {
	f.Add([]byte{})
	g := newSpillGroups()
	g.add([]byte("talpha"), 10, 3, false)
	g.add([]byte("talpha"), 25, 2, true)
	seen := map[string]bool{}
	var valid []byte
	for _, buf := range g.encode(seen) {
		valid = append(valid, buf...)
	}
	f.Add(valid)
	f.Add(binary.AppendUvarint(nil, math.MaxUint64))
	f.Add(binary.AppendUvarint(nil, 16<<20))
	f.Add([]byte("DJV1extra"))

	var badCount []byte
	badCount = binary.AppendUvarint(badCount, 2)
	badCount = append(badCount, "ta"...)
	badCount = binary.AppendUvarint(badCount, math.MaxUint64)
	f.Add(badCount)

	dir := f.TempDir()
	path := filepath.Join(dir, "000.spill")
	f.Fuzz(func(t *testing.T, data []byte) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		sf, oErr := os.Open(path)
		if oErr != nil {
			t.Fatal(oErr)
		}
		lists, rErr := readSpill(sf)
		_ = sf.Close()
		if rErr != nil {
			return
		}
		for tok := range lists {
			if len(tok) > 1<<20 || len(tok) > len(data) {
				t.Fatalf("decoded token len=%d exceeds bounds for %d-byte shard", len(tok), len(data))
			}
		}
	})
}
