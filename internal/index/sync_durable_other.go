//go:build !windows && !darwin && !linux

package index

import "os"

func flushBucketPlatform(f *os.File) (hardwareBarrier bool, err error) {
	return true, f.Sync()
}
