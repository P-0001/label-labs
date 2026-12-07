package cache

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	"golang.org/x/image/tiff"
	"golang.org/x/image/webp"

	"labellabs-backend/internal/parallel"
)

const (
	ThumbLongestEdge       = 160 // 4x the 38px display size — HiDPI + headroom for a larger grid view later
	ThumbJPEGQuality       = 70
	maxWarmWorkers         = 4 // background warm-up: each worker holds a decoded frame, so this is a memory bound
	maxDecodePixels  int64 = 64_000_000
	// thumbDecodeBudgetBytes bounds the decoded source pixels held across every
	// thumbnail generation path — on-demand batch, single thumb and warm pool
	// all draw from it.
	thumbDecodeBudgetBytes int64 = 384 * 1024 * 1024
)

// decodeBudget bounds concurrent decoded-image memory: acquire reserves before
// any pixels are decoded and returns an idempotent release func.
type decodeBudget struct {
	budget  int64
	mu      sync.Mutex
	cond    *sync.Cond
	current int64
}

func newDecodeBudget(budget int64) *decodeBudget {
	b := &decodeBudget{budget: budget}
	b.cond = sync.NewCond(&b.mu)
	return b
}

// acquire reserves w*h RGBA pixels and waits as long as it takes. A source
// bigger than the whole budget is admitted alone once nothing else is held,
// never rejected — the 64 MP cap in DecodeImageWithAdmission is the hard limit.
func (b *decodeBudget) acquire(w, h int) func() {
	release, _ := b.acquireCtx(context.Background(), w, h)
	return release
}

// acquireCtx is acquire that gives up with ctx's error when ctx is cancelled
// while waiting, so a stopped warm-up does not sit in the queue.
func (b *decodeBudget) acquireCtx(ctx context.Context, w, h int) (func(), error) {
	reservation := 4 * int64(w) * int64(h)
	stop := context.AfterFunc(ctx, func() {
		b.mu.Lock()
		b.cond.Broadcast()
		b.mu.Unlock()
	})
	defer stop()
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if reservation > b.budget {
			if b.current == 0 {
				break
			}
		} else if b.current+reservation <= b.budget {
			break
		}
		b.cond.Wait()
	}
	b.current += reservation
	var released bool
	return func() {
		b.mu.Lock()
		if !released {
			released = true
			b.current -= reservation
			b.cond.Broadcast()
		}
		b.mu.Unlock()
	}, nil
}

var errStaleThumbnailGeneration = errors.New("thumbnail cache generation changed")

// warmFrameBytes is the worst-case decoded frame a warm-up worker holds.
const warmFrameBytes = 96 << 20

var memoryLimit atomic.Int64

// SetMemoryLimit tells the warm-up pool about the user's memory limit in
// bytes (0 = none) so it keeps at most limit/(2*96 MiB) workers, minimum 1.
func SetMemoryLimit(bytes int64) {
	memoryLimit.Store(max(bytes, 0))
}

// warmWorkers is deliberately narrower than parallel.Workers(). Background
// priority stops the warm-up competing for CPU and disk, but it cannot bound
// memory: every worker holds one fully decoded frame, and a 24 MP photo is
// ~96 MB as RGBA. Concurrency here is a memory ceiling first and a throughput
// knob second.
func warmWorkers() int {
	n := parallel.Workers() / 2
	if limit := memoryLimit.Load(); limit > 0 {
		n = min(n, int(max(limit/(2*warmFrameBytes), 1)))
	}
	if n < 1 {
		n = 1
	}
	if n > maxWarmWorkers {
		n = maxWarmWorkers
	}
	return n
}

// ThumbCache generates and disk-caches thumbnails at
// <cacheDir>/thumbs/<folderhash>/<namehash>.jpg, matching §3.2's layout.
type ThumbCache struct {
	baseDir string

	mu         sync.Mutex
	cancelWarm context.CancelFunc
	warmDone   chan struct{}
	epoch      uint64
	warmMu     sync.Mutex

	flightMu sync.Mutex
	flights  map[string]*flight

	budget *decodeBudget
}

// flight is one in-progress generation, shared by everyone who asked for the
// same thumbnail while it was running.
type flight struct {
	done chan struct{}
	path string
	err  error
}

// NewThumbCache returns a thumbnail cache rooted at baseDir.
func NewThumbCache(baseDir string) *ThumbCache {
	return &ThumbCache{baseDir: baseDir, budget: newDecodeBudget(thumbDecodeBudgetBytes)}
}

