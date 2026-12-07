//go:build linux

package cache

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// Linux has no single "background mode" like Windows' THREAD_MODE_BACKGROUND_BEGIN,
// so the two halves are set separately: nice for CPU and ioprio for disk.
// Both are per-thread on Linux — PRIO_PROCESS and IOPRIO_WHO_PROCESS act on
// the calling task, not the whole process — which is the same reason the
// Windows path pins its goroutine.
//
// Deliberately per-thread, not per-process: lowering the whole process would
// also deprioritise inference and label writes, which the user is waiting on.
const (
	// Matches the intent of Windows background mode: clearly below normal
	// without being so deep that a cold folder never finishes warming.
	backgroundNice = 10

	ioprioWhoProcess = 1
	ioprioClassNone  = 0
	ioprioClassIdle  = 3
	ioprioClassShift = 13
)

// setIOPrio puts the calling thread in the given IO scheduling class. The idle
// class only gets disk time when nothing else wants it, which is the IO half
// of what Windows background mode does in one call.
func setIOPrio(class int) bool {
	_, _, errno := unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProcess, 0, uintptr(class<<ioprioClassShift))
	return errno == 0
}

// currentNice reads the calling thread's nice value. Getpriority reports
// 20-nice rather than nice itself, so undo that here and keep the rest of the
// file in ordinary nice units.
func currentNice() (int, bool) {
	raw, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil {
		return 0, false
	}
	return 20 - raw, true
}

func setNice(nice int) bool {
	return unix.Setpriority(unix.PRIO_PROCESS, 0, nice) == nil
}

// runAsBackground runs fn on an OS thread held at background CPU and IO
// priority, so a long decode-heavy warm-up cannot make the rest of the machine
// feel slow. If neither knob can be set, fn still runs, just at normal priority.
//
// The thread is only handed back to the Go scheduler if both halves are fully
// restored. An unprivileged process cannot raise nice again (Setpriority
// returns EACCES), so returning a still-niced thread to the pool would
// silently deprioritise unrelated work that happens to land on it. Staying
// locked means the thread is destroyed when the goroutine exits instead —
// which is exactly what the warm-up workers do once their channel closes.
func runAsBackground(fn func()) {
	runtime.LockOSThread()

	previousNice, haveNice := currentNice()
	loweredCPU := haveNice && setNice(backgroundNice)
	loweredIO := setIOPrio(ioprioClassIdle)

	defer func() {
		restored := true
		if loweredCPU && !setNice(previousNice) {
			restored = false
		}
		if loweredIO && !setIOPrio(ioprioClassNone) {
			restored = false
		}
		if restored {
			runtime.UnlockOSThread()
		}
	}()

	fn()
}
