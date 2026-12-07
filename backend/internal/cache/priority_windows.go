//go:build windows

package cache

import (
	"runtime"

	"golang.org/x/sys/windows"
)

// Windows background processing mode (processthreadsapi.h). BEGIN drops the
// calling thread's CPU scheduling priority *and* its IO priority to the
// lowest band; END restores both. This is the mechanism Windows provides for
// exactly this problem — indexer-style work that must be invisible while the
// user is doing something else, and full speed when they are not.
//
// Deliberately per-thread, not per-process: PROCESS_MODE_BACKGROUND_BEGIN
// would also deprioritise inference and label writes, which the user is
// actively waiting on.
const (
	threadModeBackgroundBegin = 0x00010000
	threadModeBackgroundEnd   = 0x00020000
)

// x/sys/windows exposes CurrentThread but not SetThreadPriority, so bind it
// the same way internal/infer binds ONNX Runtime.
var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadPriority = kernel32.NewProc("SetThreadPriority")
)

func setThreadPriority(mode uintptr) bool {
	r, _, _ := procSetThreadPriority.Call(uintptr(windows.CurrentThread()), mode)
	return r != 0
}

// runAsBackground runs fn on an OS thread held at background priority, so a
// long CPU- and disk-heavy job cannot make the rest of the machine feel slow.
// The goroutine stays locked to that thread for the whole call — unlocking
// early would let the Go scheduler hand a deprioritised thread to unrelated
// work. If the mode cannot be set (it should not fail on Vista+), fn still
// runs, just at normal priority.
func runAsBackground(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if setThreadPriority(threadModeBackgroundBegin) {
		defer setThreadPriority(threadModeBackgroundEnd)
	}
	fn()
}