// ThumbJob names one image to thumbnail: the name the app knows it by, and
// the absolute path to read the pixels from.
type ThumbJob struct{ Name, Path string }

// Warm generates every missing thumbnail for a folder on a bounded background
// pool. Without it the first scroll through a cold folder pays a
// full-resolution decode per row, serialized behind the browser's per-origin
// connection limit. Any previous run is cancelled first — after a folder
// switch its remaining work is for images nobody is looking at.
//
// Workers run at Windows background priority (see runAsBackground), so this
// stays invisible while the user is labeling images and only uses the machine when
// nothing else wants it.
func (c *ThumbCache) Warm(folderPath string, jobs []ThumbJob, onDone func(generated, total int, took time.Duration)) {
	c.warmMu.Lock()
	defer c.warmMu.Unlock()
	c.stopWarm()
	if len(jobs) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.mu.Lock()
	c.cancelWarm, c.warmDone = cancel, done
	c.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		start := time.Now()
		var generated atomic.Int64
		ch := make(chan ThumbJob)
		var wg sync.WaitGroup
		for i := 0; i < warmWorkers(); i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				runAsBackground(func() {
					for j := range ch {
						if ctx.Err() != nil {
							return
						}
						if c.IsFresh(folderPath, j.Name, j.Path) {
							continue
						}
						if _, err := c.getOrGenerate(ctx, folderPath, j.Name, j.Path); err == nil {
							generated.Add(1)
						}
					}
				})
			}()
		}
	feed:
		for _, j := range jobs {
			select {
			case ch <- j:
			case <-ctx.Done():
				break feed
			}
		}
		close(ch)
		wg.Wait()
		if ctx.Err() == nil && onDone != nil {
			onDone(int(generated.Load()), len(jobs), time.Since(start))
		}
	}()
}

// StopWarm cancels an in-flight warm-up and waits for its workers to stop
// touching the cache directory. Waiting matters: a folder switch starts a new
// pool immediately, and shutdown deletes the directory the old one is still
// writing into. Safe to call when none is running.
func (c *ThumbCache) StopWarm() {
	c.warmMu.Lock()
	defer c.warmMu.Unlock()
	c.stopWarm()
}

func (c *ThumbCache) stopWarm() {
	c.mu.Lock()
	cancel, done := c.cancelWarm, c.warmDone
	c.cancelWarm, c.warmDone = nil, nil
	c.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// DataURI returns one thumbnail inline, generating it on a miss. The batch
// endpoint uses this so a chunk of list rows costs one HTTP round-trip
// instead of one per row.
func (c *ThumbCache) DataURI(folderPath, name, srcPath string) (string, error) {
	p, err := c.GetOrGenerate(folderPath, name, srcPath)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b), nil
}

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// PathFor returns the on-disk cache path for one image, without generating it.
func (c *ThumbCache) PathFor(folderPath, imageName string) string {
	folderHash := hashHex(folderPath)[:16]
	nameHash := hashHex(imageName)[:16]
	return c.thumbPath(folderHash, nameHash+".jpg")
}

func (c *ThumbCache) thumbPath(parts ...string) string {
	return filepath.Join(append([]string{c.baseDir, "thumbs"}, parts...)...)
}

type sourceStamp struct {
	Size       int64
	ModifiedNs int64
	Epoch      uint64
}

func getSourceStamp(path string) (sourceStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return sourceStamp{}, err
	}
	return sourceStamp{Size: info.Size(), ModifiedNs: info.ModTime().UnixNano()}, nil
}

func stampPath(thumbPath string) string { return thumbPath + ".stamp" }

func readStamp(path string) (sourceStamp, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return sourceStamp{}, err
	}
	var stamp sourceStamp
	count, err := fmt.Sscanf(string(data), "%d:%d:%d", &stamp.Size, &stamp.ModifiedNs, &stamp.Epoch)
	if err != nil {
		count, err = fmt.Sscanf(string(data), "%d:%d", &stamp.Size, &stamp.ModifiedNs)
	}
	if err != nil || (count != 2 && count != 3) {
		return sourceStamp{}, err
	}
	return stamp, nil
}

