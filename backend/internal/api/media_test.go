package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"labellabs-backend/internal/cache"
)

// writeSyntheticJPEG writes a real, decodable JPEG whose bytes actually match
// the .jpg extension — /thumb decodes by extension, so content and extension
// must agree, same as any real photo the app would ever see.
func writeSyntheticJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 128, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
}

// newMediaTestServer is like newTestServer but writes real, decodable
// synthetic JPEGs — /thumb needs an actually-valid image to decode.
func newMediaTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv := New("test-token", t.TempDir(), t.TempDir())
	t.Cleanup(srv.CloseFolder)
	imgDir := t.TempDir()
	writeSyntheticJPEG(t, filepath.Join(imgDir, "a.jpg"), 400, 300)
	writeSyntheticJPEG(t, filepath.Join(imgDir, "b.jpg"), 400, 300)
	return srv, imgDir
}

// imageCacheKey returns the LRU key the server uses for name: the
// symlink-resolved path, which differs from t.TempDir() on macOS, where /var
// links to /private/var.
func imageCacheKey(t *testing.T, dir, name string) string {
	t.Helper()
	key, err := resolveImagePath(dir, name)
	if err != nil {
		t.Fatalf("resolve %s: %v", name, err)
	}
	return key
}

func rawGet(srv *Server, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestHTTPImgServesBytes(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	rec := rawGet(srv, "/img/a.jpg")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	want, _ := os.ReadFile(filepath.Join(imgDir, "a.jpg"))
	if rec.Body.Len() != len(want) {
		t.Fatalf("expected %d bytes, got %d", len(want), rec.Body.Len())
	}
}

func TestHTTPImgSupportsRange(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	req := httptest.NewRequest(http.MethodGet, "/img/a.jpg", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Range", "bytes=0-99")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", rec.Code)
	}
	if rec.Body.Len() != 100 {
		t.Fatalf("expected 100 bytes for range 0-99, got %d", rec.Body.Len())
	}
}

func TestHTTPImgRejectsTraversal(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	rec := rawGet(srv, "/img/..%2f..%2fetc%2fpasswd")
	if rec.Code == http.StatusOK {
		t.Fatal("path traversal in /img should be rejected")
	}
}

func TestHTTPThumbGeneratesJPEG(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	rec := rawGet(srv, "/thumb/a.jpg")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("expected image/jpeg content-type, got %q", ct)
	}
	// A 400x300 source thumbnailed to a 160px longest edge should be much
	// smaller than the source PNG.
	srcInfo, _ := os.Stat(filepath.Join(imgDir, "a.jpg"))
	if int64(rec.Body.Len()) >= srcInfo.Size() {
		t.Fatalf("thumbnail (%d bytes) should be smaller than source (%d bytes)", rec.Body.Len(), srcInfo.Size())
	}
}

