// Package cache implements the full-image LRU and the thumbnail cache. The
// LRU caches ENCODED file bytes, not decoded pixels — the consumer is an <img> tag and Chromium does
// its own decode, so decoding here would be slower, lossy, and pointless.
package cache

import (
	"container/list"
	"os"
	"sync"
)

// Default LRU bounds.
const (
	DefaultMaxSlots    = 7
	DefaultMaxBytes    = 512 * 1024 * 1024 // 512MB ceiling, whichever binds first
	DefaultMaxFileSize = 64 * 1024 * 1024  // 64MB skip caching anything bigger; it'll never pay for itself
)

type entry struct {
	key        string
	data       []byte
	size       int64
	modifiedNs int64
}

// ImageLRU caches encoded image bytes keyed by absolute path. Bounded by
// BOTH slot count and total bytes — 7 slots is not a memory bound on its
// own (7 x 40MP TIFFs is gigabytes).
type ImageLRU struct {
	mu           sync.Mutex
	maxSlots     int
	maxBytes     int64
	maxFileBytes int64
	size         int64
	generation   uint64
	order        *list.List // front = most recently used
	items        map[string]*list.Element
}

// NewImageLRU returns an LRU bounded by slot count, total bytes and per-file bytes.
func NewImageLRU(maxSlots int, maxBytes, maxFileBytes int64) *ImageLRU {
	return &ImageLRU{
		maxSlots: maxSlots, maxBytes: maxBytes, maxFileBytes: maxFileBytes,
		order: list.New(), items: make(map[string]*list.Element),
	}
}

// Get returns the bytes cached under key and marks the entry most recently used.
func (c *ImageLRU) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*entry).data, true
}

func (c *ImageLRU) getFresh(key string, info os.FileInfo) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	e := el.Value.(*entry)
	if e.size != info.Size() || e.modifiedNs != info.ModTime().UnixNano() {
		c.size -= int64(len(e.data))
		c.order.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.order.MoveToFront(el)
	return e.data, true
}

func (c *ImageLRU) putStamped(key string, data []byte, info os.FileInfo, generation uint64) {
	if int64(len(data)) > c.maxFileBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return
	}
	c.putLocked(key, data, info.Size(), info.ModTime().UnixNano())
}

func (c *ImageLRU) putLocked(key string, data []byte, size, modifiedNs int64) {
	if el, ok := c.items[key]; ok {
		c.size -= int64(len(el.Value.(*entry).data))
		c.order.Remove(el)
		delete(c.items, key)
	}
	el := c.order.PushFront(&entry{key: key, data: data, size: size, modifiedNs: modifiedNs})
	c.items[key] = el
	c.size += int64(len(data))
	for c.order.Len() > c.maxSlots || c.size > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		e := back.Value.(*entry)
		c.size -= int64(len(e.data))
		c.order.Remove(back)
		delete(c.items, e.key)
	}
}

// Put stores data under key, evicting LRU entries as needed to stay within
// both bounds. A file over maxFileBytes is silently not cached — the caller
// still serves it, just without the acceleration.
func (c *ImageLRU) Put(key string, data []byte) {
	if int64(len(data)) > c.maxFileBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(key, data, 0, 0)
}

// Evict drops one entry (e.g. the image was just deleted from disk).
func (c *ImageLRU) Evict(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return
	}
	c.size -= int64(len(el.Value.(*entry).data))
	c.order.Remove(el)
	delete(c.items, key)
}

// Flush drops everything — called on folder switch.
func (c *ImageLRU) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.order.Init()
	c.items = make(map[string]*list.Element)
	c.size = 0
}

// Len returns the number of cached entries.
func (c *ImageLRU) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// GetOrRead returns cached bytes for path, reading and populating the cache
// on a miss (skipping the cache if the file is over maxFileBytes).
func (c *ImageLRU) GetOrRead(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	generation := c.generation
	c.mu.Unlock()
	if b, ok := c.getFresh(path, info); ok {
		return b, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	current, statErr := os.Stat(path)
	if statErr == nil && current.Size() == info.Size() && current.ModTime().Equal(info.ModTime()) {
		c.putStamped(path, b, current, generation)
	}
	return b, nil
}

// CanCacheSize reports whether an encoded file fits the per-file cache ceiling.
func (c *ImageLRU) CanCacheSize(size int64) bool { return size >= 0 && size <= c.maxFileBytes }

// MaxFileSize is the per-file encoded-byte cache ceiling.
func (c *ImageLRU) MaxFileSize() int64 { return c.maxFileBytes }
