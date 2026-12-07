package infer

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func writeBudgetTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 0, A: 255})
		}
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func budgetCurrent(b *PreparationBudget) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.current
}

func TestNewPreparationBudgetValidatesInput(t *testing.T) {
	if _, err := NewPreparationBudget(0, 640); err == nil {
		t.Fatal("expected error for zero width")
	}
	if _, err := NewPreparationBudget(640, 0); err == nil {
		t.Fatal("expected error for zero height")
	}
	if _, err := NewPreparationBudget(-1, 640); err == nil {
		t.Fatal("expected error for negative width")
	}
	if _, err := NewPreparationBudget(640, 640); err != nil {
		t.Fatalf("unexpected error for 640x640: %v", err)
	}
}

func TestNewPreparationBudgetMaxIntDoesNotOverflow(t *testing.T) {
	if _, err := NewPreparationBudget(math.MaxInt, math.MaxInt); err == nil {
		t.Fatal("expected error for MaxInt dimensions without overflow")
	}
	if _, err := NewPreparationBudget(math.MaxInt, 1); err == nil {
		t.Fatal("expected error for MaxInt width without overflow")
	}
	if _, err := NewPreparationBudget(1, math.MaxInt); err == nil {
		t.Fatal("expected error for MaxInt height without overflow")
	}
}

func TestNewPreparationBudgetBoundaryInput(t *testing.T) {
	const bytesPerInputPixel int64 = 16
	maxPixels := defaultPreparationBudget / bytesPerInputPixel
	w := int(maxPixels / 4096)
	if _, err := NewPreparationBudget(w, 4096); err != nil {
		t.Fatalf("boundary input %dx4096 should be accepted, got %v", w, err)
	}
	if _, err := NewPreparationBudget(w+1, 4096); err == nil {
		t.Fatalf("input %dx4096 exceeds boundary and should be rejected", w+1)
	}
}

func TestReservationForDimensionAndOverflowGuards(t *testing.T) {
	b, err := NewPreparationBudget(640, 640)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.reservationFor(0, 10); err == nil {
		t.Fatal("expected error for zero source width")
	}
	if _, err := b.reservationFor(10, 0); err == nil {
		t.Fatal("expected error for zero source height")
	}
	if _, err := b.reservationFor(8000, 8000); err != nil {
		t.Fatalf("8000x8000 should be allowed at the 64 MP boundary, got %v", err)
	}
	if _, err := b.reservationFor(8001, 8000); err == nil {
		t.Fatal("expected error for source exceeding 64 megapixels")
	}
}

func TestDecodeAdmitsAndReleases(t *testing.T) {
	b, err := NewPreparationBudget(640, 640)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "small.png")
	writeBudgetTestPNG(t, path, 10, 10)

	img, release, err := b.Decode(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if img == nil {
		t.Fatal("decoded image is nil")
	}
	if release == nil {
		t.Fatal("release is nil on success")
	}
	if got := budgetCurrent(b); got == 0 {
		t.Fatal("reservation not accounted after Decode")
	}
	release()
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after release = %d, want 0", got)
	}
	release()
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("idempotent re-release changed current to %d", got)
	}
}

func TestDecodeMissingFileReleasesNothing(t *testing.T) {
	b, err := NewPreparationBudget(640, 640)
	if err != nil {
		t.Fatal(err)
	}
	img, release, err := b.Decode(context.Background(), filepath.Join(t.TempDir(), "absent.png"))
	if err == nil {
		t.Fatal("expected error for missing file")
	}
	if img != nil || release != nil {
		t.Fatal("img and release must be nil on error")
	}
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after failed Decode = %d, want 0", got)
	}
}

func TestDecodeNonImageFileFails(t *testing.T) {
	b, err := NewPreparationBudget(640, 640)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "not-an-image.txt")
	if err := os.WriteFile(path, []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Decode(context.Background(), path); err == nil {
		t.Fatal("expected error for non-image file")
	}
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after non-image Decode = %d, want 0", got)
	}
}

func TestDecodeCorruptAfterHeaderReleasesReservation(t *testing.T) {
	b, err := NewPreparationBudget(640, 640)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	full := filepath.Join(dir, "full.png")
	writeBudgetTestPNG(t, full, 100, 100)
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 64 {
		t.Fatalf("test PNG too small: %d bytes", len(data))
	}
	corrupt := filepath.Join(dir, "corrupt.png")
	if err := os.WriteFile(corrupt, data[:len(data)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Decode(context.Background(), corrupt); err == nil {
		t.Fatal("expected decode error for truncated PNG")
	}
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after corrupt decode = %d, want 0", got)
	}
}

func TestDecodeOverBudgetSourceRejected(t *testing.T) {
	b, err := NewPreparationBudget(4096, 4096)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "small.png")
	writeBudgetTestPNG(t, path, 10, 10)
	if _, release, err := b.Decode(context.Background(), path); err == nil {
		if release != nil {
			release()
		}
		t.Fatal("expected over-budget rejection")
	}
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after over-budget rejection = %d, want 0", got)
	}
}

func TestDecodeCancellationWhileWaiting(t *testing.T) {
	b, err := NewPreparationBudget(4000, 4000)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "small.png")
	writeBudgetTestPNG(t, path, 10, 10)

	_, release1, err := b.Decode(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer release1()
	firstReserved := budgetCurrent(b)
	if firstReserved == 0 {
		t.Fatal("first reservation not accounted")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := b.Decode(ctx, path)
		done <- err
	}()
	if got := budgetCurrent(b); got != firstReserved {
		t.Fatalf("current before cancel = %d, want %d (waiter not admitted)", got, firstReserved)
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled Decode did not return")
	}
	if got := budgetCurrent(b); got != firstReserved {
		t.Fatalf("current after cancelled waiter = %d, want %d (first reservation held)", got, firstReserved)
	}
	release1()
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after release1 = %d, want 0", got)
	}
}

func TestDecodeReleaseReAdmitsWaiter(t *testing.T) {
	b, err := NewPreparationBudget(4000, 4000)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "small.png")
	writeBudgetTestPNG(t, path, 10, 10)

	_, release1, err := b.Decode(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer release1()
	firstReserved := budgetCurrent(b)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	admitted := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, release, err := b.Decode(ctx, path)
		if err != nil {
			return
		}
		close(admitted)
		release()
	}()
	if got := budgetCurrent(b); got != firstReserved {
		t.Fatalf("current before release = %d, want %d (waiter not admitted)", got, firstReserved)
	}
	release1()
	select {
	case <-admitted:
	case <-time.After(2 * time.Second):
		t.Fatal("waiting Decode was not admitted after release")
	}
	wg.Wait()
	if got := budgetCurrent(b); got != 0 {
		t.Fatalf("current after all releases = %d, want 0", got)
	}
}
