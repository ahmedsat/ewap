package ewap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"

	waStore "go.mau.fi/whatsmeow/store"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// Client is the main ewap object: one login/device handle per instance.
//
// Construct it with New (you opened the store) or NewSQLiteClient (the
// library opens it), then Start, react to events, then Stop. See
// docs/api-design.md §5 for the lifecycle guarantees.
type Client struct {
	cfg Config
	// bus is the single fan-out point for every Event; see eventbus.go.
	bus *eventBus
	// newTransport builds the network transport. Tests replace it with a
	// fake so Start/Stop/PairWithCode are exercised without a socket.
	newTransport func(dev *waStore.Device, log *slog.Logger) transport

	// historyFold is set while a history-sync batch is being imported, so
	// the ingest pipeline can tell a restore from live traffic.
	historyFold atomic.Bool

	mu          sync.Mutex
	state       types.ClientState
	waiters     []*stateWaiter
	session     bool      // started with a stored (paired) device
	tr          transport // nil while stopped
	trID        uint32    // whatsmeow event handler id
	bgCtx       context.Context
	bgCancel    context.CancelFunc
	reconnectCh chan error // buffered signal for the reconnect loop

	// lc serializes Start/Stop/Restart/Logout. It is never taken by State,
	// WaitForState, emit, or the event handler — those must stay live while
	// a connect is in flight.
	lc sync.Mutex
}

// New creates a Client from cfg. It returns ErrNoStore if cfg.Store is nil;
// every other zero field is defaulted (see Config.defaults). The client does
// not touch the network until Start.
func New(cfg Config) (*Client, error) {
	if cfg.Store == nil {
		return nil, ErrNoStore
	}
	cfg.defaults()
	c := &Client{
		cfg:          cfg,
		bus:          newEventBus(cfg.Logger),
		newTransport: newWATransport,
		state:        types.StateNew,
	}
	c.wireResolvers()
	return c, nil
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

// defaultLogger returns a plain text slog logger on stdout, used when the app
// does not set one; apps override via WithLogger.
func defaultLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

// Start connects and, if no session exists, lands in StateWaitingForPair
// instead of failing (QR frames start arriving on the bus). With a session it
// blocks until StateConnected — or until a terminal state, in which case the
// corresponding error is returned. Cancel ctx to abort mid-connect.
func (c *Client) Start(ctx context.Context) error {
	c.lc.Lock()
	defer c.lc.Unlock()

	// Re-entry: a live transport means either the socket is up or the
	// reconnect loop is bringing it back, and Start is idempotent then.
	// Only a terminal state (logout, ban, retries exhausted) deserves a
	// fresh transport, and it needs the old one torn down first so two
	// handlers never watch the same account.
	if c.tr != nil {
		switch c.State() {
		case types.StateBanned, types.StateLoggedOut, types.StateDisconnected:
			c.teardownLocked(types.StateDisconnected, nil)
		default:
			return nil
		}
	}
	st := c.cfg.Store
	if st == nil {
		return ErrNoStore
	}

	// A fresh install has no device row; NewDevice builds an unsaved one
	// that whatsmeow pairs and persists on success.
	dev := st.Device()
	paired := dev != nil
	if dev == nil {
		dev = st.NewDevice()
	}

	tr := c.newTransport(dev, c.cfg.Logger)
	handlerID := tr.AddEventHandler(c.handleRaw)
	bgCtx, bgCancel := context.WithCancel(context.Background())
	reconnectCh := make(chan error, 1)

	// tr/session/bg are read from the event goroutine and from Stop, so they
	// are published under mu even though lc serializes Start itself.
	c.mu.Lock()
	c.tr = tr
	c.trID = handlerID
	c.bgCtx = bgCtx
	c.bgCancel = bgCancel
	c.reconnectCh = reconnectCh
	c.session = paired
	c.mu.Unlock()
	c.bus.reopen()

	if c.hasSession() {
		c.setState(types.StateConnecting, nil)
	} else {
		c.setState(types.StateWaitingForPair, nil)
	}

	if err := tr.ConnectContext(ctx); err != nil {
		c.teardownLocked(types.StateDisconnected, err)
		return fmt.Errorf("ewap: connect: %w", err)
	}

	go c.reconnectLoop(c.bgCtx, c.reconnectCh)

	if !c.hasSession() {
		// Unpaired: the socket is up and the QR dance is the rest of the
		// story, so Start has done its job.
		return nil
	}

	// Block until the authenticated socket is up, or something terminal
	// happens (logout, ban, refused connect).
	got, err := c.WaitForState(ctx,
		types.StateConnected,
		types.StateLoggedOut,
		types.StateBanned,
		types.StateDisconnected)
	if err != nil {
		c.teardownLocked(types.StateDisconnected, err)
		return err
	}
	if got != types.StateConnected {
		c.teardownLocked(got, errors.New("start aborted: "+got.String()))
		return fmt.Errorf("ewap: start: reached state %s", got)
	}
	return nil
}

// Stop disconnects, cancels the reconnect loop, and closes every
// subscription (docs/api-design.md §7.1). It is safe to call repeatedly and
// from any goroutine. After Stop no callback runs; to resume, call Start and
// Subscribe again (handlers registered with On* survive).
func (c *Client) Stop() {
	c.lc.Lock()
	defer c.lc.Unlock()
	c.teardownLocked(types.StateDisconnected, nil)
}

// Logout unlinks this device from the phone and deletes the stored session.
// After it, Start requires pairing again.
func (c *Client) Logout(ctx context.Context) error {
	c.lc.Lock()
	defer c.lc.Unlock()

	if c.tr == nil {
		return ErrNotConnected
	}
	if err := c.tr.Logout(ctx); err != nil {
		return fmt.Errorf("ewap: logout: %w", err)
	}
	// whatsmeow deletes its session rows on success; drop the cached device
	// as well so the next Start really starts from zero.
	c.cfg.Store.ClearDevice()
	c.setSession(false)
	c.teardownLocked(types.StateLoggedOut, nil)
	return nil
}

// Restart is Stop followed by Start (useful after reprovisioning).
func (c *Client) Restart(ctx context.Context) error {
	c.Stop()
	return c.Start(ctx)
}

// teardownLocked stops the transport and background work and lands the
// client in `final`. It must be called with c.lc held.
func (c *Client) teardownLocked(final types.ClientState, reason error) {
	c.mu.Lock()
	cancel, tr, trID := c.bgCancel, c.tr, c.trID
	c.bgCancel, c.tr, c.reconnectCh = nil, nil, nil
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if tr != nil {
		tr.RemoveEventHandler(trID)
		tr.Disconnect()
	}
	c.setState(final, reason)
	// Closes every subscription channel so `range sub.C` in apps terminates.
	c.bus.shutdown()
}
