//go:build linux

package cache

import (
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// ioprioClass reads the calling thread's IO scheduling class.
func ioprioClass(t *testing.T) int {
	t.Helper()
	raw, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, ioprioWhoProcess, 0, 0)
	if errno != 0 {
		t.Fatalf("ioprio_get failed: %v", errno)
	}
	return int(raw) >> ioprioClassShift
}

// The whole point of runAsBackground is that both knobs actually land. A wrong
// constant silently leaves the warm-up competing with everything the user is
// doing, which is the bug this replaced on Linux.
//
// The probe runs on its own locked thread that is never unlocked: an
// unprivileged process cannot raise nice again, so the thread must die with
// the goroutine rather than go back to the scheduler degraded.
func TestBackgroundPriorityIsApplied(t *testing.T) {
	type result struct {
		nice     int
		ioClass  int
		niceOK   bool
		ioPrioOK bool
	}
	out := make(chan result, 1)

	go func() {
		runtime.LockOSThread()
		var r result
		r.niceOK = setNice(backgroundNice)
		r.ioPrioOK = setIOPrio(ioprioClassIdle)
		r.nice, _ = currentNice()
		raw, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, ioprioWhoProcess, 0, 0)
		if errno == 0 {
			r.ioClass = int(raw) >> ioprioClassShift
		}
		out <- r
	}()

	r := <-out
	if !r.niceOK {
		t.Fatal("setNice(backgroundNice) was rejected")
	}
	if r.nice != backgroundNice {
		t.Fatalf("nice = %d, want %d", r.nice, backgroundNice)
	}
	if !r.ioPrioOK {
		t.Fatal("ioprio_set(IOPRIO_CLASS_IDLE) was rejected")
	}
	if r.ioClass != ioprioClassIdle {
		t.Fatalf("io class = %d, want %d (idle)", r.ioClass, ioprioClassIdle)
	}
}

// fn must run whether or not the priority knobs were accepted.
func TestRunAsBackgroundRunsTheWork(t *testing.T) {
	ran := false
	runAsBackground(func() { ran = true })
	if !ran {
		t.Fatal("runAsBackground did not run fn")
	}
}

// The work itself has to observe the lowered priority — setting it after fn,
// or on a different thread, would be useless.
func TestRunAsBackgroundLowersPriorityAroundFn(t *testing.T) {
	var insideNice, insideClass int
	runAsBackground(func() {
		insideNice, _ = currentNice()
		insideClass = ioprioClass(t)
	})
	if insideNice != backgroundNice {
		t.Fatalf("nice inside fn = %d, want %d", insideNice, backgroundNice)
	}
	if insideClass != ioprioClassIdle {
		t.Fatalf("io class inside fn = %d, want %d (idle)", insideClass, ioprioClassIdle)
	}
}

// Background concurrency is a memory bound, so it must stay under the
// on-demand pool and never reach zero on a single-core machine.
func TestWarmWorkersStayUnderOnDemandPoolLinux(t *testing.T) {
	if warmWorkers() < 1 {
		t.Fatalf("warmWorkers() = %d, must be at least 1", warmWorkers())
	}
	if warmWorkers() > maxWarmWorkers {
		t.Fatalf("warmWorkers() = %d exceeds the %d memory cap", warmWorkers(), maxWarmWorkers)
	}
}
