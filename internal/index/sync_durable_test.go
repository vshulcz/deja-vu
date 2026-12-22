package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/query"
)

func distinctPrefixWords(tag string) string {
	var b strings.Builder
	write := func(w string) {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(w)
	}
	for c := byte('a'); c <= 'z'; c++ {
		write(fmt.Sprintf("%c%s", c, tag))
	}
	for c := byte('0'); c <= '9'; c++ {
		write(fmt.Sprintf("%c%s", c, tag))
	}
	for k := range 80 {
		write(fmt.Sprintf("%c%c%s", rune(0x4E00+k), rune(0x4E50+k), tag))
	}
	return b.String()
}

func TestBucketWritesBatchHardwareSyncBarriers(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("USERPROFILE", home)
	claude := filepath.Join(home, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claude)
	dir := filepath.Join(home, "index.db")
	path := filepath.Join(claude, "project", "s1.jsonl")

	writeLines(t, path, claudeLine("s1", "2026-01-01T00:01:00Z", distinctPrefixWords("initword")))

	before := currentSyncSnapshot()
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	initDelta := currentSyncSnapshot().sub(before)
	if initDelta.bucketFlushes < 40 {
		t.Fatalf("initial bucketFlushes = %d, want >= 40", initDelta.bucketFlushes)
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if initDelta.hardwareSyncs > 6 {
			t.Fatalf("initial hardwareSyncs = %d (buckets=%d), want <= 6", initDelta.hardwareSyncs, initDelta.bucketFlushes)
		}
	}

	// Incremental append with fresh distinct prefixes across >= 40 buckets.
	existing, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	appended := string(existing) + claudeLine("s1", "2026-01-01T00:02:00Z", distinctPrefixWords("appendword")) + "\n"
	if err := os.WriteFile(path, []byte(appended), 0o600); err != nil {
		t.Fatal(err)
	}

	before = currentSyncSnapshot()
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("append Ensure: %v", err)
	}
	appendDelta := currentSyncSnapshot().sub(before)
	if appendDelta.bucketFlushes < 40 {
		t.Fatalf("append bucketFlushes = %d, want >= 40", appendDelta.bucketFlushes)
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if appendDelta.hardwareSyncs > 6 {
			t.Fatalf("append hardwareSyncs = %d (buckets=%d), want <= 6", appendDelta.hardwareSyncs, appendDelta.bucketFlushes)
		}
	}

	// In-place rewrite triggers replacePass.
	rewritten := claudeLine("s1", "2026-01-01T00:01:00Z", distinctPrefixWords("replaceword")) + "\n"
	if err := os.WriteFile(path, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}

	before = currentSyncSnapshot()
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("replace Ensure: %v", err)
	}
	replaceDelta := currentSyncSnapshot().sub(before)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if replaceDelta.hardwareSyncs > 8 {
			t.Fatalf("replace hardwareSyncs = %d (buckets=%d), want <= 8", replaceDelta.hardwareSyncs, replaceDelta.bucketFlushes)
		}
	}

	got, err := Search(dir, query.Options{Query: "areplaceword", All: true})
	if err != nil {
		t.Fatalf("Search replaceword: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Search replaceword returned %d sessions, want 1", len(got))
	}
}

func TestFlushBucketFallbackCountsHardwareSync(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "bucket-*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString("payload"); err != nil {
		t.Fatal(err)
	}

	orig := syncBucketPlatformHook
	t.Cleanup(func() { syncBucketPlatformHook = orig })

	wantErr := errors.New("fallback sync failed")
	syncBucketPlatformHook = func(_ *os.File) (bool, error) {
		return true, wantErr
	}

	before := currentSyncSnapshot()
	gotErr := syncBucketData(f)
	delta := currentSyncSnapshot().sub(before)
	if !errors.Is(gotErr, wantErr) {
		t.Fatalf("syncBucketData err = %v, want %v", gotErr, wantErr)
	}
	if delta.bucketFlushes != 1 || delta.hardwareSyncs != 1 {
		t.Fatalf("delta = %+v, want bucketFlushes=1 hardwareSyncs=1", delta)
	}

	// Non-barrier data flush increments only bucketFlushes.
	syncBucketPlatformHook = func(_ *os.File) (bool, error) {
		return false, nil
	}
	before = currentSyncSnapshot()
	if err := syncBucketData(f); err != nil {
		t.Fatalf("syncBucketData non-barrier err = %v", err)
	}
	delta = currentSyncSnapshot().sub(before)
	if delta.bucketFlushes != 1 || delta.hardwareSyncs != 0 {
		t.Fatalf("non-barrier delta = %+v, want bucketFlushes=1 hardwareSyncs=0", delta)
	}
}
