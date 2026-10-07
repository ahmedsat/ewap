package ewap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// errNotImplemented is what the M0/M1 shell returns for lifecycle calls that
// land with M2. It is unexported on purpose: it is a build-order artifact, not
// a public condition.
var errNotImplemented = errors.New("ewap: not implemented in this milestone")

// Client is the main ewap object: one login/device handle per instance.
//
// Construct it with New (you opened the store) or NewSQLiteClient (the
// library opens it), then Start, react to events, then Stop. The transport
// wiring arrives with M1-M2; until then Start reports ErrNotImplemented.
type Client struct {
	cfg Config
	// bus is the single fan-out point for every Event; see eventbus.go.
	bus *eventBus

	mu    sync.Mutex
	state types.ClientState
}

// New creates a Client from cfg. It returns ErrNoStore if cfg.Store is nil;
// every other zero field is defaulted (see Config.defaults). The client does
// not touch the network until Start.
func New(cfg Config) (*Client, error) {
	if cfg.Store == nil {
		return nil, ErrNoStore
	}
	cfg.defaults()
	return &Client{cfg: cfg, bus: newEventBus(cfg.Logger), state: types.StateNew}, nil
}

// NewSQLiteClient is the one-liner: open/create the store at dbPath and build
// a Client on top of it. dbPath may be ":memory:" for tests.
func NewSQLiteClient(ctx context.Context, dbPath string, opts ...ClientOption) (*Client, error) {
	var cfg Config
	applyOptions(&cfg, opts)
	if cfg.Logger == nil {
		cfg.Logger = defaultLogger()
	}
	st, err := store.OpenSQLite(ctx, dbPath, cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("ewap: open store: %w", err)
	}
	cfg.Store = st
	return New(cfg)
}

// Config exposes the effective (post-default) configuration.
func (c *Client) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// State reports the current client state (always safe to call).
func (c *Client) State() types.ClientState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// setState applies a transition. Returns false when the target equals the
// current state, so callers can skip emitting a redundant StateChanged event.
func (c *Client) setState(s types.ClientState) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == s {
		return false
	}
	c.state = s
	return true
}

// defaultLogger returns a plain text slog logger on stdout, used when the app
// does not set one; apps override via WithLogger.
func defaultLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

// Start connects and, if no session exists, emits StateWaitingForPair instead
// of failing. This call blocks until the client is connected, or returns the
// first fatal error. Cancel ctx to abort mid-connect.
//
// NOTE: implemented in M2 (lifecycle + pairing); the M1 shell reports
// ErrNotImplemented rather than pretending to have connected.
func (c *Client) Start(ctx context.Context) error {
	return errNotImplemented
}

// Stop gracefully disconnects and cancels the background event pump.
// It is safe to call multiple times and from any goroutine.
func (c *Client) Stop() {}

// Logout unlinks this device from the phone and deletes the session.
func (c *Client) Logout(ctx context.Context) error {
	return errNotImplemented
}

// Restart is useful after reprovisioning; equivalent to Stop+Start.
func (c *Client) Restart(ctx context.Context) error {
	return errNotImplemented
}