// IsFresh reports whether the cached thumbnail matches the current source file and cache epoch.
func (c *ThumbCache) IsFresh(folderPath, imageName, srcPath string) bool {
	stamp, err := getSourceStamp(srcPath)
	if err != nil {
		return false
	}
	dst := c.PathFor(folderPath, imageName)
	cached, err := readStamp(stampPath(dst))
	c.mu.Lock()
	epoch := c.epoch
	c.mu.Unlock()
	stamp.Epoch = epoch
	if err != nil || cached != stamp {
		return false
	}
	c.mu.Lock()
	stillCurrent := c.epoch == epoch
	c.mu.Unlock()
	if !stillCurrent {
		return false
	}
	_, err = os.Stat(dst)
	return err == nil
}

// Invalidate drops one folder's thumbnails and advances the worker epoch.
// StopWarm is serialized with Warm so no obsolete worker can republish.
func (c *ThumbCache) Invalidate(folderPath string) {
	c.StopWarm()
	c.flightMu.Lock()
	c.mu.Lock()
	c.epoch++
	c.mu.Unlock()
	_ = os.RemoveAll(c.thumbPath(hashHex(folderPath)[:16]))
	c.flightMu.Unlock()
}

// Forget drops one image's thumbnail and stamp, e.g. after the image is deleted.
func (c *ThumbCache) Forget(folderPath, imageName string) {
	dst := c.PathFor(folderPath, imageName)
	_ = os.Remove(dst)
	_ = os.Remove(stampPath(dst))
}

// Flush drops all thumbnails and invalidates in-flight generations.
func (c *ThumbCache) Flush() {
	c.StopWarm()
	c.flightMu.Lock()
	c.mu.Lock()
	c.epoch++
	c.mu.Unlock()
	_ = os.RemoveAll(c.thumbPath())
	c.flightMu.Unlock()
}

// GetOrGenerate returns the cached thumbnail path, generating it first on a
// miss. Generation happens synchronously — the caller (an HTTP handler) is
// blocking on this row being visible right now, so there's nothing to gain
// by deferring it.
//
// Concurrent callers asking for the same thumbnail share one generation. The
// background warm-up and an on-demand /thumbs batch routinely reach the same
// image at the same instant; without this they each pay the full-resolution
// decode and then race to rename onto the same path, which Windows rejects
// with "Access is denied".
func (c *ThumbCache) GetOrGenerate(folderPath, imageName, srcPath string) (string, error) {
	return c.getOrGenerate(context.Background(), folderPath, imageName, srcPath)
}

// getOrGenerate is GetOrGenerate whose wait for decode budget ends with ctx.
func (c *ThumbCache) getOrGenerate(ctx context.Context, folderPath, imageName, srcPath string) (string, error) {
	dst := c.PathFor(folderPath, imageName)
	if c.IsFresh(folderPath, imageName, srcPath) {
		return dst, nil
	}

	c.flightMu.Lock()
	if c.flights == nil {
		c.flights = map[string]*flight{}
	}
	if fl, ok := c.flights[dst]; ok {
		c.flightMu.Unlock()
		<-fl.done
		if fl.err != nil {
			// A flight cancelled with its owner's context says nothing about ours.
			if errors.Is(fl.err, errStaleThumbnailGeneration) ||
				(ctx.Err() == nil && (errors.Is(fl.err, context.Canceled) || errors.Is(fl.err, context.DeadlineExceeded))) {
				return c.getOrGenerate(ctx, folderPath, imageName, srcPath)
			}
			return fl.path, fl.err
		}
		if c.IsFresh(folderPath, imageName, srcPath) {
			return fl.path, nil
		}
		return c.getOrGenerate(ctx, folderPath, imageName, srcPath)
	}
	c.mu.Lock()
	epoch := c.epoch
	c.mu.Unlock()
	fl := &flight{done: make(chan struct{})}
	c.flights[dst] = fl
	c.flightMu.Unlock()

	fl.path, fl.err = c.generate(ctx, dst, srcPath, epoch)

	c.flightMu.Lock()
	delete(c.flights, dst)
	c.flightMu.Unlock()
	close(fl.done)
	return fl.path, fl.err
}

