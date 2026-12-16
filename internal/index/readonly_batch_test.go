package index

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCanonicalBucketFilesCompletenessAndSafety(t *testing.T) {
	const chars = "abcdefghijklmnopqrstuvwxyz0123456789_"
	const hex = "0123456789abcdef"

	wantCount := len(chars)*len(chars) + len(hex)*len(hex)
	if len(canonicalBucketFiles) != wantCount {
		t.Fatalf("canonicalBucketFiles len = %d, want %d", len(canonicalBucketFiles), wantCount)
	}
	for name, file := range canonicalBucketFiles {
		if !bucketName.MatchString(name) {
			t.Fatalf("canonicalBucketFiles has invalid bucket name %q", name)
		}
		if file != name+".bin" {
			t.Fatalf("canonicalBucketFiles[%q] = %q, want %q", name, file, name+".bin")
		}
	}
	for i := range len(chars) {
		for j := range len(chars) {
			name := string([]byte{chars[i], chars[j]})
			if canonicalBucketFiles[name] != name+".bin" {
				t.Fatalf("missing ASCII bucket %q", name)
			}
		}
	}
	for i := range len(hex) {
		for j := range len(hex) {
			name := string([]byte{'x', hex[i], hex[j]})
			if canonicalBucketFiles[name] != name+".bin" {
				t.Fatalf("missing CJK/hex bucket %q", name)
			}
		}
	}

	dir := t.TempDir()
	for _, tok := range []string{"alpha", "_init", "z9", "x0", "тест", "a", "", "../etc"} {
		b := bucket(tok)
		gotPath, gotOK := bucketPath(dir, tok)
		wantOK := bucketName.MatchString(b)
		if gotOK != wantOK {
			t.Fatalf("bucketPath(%q) ok = %v, want %v (bucket=%q)", tok, gotOK, wantOK, b)
		}
		wantPath := filepath.Join(dir, "buckets", b+".bin")
		if wantOK && gotPath != wantPath {
			t.Fatalf("bucketPath(%q) = %q, want %q", tok, gotPath, wantPath)
		}
		if !wantOK && gotPath != "" {
			t.Fatalf("bucketPath(%q) = %q on rejected bucket", tok, gotPath)
		}
	}
}