func TestHTTPPrefetchWarmsCacheWindow(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	rec := doJSON(t, srv, http.MethodPost, "/prefetch", map[string]int{"index": 0})
	if rec.Code != http.StatusOK {
		t.Fatalf("prefetch failed: %d %s", rec.Code, rec.Body.String())
	}
	// Prefetch launches goroutines; give them a moment, then confirm both
	// images in this 2-image folder ended up in the LRU.
	aKey, bKey := imageCacheKey(t, imgDir, "a.jpg"), imageCacheKey(t, imgDir, "b.jpg")
	waitFor(t, func() bool {
		_, aOK := srv.imageLRU.Get(aKey)
		_, bOK := srv.imageLRU.Get(bKey)
		return aOK && bOK
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatal("condition not met in time")
	}
}

// The batch endpoint is what the image list actually uses: one round-trip per
// rendered chunk, inline data URIs, and unreadable or unsafe names omitted
// rather than failing the whole chunk.
func TestHTTPThumbBatch(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	rec := doJSON(t, srv, http.MethodPost, "/thumbs", map[string]any{
		"names": []string{"a.jpg", "b.jpg", "missing.jpg", "../escape.jpg"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch failed: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON[struct {
		Thumbs map[string]string `json:"thumbs"`
	}](t, rec)
	if len(body.Thumbs) != 2 {
		t.Fatalf("got %d thumbnails, want 2 (a.jpg and b.jpg only): %v", len(body.Thumbs), keysOf(body.Thumbs))
	}
	for _, name := range []string{"a.jpg", "b.jpg"} {
		uri := body.Thumbs[name]
		const prefix = "data:image/jpeg;base64,"
		if !strings.HasPrefix(uri, prefix) {
			t.Fatalf("%s: bad data URI %.40q", name, uri)
		}
		raw, err := base64.StdEncoding.DecodeString(uri[len(prefix):])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := jpeg.Decode(bytes.NewReader(raw)); err != nil {
			t.Fatalf("%s: payload is not a JPEG: %v", name, err)
		}
	}

	// Oversized requests are truncated, never rejected — the client would
	// otherwise lose a whole chunk of rows to a size it cannot predict.
	names := make([]string, maxThumbBatch+50)
	for i := range names {
		names[i] = "a.jpg"
	}
	if rec := doJSON(t, srv, http.MethodPost, "/thumbs", map[string]any{"names": names}); rec.Code != http.StatusOK {
		t.Fatalf("oversized batch returned %d, want 200", rec.Code)
	}
}

func TestTypedMediaMIMEParity(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	got, err := srv.Image(context.Background(), "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	rec := rawGet(srv, "/img/a.jpg")
	if !bytes.Equal(got.Data, rec.Body.Bytes()) || got.MIME != rec.Header().Get("Content-Type") {
		t.Fatalf("typed %q %q differs from HTTP %q %q", got.Data, got.MIME, rec.Body.Bytes(), rec.Header().Get("Content-Type"))
	}
}

func TestTypedMediaRejectsUnsafeAndWrongType(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "directory.jpg"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "..", "../a.jpg", `..\a.jpg`, "a/b.jpg", `a\b.jpg`, "notes.txt", "directory.jpg", "missing.jpg", "a.jpg:stream.jpg"} {
		t.Run(name, func(t *testing.T) {
			if _, err := srv.Image(context.Background(), name); err == nil {
				t.Fatal("image accepted unsafe or wrong-type name")
			}
			if _, err := srv.Thumbnail(context.Background(), name); err == nil {
				t.Fatal("thumbnail accepted unsafe or wrong-type name")
			}
		})
	}
	for _, path := range []string{"/img/a%2fb.jpg", "/img/a%5cb.jpg", "/thumb/%2e%2e%5ca.jpg", "/img/notes.txt", "/img/directory.jpg"} {
		if rec := rawGet(srv, path); rec.Code == http.StatusOK {
			t.Fatalf("HTTP accepted %s", path)
		}
	}
}

func TestMediaCanonicalSymlinkEscape(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	outside := filepath.Join(t.TempDir(), "outside.jpg")
	writeSyntheticJPEG(t, outside, 40, 30)
	if err := os.Symlink(outside, filepath.Join(dir, "escape.jpg")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Image(context.Background(), "escape.jpg"); err == nil {
		t.Fatal("canonical file escape was served")
	}
	if _, err := srv.Thumbnail(context.Background(), "escape.jpg"); err == nil {
		t.Fatal("canonical file escape was thumbnailed")
	}
	if rec := rawGet(srv, "/img/escape.jpg"); rec.Code == http.StatusOK {
		t.Fatal("HTTP served canonical file escape")
	}
}

func TestMediaWindowsCaseInsensitiveRoot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path case semantics")
	}
	srv, dir := newMediaTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), strings.ToUpper(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Image(context.Background(), "A.JPG"); err != nil {
		t.Fatalf("case-insensitive media lookup: %v", err)
	}
}

func TestTypedMediaCancellation(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := srv.Image(ctx, "a.jpg"); !errors.Is(err, context.Canceled) {
		t.Errorf("Image cancellation = %v", err)
	}
	if _, err := srv.Thumbnail(ctx, "a.jpg"); !errors.Is(err, context.Canceled) {
		t.Errorf("Thumbnail cancellation = %v", err)
	}
	if _, err := srv.Thumbnails(ctx, []string{"a.jpg"}); !errors.Is(err, context.Canceled) {
		t.Errorf("Thumbnails cancellation = %v", err)
	}
	if err := srv.Prefetch(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("Prefetch cancellation = %v", err)
	}
}

func TestTypedMediaOversizedStreamsAndHTTPRange(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	srv.imageLRU = cache.NewImageLRU(1, 1, 1)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	result, err := srv.Image(context.Background(), "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	if result.Data != nil || result.Body == nil || result.CacheControl != "no-cache" || result.MIME != "image/jpeg" {
		t.Fatalf("oversized image did not return streaming metadata: %#v", result)
	}
	got, err := io.ReadAll(result.Reader())
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(dir, "a.jpg"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("stream differs from source: %v", err)
	}
	if srv.imageLRU.Len() != 0 {
		t.Fatal("oversized image entered LRU")
	}
	req := httptest.NewRequest(http.MethodGet, "/img/a.jpg", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Range", "bytes=10-29")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), want[10:30]) || rec.Header().Get("Content-Length") != "20" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("oversized range: status %d headers %v", rec.Code, rec.Header())
	}
	if err := result.Close(); err != nil {
		t.Fatal(err)
	}
	if err := result.Close(); err != nil {
		t.Fatalf("close must be idempotent: %v", err)
	}
}

func TestTypedMediaStreamRetainsGenerationUntilClose(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	srv.imageLRU = cache.NewImageLRU(1, 1, 1)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	result, err := srv.Image(context.Background(), "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	next := t.TempDir()
	writeSyntheticJPEG(t, filepath.Join(next, "a.jpg"), 20, 10)
	done := make(chan error, 1)
	go func() {
		_, err := srv.OpenFolder(context.Background(), next)
		done <- err
	}()
	waitFor(t, func() bool {
		srv.folders.mu.Lock()
		defer srv.folders.mu.Unlock()
		return srv.folders.current == nil
	})
	select {
	case err := <-done:
		t.Fatalf("folder switch completed with stream lease held: %v", err)
	default:
	}
	if _, err := result.Reader().Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("retired generation stream read = %v", err)
	}
	if err := result.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("folder switch did not drain released media lease")
	}
	newResult, err := srv.Image(context.Background(), "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer newResult.Close()
	got, err := io.ReadAll(newResult.Reader())
	want, readErr := os.ReadFile(filepath.Join(next, "a.jpg"))
	if err != nil || readErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("new generation returned old data: %v %v", err, readErr)
	}
}

func TestTypedMediaCacheEncodedByteBounds(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	info, err := os.Stat(filepath.Join(dir, "a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	srv.imageLRU = cache.NewImageLRU(7, info.Size()+1, info.Size()+1)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jpg", "b.jpg"} {
		result, err := srv.Image(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(result.Data)) != info.Size() || result.Body != nil {
			t.Fatalf("small encoded image must be byte backed: %s", name)
		}
	}
	if srv.imageLRU.Len() != 1 {
		t.Fatalf("encoded byte ceiling did not evict: %d", srv.imageLRU.Len())
	}
	if _, ok := srv.imageLRU.Get(imageCacheKey(t, dir, "a.jpg")); ok {
		t.Fatal("least-recent encoded image was not evicted")
	}
}

func TestTypedMediaThumbnailBatchParityAndCap(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	names := make([]string, maxThumbBatch+1)
	for i := range names {
		names[i] = "a.jpg"
	}
	names[maxThumbBatch] = "b.jpg"
	names[1] = "missing.jpg"
	names[2] = "../escape.jpg"
	got, err := srv.Thumbnails(context.Background(), names)
	if err != nil || len(got) != 1 {
		t.Fatalf("bounded thumbnail map: %v %v", keysOf(got), err)
	}
	rec := doJSON(t, srv, http.MethodPost, "/thumbs", map[string]any{"names": names})
	body := decodeJSON[struct {
		Thumbs map[string]string `json:"thumbs"`
	}](t, rec)
	if len(body.Thumbs) != 1 || body.Thumbs["a.jpg"] != got["a.jpg"] {
		t.Fatal("typed and HTTP thumbnail batch shape differs")
	}
	result, err := srv.Thumbnail(context.Background(), "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(result.Data))
	if err != nil || img.Bounds().Dx() != 160 || img.Bounds().Dy() != 120 {
		t.Fatalf("thumbnail is not a 160x120 JPEG: %v", err)
	}
	if got["a.jpg"] != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(result.Data) {
		t.Fatal("single/batch thumbnail bytes differ")
	}
	single := rawGet(srv, "/thumb/a.jpg")
	if !bytes.Equal(single.Body.Bytes(), result.Data) || single.Header().Get("Cache-Control") != result.CacheControl {
		t.Fatal("single typed/HTTP thumbnail mismatch")
	}
}

func TestTypedMediaLiteralEncodedNameIsNotDecodedTwice(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	writeSyntheticJPEG(t, filepath.Join(dir, "literal%2fname.jpg"), 30, 20)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	result, err := srv.Image(context.Background(), "literal%2fname.jpg")
	if err != nil {
		t.Fatal(err)
	}
	rec := rawGet(srv, "/img/literal%252fname.jpg")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), result.Data) {
		t.Fatalf("literal encoded filename changed: %d", rec.Code)
	}
	if rec := rawGet(srv, "/img/literal%2fname.jpg"); rec.Code == http.StatusOK {
		t.Fatal("encoded separator was treated as a lexical filename")
	}
}

func TestTypedPrefetchWindowAndOversizedSkip(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	for _, name := range []string{"c.jpg", "d.jpg", "e.jpg", "f.jpg", "g.jpg", "h.jpg", "i.jpg", "j.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("small"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv.imageLRU = cache.NewImageLRU(20, 1000, 10)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if err := srv.Prefetch(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	srv.prefetchWG.Wait()
	for _, name := range []string{"c.jpg", "d.jpg", "e.jpg", "f.jpg", "g.jpg", "h.jpg"} {
		if _, ok := srv.imageLRU.Get(imageCacheKey(t, dir, name)); !ok {
			t.Fatalf("prefetch window did not warm %s", name)
		}
	}
	for _, name := range []string{"a.jpg", "b.jpg", "i.jpg", "j.jpg"} {
		if _, ok := srv.imageLRU.Get(imageCacheKey(t, dir, name)); ok {
			t.Fatalf("prefetch cached oversized or out-of-window %s", name)
		}
	}
	if err := srv.Prefetch(context.Background(), -1); err == nil {
		t.Fatal("out-of-range prefetch accepted")
	}
	if rec := doJSON(t, srv, http.MethodPost, "/prefetch", map[string]int{"index": -1}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("HTTP invalid-index compatibility: %d", rec.Code)
	}
}

func TestTypedPrefetchAdmissionIsBoundedAndNonblocking(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < cap(srv.prefetchSem); i++ {
		srv.prefetchSem <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(srv.prefetchSem); i++ {
			<-srv.prefetchSem
		}
	}()
	done := make(chan error, 1)
	go func() { done <- srv.Prefetch(context.Background(), 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("prefetch blocked waiting for speculative worker admission")
	}
	if srv.imageLRU.Len() != 0 {
		t.Fatal("saturated prefetch performed synchronous work")
	}
}

func TestMediaWindowsJunctionEscapeAndRoot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows junction semantics")
	}
	srv, dir := newMediaTestServer(t)
	outside := t.TempDir()
	writeSyntheticJPEG(t, filepath.Join(outside, "private.jpg"), 40, 30)
	junction := filepath.Join(dir, "escape.jpg")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Skipf("junction creation unavailable: %v: %s", err, output)
	}
	canonical, err := canonicalMediaPath(junction, 0)
	if err != nil || !sameFolder(canonical, outside) {
		t.Fatalf("junction was not resolved: %q %v", canonical, err)
	}
	if _, err := os.Stat(filepath.Join(junction, "private.jpg")); err != nil {
		t.Fatalf("junction target is not readable: %v", err)
	}
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"escape.jpg", "escape.jpg/private.jpg", `escape.jpg\private.jpg`} {
		if _, err := srv.Image(context.Background(), name); err == nil {
			t.Fatalf("junction escape accepted: %s", name)
		}
		if _, ok := safeJoin(dir, name); ok {
			t.Fatalf("junction escape accepted by canonical resolver: %s", name)
		}
	}
	if _, err := srv.OpenFolder(context.Background(), junction); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Image(context.Background(), "private.jpg"); err != nil {
		t.Fatalf("explicitly opened junction root must resolve canonically: %v", err)
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// RefreshFolder re-lists the folder but must not wipe the thumbnail cache:
// IsFresh already regenerates exactly the sources that changed on disk.
func TestRefreshFolderKeepsFreshThumbnails(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	ctx := context.Background()
	if _, err := srv.OpenFolder(ctx, imgDir); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(imgDir, "a.jpg")
	thumb := srv.thumbs.PathFor(imgDir, "a.jpg")
	if _, err := srv.thumbs.GetOrGenerate(imgDir, "a.jpg", src); err != nil {
		t.Fatal(err)
	}
	sentinel := time.Now().Add(-time.Hour)
	if err := os.Chtimes(thumb, sentinel, sentinel); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.RefreshFolder(ctx); err != nil {
		t.Fatal(err)
	}
	srv.thumbs.StopWarm()
	info, err := os.Stat(thumb)
	if err != nil {
		t.Fatalf("refresh deleted the cached thumbnail: %v", err)
	}
	if info.ModTime().After(sentinel.Add(time.Minute)) {
		t.Fatal("refresh regenerated a thumbnail whose source did not change")
	}
	if !srv.thumbs.IsFresh(imgDir, "a.jpg", src) {
		t.Fatal("cached thumbnail is not fresh after refresh")
	}
}

// Opening a folder must leave every image thumbnailed without anyone asking.
func TestFolderOpenWarmsThumbnails(t *testing.T) {
	srv, imgDir := newMediaTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	deadline := time.Now().Add(30 * time.Second)
	for {
		a := srv.thumbs.PathFor(imgDir, "a.jpg")
		b := srv.thumbs.PathFor(imgDir, "b.jpg")
		_, errA := os.Stat(a)
		_, errB := os.Stat(b)
		if errA == nil && errB == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("warm-up did not produce thumbnails: %v %v", errA, errB)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
