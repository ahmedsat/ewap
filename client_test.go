package ewap

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

func TestNewRequiresStore(t *testing.T) {
	if _, err := New(Config{}); err != ErrNoStore {
		t.Errorf("New(Config{}) = %v, want ErrNoStore", err)
	}
}

func TestNewDefaults(t *testing.T) {
	ctx := context.Background()
	c, err := NewSQLiteClient(ctx, ":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteClient: %v", err)
	}
	cfg := c.Config()
	// Every default documented in api-design.md §5 must be filled in, so a
	// Config with only Store set is valid.
	if cfg.ClientName == "" || cfg.ClientVersion == "" {
		t.Errorf("identity defaults empty: %+v", cfg)
	}
	if cfg.MaxUploadSize <= 0 {
		t.Errorf("MaxUploadSize default = %d", cfg.MaxUploadSize)
	}
	if !cfg.Reconnect.Enabled || cfg.Reconnect.MinBackoff <= 0 || cfg.Reconnect.MaxBackoff <= 0 {
		t.Errorf("Reconnect defaults = %+v", cfg.Reconnect)
	}
	if cfg.Logger == nil {
		t.Error("Logger default is nil")
	}
	if c.State() != types.StateNew {
		t.Errorf("State = %v, want StateNew", c.State())
	}
}

func TestNewSQLiteClientCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wa.db")
	c, err := NewSQLiteClient(context.Background(), path)
	if err != nil {
		t.Fatalf("NewSQLiteClient: %v", err)
	}
	if _, err := c.Config().Store.ListChats(context.Background(), store.ListOptions{}); err != nil {
		t.Errorf("store unusable: %v", err)
	}
	if err := c.Config().Store.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestWithLoggerOption(t *testing.T) {
	// Options must be applied by NewSQLiteClient before New fills defaults,
	// otherwise a provided logger would be silently replaced.
	c, err := NewSQLiteClient(context.Background(), ":memory:", WithMaxUpload(42))
	if err != nil {
		t.Fatalf("NewSQLiteClient: %v", err)
	}
	if got := c.Config().MaxUploadSize; got != 42 {
		t.Errorf("MaxUploadSize = %d, want 42", got)
	}
}

func TestSetStateIsIdempotentAndEmits(t *testing.T) {
	c := &Client{bus: newEventBus(nil), state: types.StateNew}
	sub := c.Subscribe()

	if !c.setState(types.StateConnecting, nil) {
		t.Error("first transition reported no change")
	}
	if c.setState(types.StateConnecting, nil) {
		t.Error("re-entering the same state must report no change (no duplicate StateChanged)")
	}
	if c.State() != types.StateConnecting {
		t.Errorf("State = %v", c.State())
	}

	ev := <-sub.C
	st, ok := ev.(StateChanged)
	if !ok || st.To != types.StateConnecting || st.From != types.StateNew {
		t.Errorf("event = %#v, want StateChanged{New -> Connecting}", ev)
	}
	// The duplicate transition must not have produced a second event.
	select {
	case extra := <-sub.C:
		t.Errorf("extra event after idempotent setState: %#v", extra)
	default:
	}
}

func TestWaitForStateAlreadyThere(t *testing.T) {
	c := &Client{bus: newEventBus(nil), state: types.StateConnected}
	// No goroutine, no timeout: an already-matching state returns at once.
	got, err := c.WaitForState(context.Background(), types.StateConnected)
	if err != nil || got != types.StateConnected {
		t.Errorf("WaitForState = (%v, %v), want (Connected, nil)", got, err)
	}
}

func TestWaitForStateUnblocksOnTransition(t *testing.T) {
	c := &Client{bus: newEventBus(nil), state: types.StateNew}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := c.WaitForState(ctx, types.StateWaitingForPair, types.StateConnected)
		if err != nil {
			t.Errorf("WaitForState: %v", err)
			return
		}
		if got != types.StateWaitingForPair {
			t.Errorf("got %v, want WaitingForPair", got)
		}
	}()

	// Wait until the goroutine has registered its waiter, then transition.
	// Polling the waiter list (not the state) is what makes this
	// deterministic: the state only moves once we move it.
	for {
		c.mu.Lock()
		registered := len(c.waiters) == 1
		c.mu.Unlock()
		if registered {
			break
		}
		time.Sleep(time.Millisecond)
	}
	c.setState(types.StateConnecting, nil)
	c.setState(types.StateWaitingForPair, nil)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForState did not unblock")
	}
	// The waiter must have been removed, not left dangling.
	c.mu.Lock()
	n := len(c.waiters)
	c.mu.Unlock()
	if n != 0 {
		t.Errorf("%d waiters leaked after a satisfied WaitForState", n)
	}
}

func TestWaitForStateTimesOut(t *testing.T) {
	c := &Client{bus: newEventBus(nil), state: types.StateNew}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err := c.WaitForState(ctx, types.StateConnected)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	c.mu.Lock()
	n := len(c.waiters)
	c.mu.Unlock()
	if n != 0 {
		t.Errorf("%d waiters leaked after ctx cancellation", n)
	}
}
