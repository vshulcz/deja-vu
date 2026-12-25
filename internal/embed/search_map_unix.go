//go:build linux || darwin

package embed

import (
	"math"
	"os"
	"sync"
	"syscall"
)

// The writer publishes a new inode by atomic rename, so active readers keep
// their original view when the sidecar is replaced. No mapping is kept in the
// idle memo. In particular, do not hold a Windows file mapping over a publish.
func mapSearchFile(path string) ([]byte, func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	// A group/world-writable file can be truncated by another writer.
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o022 != 0 || st.Size() <= 0 || st.Size() > int64(math.MaxInt) {
		return nil, nil, nil
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, nil, nil
	}
	return data, sync.OnceFunc(func() { _ = syscall.Munmap(data) }), nil
}
