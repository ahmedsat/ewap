package ewap

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/engine"
	"github.com/ahmedsat/ewap/internal/engine/fake"
	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
	waTypes "go.mau.fi/whatsmeow/types"
)

func newTestApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	app, err := Open(context.Background(), ":memory:", opts...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app
}

func seedPaired(t *testing.T, app *App, user, label string) *Account {
	t.Helper()
	ctx := context.Background()
	dev, err := app.Store().NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	dev.SetJID(waTypes.NewADJID(user, 0, 1))
	if err := app.Store().SaveDevice(ctx, dev); err != nil {
		t.Fatalf("SaveDevice: %v", err)
	}
	if err := app.Store().PutAccountMeta(ctx, store.AccountRecord{
		JID:       user + "@s.whatsapp.net",
		Phone:     "+" + user,
		Label:     label,
		CreatedAt: time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("PutAccountMeta: %v", err)
	}
	acc, err := app.Account(ctx, "+"+user)
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	return acc
}

func useFake(t *testing.T, app *App) *fake.Conn {
	t.Helper()
	conn := fake.New()
	app.connFactory = func(*store.Device) (engine.Conn, error) { return conn, nil }
	return conn
}

func waitState(t *testing.T, acc *Account, want types.AccountState) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := acc.WaitForState(ctx, want)
	if err != nil {
		t.Fatalf("WaitForState(%v): %v (current %v)", want, err, got)
	}
	if got != want {
		t.Fatalf("state = %v, want %v", got, want)
	}
}

func TestStartUnpairedWaitsForPair(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)

	acc, err := app.NewAccount(ctx, AccountOptions{Label: "new"})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := acc.State(); got != types.AccountWaitingForPair {
		t.Fatalf("state = %v, want waiting-for-pair", got)
	}
	if n := conn.CallCount("Connect"); n != 0 {
		t.Fatalf("Connect calls = %d, want 0", n)
	}
}

func TestStartPairedConnectsAndStopDisconnects(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := acc.State(); got != types.AccountConnected {
		t.Fatalf("state = %v, want connected", got)
	}
	if n := conn.CallCount("Connect"); n != 1 {
		t.Fatalf("Connect calls = %d, want 1", n)
	}
	if got := acc.Me().LastSeen; got.IsZero() {
		t.Fatal("LastSeen was not recorded")
	}

	acc.Stop()
	if got := acc.State(); got != types.AccountStopped {
		t.Fatalf("state after Stop = %v, want stopped", got)
	}
	if n := conn.CallCount("Disconnect"); n != 1 {
		t.Fatalf("Disconnect calls = %d, want 1", n)
	}
	if n := conn.HandlerCount(); n != 0 {
		t.Fatalf("handlers after Stop = %d, want 0", n)
	}

	// A late event from a removed handler must not change state.
	conn.Emit(engine.Disconnected{})
	if got := acc.State(); got != types.AccountStopped {
		t.Fatalf("state after late event = %v, want stopped", got)
	}
}

func TestDisconnectReconnectsWithBackoff(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t, WithReconnect(ReconnectPolicy{
		Enabled:    true,
		MinBackoff: 5 * time.Millisecond,
		MaxBackoff: 10 * time.Millisecond,
	}))
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	conn.Emit(engine.Disconnected{})
	if got := acc.State(); got != types.AccountBackoff {
		t.Fatalf("state after disconnect = %v, want backoff", got)
	}
	waitState(t, acc, types.AccountConnected)
	if n := conn.CallCount("Connect"); n != 2 {
		t.Fatalf("Connect calls = %d, want 2", n)
	}
}

func TestReconnectStopsAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t, WithReconnect(ReconnectPolicy{
		Enabled:     true,
		MinBackoff:  time.Millisecond,
		MaxBackoff:  2 * time.Millisecond,
		MaxAttempts: 2,
	}))
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	conn.ConnectErr = errors.New("offline")
	conn.Emit(engine.Disconnected{})

	waitState(t, acc, types.AccountStopped)
	if n := conn.CallCount("Connect"); n != 3 {
		t.Fatalf("Connect calls = %d, want 3 (1 initial + 2 retries)", n)
	}
}

func TestPairQRStreamsFrames(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	conn.PairItems = []engine.QRItem{
		{Event: engine.QREventCode, Code: "first", Timeout: 60 * time.Second},
		{Event: engine.QREventCode, Code: "second", Timeout: 60 * time.Second},
		{Event: engine.QREventSuccess},
	}

	acc, err := app.NewAccount(ctx, AccountOptions{Label: "new"})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	frames, err := acc.PairQR(ctx)
	if err != nil {
		t.Fatalf("PairQR: %v", err)
	}

	var got []types.PairQR
	for frame := range frames {
		got = append(got, frame)
	}
	if len(got) != 2 {
		t.Fatalf("frames = %d, want 2", len(got))
	}
	for i, frame := range got {
		if frame.Index != i {
			t.Fatalf("frame[%d].Index = %d", i, frame.Index)
		}
		if frame.ExpiresIn != 60*time.Second {
			t.Fatalf("frame[%d].ExpiresIn = %v", i, frame.ExpiresIn)
		}
	}
	if got[0].Code != "first" || got[1].Code != "second" {
		t.Fatalf("codes = %q, %q", got[0].Code, got[1].Code)
	}
	if got := acc.State(); got != types.AccountWaitingForPair {
		t.Fatalf("state after QR end = %v, want waiting-for-pair", got)
	}
}

