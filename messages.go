package ewap

import (
	"context"
	"io"
	"sync"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// types.Resolvers is a process-wide seam: the types package cannot tell which
// client a *types.Message came from, so the client installs the hooks. Guard
// it so constructing two clients concurrently cannot race.
var resolversMu sync.Mutex

// wireResolvers points the Message helpers (Download, EditHistory) at this
// client's store. Called by New.
func wireResolvers(st *store.SQLStore) {
	resolversMu.Lock()
	defer resolversMu.Unlock()

	types.Resolvers.EditHistory = func(ctx context.Context, m *types.Message) ([]types.MessageEdit, error) {
		if st == nil {
			return nil, ErrNoStore
		}
		return st.EditHistory(ctx, m.Chat, m.ID)
	}
	// Media bytes need the whatsmeow download path plus the cache; until
	// that layer exists the helpers fail with the sentinel apps already
	// handle instead of pretending the media is missing.
	types.Resolvers.Download = func(context.Context, *types.Message) (io.ReadCloser, error) {
		return nil, ErrMediaDownload
	}
	types.Resolvers.DownloadToFile = func(context.Context, *types.Message, string) (string, error) {
		return "", ErrMediaDownload
	}
}
