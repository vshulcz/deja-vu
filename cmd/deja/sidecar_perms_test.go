package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func makeSetgidCmdDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	_ = os.Chown(dir, -1, os.Getegid())
	if err := os.Chmod(dir, 0o770|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSetgid == 0 {
		t.Skip("filesystem does not preserve setgid bit")
	}
}

func TestSidecarWritersPreserveSharedGroupPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions are not modeled on Windows")
	}
	withVersion(t, "0.2.0")
	_ = releaseNoticeEnv(t)
	t.Setenv("DEJA_SHARED_GROUP", "")

	dir := filepath.Join(t.TempDir(), "team", "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	makeSetgidCmdDir(t, dir)
	makeSetgidCmdDir(t, filepath.Join(dir, "buckets"))

	var tipBuf bytes.Buffer
	maybeTip(&tipBuf, dir+".tip", time.Now())
	if tipBuf.Len() == 0 {
		t.Fatal("maybeTip produced empty output on first call")
	}

	if err := writeReleaseStamp(dir+".release", releaseStamp{Looked: time.Now().Unix(), Latest: "v1.2.3"}); err != nil {
		t.Fatalf("writeReleaseStamp: %v", err)
	}

	_, _ = whatChangedFor(dir)
	recordLastImport(dir, 3, 1, 2)

	sidecars := []string{
		dir + ".tip",
		dir + ".release",
		dir + ".lastversion",
		dir + ".lastimport",
	}
	for _, p := range sidecars {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o660 {
			t.Errorf("%s mode = %04o, want 0660", p, perm)
		}
	}
	if n := index.UnsharedFiles(dir); n != 0 {
		t.Fatalf("index.UnsharedFiles(%s) = %d, want 0", dir, n)
	}

	matches, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "*tmp*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("leftover temp files beside sidecars: %v", matches)
	}
}