func TestPairPhonePersistsAccountOnSuccess(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)

	acc, err := app.NewAccount(ctx, AccountOptions{Label: "work phone"})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	code, expires, err := acc.PairPhone(ctx, "+201234567890")
	if err != nil {
		t.Fatalf("PairPhone: %v", err)
	}
	if code != "ABCD-1234" {
		t.Fatalf("code = %q, want ABCD-1234", code)
	}
	if !expires.After(time.Now()) {
		t.Fatalf("expires = %v, want in the future", expires)
	}

	conn.Emit(engine.PairSuccess{
		ID:       waTypes.NewADJID("201234567890", 0, 1),
		Platform: "Android",
	})

	me := acc.Me()
	if !me.Paired {
		t.Fatal("account is not paired after PairSuccess")
	}
	if me.Phone != "+201234567890" {
		t.Fatalf("phone = %q", me.Phone)
	}
	if me.Label != "work phone" {
		t.Fatalf("label = %q, want work phone", me.Label)
	}
	if me.Platform != "Android" {
		t.Fatalf("platform = %q", me.Platform)
	}
	if got := acc.State(); got != types.AccountConnecting {
		t.Fatalf("state after PairSuccess = %v, want connecting", got)
	}

	accounts, err := app.Accounts(ctx)
	if err != nil {
		t.Fatalf("Accounts: %v", err)
	}
	if len(accounts) != 1 || accounts[0].Phone != "+201234567890" {
		t.Fatalf("accounts = %+v", accounts)
	}
}

func TestLogoutDeletesSession(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := acc.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if got := acc.State(); got != types.AccountLoggedOut {
		t.Fatalf("state = %v, want logged-out", got)
	}
	if n := conn.CallCount("Logout"); n != 1 {
		t.Fatalf("Logout calls = %d, want 1", n)
	}
	if _, err := app.Account(ctx, "+201111111111"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("Account after Logout = %v, want ErrAccountNotFound", err)
	}
}

func TestWaitForStateHonorsContext(t *testing.T) {
	app := newTestApp(t)
	acc, err := app.NewAccount(context.Background(), AccountOptions{})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := acc.WaitForState(ctx, types.AccountConnected); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitForState = %v, want deadline exceeded", err)
	}
}

func TestStopDuringQRPairing(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	conn.PairQRBlock = true

	acc, err := app.NewAccount(ctx, AccountOptions{})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	frames, err := acc.PairQR(ctx)
	if err != nil {
		t.Fatalf("PairQR: %v", err)
	}
	waitState(t, acc, types.AccountConnecting)

	acc.Stop()
	if got := acc.State(); got != types.AccountStopped {
		t.Fatalf("state after Stop = %v, want stopped", got)
	}
	select {
	case _, ok := <-frames:
		if ok {
			t.Fatal("received a frame after Stop")
		}
	case <-time.After(time.Second):
		t.Fatal("pairing channel did not close after Stop")
	}
	if n := conn.HandlerCount(); n != 0 {
		t.Fatalf("handlers after Stop = %d, want 0", n)
	}
}

func TestPairPhoneHonorsContext(t *testing.T) {
	app := newTestApp(t)
	conn := useFake(t, app)
	conn.PairPhoneBlock = true

	acc, err := app.NewAccount(context.Background(), AccountOptions{})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := acc.PairPhone(ctx, "+201234567890"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PairPhone = %v, want deadline exceeded", err)
	}
	waitState(t, acc, types.AccountWaitingForPair)
	if n := conn.HandlerCount(); n != 0 {
		t.Fatalf("handlers after cancelled pairing = %d, want 0", n)
	}
}

func TestFatalEventsHaltTheAccount(t *testing.T) {
	tests := []struct {
		name  string
		event any
		want  types.AccountState
	}{
		{"logged out", engine.LoggedOut{Reason: "removed"}, types.AccountLoggedOut},
		{"stream replaced", engine.StreamReplaced{}, types.AccountLoggedOut},
		{"temporary ban", engine.TemporaryBan{Code: 402, Expire: time.Hour}, types.AccountBanned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			app := newTestApp(t)
			conn := useFake(t, app)
			acc := seedPaired(t, app, "201111111111", "work")

			if err := acc.Start(ctx); err != nil {
				t.Fatalf("Start: %v", err)
			}
			conn.Emit(tt.event)
			waitState(t, acc, tt.want)

			deadline := time.Now().Add(time.Second)
			for conn.HandlerCount() != 0 || conn.CallCount("Disconnect") == 0 {
				if time.Now().After(deadline) {
					t.Fatalf("connection was not cleaned up: handlers=%d disconnects=%d",
						conn.HandlerCount(), conn.CallCount("Disconnect"))
				}
				time.Sleep(time.Millisecond)
			}

			// A terminal account must not silently reconnect.
			if err := acc.Start(ctx); !errors.Is(err, ErrLoggedOut) && !errors.Is(err, ErrBanned) {
				t.Fatalf("Start after fatal event = %v, want terminal error", err)
			}
		})
	}
}
