package cache

import (
	"os"
	"path/filepath"
	"testing"

	"labellabs-backend/internal/folder"
)

func benchmarkImage(b *testing.B) (string, string) {
	b.Helper()
	dir := os.Getenv("LL_BENCH_DATASET")
	if dir == "" {
		b.Skip("LL_BENCH_DATASET is not set")
	}
	images, err := folder.ListImages(dir)
	if err != nil || len(images) == 0 {
		b.Fatalf("LL_BENCH_DATASET has no readable image list: %v", err)
	}
	return dir, filepath.Join(dir, images[0].Name)
}

func BenchmarkImageLRUGetOrRead(b *testing.B) {
	_, path := benchmarkImage(b)
	b.Run("warm", func(b *testing.B) {
		c := NewImageLRU(DefaultMaxSlots, DefaultMaxBytes, DefaultMaxFileSize)
		if _, err := c.GetOrRead(path); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := c.GetOrRead(path); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cold", func(b *testing.B) {
		c := NewImageLRU(DefaultMaxSlots, DefaultMaxBytes, DefaultMaxFileSize)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			c.Flush()
			if _, err := c.GetOrRead(path); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkThumbCacheGetOrGenerate(b *testing.B) {
	dir, path := benchmarkImage(b)
	name := filepath.Base(path)
	b.Run("warm", func(b *testing.B) {
		c := NewThumbCache(b.TempDir())
		if _, err := c.GetOrGenerate(dir, name, path); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := c.GetOrGenerate(dir, name, path); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cold", func(b *testing.B) {
		c := NewThumbCache(b.TempDir())
		cached := c.PathFor(dir, name)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = os.Remove(cached)
			if _, err := c.GetOrGenerate(dir, name, path); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkThumbCacheChunk120(b *testing.B) {
	dir := os.Getenv("LL_BENCH_DATASET")
	if dir == "" {
		b.Skip("LL_BENCH_DATASET is not set")
	}
	images, err := folder.ListImages(dir)
	if err != nil {
		b.Fatalf("LL_BENCH_DATASET unavailable: %v", err)
	}
	if len(images) == 0 {
		b.Fatal("LL_BENCH_DATASET contains no images")
	}
	if len(images) > 120 {
		images = images[:120]
	}
	c := NewThumbCache(b.TempDir())
	for _, image := range images {
		if _, err := c.GetOrGenerate(dir, image.Name, image.Path); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, image := range images {
			if _, err := c.GetOrGenerate(dir, image.Name, image.Path); err != nil {
				b.Fatal(err)
			}
		}
	}
}
