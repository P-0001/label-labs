package cache

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImageLRUEvictsBySlotCount(t *testing.T) {
	c := NewImageLRU(3, DefaultMaxBytes, DefaultMaxFileSize)
	for i := 0; i < 5; i++ {
		c.Put(string(rune('a'+i)), []byte{byte(i)})
	}
	if c.Len() != 3 {
		t.Fatalf("expected 3 slots retained, got %d", c.Len())
	}
	// Least-recently-used ("a", "b") should have been evicted.
	if _, ok := c.Get("a"); ok {
		t.Fatal("oldest entry should have been evicted")
	}
	if _, ok := c.Get("e"); !ok {
		t.Fatal("most recent entry should still be cached")
	}
}

func TestImageLRUEvictsByByteCeiling(t *testing.T) {
	c := NewImageLRU(100, 10, DefaultMaxFileSize) // 10-byte ceiling, generous slot count
	c.Put("a", make([]byte, 6))
	c.Put("b", make([]byte, 6)) // pushes total to 12 > 10, "a" must go
	if _, ok := c.Get("a"); ok {
		t.Fatal("byte ceiling should have evicted the oldest entry")
	}
	if _, ok := c.Get("b"); !ok {
		t.Fatal("b should still be cached")
	}
}

func TestImageLRUSkipsOversizedFiles(t *testing.T) {
	c := NewImageLRU(10, DefaultMaxBytes, 5) // 5-byte per-file ceiling
	c.Put("big", make([]byte, 100))
	if _, ok := c.Get("big"); ok {
		t.Fatal("oversized entry should never be cached")
	}
}

func TestImageLRUGetOrReadCachesOnMiss(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "photo.jpg")
	want := []byte("fake-jpeg-bytes")
	if err := os.WriteFile(path, want, 0644); err != nil {
		t.Fatal(err)
	}
	c := NewImageLRU(DefaultMaxSlots, DefaultMaxBytes, DefaultMaxFileSize)
	got, err := c.GetOrRead(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, ok := c.Get(path); !ok {
		t.Fatal("GetOrRead should have populated the cache")
	}
}

func TestImageLRUGetOrReadRefreshesChangedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	c := NewImageLRU(DefaultMaxSlots, DefaultMaxBytes, DefaultMaxFileSize)
	if _, err := c.GetOrRead(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new-content"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetOrRead(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-content" {
		t.Fatalf("got stale cached bytes %q", got)
	}
}

func TestImageLRUFlush(t *testing.T) {
	c := NewImageLRU(DefaultMaxSlots, DefaultMaxBytes, DefaultMaxFileSize)
	c.Put("a", []byte("x"))
	c.Flush()
	if c.Len() != 0 {
		t.Fatal("Flush should empty the cache")
	}
}
