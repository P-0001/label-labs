//go:build windows

package main

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processMemoryCounters is PROCESS_MEMORY_COUNTERS (psapi.h). Working set is
// the number Task Manager shows, which is the one users report back.
type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

// K32GetProcessMemoryInfo rather than psapi.dll's export: it is in kernel32 on
// every supported Windows and needs no second DLL.
var procGetProcessMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

func counters() (processMemoryCounters, bool) {
	var c processMemoryCounters
	c.cb = uint32(unsafe.Sizeof(c))
	r, _, _ := procGetProcessMemoryInfo.Call(
		uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&c)), uintptr(c.cb))
	runtime.KeepAlive(&c)
	return c, r != 0
}

func currentRSS() uint64 {
	c, ok := counters()
	if !ok {
		return 0
	}
	return uint64(c.workingSetSize)
}

func peakRSS() uint64 {
	c, ok := counters()
	if !ok {
		return 0
	}
	return uint64(c.peakWorkingSetSize)
}

func rssLabel() string { return "working set" }
