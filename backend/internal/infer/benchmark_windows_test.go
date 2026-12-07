//go:build windows

package infer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"labellabs-backend/internal/cache"
)

func benchmarkSession(b *testing.B) (*Session, string) {
	b.Helper()
	model := os.Getenv("LL_BENCH_MODEL")
	dataset := os.Getenv("LL_BENCH_DATASET")
	if model == "" || dataset == "" {
		b.Skip("LL_BENCH_MODEL and LL_BENCH_DATASET are not set")
	}
	entries, err := os.ReadDir(dataset)
	if err != nil {
		b.Fatalf("LL_BENCH_DATASET unavailable: %v", err)
	}
	var imagePath string
	for _, entry := range entries {
		if !entry.IsDir() && cacheImage(entry.Name()) {
			imagePath = filepath.Join(dataset, entry.Name())
			break
		}
	}
	if imagePath == "" {
		b.Skip("benchmark dataset contains no supported image")
	}
	s, err := OpenSession(mustRuntime(b), model, "cpu")
	if err != nil {
		b.Fatalf("runtime/model unavailable: %v", err)
	}
	b.Cleanup(s.Close)
	return s, imagePath
}

func cacheImage(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	for _, allowed := range []string{".jpg", ".jpeg", ".png", ".bmp", ".webp", ".tif", ".tiff"} {
		if ext == allowed {
			return true
		}
	}
	return false
}

func mustRuntime(b *testing.B) string {
	b.Helper()
	path, err := RuntimeLibraryPath()
	if err != nil {
		b.Skipf("ONNX Runtime unavailable: %v", err)
	}
	return path
}

func BenchmarkPrepare(b *testing.B) {
	s, path := benchmarkSession(b)
	img, err := cache.DecodeImage(path)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Prepare(img); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRunPrepared(b *testing.B) {
	s, path := benchmarkSession(b)
	img, err := cache.DecodeImage(path)
	if err != nil {
		b.Fatal(err)
	}
	prepared, err := s.Prepare(img)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.RunPrepared(prepared, 0.25); err != nil {
			b.Fatal(err)
		}
	}
}
