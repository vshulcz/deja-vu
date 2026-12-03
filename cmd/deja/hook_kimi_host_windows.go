//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	th32csSnapProcess              = 0x00000002
	processQueryLimitedInformation = 0x1000
)

var (
	kimiHostKernel32               = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot   = kimiHostKernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW            = kimiHostKernel32.NewProc("Process32FirstW")
	procProcess32NextW             = kimiHostKernel32.NewProc("Process32NextW")
	procOpenProcess                = kimiHostKernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kimiHostKernel32.NewProc("QueryFullProcessImageNameW")
)

type windowsProcessEntry32W struct {
	dwSize              uint32
	cntUsage            uint32
	th32ProcessID       uint32
	th32DefaultHeapID   uintptr
	th32ModuleID        uint32
	cntThreads          uint32
	th32ParentProcessID uint32
	pcPriClassBase      int32
	dwFlags             uint32
	szExeFile           [260]uint16
}

func kimiAncestors(depth int) []kimiAncestor {
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == uintptr(syscall.InvalidHandle) || snap == 0 {
		return nil
	}
	defer func() { _ = syscall.CloseHandle(syscall.Handle(snap)) }()

	type procInfo struct {
		ppid    int
		exeName string
	}
	table := map[int]procInfo{}
	var entry windowsProcessEntry32W
	entry.dwSize = uint32(unsafe.Sizeof(entry))                                //nolint:gosec // Win32 PROCESSENTRY32W requires struct size in dwSize
	r, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry))) //nolint:gosec // Win32 Process32FirstW fills PROCESSENTRY32W through pointer
	for r != 0 {
		table[int(entry.th32ProcessID)] = procInfo{
			ppid:    int(entry.th32ParentProcessID),
			exeName: syscall.UTF16ToString(entry.szExeFile[:]),
		}
		entry.dwSize = uint32(unsafe.Sizeof(entry))                              //nolint:gosec // Win32 PROCESSENTRY32W requires struct size in dwSize
		r, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry))) //nolint:gosec // Win32 Process32NextW fills PROCESSENTRY32W through pointer
	}

	var out []kimiAncestor
	pid := os.Getppid()
	seen := map[int]bool{}
	for i := 0; i < depth && pid > 0 && !seen[pid]; i++ {
		seen[pid] = true
		info, ok := table[pid]
		if !ok {
			break
		}
		exe := windowsProcessImagePath(pid)
		if exe == "" {
			exe = info.exeName
		}
		out = append(out, kimiAncestor{exe: exe})
		pid = info.ppid
	}
	return out
}

func windowsProcessImagePath(pid int) string {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid)) //nolint:gosec // pid > 0 is checked by caller
	if h == 0 {
		return ""
	}
	defer func() { _ = syscall.CloseHandle(syscall.Handle(h)) }()

	buf := make([]uint16, 1024)
	size := uint32(len(buf))                                                                                               //nolint:gosec // fixed buffer size 1024 fits in uint32
	r, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))) //nolint:gosec // Win32 QueryFullProcessImageNameW writes path into caller buffer
	if r == 0 || size == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}
