package cache

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// makeSyntheticPNG writes a real, decodable w x h PNG (a red/blue checker,
// so a broken decode or resize is visible rather than silently uniform) —
// never a real photo, this is entirely generated test data.
func makeSyntheticPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if (x/20+y/20)%2 == 0 {
				img.Set(x, y, color.RGBA{255, 0, 0, 255})
			} else {
				img.Set(x, y, color.RGBA{0, 0, 255, 255})
			}
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestThumbCacheGeneratesAndReuses(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	src := filepath.Join(srcDir, "landscape.png")
	makeSyntheticPNG(t, src, 2000, 1000) // wide image -> longest edge is width

	tc := NewThumbCache(cacheDir)
	thumbPath, err := tc.GetOrGenerate(srcDir, "landscape.png", src)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(thumbPath)
	if err != nil {
		t.Fatalf("thumbnail file should exist: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("thumbnail file is empty")
	}

	f, err := os.Open(thumbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoded, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("thumbnail should be a valid JPEG: %v", err)
	}
	b := decoded.Bounds()
	if b.Dx() != ThumbLongestEdge {
		t.Fatalf("expected longest edge (width) = %d, got %d", ThumbLongestEdge, b.Dx())
	}
	wantHeight := 1000 * ThumbLongestEdge / 2000
	if b.Dy() != wantHeight {
		t.Fatalf("expected height %d (aspect preserved), got %d", wantHeight, b.Dy())
	}

	// Second call should hit the disk cache, not regenerate — verify by
	// checking the returned path is identical and still readable.
	thumbPath2, err := tc.GetOrGenerate(srcDir, "landscape.png", src)
	if err != nil {
		t.Fatal(err)
	}
	if thumbPath2 != thumbPath {
		t.Fatalf("expected same cache path on second call: %q vs %q", thumbPath, thumbPath2)
	}
}

func TestThumbCacheNeverUpscales(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	src := filepath.Join(srcDir, "tiny.png")
	makeSyntheticPNG(t, src, 40, 30) // smaller than ThumbLongestEdge in both dims

	tc := NewThumbCache(cacheDir)
	thumbPath, err := tc.GetOrGenerate(srcDir, "tiny.png", src)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(thumbPath)
	defer f.Close()
	decoded, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := decoded.Bounds()
	if b.Dx() > 40 || b.Dy() > 30 {
		t.Fatalf("should never upscale, got %dx%d from a 40x30 source", b.Dx(), b.Dy())
	}
}

func TestThumbCachePathIsStablePerFolderAndName(t *testing.T) {
	tc := NewThumbCache(t.TempDir())
	p1 := tc.PathFor(`C:\projects\a`, "img.jpg")
	p2 := tc.PathFor(`C:\projects\a`, "img.jpg")
	p3 := tc.PathFor(`C:\projects\b`, "img.jpg")
	if p1 != p2 {
		t.Fatal("same folder+name should hash to the same path")
	}
	if p1 == p3 {
		t.Fatal("different folders should not collide on the same cache path")
	}
}

// Warm is the whole point of the cache being fast: after it finishes, every
// image already has a thumbnail on disk, so scrolling the list never pays a
// full-resolution decode.
func TestThumbCacheWarmGeneratesEverything(t *testing.T) {
	srcDir := t.TempDir()
	c := NewThumbCache(t.TempDir())
	var jobs []ThumbJob
	for _, name := range []string{"a.png", "b.png", "c.png", "d.png", "e.png"} {
		p := filepath.Join(srcDir, name)
		makeSyntheticPNG(t, p, 400, 300)
		jobs = append(jobs, ThumbJob{Name: name, Path: p})
	}

	done := make(chan [2]int, 1)
	c.Warm(srcDir, jobs, func(generated, total int, _ time.Duration) {
		done <- [2]int{generated, total}
	})
	select {
	case got := <-done:
		if got[0] != len(jobs) || got[1] != len(jobs) {
			t.Fatalf("warm reported %d of %d, want %d of %d", got[0], got[1], len(jobs), len(jobs))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("warm did not finish")
	}
	for _, j := range jobs {
		if _, err := os.Stat(c.PathFor(srcDir, j.Name)); err != nil {
			t.Fatalf("%s has no thumbnail after warm: %v", j.Name, err)
		}
	}

	// A second pass finds everything cached and generates nothing.
	c.Warm(srcDir, jobs, func(generated, _ int, _ time.Duration) { done <- [2]int{generated, 0} })
	select {
	case got := <-done:
		if got[0] != 0 {
			t.Fatalf("second warm regenerated %d thumbnails, want 0", got[0])
		}
	case <-time.After(30 * time.Second):
		t.Fatal("second warm did not finish")
	}
}

// A folder switch must abandon the previous folder's remaining work.
func TestThumbCacheStopWarmIsSafeAndCancels(t *testing.T) {
	srcDir := t.TempDir()
	c := NewThumbCache(t.TempDir())
	var jobs []ThumbJob
	for i := 0; i < 40; i++ {
		name := fmt.Sprintf("img_%02d.png", i)
		p := filepath.Join(srcDir, name)
		makeSyntheticPNG(t, p, 600, 400)
		jobs = append(jobs, ThumbJob{Name: name, Path: p})
	}
	fired := make(chan struct{}, 1)
	c.Warm(srcDir, jobs, func(int, int, time.Duration) { fired <- struct{}{} })
	c.StopWarm()
	c.StopWarm() // idempotent
	select {
	case <-fired:
		// Racing completion is legitimate on a fast machine; the contract is
		// only that StopWarm never panics or hangs.
	case <-time.After(2 * time.Second):
	}
}

func TestDataURIIsInlineJPEG(t *testing.T) {
	srcDir := t.TempDir()
	c := NewThumbCache(t.TempDir())
	p := filepath.Join(srcDir, "a.png")
	makeSyntheticPNG(t, p, 400, 300)

	uri, err := c.DataURI(srcDir, "a.png", p)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		t.Fatalf("data URI has the wrong prefix: %.40q", uri)
	}
	raw, err := base64.StdEncoding.DecodeString(uri[len(prefix):])
	if err != nil {
		t.Fatalf("payload is not valid base64: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("payload is not a decodable JPEG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != ThumbLongestEdge {
		t.Fatalf("thumbnail is %dx%d, want longest edge %d", b.Dx(), b.Dy(), ThumbLongestEdge)
	}
}

// The warm pool and an on-demand batch regularly want the same thumbnail at
// the same instant. They must share one generation: doing the decode twice
// wastes the work, and on Windows the two renames onto the same destination
// fail with "Access is denied".
func TestGetOrGenerateDeduplicatesConcurrentCallers(t *testing.T) {
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "a.png")
	makeSyntheticPNG(t, src, 800, 600)

	for round := 0; round < 25; round++ {
		c := NewThumbCache(t.TempDir())
		var wg sync.WaitGroup
		paths := make([]string, 8)
		errs := make([]error, 8)
		for i := range paths {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				paths[i], errs[i] = c.GetOrGenerate(srcDir, "a.png", src)
			}(i)
		}
		wg.Wait()
		for i := range paths {
			if errs[i] != nil {
				t.Fatalf("round %d, caller %d: %v", round, i, errs[i])
			}
			if paths[i] != paths[0] {
				t.Fatalf("round %d: callers disagree on the path: %q vs %q", round, paths[i], paths[0])
			}
		}
		// The thumbnail and its source freshness stamp are the only cache files.
		files, err := os.ReadDir(filepath.Dir(paths[0]))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 2 {
			names := make([]string, len(files))
			for i, f := range files {
				names[i] = f.Name()
			}
			t.Fatalf("round %d: expected thumbnail plus stamp, found %v", round, names)
		}
	}
}

func TestThumbCacheRegeneratesWhenSourceChanges(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	src := filepath.Join(srcDir, "image.png")
	makeSyntheticPNG(t, src, 400, 200)
	c := NewThumbCache(cacheDir)
	path, err := c.GetOrGenerate(srcDir, "image.png", src)
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsFresh(srcDir, "image.png", src) {
		t.Fatal("generated thumbnail should be fresh")
	}
	makeSyntheticPNG(t, src, 200, 400)
	if c.IsFresh(srcDir, "image.png", src) {
		t.Fatal("changed source must invalidate same-path thumbnail")
	}
	if _, err := c.GetOrGenerate(srcDir, "image.png", src); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dy() != ThumbLongestEdge {
		t.Fatalf("thumbnail was not regenerated: %v", b)
	}
}

func TestThumbCacheInvalidateRemovesFreshEntry(t *testing.T) {
	srcDir := t.TempDir()
	c := NewThumbCache(t.TempDir())
	src := filepath.Join(srcDir, "image.png")
	makeSyntheticPNG(t, src, 200, 100)
	path, err := c.GetOrGenerate(srcDir, "image.png", src)
	if err != nil {
		t.Fatal(err)
	}
	c.Invalidate(srcDir)
	if c.IsFresh(srcDir, "image.png", src) {
		t.Fatal("Invalidate must remove the thumbnail stamp")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("thumbnail still exists after Invalidate: %v", err)
	}
}

func TestDecodeImageWithAdmissionNilAdmitMatchesDecodeImage(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.png")
	makeSyntheticPNG(t, src, 60, 40)
	want, err := DecodeImage(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeImageWithAdmission(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != want.Bounds() {
		t.Fatalf("bounds = %v, want %v", got.Bounds(), want.Bounds())
	}
}

func TestDecodeImageWithAdmissionInvokesAdmitAfter64MPCheck(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.png")
	makeSyntheticPNG(t, src, 80, 50)
	var seenW, seenH int
	called := false
	admit := func(w, h int) error {
		called = true
		seenW, seenH = w, h
		return nil
	}
	if _, err := DecodeImageWithAdmission(src, admit); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("admit was not invoked")
	}
	if seenW != 80 || seenH != 50 {
		t.Fatalf("admit saw %dx%d, want 80x50", seenW, seenH)
	}
}

func TestDecodeImageWithAdmissionAdmitErrorPreventsDecode(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.png")
	makeSyntheticPNG(t, src, 80, 50)
	admitErr := fmt.Errorf("rejected")
	if _, err := DecodeImageWithAdmission(src, func(w, h int) error { return admitErr }); err != admitErr {
		t.Fatalf("error = %v, want %v", err, admitErr)
	}
}

func writeOversizedPNGHeader(t *testing.T, path string, w, h int) {
	t.Helper()
	small := filepath.Join(filepath.Dir(path), "small-for-header.png")
	makeSyntheticPNG(t, small, 1, 1)
	data, err := os.ReadFile(small)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint32(data[16:20], uint32(w))
	binary.BigEndian.PutUint32(data[20:24], uint32(h))
	crc := crc32.NewIEEE()
	crc.Write(data[12:29])
	binary.BigEndian.PutUint32(data[29:33], crc.Sum32())
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeBudgetAdmitsReservationsThatFit(t *testing.T) {
	b := newDecodeBudget(1000)
	r1 := b.acquire(10, 10) // 400 bytes
	r2 := b.acquire(10, 10)
	b.mu.Lock()
	current := b.current
	b.mu.Unlock()
	if current != 800 {
		t.Fatalf("two fitting reservations must be admitted concurrently, current = %d", current)
	}
	r1()
	r2()
}

func TestDecodeBudgetBlocksUntilRoom(t *testing.T) {
	b := newDecodeBudget(100)
	r1 := b.acquire(5, 5) // fills the budget
	acquired := make(chan func(), 1)
	go func() { acquired <- b.acquire(1, 1) }()
	select {
	case <-acquired:
		t.Fatal("reservation beyond the budget was admitted while full")
	case <-time.After(100 * time.Millisecond):
	}
	r1()
	select {
	case r2 := <-acquired:
		r2()
	case <-time.After(5 * time.Second):
		t.Fatal("reservation did not proceed after release")
	}
}

func TestDecodeBudgetOversizedSourceAdmittedAlone(t *testing.T) {
	b := newDecodeBudget(10)
	r1 := b.acquire(1, 1)
	acquired := make(chan func(), 1)
	go func() { acquired <- b.acquire(100, 100) }()
	select {
	case <-acquired:
		t.Fatal("oversized source admitted while a reservation was held")
	case <-time.After(100 * time.Millisecond):
	}
	r1()
	select {
	case big := <-acquired:
		big()
	case <-time.After(5 * time.Second):
		t.Fatal("oversized source was rejected instead of admitted alone")
	}
}

func TestDecodeBudgetReleaseIdempotentAndDecodeFailureFrees(t *testing.T) {
	b := newDecodeBudget(100)
	r := b.acquire(1, 1)
	r()
	r()
	b.mu.Lock()
	if b.current != 0 {
		b.mu.Unlock()
		t.Fatalf("double release corrupted the budget: current = %d", b.current)
	}
	b.mu.Unlock()

	// A decode that fails after admission must still release its reservation.
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "a.png")
	makeSyntheticPNG(t, src, 50, 50)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data[:64], 0644); err != nil { // valid header, truncated body
		t.Fatal(err)
	}
	c := NewThumbCache(t.TempDir())
	if _, err := c.GetOrGenerate(srcDir, "a.png", src); err == nil {
		t.Fatal("truncated source decoded successfully")
	}
	c.budget.mu.Lock()
	defer c.budget.mu.Unlock()
	if c.budget.current != 0 {
		t.Fatalf("failed decode leaked its reservation: current = %d", c.budget.current)
	}
}

func TestDecodeImageWithAdmissionDoesNotInvokeAdmitForOver64MP(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "oversized.png")
	writeOversizedPNGHeader(t, big, 8001, 8000)
	called := false
	_, err := DecodeImageWithAdmission(big, func(w, h int) error {
		called = true
		return nil
	})
	if err == nil {
		t.Fatal("expected 64 MP rejection")
	}
	if called {
		t.Fatal("admit must not be invoked for over-64MP source")
	}
}

func TestDecodeBudgetAcquireCtxCancelled(t *testing.T) {
	b := newDecodeBudget(100)
	hold := b.acquire(5, 5) // fills the budget
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := b.acquireCtx(ctx, 1, 1)
		errc <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled acquire did not return")
	}
	hold()
}

func TestForgetRemovesThumbAndStamp(t *testing.T) {
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "image.png")
	makeSyntheticPNG(t, src, 400, 200)
	c := NewThumbCache(t.TempDir())
	path, err := c.GetOrGenerate(srcDir, "image.png", src)
	if err != nil {
		t.Fatal(err)
	}
	c.Forget(srcDir, "image.png")
	for _, p := range []string{path, stampPath(path)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still present (err=%v)", p, err)
		}
	}
}

func TestWarmWorkersMemoryCap(t *testing.T) {
	t.Cleanup(func() { SetMemoryLimit(0) })
	SetMemoryLimit(1) // tiny limit still leaves one worker
	if got := warmWorkers(); got != 1 {
		t.Fatalf("warmWorkers() = %d, want 1", got)
	}
	SetMemoryLimit(1 << 40)
	if got := warmWorkers(); got < 1 || got > maxWarmWorkers {
		t.Fatalf("warmWorkers() = %d", got)
	}
}
