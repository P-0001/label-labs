package infer

import (
	"context"
	"fmt"
	"sync"
)

// prepareFlight shares one in-flight run of a slow, uncancellable function
// between concurrent callers. WinMLEpEnsureReady cannot be cancelled, so a
// caller whose ctx ends is released while the run continues in the background;
// the next caller joins that run instead of starting a second download.
type prepareFlight struct {
	mu   sync.Mutex
	call *prepareCall
}

type prepareCall struct {
	done chan struct{}
	err  error
}

func (f *prepareFlight) do(ctx context.Context, fn func() error) error {
	f.mu.Lock()
	c := f.call
	if c == nil {
		c = &prepareCall{done: make(chan struct{})}
		f.call = c
		go func() {
			// A panic must still release every waiter and clear the slot,
			// or no later caller could ever start a new run.
			defer func() {
				if r := recover(); r != nil {
					c.err = fmt.Errorf("prepare panicked: %v", r)
				}
				f.mu.Lock()
				f.call = nil
				f.mu.Unlock()
				close(c.done)
			}()
			c.err = fn()
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
