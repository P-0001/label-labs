// Package parallel is the one bounded worker pool the backend uses for
// whole-folder jobs. Every one of them — listing, generating empty .txt
// label files, clearing labels, class reindex, auto-label saves, dataset
// export — touches a different file per image, so there is nothing to
// serialize on and the work is latency-bound rather than CPU-bound. On a
// scanned or network dataset drive a single .txt write measured ~38 ms, and
// doing thousands of them one after another is where the old build spent
// minutes.
//
// Deliberately not errgroup: golang.org/x/sync would be a third dependency
// for thirty lines.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

const maxWorkers = 8 // enough to hide IO latency; past this, disks stop rewarding you

// override is the user-configured worker count; 0 means automatic.
var override atomic.Int64

// DefaultWorkers is what Workers() returns when no override is set.
func DefaultWorkers() int {
	return max(min(runtime.NumCPU(), maxWorkers), 1)
}

// SetMaxWorkers overrides the pool size. 0 restores the automatic default;
// other values are clamped to [1, NumCPU] when read. Safe for concurrent use.
func SetMaxWorkers(n int) {
	override.Store(int64(max(n, 0)))
}

// Workers is the pool size for work the user is waiting on.
func Workers() int {
	if n := int(override.Load()); n > 0 {
		return max(min(n, runtime.NumCPU()), 1)
	}
	return DefaultWorkers()
}

// Each runs fn for every index in [0,n) across Workers() goroutines, in no
// particular order, and returns the first error any of them produced.
//
// After an error the pool stops picking up new items, but items already in
// flight run to completion — so a failed batch can leave some of its work
// done. Every caller here is idempotent and re-runnable, which is what makes
// that acceptable; fn itself must be safe to call concurrently.
func Each(n int, fn func(i int) error) error {
	return EachN(n, Workers(), fn)
}

// EachN is Each with an explicit worker limit.
func EachN(n, workers int, fn func(i int) error) error {
	if n <= 0 {
		return nil
	}
	w := min(max(workers, 1), n)

	var (
		next     atomic.Int64
		failed   atomic.Bool
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	for range w {
		wg.Go(func() {
			for !failed.Load() {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				if err := fn(i); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					failed.Store(true)
					return
				}
			}
		})
	}
	wg.Wait()
	return firstErr
}
