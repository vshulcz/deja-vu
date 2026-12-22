//go:build darwin

package index

import (
	"errors"
	"os"
	"syscall"
)

func flushBucketPlatform(f *os.File) (hardwareBarrier bool, err error) {
	fd := int(f.Fd())
	for {
		err = syscall.Fsync(fd)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err == nil {
		return false, nil
	}
	return true, f.Sync()
}
