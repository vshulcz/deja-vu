//go:build linux || darwin

package embed

import (
	"math"
	"os"
	"syscall"
)

// Hold only the descriptor and mapping for the active search. Keeping the fd
// also lets us detect a non-rename overwrite before publishing search scores.
func mapSearchFile(path string) (*searchMapping, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o022 != 0 || st.Size() <= 0 || st.Size() > int64(math.MaxInt) {
		_ = f.Close()
		return nil, errSearchMappingUnavailable
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		_ = f.Close()
		return nil, errSearchMappingUnavailable
	}
	return &searchMapping{file: f, info: st, data: data, unmap: func() { _ = syscall.Munmap(data) }}, nil
}
