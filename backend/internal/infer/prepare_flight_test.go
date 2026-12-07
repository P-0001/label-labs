package infer

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrepareFlightSharesOneRun(t *testing.T) {
	var f prepareFlight
	var runs atomic.Int32
	release := make(chan struct{})
	fn := func() error {
		runs.Add(1)
		<-release
		return errors.New("boom")
	}
	// First caller is cancelled while the run keeps going.
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { first <- f.do(ctx, fn) }()
	for runs.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller got %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = f.do(context.Background(), fn) }()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	for _, err := range errs {
		if err == nil || err.Error() != "boom" {
			t.Fatalf("joiner got %v", err)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("fn ran %d times, want 1", n)
	}
	// After completion a new call starts a fresh run.
	if err := f.do(context.Background(), func() error { runs.Add(1); return nil }); err != nil || runs.Load() != 2 {
		t.Fatalf("fresh run: err=%v runs=%d", err, runs.Load())
	}
}

func TestPrepareFlightRecoversPanic(t *testing.T) {
	var f prepareFlight
	if err := f.do(context.Background(), func() error { panic("boom") }); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("panic run returned %v, want an error naming the panic", err)
	}
	if err := f.do(context.Background(), func() error { return nil }); err != nil {
		t.Fatalf("run after a panic = %v, want a fresh successful run", err)
	}
}
