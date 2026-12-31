package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
)

func TestAppendsInPlaceCompactsPastDeadCaps(t *testing.T) {
	dir := t.TempDir()
	tmp := t.TempDir()
	base := Manifest{RecordsSize: 1 << 30}
	if appendsInPlace(dir, tmp, Manifest{}) {
		t.Fatal("expected empty manifest not to append in place")
	}
	overBytes := base
	overBytes.DeadBytes = maxInPlaceDeadBytes + 1
	if appendsInPlace(dir, tmp, overBytes) {
		t.Fatalf("expected appendsInPlace=false when DeadBytes=%d > %d", overBytes.DeadBytes, maxInPlaceDeadBytes)
	}
	overRecs := base
	overRecs.DeadRecords = make([]int64, maxInPlaceDeadRecords+1)
	if appendsInPlace(dir, tmp, overRecs) {
		t.Fatalf("expected appendsInPlace=false when len(DeadRecords)=%d > %d", len(overRecs.DeadRecords), maxInPlaceDeadRecords)
	}
}

func TestServableAndEnsureStaleNonBlockingDuringRebuild(t *testing.T) {
	tmp := t.TempDir()
	isolateStores(t, tmp)
	dir := filepath.Join(tmp, "index.db")
	if err := os.MkdirAll(filepath.Join(dir, "buckets"), 0o755); err != nil {
		t.Fatal(err)
	}
	recPath := filepath.Join(dir, "records.bin")
	if err := os.WriteFile(recPath, []byte("01234567"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := Manifest{
		Format:  onDiskFormat,
		Version: version,
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recPath, []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Hold the index lock to simulate an in-progress rebuild while records.bin grew.
	unlock, ok, err := tryLockDir(dir)
	if err != nil || !ok {
		t.Fatalf("tryLockDir failed: ok=%v err=%v", ok, err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			unlock()
		}
	}
	defer release()

	if _, got := servable(dir); !got {
		t.Fatalf("expected servable=true when RebuildInProgress && recordsReadable")
	}
	stop := KeepFresh(dir, time.Hour, nil, nil)
	defer func() {
		release()
		stop()
	}()

	stale, err := EnsureForSearchStale(dir, query.Options{Activation: policy.ActivationMCP}, nil)
	if err != nil {
		t.Fatalf("EnsureForSearchStale returned err=%v", err)
	}
	if !stale {
		t.Fatalf("expected stale=true for longer records.bin during rebuild")
	}
}

func TestSearchWithRecoveryDetailedSkipsSyncRebuildOnMCP(t *testing.T) {
	tmp := t.TempDir()
	isolateStores(t, tmp)
	dir := filepath.Join(tmp, "index.db")
	if err := os.MkdirAll(filepath.Join(dir, "buckets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "records.bin"), []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(dir, Manifest{
		Format:      onDiskFormat,
		Version:     version,
		RecordsSize: 7,
		Files:       map[string]FileState{"/Users/alex/repo/s.jsonl": {Size: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "buckets", "00.bin"), []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := SearchWithRecoveryDetailed(dir, query.Options{Query: "needle", Activation: policy.ActivationMCP}, nil)
	if err == nil {
		t.Fatal("expected error from corrupt index under ActivationMCP")
	}
	if !IsCorrupt(err) {
		t.Fatalf("expected corrupt error without synchronous rebuild, got %v", err)
	}
}
