package refresh

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestPruneCacheArtifacts(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	touch := func(name string, age time.Duration, data string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Protected files that must never be pruned.
	keepProtected := []string{
		touch("index.db.lock", 30*24*time.Hour, "x"),
		touch("index.db.usage.jsonl", 30*24*time.Hour, "x"),
		touch("index.db.usage.worn", 30*24*time.Hour, "x"),
		touch("other.hookcache-exp-00000001", 30*24*time.Hour, "x"),
	}
	// Protected directory.
	parkedDir := filepath.Join(root, "index.db.parked-1")
	if err := os.MkdirAll(parkedDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Live and orphaned .refreshing files.
	liveStamp := now.Add(-30 * time.Minute).UnixNano()
	liveRefreshing := touch("index.db.hookcache-live.refreshing", 30*time.Minute,
		strconv.FormatInt(liveStamp, 10)+"\nowner 7001 start1 "+Host()+"\n")
	deadRefreshing := touch("index.db.hookcache-dead.refreshing", 30*time.Minute,
		strconv.FormatInt(liveStamp, 10)+"\nowner 7002 start2 "+Host()+"\n")
	recentUnknownRefreshing := touch("index.db.hookcache-new.refreshing", 2*time.Minute,
		strconv.FormatInt(now.Add(-2*time.Minute).UnixNano(), 10)+"\n")

	// 20 hookcache-exp files: newest 16 within 7d stay, oldest 4 (and any >7d) go.
	expPaths := make([]string, 0, 20)
	for i := range 20 {
		age := time.Duration(i) * time.Hour
		if i == 15 {
			age = 8 * 24 * time.Hour
		}
		expPaths = append(expPaths, touch(fmt.Sprintf("index.db.hookcache-exp-%08x", i), age, "payload"))
	}
	// 18 symmap files: newest 16 stay, oldest 2 go.
	symPaths := make([]string, 0, 18)
	for i := range 18 {
		symPaths = append(symPaths, touch(fmt.Sprintf("index.db.symmap-%016x", i), time.Duration(i)*time.Minute, "sym"))
	}
	// 34 repotree files: newest 32 within 14d stay; one >14d inside top 32 and oldest 2 go.
	treePaths := make([]string, 0, 34)
	for i := range 34 {
		age := time.Duration(i) * time.Minute
		if i == 30 {
			age = 15 * 24 * time.Hour
		}
		treePaths = append(treePaths, touch(fmt.Sprintf("index.db.repotree-%016x", i), age, "tree"))
	}
	// 66 hookcache digest/done files: newest 64 stay, oldest 2 go.
	digestPaths := make([]string, 0, 66)
	for i := range 66 {
		digestPaths = append(digestPaths, touch(fmt.Sprintf("index.db.hookcache-%08x.done", i), time.Duration(i)*time.Minute, "1"))
	}
	// One recent digest older than 14d inside top 64 must still be deleted.
	oldDigest := touch("index.db.hookcache-olddigest", 15*24*time.Hour, "old")

	removed, freed := PruneCacheArtifacts(dir, now, func(pid int) (string, bool, bool) {
		if pid == 7001 {
			return "start1", true, true
		}
		return "", false, true
	})
	if removed == 0 || freed <= 0 {
		t.Fatalf("PruneCacheArtifacts removed=%d freed=%d, want >0", removed, freed)
	}
	mustExist := func(p string) {
		t.Helper()
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected %s to exist: %v", filepath.Base(p), err)
		}
	}
	mustGone := func(p string) {
		t.Helper()
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted: %v", filepath.Base(p), err)
		}
	}
	for _, p := range keepProtected {
		mustExist(p)
	}
	mustExist(parkedDir)
	mustExist(liveRefreshing)
	mustExist(recentUnknownRefreshing)
	mustGone(deadRefreshing)
	for i := range 15 {
		mustExist(expPaths[i])
	}
	// expPaths[15] is >7d old so it is evicted; expPaths[16] is the 16th newest within 7d.
	mustExist(expPaths[16])
	mustGone(expPaths[15])
	for i := 17; i < 20; i++ {
		mustGone(expPaths[i])
	}
	for i := range 16 {
		mustExist(symPaths[i])
	}
	for i := 16; i < 18; i++ {
		mustGone(symPaths[i])
	}
	for i := range 30 {
		mustExist(treePaths[i])
	}
	mustGone(treePaths[30])
	mustExist(treePaths[31])
	mustExist(treePaths[32])
	mustGone(treePaths[33])
	for i := range 64 {
		mustExist(digestPaths[i])
	}
	for i := 64; i < 66; i++ {
		mustGone(digestPaths[i])
	}
	mustGone(oldDigest)
}
