package parallel

import (
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestEachNUsesRequestedWorkerCount(t *testing.T) {
	const workers = 2
	started := make(chan struct{}, workers)
	release := make(chan struct{})
	var active, peak atomic.Int64
	done := make(chan error, 1)
	go func() {
		done <- EachN(workers*2, workers, func(int) error {
			current := active.Add(1)
			for {
				old := peak.Load()
				if current <= old || peak.CompareAndSwap(old, current) {
					break
				}
			}
			started <- struct{}{}
			<-release
			active.Add(-1)
			return nil
		})
	}()
	for range workers {
		<-started
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got != workers {
		t.Fatalf("peak concurrency = %d, want %d", got, workers)
	}
}

func TestEachRunsEveryIndexExactlyOnce(t *testing.T) {
	const n = 500
	seen := make([]int32, n)
	if err := Each(n, func(i int) error {
		atomic.AddInt32(&seen[i], 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i, c := range seen {
		if c != 1 {
			t.Fatalf("index %d ran %d times, want exactly 1", i, c)
		}
	}
}

func TestEachHandlesEmptyAndSingle(t *testing.T) {
	if err := Each(0, func(int) error { return errors.New("must not run") }); err != nil {
		t.Fatalf("Each(0) = %v, want nil", err)
	}
	if err := Each(-3, func(int) error { return errors.New("must not run") }); err != nil {
		t.Fatalf("Each(-3) = %v, want nil", err)
	}
	ran := 0
	if err := Each(1, func(int) error { ran++; return nil }); err != nil || ran != 1 {
		t.Fatalf("Each(1): ran=%d err=%v", ran, err)
	}
}

func TestEachReturnsTheFirstErrorAndStops(t *testing.T) {
	boom := errors.New("boom")
	const workers = 4
	// Items other than 0 park until the error is certainly recorded, so the
	// result does not depend on how fast the runner drains trivial items.
	// Once released, each worker may finish only the item it already holds
	// and must then see the failure and stop.
	gate := make(chan struct{})
	timer := time.AfterFunc(100*time.Millisecond, func() { close(gate) })
	defer timer.Stop()
	var ran atomic.Int64
	err := EachN(10000, workers, func(i int) error {
		ran.Add(1)
		if i == 0 {
			return boom
		}
		<-gate
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Each returned %v, want boom", err)
	}
	if n := ran.Load(); n > workers {
		t.Fatalf("Each ran %d items after an error, want at most %d (one in flight per worker)", n, workers)
	}
}

func TestEachNSingleWorkerStopsImmediately(t *testing.T) {
	boom := errors.New("boom")
	ran := 0
	err := EachN(10000, 1, func(i int) error {
		ran++
		if i == 0 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) || ran != 1 {
		t.Fatalf("ran=%d err=%v, want ran=1 err=boom", ran, err)
	}
}

func TestWorkersIsSaneAndBounded(t *testing.T) {
	w := Workers()
	if w < 1 || w > maxWorkers {
		t.Fatalf("Workers() = %d, want between 1 and %d", w, maxWorkers)
	}
}

func TestSetMaxWorkersOverride(t *testing.T) {
	t.Cleanup(func() { SetMaxWorkers(0) })
	def := DefaultWorkers()
	if Workers() != def {
		t.Fatalf("Workers() = %d, want default %d", Workers(), def)
	}
	SetMaxWorkers(1)
	if Workers() != 1 {
		t.Fatalf("override 1: got %d", Workers())
	}
	SetMaxWorkers(1 << 20)
	if Workers() != runtime.NumCPU() {
		t.Fatalf("clamp to NumCPU: got %d", Workers())
	}
	SetMaxWorkers(0)
	if Workers() != def {
		t.Fatalf("reset: got %d", Workers())
	}
}
