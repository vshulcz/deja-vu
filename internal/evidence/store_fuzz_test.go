package evidence

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// receiptsFile lays out a receipts.bin with the given header count, table
// entries, and blob, without the consistency write enforces.
func receiptsFile(count uint32, entries [][3]uint64, blob string) []byte {
	b := []byte(magic)
	b = binary.LittleEndian.AppendUint32(b, count)
	for _, e := range entries {
		b = binary.LittleEndian.AppendUint64(b, e[0])
		b = binary.LittleEndian.AppendUint32(b, uint32(e[1])) //nolint:gosec // test input
		b = binary.LittleEndian.AppendUint32(b, uint32(e[2])) //nolint:gosec // test input
	}
	return append(b, blob...)
}

func storeDir(tb testing.TB, data []byte) string {
	tb.Helper()
	dir := tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fileName), data, 0o600); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		readersMu.Lock()
		delete(readers, dir)
		readersMu.Unlock()
	})
	return dir
}

func TestCorruptHeaderCountIsRejected(t *testing.T) {
	dir := storeDir(t, receiptsFile(0xFFFFFFFF, nil, ""))
	if _, ok := load(dir); ok {
		t.Fatal("load accepted a count the file cannot hold")
	}
	if r := Open(dir); r != nil {
		t.Fatalf("Open accepted a count the file cannot hold: n=%d", r.n)
	}
}

func TestTableLenRejectsShortFiles(t *testing.T) {
	h := []byte{0, 0, 0, 0}
	for size := range int64(len(magic) + 4) {
		if n, ok := tableLen(h, size); ok {
			t.Fatalf("size %d: tableLen = %d, true; want false", size, n)
		}
	}
	if n, ok := tableLen(h, int64(len(magic)+4)); !ok || n != 0 {
		t.Fatalf("empty table: tableLen = %d, %v; want 0, true", n, ok)
	}
}

func TestTruncatedTableIsRejected(t *testing.T) {
	k := Key("h", "id", "text")
	dir := storeDir(t, receiptsFile(2, [][3]uint64{{k, 0, 4}}, "line"))
	if _, ok := load(dir); ok {
		t.Fatal("load accepted a table cut short")
	}
	if r := Open(dir); r != nil {
		t.Fatal("Open accepted a table cut short")
	}
}

func TestOversizedReceiptLengthIsNotAllocated(t *testing.T) {
	k := Key("h", "id", "text")
	dir := storeDir(t, receiptsFile(1, [][3]uint64{{k, 0, 1 << 30}}, "line"))
	if _, ok := load(dir); ok {
		t.Fatal("load accepted a receipt past the end of the file")
	}
	r := Open(dir)
	if r == nil {
		t.Fatal("Open rejected a well-formed table")
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := r.Lookup("h", "id", "text")
	runtime.ReadMemStats(&after)
	if got != nil {
		t.Fatalf("Lookup = %q, want nil", got)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
		t.Fatalf("Lookup allocated %d bytes for a receipt past the end of the file", grew)
	}
}

func TestReceiptOffsetPastTheEndIsRejected(t *testing.T) {
	k := Key("h", "id", "text")
	dir := storeDir(t, receiptsFile(1, [][3]uint64{{k, 0xFFFFFFFF, 0xFFFFFFFF}}, "line"))
	if _, ok := load(dir); ok {
		t.Fatal("load accepted an offset past the end of the file")
	}
	if got := Open(dir).Lookup("h", "id", "text"); got != nil {
		t.Fatalf("Lookup = %q, want nil", got)
	}
}

func TestZeroLengthReceiptIsNil(t *testing.T) {
	k := Key("h", "id", "text")
	dir := storeDir(t, receiptsFile(1, [][3]uint64{{k, 0, 0}}, ""))
	all, ok := load(dir)
	if !ok || len(all) != 1 {
		t.Fatalf("load = %v, %v", all, ok)
	}
	if got := Open(dir).Lookup("h", "id", "text"); got != nil {
		t.Fatalf("Lookup = %q, want nil", got)
	}
}

func FuzzReceiptsStore(f *testing.F) {
	k := Key("h", "id", "text")
	f.Add(receiptsFile(1, [][3]uint64{{k, 0, 4}}, "line"))
	f.Add(receiptsFile(1, [][3]uint64{{k, 0, 0}}, ""))
	f.Add(receiptsFile(0xFFFFFFFF, nil, ""))
	f.Add(receiptsFile(2, [][3]uint64{{k, 0, 4}}, "line"))
	f.Add(receiptsFile(1, [][3]uint64{{k, 0xFFFFFFFF, 0xFFFFFFFF}}, "line"))
	f.Add([]byte(magic))
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := storeDir(t, data)
		_, _ = load(dir)
		r := Open(dir)
		if r == nil {
			return
		}
		got := r.Lookup("h", "id", "text")
		if size := len(strings.Join(got, "\n")); size > len(data) {
			t.Fatalf("Lookup returned %d bytes from a %d-byte file", size, len(data))
		}
		if len(got) == 1 && got[0] == "" {
			t.Fatal("Lookup returned [\"\"] for an empty receipt")
		}
	})
}
