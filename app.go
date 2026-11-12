package ewap

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmedsat/ewap/internal/engine"
	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// App is an open ewap database. It owns the SQLite store and the live Account
// handles created from it.
type App struct {
	mu       sync.Mutex
	opts     Options
	store    *store.SQLStore
	accounts map[string]*Account // keyed by user JID string
	live     map[*Account]struct{}
	closed   bool

	// connFactory is overridden by tests to avoid a real network client.
	connFactory func(*store.Device) (engine.Conn, error)

	// mediaCache is the shared on-disk media cache.
	mediaCache *mediaCache
}

// Open opens (or creates) the SQLite database at path and prepares it for use.
// The special path ":memory:" creates a private in-memory database, useful for
// tests.
func Open(ctx context.Context, path string, opts ...Option) (*App, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("ewap: empty database path")
	}

	options := Options{
		Reconnect: ReconnectPolicy{Enabled: true},
	}
	for _, opt := range opts {
		opt(&options)
	}
	options.applyDefaults(path)

	st, err := store.OpenSQLite(ctx, path, options.Logger)
	if err != nil {
		return nil, err
	}

	mc, err := newMediaCache(options.MediaCacheDir, options.MediaCacheMaxBytes)
	if err != nil {
		_ = st.Close()
		return nil, err
	}

	return &App{
		opts:       options,
		store:      st,
		accounts:   make(map[string]*Account),
		live:       make(map[*Account]struct{}),
		mediaCache: mc,
	}, nil
}

// Path returns the database path passed to Open.
func (a *App) Path() string { return a.store.Path() }

// Store exposes the underlying SQL store for advanced use.
func (a *App) Store() *store.SQLStore { return a.store }

// Options returns the effective configuration after defaults were applied.
func (a *App) Options() Options { return a.opts }

// Accounts returns every paired account stored in this database, ordered by
// phone number. Accounts that are mid-pairing are not listed; they have no JID
// yet and live only in memory.
func (a *App) Accounts(ctx context.Context) ([]types.Account, error) {
	if err := a.checkOpen(); err != nil {
		return nil, err
	}
	records, err := a.store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]types.Account, 0, len(records))
	for _, rec := range records {
		out = append(out, a.accountValue(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Phone < out[j].Phone })
	return out, nil
}

// Account resolves ref to an account handle. ref may be a phone number, a user
// or device JID, a label, "#N" (1-based index), or a small bare index.
func (a *App) Account(ctx context.Context, ref string) (*Account, error) {
	if err := a.checkOpen(); err != nil {
		return nil, err
	}
	records, err := a.store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	rec, err := resolveAccount(records, ref)
	if err != nil {
		return nil, err
	}
	return a.handleFor(rec), nil
}

// NewAccount returns an unpaired account handle. Nothing is written to the
// database until pairing succeeds; a restart before that simply loses the
// attempt.
func (a *App) NewAccount(ctx context.Context, opts AccountOptions) (*Account, error) {
	if err := a.checkOpen(); err != nil {
		return nil, err
	}
	dev, err := a.store.NewDevice()
	if err != nil {
		return nil, err
	}
	acc := &Account{
		app: a,
		dev: dev,
		meta: store.AccountRecord{
			Label:     opts.Label,
			CreatedAt: time.Now(),
		},
		state:      types.AccountWaitingForPair,
		stateCh:    make(chan struct{}),
		workers:    newWorkerSet(),
		bus:        newEventBus(a.opts.Logger),
		stopCh:     make(chan struct{}),
		groupCache: map[types.JID][]types.GroupParticipant{},
	}
	a.track(acc)
	return acc, nil
}

// Close stops all accounts and closes the database. It is safe to call more
// than once.
func (a *App) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	accounts := make([]*Account, 0, len(a.live))
	for acc := range a.live {
		accounts = append(accounts, acc)
	}
	a.mu.Unlock()

	for _, acc := range accounts {
		acc.Stop()
	}
	if err := a.store.Close(); err != nil {
		_ = a.mediaCache.Close()
		return err
	}
	_ = a.mediaCache.Close()
	return nil
}

