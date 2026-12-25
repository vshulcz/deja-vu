//go:build darwin

package embed

import (
	"os"
	"syscall"
)

func searchChangeTime(st os.FileInfo) (int64, int64, bool) {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	sec, nsec := s.Ctimespec.Unix()
	return sec, nsec, true
}
