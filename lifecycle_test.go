package ewap

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	waAdv "go.mau.fi/whatsmeow/proto/waAdv"
	waStore "go.mau.fi/whatsmeow/store"

	"github.com/ahmedsat/ewap/internal/whatstest"
	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// newFakeClient wires a Client to a fake transport with a fast backoff, so
// the lifecycle tests never touch the network and never wait a real second.
func newFakeClient(t *testing.T) (*Client, *whatstest.Fake) {
	t.Helper()
	st, err := store.OpenSQLite(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	c, err := New(Config{
		Store: st,
		Reconnect: ReconnectPolicy{
			Enabled:    true,
			MinBackoff: 2 * time.Millisecond,
			MaxBackoff: 10 * time.Millisecond,
		},
		Logger: slog.New(slog.DiscardHandler),
		// An isolated cache keeps tests from ever writing into the repo
		// directory (the default cache sits next to the database, and the
		// database here is ":memory:").
		MediaCacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fake := whatstest.New()
	c.newTransport = func(*waStore.Device, *slog.Logger) transport { return fake }
	t.Cleanup(c.Stop)
	return c, fake
}

// seedSession persists a device so Start takes the "already paired" branch.
func seedSession(t *testing.T, c *Client) {
	t.Helper()
	st := c.cfg.Store
	dev := st.NewDevice()
	jid, err := types.ParseUserJID("+1234567890")
	if err != nil {
		t.Fatalf("ParseUserJID: %v", err)
	}
	dev.ID = &jid
	// A freshly generated device has no identity yet; the server only fills
	// this in during pairing. The row must carry one to be persistable.
	dev.Account = &waAdv.ADVSignedDeviceIdentity{
		Details: []byte(`{"phoneNumber":"1234567890"}`),
		// The schema pins every signature to 64 bytes, like ed25519.
		AccountSignature:    bytes.Repeat([]byte{0x01}, 64),
		AccountSignatureKey: bytes.Repeat([]byte{0x02}, 32),
		DeviceSignature:     bytes.Repeat([]byte{0x03}, 64),
	}
	if err := st.SaveDevice(context.Background(), dev); err != nil {
		t.Fatalf("SaveDevice: %v", err)
	}
}

// wantState polls until the client reaches `want` or the deadline passes, so
// tests do not depend on the goroutine scheduling of the reconnect loop.
func wantState(t *testing.T, c *Client, want types.ClientState, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c.State() == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("state = %s, want %s", c.State(), want)
}

func TestStartUnpairedWaitsForPair(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if c.State() != types.StateWaitingForPair {
		t.Errorf("state = %s, want WaitingForPair", c.State())
	}
	if c.hasSession() {
		t.Error("fresh client claims a session")
	}
	if fake.Calls() != 1 {
		t.Errorf("ConnectContext calls = %d, want 1", fake.Calls())
	}
	// Start is idempotent while the transport is up.
	if err := c.Start(context.Background()); err != nil {
		t.Errorf("second Start: %v", err)
	}
	if fake.Calls() != 1 {
		t.Errorf("second Start reconnected: calls = %d", fake.Calls())
	}
}

func TestStartWithSessionBlocksUntilConnected(t *testing.T) {
	c, fake := newFakeClient(t)
	seedSession(t, c)

	// Start blocks until Connected, so drive it from a goroutine.
	errCh := make(chan error, 1)
	go func() { errCh <- c.Start(context.Background()) }()

	wantState(t, c, types.StateConnecting, 2*time.Second)
	fake.EmitConnected()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after Connected")
	}
	if !c.hasSession() {
		t.Error("connected client lost its session flag")
	}
}

func TestStartConnectErrorPropagates(t *testing.T) {
	c, fake := newFakeClient(t)
	seedSession(t, c)
	boom := errors.New("boom")
	fake.ConnectErr = boom

	err := c.Start(context.Background())
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want wrapped boom", err)
	}
	if c.State() != types.StateDisconnected {
		t.Errorf("state = %s, want Disconnected after a failed start", c.State())
	}
	if fake.Calls() != 1 {
		t.Errorf("ConnectContext calls = %d, want 1 (the loop must not retry a failed Start)", fake.Calls())
	}
}

func TestPairQRFlow(t *testing.T) {
	c, fake := newFakeClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := c.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	qrCh, err := c.SubscribePairQR(ctx)
	if err != nil {
		t.Fatalf("SubscribePairQR: %v", err)
	}

	fake.EmitQR("code-a", "code-b")
	for i, want := range []string{"code-a", "code-b"} {
		select {
		case frame, ok := <-qrCh:
			if !ok {
				t.Fatalf("QR channel closed after frame %d", i)
			}
			if frame.Code != want || frame.Index != i || frame.Count != 2 {
				t.Errorf("frame %d = %+v, want code=%q index=%d count=2", i, frame, want, i)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for QR frame %d", i)
		}
	}

	fake.EmitPairSuccess("1234567890")
	if !c.hasSession() {
		t.Error("PairSuccess did not mark the session")
	}
	if _, err := c.SubscribePairQR(ctx); !errors.Is(err, ErrAlreadyPaired) {
		t.Errorf("SubscribePairQR after pair = %v, want ErrAlreadyPaired", err)
	}
	if _, _, err := c.PairWithCode(ctx, "+1234567890"); !errors.Is(err, ErrAlreadyPaired) {
		t.Errorf("PairWithCode after pair = %v, want ErrAlreadyPaired", err)
	}

	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	// Pairing over: the QR channel must close so a ranging loop exits.
	select {
	case _, ok := <-qrCh:
		if ok {
			t.Error("QR channel delivered an extra frame after connecting")
		}
	case <-time.After(2 * time.Second):
		t.Error("QR channel did not close after connecting")
	}
}

func TestPairWithCode(t *testing.T) {
	c, _ := newFakeClient(t)
	// Not started yet: there is no transport to pair with.
	if _, _, err := c.PairWithCode(context.Background(), "+1234567890"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("cold PairWithCode = %v, want ErrNotConnected", err)
	}

	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	code, expireAt, err := c.PairWithCode(context.Background(), "+1234567890")
	if err != nil {
		t.Fatalf("PairWithCode: %v", err)
	}
	if code == "" {
		t.Error("empty pairing code")
	}
	if time.Until(expireAt) <= 0 {
		t.Errorf("expireAt %v is already past", expireAt)
	}
}

func TestStartAfterTerminalStateStartsOver(t *testing.T) {
	c, fake := newFakeClient(t)
	seedSession(t, c)

	go func() { _ = c.Start(context.Background()) }()
	wantState(t, c, types.StateConnecting, 2*time.Second)
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	// A logout leaves a transport installed but the client terminal; the
	// next Start must discard that transport rather than treat the client
	// as still running.
	fake.EmitLoggedOut()
	wantState(t, c, types.StateLoggedOut, 2*time.Second)

	go func() { _ = c.Start(context.Background()) }()
	wantState(t, c, types.StateConnecting, 2*time.Second)
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	if fake.Calls() != 2 {
		t.Errorf("ConnectContext calls = %d, want 2", fake.Calls())
	}
	if len(fake.RemovedIDs) == 0 {
		t.Error("the old transport kept its event handler")
	}
}

func TestStopClosesSubscriptionsAndIsIdempotent(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	sub := c.Subscribe()
	fake.EmitConnected()

	select {
	case <-sub.C:
	case <-time.After(2 * time.Second):
		t.Fatal("no event before Stop")
	}

	c.Stop()
	c.Stop() // idempotent

	// Shutdown closes the channel behind whatever is still buffered, so a
	// consumer has to drain it rather than read a single value.
	drainUntilClosed(t, sub.C, 2*time.Second)
	if c.State() != types.StateDisconnected {
		t.Errorf("state = %s, want Disconnected", c.State())
	}
	if fake.Disconnects == 0 {
		t.Error("transport was never disconnected")
	}
	if len(fake.RemovedIDs) == 0 {
		t.Error("event handler was never removed")
	}
	// The bus must accept new subscribers again once we restart.
	if _, open := <-c.Subscribe().C; open {
		t.Error("Subscribe after Stop returned an open channel")
	}
}

func TestRestartReArmsTheBus(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	c.Stop()

	if err := c.Restart(context.Background()); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if fake.Calls() != 2 {
		t.Errorf("ConnectContext calls = %d, want 2", fake.Calls())
	}
	sub := c.Subscribe()
	fake.EmitQR("hello")
	select {
	case ev := <-sub.C:
		if _, ok := ev.(QRReceived); !ok {
			t.Errorf("event = %T, want QRReceived", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no QR after Restart")
	}
}

func TestReconnectBackoffLoop(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	// The socket drops: the loop must take over and reconnect. The fake
	// transport does not emit Connected by itself (only the real handshake
	// does), so wait for the retry and then complete it by hand.
	fake.EmitDisconnected()
	wantCalls(t, fake, 2, 5*time.Second)
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)
}

// drainUntilClosed reads a subscription dry and fails unless it reaches the
// close that Stop must eventually deliver.
func drainUntilClosed(t *testing.T, ch <-chan Event, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Error("subscription channel not closed after Stop")
}

// wantCalls polls until the fake transport has been asked to connect n times.
func wantCalls(t *testing.T, fake *whatstest.Fake, n int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fake.Calls() >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("ConnectContext calls = %d, want >= %d", fake.Calls(), n)
}

func TestReconnectDisabledStaysDisconnected(t *testing.T) {
	c, fake := newFakeClient(t)
	c.cfg.Reconnect.Enabled = false

	sub := c.Subscribe()
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	fake.EmitDisconnected()
	wantState(t, c, types.StateDisconnected, 2*time.Second)

	// WillReconnect must be decided by the policy and published on the event
	// itself, so apps do not have to re-read Config to interpret it.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if de, ok := readEvent[DisconnectedEvent](t, sub); ok {
			if de.WillReconnect {
				t.Error("WillReconnect = true with the policy disabled")
			}
			if fake.Calls() != 1 {
				t.Errorf("ConnectContext calls = %d, want 1", fake.Calls())
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no DisconnectedEvent observed")
}

// TestReconnectGivesUpAfterMaxAttempts pins the hardening: once the policy
// is exhausted the client lands in Disconnected and says so on the bus, so a
// subscriber that follows WillReconnect is not left waiting for a retry that
// will never come.
func TestReconnectGivesUpAfterMaxAttempts(t *testing.T) {
	c, fake := newFakeClient(t)
	c.cfg.Reconnect.MaxAttempts = 2

	sub := c.Subscribe()
	defer sub.Close()
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	fake.ConnectErr = errors.New("tower is down")
	fake.EmitDisconnected()

	wantState(t, c, types.StateDisconnected, 2*time.Second)
	if want := 3; fake.Calls() != want { // the first connect plus MaxAttempts retries
		t.Errorf("ConnectContext calls = %d, want %d", fake.Calls(), want)
	}

	deadline := time.Now().Add(2 * time.Second)
	sawPromise, sawGiveUp := false, false
	for time.Now().Before(deadline) && !sawGiveUp {
		de, ok := readEvent[DisconnectedEvent](t, sub)
		if !ok {
			time.Sleep(time.Millisecond)
			continue
		}
		if de.WillReconnect {
			sawPromise = true
		} else {
			sawGiveUp = true
		}
	}
	if !sawPromise {
		t.Error("no DisconnectedEvent promising a retry")
	}
	if !sawGiveUp {
		t.Error("no DisconnectedEvent announcing the give-up")
	}
}

func TestStreamReplacedIsTerminal(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	fake.EmitStreamReplaced()
	wantState(t, c, types.StateDisconnected, 2*time.Second)

	// No retries: stealing the socket back would fight the other device.
	time.Sleep(50 * time.Millisecond)
	if fake.Calls() != 1 {
		t.Errorf("ConnectContext calls = %d, want 1 (stream replaced must not retry)", fake.Calls())
	}
}

func TestTemporaryBanIsTerminal(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	fake.EmitTemporaryBan(time.Hour)
	wantState(t, c, types.StateBanned, 2*time.Second)

	time.Sleep(50 * time.Millisecond)
	if fake.Calls() != 1 {
		t.Errorf("ConnectContext calls = %d, want 1 (a ban must not be retried)", fake.Calls())
	}
}

func TestLoggedOutIsTerminal(t *testing.T) {
	c, fake := newFakeClient(t)
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	fake.EmitLoggedOut()
	wantState(t, c, types.StateLoggedOut, 2*time.Second)

	time.Sleep(50 * time.Millisecond)
	if fake.Calls() != 1 {
		t.Errorf("ConnectContext calls = %d, want 1 (logout must not reconnect)", fake.Calls())
	}
}

func TestLogoutClearsSession(t *testing.T) {
	c, fake := newFakeClient(t)
	seedSession(t, c)

	// Start blocks until Connected, so drive it from a goroutine.
	go func() { _ = c.Start(context.Background()) }()
	wantState(t, c, types.StateConnecting, 2*time.Second)
	fake.EmitConnected()
	wantState(t, c, types.StateConnected, 2*time.Second)

	if err := c.Logout(context.Background()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if fake.Logouts != 1 {
		t.Errorf("Logout calls = %d, want 1", fake.Logouts)
	}
	if c.hasSession() {
		t.Error("session flag survived Logout")
	}
	if c.State() != types.StateLoggedOut {
		t.Errorf("state = %s, want LoggedOut", c.State())
	}
	// A second Logout has no transport to talk to.
	if err := c.Logout(context.Background()); !errors.Is(err, ErrNotConnected) {
		t.Errorf("second Logout = %v, want ErrNotConnected", err)
	}
}

func TestBackoffDelayBounds(t *testing.T) {
	p := ReconnectPolicy{MinBackoff: 100 * time.Millisecond, MaxBackoff: 800 * time.Millisecond}
	for attempt := 1; attempt <= 8; attempt++ {
		for i := 0; i < 50; i++ {
			d := backoffDelay(p, attempt)
			// The theoretical uncapped value doubles each attempt; the
			// jitter must stay inside [base, base+base/2) — capped at
			// MaxBackoff — so a retry is never *faster* than the policy's
			// own MinBackoff floor.
			base := p.MinBackoff << (attempt - 1)
			if attempt > 4 { // 100,200,400,800 -> capped at 4
				base = p.MaxBackoff
			}
			ceiling := base + base/2
			if ceiling > p.MaxBackoff {
				ceiling = p.MaxBackoff
			}
			if d > ceiling {
				t.Fatalf("attempt %d: delay %v exceeds ceiling %v", attempt, d, ceiling)
			}
			if d < p.MinBackoff {
				t.Fatalf("attempt %d: delay %v below MinBackoff %v", attempt, d, p.MinBackoff)
			}
			if d < base {
				t.Fatalf("attempt %d: delay %v below base %v", attempt, d, base)
			}
		}
	}
	// Zero-value policy still behaves (defaults kicked in).
	if d := backoffDelay(ReconnectPolicy{}, 1); d <= 0 {
		t.Errorf("zero policy delay = %v", d)
	}
}

// readEvent drains one event from the subscription without blocking: it
// reports false when nothing is buffered yet.
func readEvent[T Event](t *testing.T, s *Subscription) (T, bool) {
	t.Helper()
	var zero T
	select {
	case ev, ok := <-s.C:
		if !ok {
			return zero, false
		}
		v, ok := ev.(T)
		if !ok {
			return zero, false
		}
		return v, true
	default:
		return zero, false
	}
}