func (c *ThumbCache) generate(ctx context.Context, dst, srcPath string, epoch uint64) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return "", err
	}
	stamp, err := getSourceStamp(srcPath)
	if err != nil {
		return "", err
	}
	stamp.Epoch = epoch
	var release func()
	admit := func(w, h int) error {
		var err error
		release, err = c.budget.acquireCtx(ctx, w, h)
		return err
	}
	img, err := DecodeImageWithAdmission(srcPath, admit)
	if err != nil {
		if release != nil {
			release()
		}
		return "", err
	}
	thumb := resizeToLongestEdge(img, ThumbLongestEdge)
	release() // the source frame is dead after the scale; encoding holds only the thumbnail
	// A unique temp name per attempt, not "<dst>.tmp": the warm-up pool and a
	// /thumbs batch can ask for the same image at the same moment, and a
	// shared temp path means one of them renames the file out from under the
	// other and fails.
	tmp, err := encodeThumbnail(dst, thumb)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	latestStamp, err := getSourceStamp(srcPath)
	if err != nil {
		return "", err
	}
	if latestStamp.Size != stamp.Size || latestStamp.ModifiedNs != stamp.ModifiedNs {
		return "", errors.New("source changed during thumbnail generation")
	}
	c.flightMu.Lock()
	c.mu.Lock()
	currentEpoch := c.epoch
	c.mu.Unlock()
	if currentEpoch != epoch {
		c.flightMu.Unlock()
		return "", errStaleThumbnailGeneration
	}
	if err := os.Rename(tmp, dst); err != nil {
		c.flightMu.Unlock()
		return "", err
	}
	stampTmpName, err := writeThumbnailStamp(dst, stamp)
	if err != nil {
		c.flightMu.Unlock()
		return "", err
	}
	defer os.Remove(stampTmpName)
	if err := os.Rename(stampTmpName, stampPath(dst)); err != nil {
		c.flightMu.Unlock()
		return "", err
	}
	c.flightMu.Unlock()
	return dst, nil
}

func encodeThumbnail(dst string, thumb image.Image) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	if err := jpeg.Encode(f, thumb, &jpeg.Options{Quality: ThumbJPEGQuality}); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("close thumbnail temp file: %w", err)
	}
	return tmp, nil
}

func writeThumbnailStamp(dst string, stamp sourceStamp) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".stamp.*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, writeErr := fmt.Fprintf(f, "%d:%d:%d", stamp.Size, stamp.ModifiedNs, stamp.Epoch)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("write thumbnail stamp: %w", errors.Join(writeErr, closeErr))
	}
	return tmp, nil
}

// ErrImageTooLarge is returned before decoding an image over the pixel cap.
var ErrImageTooLarge = errors.New("image dimensions exceed 64 megapixels")

// DecodeImage decodes the image at path, rejecting images over the pixel cap.
func DecodeImage(path string) (image.Image, error) {
	return DecodeImageWithAdmission(path, nil)
}

// DecodeImageWithAdmission is DecodeImage with an admit hook called with the
// image dimensions before any pixels are decoded.
func DecodeImageWithAdmission(path string, admit func(width, height int) error) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	config, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	if config.Width <= 0 || config.Height <= 0 {
		return nil, fmt.Errorf("invalid image dimensions: %dx%d", config.Width, config.Height)
	}
	if int64(config.Width) > maxDecodePixels/int64(config.Height) {
		return nil, fmt.Errorf("%w: %dx%d", ErrImageTooLarge, config.Width, config.Height)
	}
	if admit != nil {
		if err := admit(config.Width, config.Height); err != nil {
			return nil, err
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return decodeByExt(f, strings.ToLower(filepath.Ext(path)))
}

func decodeByExt(r io.Reader, ext string) (image.Image, error) {
	switch ext {
	case ".jpg", ".jpeg":
		return jpeg.Decode(r)
	case ".png":
		return png.Decode(r)
	case ".gif":
		return gif.Decode(r)
	case ".bmp":
		return bmp.Decode(r)
	case ".webp":
		return webp.Decode(r)
	case ".tif", ".tiff":
		return tiff.Decode(r)
	default:
		img, _, err := image.Decode(r) // last resort: format sniffing
		return img, err
	}
}

// resizeToLongestEdge scales img so its longer side is exactly n pixels,
// preserving aspect ratio. ponytail: a single draw.CatmullRom pass, not the
// plan's two-pass box-filter-then-CatmullRom — correct and simple; upgrade
// to the two-pass version only if thumbnailing very large (>20MP) sources
// measurably shows up in profiling.
func resizeToLongestEdge(img image.Image, n int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	var nw, nh int
	if w >= h {
		nw = n
		nh = max(1, h*n/w)
	} else {
		nh = n
		nw = max(1, w*n/h)
	}
	if nw >= w && nh >= h {
		return img // never upscale
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}
