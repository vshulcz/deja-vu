package embed

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestReadHeaderMatchesReadAndRejectsCorrupt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := Sidecar{
		Model:      "test-model",
		Generation: "2026-12-25T00:00:00Z+1024",
		Dim:        4,
		Covered:    2,
		Vectors: []Vector{
			{Offset: 0, Ident: 11, Key: "claude:s1", Values: []float32{1, 0, 0, 0}},
			{Offset: 42, Ident: 22, Key: "claude:s2", Values: []float32{0, 1, 0, 0}},
		},
	}
	if err := write(dir, want); err != nil {
		t.Fatal(err)
	}
	h, err := ReadHeader(dir)
	if err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if h.Model != want.Model || h.Generation != want.Generation || h.Dim != want.Dim ||
		h.Count != len(want.Vectors) || h.Covered != want.Covered || h.Version != sidecarVersion {
		t.Fatalf("header = %+v, want model=%q gen=%q dim=%d count=%d covered=%d ver=%d",
			h, want.Model, want.Generation, want.Dim, len(want.Vectors), want.Covered, sidecarVersion)
	}
	if StaleHeader(dir, h) {
		t.Fatal("v3 header with vectors should not be stale")
	}

	// Corrupt and truncated files must fail the same way Read does.
	cases := []struct {
		name string
		data []byte
	}{
		{"bad magic", []byte("NOPE")},
		{"bad version", func() []byte {
			var b bytes.Buffer
			b.Write(magic[:])
			_ = binary.Write(&b, binary.LittleEndian, uint16(99))
			return b.Bytes()
		}()},
		{"truncated dim", func() []byte {
			var b bytes.Buffer
			b.Write(magic[:])
			_ = binary.Write(&b, binary.LittleEndian, uint16(3))
			return b.Bytes()
		}()},
		{"truncated body", func() []byte {
			var b bytes.Buffer
			b.Write(magic[:])
			_ = binary.Write(&b, binary.LittleEndian, uint16(1))
			_ = binary.Write(&b, binary.LittleEndian, uint16(8))
			_ = writeString(&b, "m")
			_ = writeString(&b, "g")
			_ = binary.Write(&b, binary.LittleEndian, uint64(5))
			_ = binary.Write(&b, binary.LittleEndian, uint64(5))
			b.Write(make([]byte, 4))
			return b.Bytes()
		}()},
		{"overflow covered", func() []byte {
			var b bytes.Buffer
			b.Write(magic[:])
			_ = binary.Write(&b, binary.LittleEndian, uint16(3))
			_ = binary.Write(&b, binary.LittleEndian, uint16(4))
			_ = writeString(&b, "m")
			_ = writeString(&b, "g")
			_ = binary.Write(&b, binary.LittleEndian, uint64(0))
			_ = binary.Write(&b, binary.LittleEndian, uint64(math.MaxUint64))
			return b.Bytes()
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cdir := filepath.Join(t.TempDir(), "index.db")
			if err := os.WriteFile(Path(cdir), tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadHeader(cdir); err == nil {
				t.Fatalf("ReadHeader(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func TestReadHeaderEncryptedVaultAndStaleV1(t *testing.T) {
	vault.ClearCache()
	t.Cleanup(vault.ClearCache)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	tmp := t.TempDir()
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "passphrase-for-header-test")
	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = oldIter })

	dir := filepath.Join(tmp, "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Init(dir, "passphrase-for-header-test", 0); err != nil {
		t.Fatal(err)
	}
	if err := vault.Unlock(dir, "passphrase-for-header-test"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vault.Lock(dir, "passphrase-for-header-test") }()

	car := Sidecar{
		Model:      "enc-model",
		Generation: "gen+10",
		Dim:        2,
		Covered:    1,
		Vectors:    []Vector{{Offset: 0, Ident: 7, Key: "claude:enc", Values: []float32{1, 0}}},
	}
	if err := write(dir, car); err != nil {
		t.Fatal(err)
	}
	h, err := ReadHeader(dir)
	if err != nil {
		t.Fatalf("ReadHeader encrypted: %v", err)
	}
	if h.Model != "enc-model" || h.Dim != 2 || h.Count != 1 || h.Covered != 1 {
		t.Fatalf("unexpected encrypted header: %+v", h)
	}

	if err := vault.Lock(dir, "passphrase-for-header-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHeader(dir); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("ReadHeader locked = %v, want ErrLocked", err)
	}

	// Version 1 header without a matching index generation is stale.
	if !StaleHeader(filepath.Join(t.TempDir(), "missing"), SidecarHeader{Version: 1, Count: 1, Generation: "old+10"}) {
		t.Fatal("v1 header against missing index should be stale")
	}
	if StaleHeader(filepath.Join(t.TempDir(), "missing"), SidecarHeader{Version: 1, Count: 0}) {
		t.Fatal("empty v1 header should not be stale")
	}
}

func TestStaleHeaderV1AgainstLiveIndex(t *testing.T) {
	idxDir, _ := threeSessionStore(t)
	if !StaleHeader(idxDir, SidecarHeader{Version: 1, Count: 1, Generation: "old+10"}) {
		t.Fatal("v1 header with mismatched generation should be stale")
	}
}
