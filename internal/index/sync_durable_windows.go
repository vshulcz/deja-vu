//go:build windows

package index

import (
	"os"
	"syscall"
	"unsafe"
)

type ioStatusBlock struct {
	status uintptr
	info   uintptr
}

const flushFlagsFileDataOnly = 0x00000001

var (
	modntdll                 = syscall.NewLazyDLL("ntdll.dll")
	procNtFlushBuffersFileEx = modntdll.NewProc("NtFlushBuffersFileEx")
)

func flushBucketPlatform(f *os.File) (hardwareBarrier bool, err error) {
	if procNtFlushBuffersFileEx.Find() == nil {
		var iosb ioStatusBlock
		r1, _, _ := procNtFlushBuffersFileEx.Call(
			f.Fd(),
			flushFlagsFileDataOnly,
			0,
			0,
			uintptr(unsafe.Pointer(&iosb)), //nolint:gosec // kernel writes completion status into stack-allocated IO_STATUS_BLOCK during synchronous call
		)
		if r1 == 0 {
			return false, nil
		}
	}
	return true, f.Sync()
}
