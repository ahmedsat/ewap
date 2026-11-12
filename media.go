package ewap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// mediaCache is a disk-backed LRU cache for media blobs. Each blob is stored as
// a file named by its key under dir. An in-memory index tracks sizes and
// last-access times so eviction can respect the byte cap.
//
// Zero value is not usable; create with newMediaCache.
type mediaCache struct {
	dir      string
	maxBytes int64 // negative disables eviction

	mu    sync.Mutex
	index map[string]*cacheEntry // key -> entry
	order []string               // MRU order, front = most recently used
	total int64                  // total bytes of all entries
}

type cacheEntry struct {
	size int64
	at   time.Time
}

// newMediaCache creates a cache rooted at dir. If maxBytes is negative, eviction
// is disabled. The directory is created if needed. Existing files in dir are
// scanned to rebuild the in-memory index.
func newMediaCache(dir string, maxBytes int64) (*mediaCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("ewap: create media cache dir: %w", err)
	}
	c := &mediaCache{
		dir:      dir,
		maxBytes: maxBytes,
		index:    make(map[string]*cacheEntry),
	}
	if err := c.scan(); err != nil {
		return nil, err
	}
	return c, nil
}

// scan rebuilds the in-memory index from files on disk.
func (c *mediaCache) scan() error {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		key := e.Name()
		c.index[key] = &cacheEntry{size: info.Size(), at: info.ModTime()}
		c.total += info.Size()
		c.order = append(c.order, key)
	}
	sort.Strings(c.order)
	return nil
}

// keyFor returns the cache key for a media blob. It uses the media key when
// available (uniquely identifies encrypted content), falling back to the SHA-256
// of the direct path.
func keyFor(mediaKey []byte, directPath string) string {
	if len(mediaKey) > 0 {
		return hex.EncodeToString(mediaKey)
	}
	sum := sha256Sum([]byte(directPath))
	return hex.EncodeToString(sum[:])
}

// get returns the cached blob for key, or (nil, false) if absent. On hit the
// entry's access time is refreshed.
func (c *mediaCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.index[key]
	if !ok {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(c.dir, key))
	if err != nil {
		delete(c.index, key)
		c.total -= ent.size
		c.removeOrder(key)
		return nil, false
	}
	ent.at = time.Now()
	c.touch(key)
	return data, true
}

// put stores data under key, evicting least-recently-used entries if the byte
// cap would be exceeded.
func (c *mediaCache) put(key string, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	size := int64(len(data))
	if ent, ok := c.index[key]; ok {
		c.total -= ent.size
		ent.size = size
		ent.at = time.Now()
		c.total += size
		c.touch(key)
		return c.writeFile(key, data)
	}

	for c.maxBytes >= 0 && c.total+size > c.maxBytes && len(c.order) > 0 {
		lru := c.order[len(c.order)-1] // back = least recently used
		if err := c.evictLocked(lru); err != nil {
			return err
		}
	}

	ent := &cacheEntry{size: size, at: time.Now()}
	c.index[key] = ent
	c.total += size
	c.order = append([]string{key}, c.order...) // front = most recent
	return c.writeFile(key, data)
}

// writeFile atomically writes data to the file for key.
func (c *mediaCache) writeFile(key string, data []byte) error {
	path := filepath.Join(c.dir, key)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// evictLocked removes the entry for key from disk and the index. Caller holds c.mu.
func (c *mediaCache) evictLocked(key string) error {
	ent, ok := c.index[key]
	if !ok {
		return nil
	}
	_ = os.Remove(filepath.Join(c.dir, key))
	delete(c.index, key)
	c.total -= ent.size
	c.removeOrder(key)
	return nil
}

// removeOrder removes key from the MRU order slice. Caller holds c.mu.
func (c *mediaCache) removeOrder(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

// touch moves key to the front of the MRU order (most recently used).
func (c *mediaCache) touch(key string) {
	c.removeOrder(key)
	c.order = append([]string{key}, c.order...)
}

// Close removes all cached files and resets the index. It is idempotent.
func (c *mediaCache) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.index {
		_ = os.Remove(filepath.Join(c.dir, key))
	}
	c.index = make(map[string]*cacheEntry)
	c.order = nil
	c.total = 0
	return nil
}

// Size returns the total bytes currently cached.
func (c *mediaCache) Size() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}

// sha256Sum returns the SHA-256 digest of data.
func sha256Sum(data []byte) []byte {
	h := sha256.New() //nolint:gosec // media cache fingerprinting, not security
	h.Write(data)
	return h.Sum(nil)
}