func (a *App) checkOpen() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrAppClosed
	}
	return nil
}

func (a *App) handleFor(rec store.AccountRecord) *Account {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acc, ok := a.accounts[rec.JID]; ok {
		acc.update(rec)
		return acc
	}
	acc := &Account{
		app:        a,
		meta:       rec,
		state:      types.AccountStopped,
		stateCh:    make(chan struct{}),
		workers:    newWorkerSet(),
		bus:        newEventBus(a.opts.Logger),
		stopCh:     make(chan struct{}),
		groupCache: map[types.JID][]types.GroupParticipant{},
	}
	a.accounts[rec.JID] = acc
	a.live[acc] = struct{}{}
	return acc
}

// registerAccount makes a newly paired handle the canonical one for jid.
func (a *App) registerAccount(jid string, acc *Account) {
	a.mu.Lock()
	a.accounts[jid] = acc
	a.live[acc] = struct{}{}
	a.mu.Unlock()
}

func (a *App) unregisterAccount(jid string, acc *Account) {
	a.mu.Lock()
	delete(a.accounts, jid)
	delete(a.live, acc)
	a.mu.Unlock()
}

func (a *App) track(acc *Account) {
	a.mu.Lock()
	a.live[acc] = struct{}{}
	a.mu.Unlock()
}

func (a *App) newConn(dev *store.Device) (engine.Conn, error) {
	if a.connFactory != nil {
		return a.connFactory(dev)
	}
	return engine.New(dev.Unwrap(), a.opts.Logger)
}

func (a *App) accountValue(rec store.AccountRecord) types.Account {
	a.mu.Lock()
	acc, live := a.accounts[rec.JID]
	a.mu.Unlock()

	state := types.AccountStopped
	if live {
		state = acc.State()
	}
	return types.Account{
		JID:       parseOrEmpty(rec.JID),
		Device:    parseOrEmpty(rec.DeviceJID),
		Phone:     rec.Phone,
		PushName:  rec.PushName,
		Platform:  rec.Platform,
		Label:     rec.Label,
		Paired:    rec.Paired,
		State:     state,
		CreatedAt: rec.CreatedAt,
		LastSeen:  rec.LastConnectedAt,
	}
}

func parseOrEmpty(s string) types.JID {
	if s == "" {
		return types.EmptyJID
	}
	jid, err := types.ParseJID(s)
	if err != nil {
		return types.EmptyJID
	}
	return jid
}

func resolveAccount(records []store.AccountRecord, ref string) (store.AccountRecord, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || len(records) == 0 {
		return store.AccountRecord{}, ErrAccountNotFound
	}

	if strings.HasPrefix(ref, "#") {
		return accountByIndex(records, ref[1:])
	}

	if strings.Contains(ref, "@") {
		if jid, err := types.ParseJID(ref); err == nil {
			for _, rec := range records {
				if rec.JID == jid.String() || rec.DeviceJID == jid.String() {
					return rec, nil
				}
			}
		}
	}

	if phone, err := types.NormalizePhone(ref); err == nil {
		want := "+" + phone
		for _, rec := range records {
			if rec.Phone == want {
				return rec, nil
			}
		}
	}

	var matches []store.AccountRecord
	for _, rec := range records {
		if rec.Label == ref {
			matches = append(matches, rec)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		// Fall through to a bare index.
	default:
		return store.AccountRecord{}, ErrAmbiguousAccount
	}

	if _, err := strconv.Atoi(ref); err == nil {
		return accountByIndex(records, ref)
	}
	return store.AccountRecord{}, ErrAccountNotFound
}

func accountByIndex(records []store.AccountRecord, raw string) (store.AccountRecord, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 || n > len(records) {
		return store.AccountRecord{}, ErrAccountNotFound
	}
	return records[n-1], nil
}
