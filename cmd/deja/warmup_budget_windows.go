//go:build windows

package main

import (
	"os"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"
)

const (
	normalPriorityClass      = 0x00000020
	belowNormalPriorityClass = 0x00004000
	processIoPriority        = 33
	ioPriorityLow            = uint32(1)
	ioPriorityNormal         = uint32(2)
)

var (
	warmupKernel32              = syscall.NewLazyDLL("kernel32.dll")
	warmupNtdll                 = syscall.NewLazyDLL("ntdll.dll")
	procGetCurrentProcess       = warmupKernel32.NewProc("GetCurrentProcess")
	procSetPriorityClass        = warmupKernel32.NewProc("SetPriorityClass")
	procNtSetInformationProcess = warmupNtdll.NewProc("NtSetInformationProcess")
)

// takeWarmupBudget caps detached warmups and hook refreshes on windows and
// lowers CPU and I/O priority without using PROCESS_MODE_BACKGROUND_BEGIN or
// IoPriorityVeryLow, which starve disk flushes on busy drives.
func takeWarmupBudget() {
	if os.Getenv("DEJA_WARMUP_SENTINEL") == "" && os.Getenv("DEJA_HOOK_REFRESH") == "" && os.Getenv("DEJA_HOOK_EMBED") == "" {
		return
	}
	if os.Getenv("GOMAXPROCS") == "" {
		n := min(max(runtime.NumCPU()/2, 1), 8)
		runtime.GOMAXPROCS(n)
		_ = os.Setenv("GOMAXPROCS", strconv.Itoa(n))
	}
	warmupPriorityLowered.Add(1)
	lowerBackgroundPriority()
}

func setProcessPriority(cpuClass uint32, ioPrio uint32) {
	if procGetCurrentProcess.Find() != nil {
		return
	}
	h, _, _ := procGetCurrentProcess.Call()
	if h == 0 {
		return
	}
	if procSetPriorityClass.Find() == nil {
		_, _, _ = procSetPriorityClass.Call(h, uintptr(cpuClass))
	}
	if procNtSetInformationProcess.Find() == nil {
		p := ioPrio
		_, _, _ = procNtSetInformationProcess.Call(h, processIoPriority, uintptr(unsafe.Pointer(&p)), unsafe.Sizeof(p)) //nolint:gosec // NtSetInformationProcess takes the priority value by pointer
	}
}

func lowerBackgroundPriority() {
	setProcessPriority(belowNormalPriorityClass, ioPriorityLow)
}

func restoreForegroundPriority() {
	setProcessPriority(normalPriorityClass, ioPriorityNormal)
}