func TestEnterReadOnlyBatchLifecycleAndInvalidation(t *testing.T) {
	resetAllSnapshots()
	defer resetAllSnapshots()

	if inReadOnlyBatch() {
		t.Fatal("inReadOnlyBatch() = true before EnterReadOnlyBatch")
	}
	dir := t.TempDir()
	tok := "workerpool"
	p, ok := bucketPath(dir, tok)
	if !ok {
		t.Fatalf("bucketPath(%q) returned false", tok)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, encodeBucketBytes(map[string][]posting{
		tok: {{Off: 128, Sid: 3}},
	}), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, hit := batchTokenPostings(dir, tok, 0); hit {
		t.Fatal("batchTokenPostings hit outside read-only batch")
	}

	leaveOuter := EnterReadOnlyBatch()
	defer leaveOuter()
	if !inReadOnlyBatch() {
		t.Fatal("inReadOnlyBatch() = false after outer EnterReadOnlyBatch")
	}
	leaveInner := EnterReadOnlyBatch()

	br1 := newBucketReaderFor(dir, nil)
	posts1, err := br1.postings(tok)
	br1.close()
	if err != nil {
		t.Fatalf("br1.postings: %v", err)
	}
	if len(posts1) != 1 || posts1[0] != (posting{Off: 128, Sid: 3}) {
		t.Fatalf("posts1 = %+v, want [{Off:128 Sid:3}]", posts1)
	}
	if _, hit := batchBucketLayers(dir, p); !hit {
		t.Fatal("expected batchBucketLayers hit inside read-only batch")
	}
	if _, hit := batchTokenPostings(dir, tok, 0); !hit {
		t.Fatal("expected batchTokenPostings hit inside read-only batch")
	}

	leaveInner()
	leaveInner()
	if !inReadOnlyBatch() {
		t.Fatal("inReadOnlyBatch() became false while outer batch still active")
	}

	if err = os.WriteFile(p, encodeBucketBytes(map[string][]posting{
		tok: {{Off: 256, Sid: 5}},
	}), 0o600); err != nil {
		t.Fatal(err)
	}

	br2 := newBucketReaderFor(dir, nil)
	posts2, err := br2.postings(tok)
	br2.close()
	if err != nil {
		t.Fatalf("br2.postings: %v", err)
	}
	if len(posts2) != 1 || posts2[0] != (posting{Off: 128, Sid: 3}) {
		t.Fatalf("posts2 = %+v, expected cached batch postings before invalidation", posts2)
	}

	invalidateSnapshot(dir)
	if _, hit := batchBucketLayers(dir, p); hit {
		t.Fatal("batchBucketLayers still hit after invalidateSnapshot")
	}
	if _, hit := batchTokenPostings(dir, tok, 0); hit {
		t.Fatal("batchTokenPostings still hit after invalidateSnapshot")
	}

	br3 := newBucketReaderFor(dir, nil)
	posts3, err := br3.postings(tok)
	br3.close()
	if err != nil {
		t.Fatalf("br3.postings: %v", err)
	}
	if len(posts3) != 1 || posts3[0] != (posting{Off: 256, Sid: 5}) {
		t.Fatalf("posts3 = %+v, want [{Off:256 Sid:5}] after invalidateSnapshot", posts3)
	}

	resetAllSnapshots()
	if _, hit := batchTokenPostings(dir, tok, 0); hit {
		t.Fatal("batchTokenPostings still hit after resetAllSnapshots")
	}

	leaveOuter()
	leaveOuter()
	if inReadOnlyBatch() {
		t.Fatal("inReadOnlyBatch() stayed true after outer leave")
	}
	if _, hit := batchTokenPostings(dir, tok, 0); hit {
		t.Fatal("batchTokenPostings hit after outer leave")
	}
}

func TestReadOnlyBatchSkipsLockCachesPostingsCooccurAndOffsets(t *testing.T) {
	resetAllSnapshots()
	defer resetAllSnapshots()

	dir := seedOneWord(t, "workerpool")
	lockPath := dir + ".lock"
	_ = os.Remove(lockPath)

	cdir := t.TempDir()
	buildCooccur(cdir, seedCooccurSessions())
	dropCooccurCache(cdir)

	leave := EnterReadOnlyBatch()
	defer leave()

	unlock, ok, err := tryLockDir(dir)
	if err != nil || ok || unlock != nil {
		t.Fatalf("tryLockDir inside batch = (%v, %v, %v), want (nil, false, nil)", unlock != nil, ok, err)
	}
	if _, statErr := os.Stat(lockPath); !os.IsNotExist(statErr) {
		t.Fatalf("tryLockDir created %s inside read-only batch (statErr=%v)", lockPath, statErr)
	}

	const tok = "tworkerpool"
	posts, err := postingsForDead(dir, tok, nil)
	if err != nil || len(posts) == 0 {
		t.Fatalf("postingsForDead inside batch = (%d, %v), want non-empty", len(posts), err)
	}
	br := newBucketReaderFor(dir, nil)
	defer br.close()
	has, err := br.hasToken(tok)
	if err != nil || !has {
		t.Fatalf("br.hasToken(%s) = (%v, %v), want (true, nil)", tok, has, err)
	}
	hasMiss, err := br.hasToken("tzzzzmissingtok")
	if err != nil || hasMiss {
		t.Fatalf("br.hasToken(missing) = (%v, %v), want (false, nil)", hasMiss, err)
	}

	bPath, _ := bucketPath(dir, tok)
	if rmErr := os.Remove(bPath); rmErr != nil {
		t.Fatal(rmErr)
	}
	cachedPosts, err := postingsForDead(dir, tok, nil)
	if err != nil || !reflect.DeepEqual(cachedPosts, posts) {
		t.Fatalf("postingsForDead after bucket delete = (%+v, %v), want %+v", cachedPosts, err, posts)
	}

	rf, err := os.Open(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rf.Close() }()
	wantKeys := map[string]bool{"claude:s1": true}
	ro1, err := readRecordOffsetsFor(dir, rf, wantKeys)
	if err != nil || len(ro1.byKey["claude:s1"]) == 0 {
		t.Fatalf("readRecordOffsetsFor #1 = (%+v, %v), want offsets", ro1, err)
	}
	if rmErr := os.Remove(filepath.Join(dir, recordOffsetsFile)); rmErr != nil {
		t.Fatal(rmErr)
	}
	ro2, err := readRecordOffsetsFor(dir, rf, wantKeys)
	if err != nil || !reflect.DeepEqual(ro2.byKey, ro1.byKey) {
		t.Fatalf("readRecordOffsetsFor #2 after delete = (%+v, %v), want %+v", ro2.byKey, err, ro1.byKey)
	}

	got1, ok1 := lookupCooccurMany(cdir, []string{"quokkabloom00"})
	if !ok1 || len(got1["quokkabloom00"]) == 0 {
		t.Fatalf("lookupCooccurMany #1 = (%v, %v), want non-empty", got1, ok1)
	}
	if rmErr := os.Remove(cooccurPath(cdir)); rmErr != nil {
		t.Fatal(rmErr)
	}
	got2, ok2 := lookupCooccurMany(cdir, []string{"quokkabloom00"})
	if !ok2 || !reflect.DeepEqual(got2, got1) {
		t.Fatalf("lookupCooccurMany #2 after gob delete = (%v, %v), want %v", got2, ok2, got1)
	}
	got3, ok3 := lookupCooccurMany(cdir, []string{"quokkabloom01"})
	if !ok3 || len(got3["quokkabloom01"]) == 0 {
		t.Fatalf("lookupCooccurMany #3 uncached term after gob delete = (%v, %v), want non-empty", got3, ok3)
	}

	ReleaseCaches()
	if _, roErr := readRecordOffsetsFor(dir, rf, wantKeys); roErr == nil {
		t.Fatal("readRecordOffsetsFor succeeded after ReleaseCaches with missing recoffsets.bin")
	}
	if m, ok := lookupCooccurMany(cdir, []string{"quokkabloom00"}); ok || m != nil {
		t.Fatalf("lookupCooccurMany after ReleaseCaches with missing gob = (%v, %v), want (nil, false)", m, ok)
	}
}
