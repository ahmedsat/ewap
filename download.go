package ewap

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// This file is the incoming half of the media pipeline: the cache on disk,
// the download that fills it, and the path-returning helper apps use to hand
// a file to an image viewer. Everything prefers the cache — a chat list
// scrolling past old photos must never re-fetch what it already has.

// mediaCacheDir is where cached downloads live. An explicit Config wins;
// otherwise the cache sits next to the database so the whole client can be
// moved or backed up as one unit.
func (c *Client) mediaCacheDir() string {
	if c.cfg.MediaCacheDir != "" {
		return c.cfg.MediaCacheDir
	}
	return filepath.Join(filepath.Dir(c.cfg.Store.Path()), "media")
}

// cachedPath is the file a message's bytes live at. Message ids are base64,
// so they are escaped before becoming part of a path.
func (c *Client) cachedPath(id types.MessageID) string {
	return filepath.Join(c.mediaCacheDir(), escapeID(string(id))+"bin")
}

// fetchMedia returns the message's bytes, preferring the cache. It reports
// whether the data came from disk (cached) so callers can tell a cheap read
// from a network round trip.
func (c *Client) fetchMedia(ctx context.Context, m *types.Message) (data []byte, cached bool, err error) {
	if m == nil || m.Media == nil || m.Media.DirectPath == "" {
		return nil, false, fmt.Errorf("ewap: no media credentials: %w", ErrMediaDownload)
	}
	path := c.cachedPath(m.ID)
	if data, err := os.ReadFile(path); err == nil {
		return data, true, nil
	}

	tr := c.transport()
	if tr == nil {
		return nil, false, ErrNotConnected
	}
	kind, total := m.Media.Kind, int64(m.Media.Size)
	c.emit(MediaProgress{Direction: "download", Kind: kind, Transfer: 0, Total: total})
	data, err = tr.DownloadMedia(ctx, m.Media)
	if err != nil {
		return nil, false, fmt.Errorf("ewap: download: %w", err)
	}
	c.emit(MediaProgress{Direction: "download", Kind: kind, Transfer: int64(len(data)), Total: int64(len(data))})
	if err := writeCache(path, data); err != nil {
		// A full disk costs one re-download later; it must not fail the read
		// the app is waiting on right now.
		c.cfg.Logger.Warn("media: cache write", "path", path, "err", err)
		return data, false, nil
	}
	c.pruneCache()
	return data, false, nil
}

// ensureCached materializes the file under the cache directory and returns
// its path, without re-downloading when it is already there.
func (c *Client) ensureCached(ctx context.Context, m *types.Message) (string, error) {
	path := c.cachedPath(m.ID)
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		return path, nil
	}
	if _, _, err := c.fetchMedia(ctx, m); err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("ewap: cache the media: %w", ErrMediaDownload)
	}
	return path, nil
}

// downloadToFile writes the media to an explicit path (creating parents) and
// returns it.
func (c *Client) downloadToFile(ctx context.Context, m *types.Message, path string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("ewap: media directory: %w", err)
	}
	data, _, err := c.fetchMedia(ctx, m)
	if err != nil {
		return "", err
	}
	if err := writeCache(path, data); err != nil {
		return "", fmt.Errorf("ewap: write media: %w", ErrMediaDownload)
	}
	return path, nil
}

// writeCache writes bytes through a temp file and renames, so an interrupted
// write can never leave a truncated file that later reads would trust.
func writeCache(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".incoming-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// pruneCache trims the cache back to Config.MediaCacheMaxBytes, deleting the
// oldest files first. It is deliberately naive: cached media is disposable,
// so losing a race with another reader only costs a re-download.
func (c *Client) pruneCache() {
	max := c.cfg.MediaCacheMaxBytes
	if max <= 0 {
		return
	}
	dir := c.mediaCacheDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type entry struct {
		path string
		size int64
		mod  time.Time
	}
	var files []entry
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, entry{path: filepath.Join(dir, e.Name()), size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	if total <= max {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= max {
			return
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}

// escapeID keeps a message id filesystem-safe without hashing it: the file
// name has to stay reversible for a human debugging a cache directory.
func escapeID(id string) string {
	out := make([]byte, 0, len(id))
	for i := 0; i < len(id); i++ {
		b := id[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', b == '-', b == '_':
			out = append(out, b)
		default:
			out = append(out, '_', b)
		}
	}
	return string(out) + "."
}

// readCloser adapts in-memory bytes for the types.Resolvers shape.
func readCloser(data []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(data)) }
