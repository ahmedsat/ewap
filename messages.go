package ewap

import (
	"context"
	"io"
	"sync"

	"github.com/ahmedsat/ewap/types"
)

// types.Resolvers is a process-wide seam: the types package cannot tell which
// client a *types.Message came from, so the client installs the hooks. Guard
// it so constructing two clients concurrently cannot race.
var resolversMu sync.Mutex

// wireResolvers points the Message helpers (Download*, EditHistory) at this
// client, so they can reach the transport, the cache and the event bus. Called
// by New: the seams live on the process-wide Resolvers struct, so the most
// recently constructed client owns them.
func (c *Client) wireResolvers() {
	resolversMu.Lock()
	defer resolversMu.Unlock()

	types.Resolvers.EditHistory = func(ctx context.Context, m *types.Message) ([]types.MessageEdit, error) {
		if c.cfg.Store == nil {
			return nil, ErrNoStore
		}
		return c.cfg.Store.EditHistory(ctx, m.Chat, m.ID)
	}
	types.Resolvers.Download = func(ctx context.Context, m *types.Message) (io.ReadCloser, error) {
		data, _, err := c.fetchMedia(ctx, m)
		if err != nil {
			return nil, err
		}
		return readCloser(data), nil
	}
	types.Resolvers.DownloadToFile = c.downloadToFile
	types.Resolvers.DownloadToCache = c.ensureCached
}
