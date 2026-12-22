//go:build linux

package index

import (
	"errors"
	"os"
	"syscall"
)

func flushBucketPlatform(f *os.File) (hardwareBarrier bool, err error) {
	fd := int(f.Fd()) //nolint:gosec // file descriptors fit in int on linux
	for {
		err = syscall.Fdatasync(fd)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err == nil {
		return false, nil
	}
	return true, f.Sync()
}
