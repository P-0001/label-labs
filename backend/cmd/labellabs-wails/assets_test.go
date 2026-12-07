package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"labellabs-backend/internal/api"
)

func TestAssetHandlerMedia(t *testing.T) {
	var calls []string
	h := newAssetHandler(os.DirFS(t.TempDir()), func(_ context.Context, path string) (api.ImageResult, error) {
		calls = append(calls, path)
		if path == "/img/missing.jpg" {
			return api.ImageResult{}, errors.New("secret-token")
		}
		return api.ImageResult{Data: []byte{0xff, 0xd8, 0xff}, MIME: "image/jpeg", CacheControl: "no-cache"}, nil
	})

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	w := get("/img/one.jpg")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("media response = %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
	}
	if len(calls) != 1 || calls[0] != "/img/one.jpg" {
		t.Fatalf("media calls = %v", calls)
	}
	for _, path := range []string{"/img/", "/img/..", "/img/a..jpg", "/img/a/b.jpg", `/thumb/a\\b.jpg`} {
		if got := get(path); got.Code != 404 {
			t.Fatalf("%s status = %d", path, got.Code)
		}
	}
	w = get("/img/missing.jpg")
	if w.Code != 404 || strings.Contains(w.Body.String(), "secret-token") {
		t.Fatalf("backend error leaked: %d %q", w.Code, w.Body.String())
	}
}

type assetTestStream struct {
	*strings.Reader
	ctx       context.Context
	closed    bool
	readBytes int
}

func (s *assetTestStream) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := s.Reader.Read(p)
	s.readBytes += n
	return n, err
}
func (s *assetTestStream) Close() error { s.closed = true; return nil }

func TestAssetHandlerStreamingRangeAndClose(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		stream := &assetTestStream{Reader: strings.NewReader("0123456789"), ctx: context.Background()}
		mod := time.Unix(100000, 0)
		h := newAssetHandler(os.DirFS(t.TempDir()), func(ctx context.Context, path string) (api.ImageResult, error) {
			if path != "/img/literal%2fname.jpg" {
				t.Fatalf("filename decoded twice: %q", path)
			}
			stream.ctx = ctx
			return api.ImageResult{Body: stream, MIME: "image/jpeg", CacheControl: "no-cache", ModTime: mod}, nil
		})
		req := httptest.NewRequest(method, "/img/literal%252fname.jpg", nil)
		req.Header.Set("Range", "bytes=2-4")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusPartialContent || w.Header().Get("Content-Range") != "bytes 2-4/10" || w.Header().Get("Last-Modified") != mod.UTC().Format(http.TimeFormat) || !stream.closed {
			t.Fatalf("stream response: %d %v closed=%v", w.Code, w.Header(), stream.closed)
		}
		if method == http.MethodGet && (w.Body.String() != "234" || stream.readBytes != 3) {
			t.Fatalf("range was buffered or not streamed: %q bytes=%d", w.Body.String(), stream.readBytes)
		}
		if method == http.MethodHead && (w.Body.Len() != 0 || stream.readBytes != 0) {
			t.Fatal("HEAD read body")
		}
	}
}

func TestAssetHandlerCancellationAndSecurity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := newAssetHandler(os.DirFS(t.TempDir()), func(got context.Context, path string) (api.ImageResult, error) {
		if got != ctx {
			t.Fatal("caller context not forwarded")
		}
		return api.ImageResult{}, got.Err()
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/thumb/a.jpg", nil).WithContext(ctx))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("cancel: %d", w.Code)
	}
	h = newAssetHandler(os.DirFS(t.TempDir()), func(context.Context, string) (api.ImageResult, error) {
		t.Fatal("unsafe request reached service")
		return api.ImageResult{}, io.EOF
	})
	for _, path := range []string{"/img/a%2fb.jpg", "/img/a%5cb.jpg", "/img/a.jpg:stream.jpg", "/img/%00.jpg"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/img/a.jpg", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", w.Code)
	}
}

func TestAssetHandlerContract(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "index.html"), []byte(`<!doctype html><script type="module" src="/api.js"></script><script type="module" src="/app.js"></script>`), 0o644)
	_ = os.WriteFile(filepath.Join(root, "app.js"), []byte("renderer"), 0o644)
	_ = os.Mkdir(filepath.Join(root, "modules"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "bindings", "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "api.js"), []byte("api"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "bindings", "pkg", "index.js"), []byte("bound"), 0o644)
	h := newAssetHandler(os.DirFS(root), nil)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	if got := get("/"); got.Code != 200 || !strings.Contains(got.Body.String(), `src="/api.js"`) ||
		got.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("index: %d", got.Code)
	}
	if got := get("/app.js"); got.Code != 200 || got.Body.String() != "renderer" {
		t.Fatalf("app: %d", got.Code)
	}
	if got := get("/favicon.ico"); got.Code != 204 {
		t.Errorf("favicon: got %d, want 204", got.Code)
	}
	for _, path := range []string{"/missing.js", "/../go.mod", "/modules/", "/bindings/"} {
		if got := get(path); got.Code != 404 {
			t.Errorf("%s: got %d", path, got.Code)
		}
	}

	if got := get("/api.js"); got.Code != 200 || got.Body.String() != "api" {
		t.Fatalf("api: %d %q", got.Code, got.Body.String())
	}
	if got := get("/bindings/pkg/index.js"); got.Code != 200 || got.Body.String() != "bound" {
		t.Fatalf("bindings: %d %q", got.Code, got.Body.String())
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST: status=%d allow=%q", w.Code, w.Header().Get("Allow"))
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/", nil))
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("HEAD: status=%d body=%d", w.Code, w.Body.Len())
	}
}
