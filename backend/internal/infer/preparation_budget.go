package infer

import (
	"context"
	"fmt"
	"image"
	"sync"

	"labellabs-backend/internal/cache"
)

const maxSourcePixels int64 = 64_000_000

const defaultPreparationBudget int64 = 256 * 1024 * 1024

// PreparationBudget bounds concurrent image decoding by memory.
type PreparationBudget struct {
	inputW     int
	inputH     int
	inputFixed int64
	budget     int64

	mu      sync.Mutex
	cond    *sync.Cond
	current int64
}

// NewPreparationBudget sizes a budget for the given model input size.
func NewPreparationBudget(inputW, inputH int) (*PreparationBudget, error) {
	if inputW <= 0 || inputH <= 0 {
		return nil, fmt.Errorf("invalid model input dimensions: %dx%d", inputW, inputH)
	}
	const bytesPerInputPixel int64 = 16
	maxInputPixels := defaultPreparationBudget / bytesPerInputPixel
	if int64(inputW) > maxInputPixels/int64(inputH) {
		return nil, fmt.Errorf("model input %dx%d exceeds the 256 MiB preparation budget on its own", inputW, inputH)
	}
	inputFixed := bytesPerInputPixel * int64(inputW) * int64(inputH)
	b := &PreparationBudget{
		inputW:     inputW,
		inputH:     inputH,
		inputFixed: inputFixed,
		budget:     defaultPreparationBudget,
	}
	b.cond = sync.NewCond(&b.mu)
	return b, nil
}

func (b *PreparationBudget) reservationFor(srcW, srcH int) (int64, error) {
	if srcW <= 0 || srcH <= 0 {
		return 0, fmt.Errorf("invalid source dimensions: %dx%d", srcW, srcH)
	}
	if int64(srcW) > maxSourcePixels/int64(srcH) {
		return 0, fmt.Errorf("source dimensions exceed 64 megapixels: %dx%d", srcW, srcH)
	}
	const (
		decodedBytesPerPixel    int64 = 8
		sourceCopyBytesPerPixel int64 = 4
		axisSampleBytesPerAxis  int64 = 64
	)
	pixels := int64(srcW) * int64(srcH)
	reservation := decodedBytesPerPixel*pixels + sourceCopyBytesPerPixel*pixels + b.inputFixed + axisSampleBytesPerAxis*(int64(b.inputW)+int64(b.inputH))
	if reservation < 0 {
		return 0, fmt.Errorf("reservation overflow for source %dx%d", srcW, srcH)
	}
	return reservation, nil
}

func (b *PreparationBudget) acquire(ctx context.Context, srcW, srcH int) (func(), error) {
	reservation, err := b.reservationFor(srcW, srcH)
	if err != nil {
		return nil, err
	}
	if reservation > b.budget {
		return nil, fmt.Errorf("source %dx%d requires %d bytes, exceeding the %d-byte preparation budget", srcW, srcH, reservation, b.budget)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	stop := context.AfterFunc(ctx, func() {
		b.mu.Lock()
		b.cond.Broadcast()
		b.mu.Unlock()
	})
	defer stop()
	for b.current+reservation > b.budget {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.cond.Wait()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.current += reservation
	var released bool
	release := func() {
		b.mu.Lock()
		if !released {
			released = true
			b.current -= reservation
			b.cond.Broadcast()
		}
		b.mu.Unlock()
	}
	return release, nil
}

// Decode decodes the image at path within the budget; call the returned func to release it.
func (b *PreparationBudget) Decode(ctx context.Context, path string) (image.Image, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var release func()
	admit := func(srcW, srcH int) error {
		rel, err := b.acquire(ctx, srcW, srcH)
		if err != nil {
			return err
		}
		release = rel
		return nil
	}
	img, err := cache.DecodeImageWithAdmission(path, admit)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, nil, err
	}
	return img, release, nil
}
