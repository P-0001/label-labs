//go:build windows

package cache

import (
	"runtime"
	"testing"

	"labellabs-backend/internal/parallel"
)

// The whole point of runAsBackground is the SetThreadPriority call actually
// landing. A wrong constant returns 0 (ERROR_INVALID_PARAMETER) and the
// warm-up would silently keep competing with everything the user is doing.
func TestBackgroundModeIsAccepted(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !setThreadPriority(threadModeBackgroundBegin) {
		t.Fatal("SetThreadPriority(THREAD_MODE_BACKGROUND_BEGIN) was rejected")
	}
	if !setThreadPriority(threadModeBackgroundEnd) {
		t.Fatal("SetThreadPriority(THREAD_MODE_BACKGROUND_END) was rejected")
	}
}

func TestRunAsBackgroundRunsTheWork(t *testing.T) {
	ran := false
	runAsBackground(func() { ran = true })
	if !ran {
		t.Fatal("runAsBackground did not run fn")
	}
}

// Background concurrency is a memory bound, so it must stay under the
// on-demand pool and never reach zero on a single-core machine.
func TestWarmWorkersStayUnderOnDemandPool(t *testing.T) {
	w, warm := parallel.Workers(), warmWorkers()
	if warm < 1 {
		t.Fatalf("warmWorkers() = %d, must be at least 1", warm)
	}
	if warm > w {
		t.Fatalf("warmWorkers() = %d exceeds parallel.Workers() = %d", warm, w)
	}
	if warm > maxWarmWorkers {
		t.Fatalf("warmWorkers() = %d exceeds the %d memory cap", warm, maxWarmWorkers)
	}
}
