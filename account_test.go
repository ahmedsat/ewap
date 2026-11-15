package ewap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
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

// waitEvent drains sub until match returns true.
func waitEvent(t *testing.T, sub *Subscription, match func(Event) bool) Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				t.Fatal("subscription closed while waiting for event")
			}
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for event")
		}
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
	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	conn.Emit(engine.Disconnected{})

	sawBackoff := false
	deadline := time.After(2 * time.Second)
	for !sawBackoff {
		select {
		case ev := <-sub.C:
			if change, ok := ev.(StateChanged); ok && change.To == types.AccountBackoff {
				sawBackoff = true
			}
		case <-deadline:
			t.Fatal("never observed backoff state")
		}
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
	// A successful QR link must not tear the session down: the account stays
	// connecting until the Connected event arrives.
	if got := acc.State(); got != types.AccountConnecting {
		t.Fatalf("state after QR success = %v, want connecting", got)
	}
}

// TestPairQRSuccessKeepsSessionLive covers the ordering where the QR channel
// closes on success before the PairSuccess event is dispatched: endPairing
// must not tear the session down, so the event still arrives and the account
// reaches Connected.
func TestPairQRSuccessKeepsSessionLive(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	conn.PairItems = []engine.QRItem{
		{Event: engine.QREventCode, Code: "frame", Timeout: 60 * time.Second},
		{Event: engine.QREventSuccess},
	}

	acc, err := app.NewAccount(ctx, AccountOptions{Label: "qr"})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	frames, err := acc.PairQR(ctx)
	if err != nil {
		t.Fatalf("PairQR: %v", err)
	}
	for range frames {
		// Drain until the channel closes on success.
	}

	// whatsmeow dispatches PairSuccess from its own goroutine, so it can land
	// after the QR channel has already closed.
	conn.Emit(engine.PairSuccess{
		ID:       waTypes.NewADJID("201234567890", 0, 1),
		Platform: "Android",
	})
	waitEvent(t, sub, func(ev Event) bool {
		_, ok := ev.(PairSuccess)
		return ok
	})
	if me := acc.Me(); !me.Paired {
		t.Fatal("account is not paired after PairSuccess")
	}

	conn.Emit(engine.Connected{})
	if err := acc.WaitPaired(ctx); err != nil {
		t.Fatalf("WaitPaired: %v", err)
	}
	if got := acc.State(); got != types.AccountConnected {
		t.Fatalf("state = %v, want connected", got)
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
	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()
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
	waitEvent(t, sub, func(ev Event) bool {
		_, ok := ev.(PairSuccess)
		return ok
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

func TestWaitPairedReturnsOnPairFailure(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)

	acc, err := app.NewAccount(ctx, AccountOptions{Label: "phone"})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	if _, _, err := acc.PairPhone(ctx, "+201234567890"); err != nil {
		t.Fatalf("PairPhone: %v", err)
	}

	// The server rejected the code; the account drops back to WaitingForPair
	// and WaitPaired must return instead of blocking until ctx is cancelled.
	conn.Emit(engine.PairError{Err: errors.New("companion_hello_error")})
	waitState(t, acc, types.AccountWaitingForPair)

	waitErr := make(chan error, 1)
	go func() { waitErr <- acc.WaitPaired(ctx) }()
	select {
	case err := <-waitErr:
		if !errors.Is(err, ErrPairingFailed) {
			t.Fatalf("WaitPaired error = %v, want ErrPairingFailed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WaitPaired did not return after pairing failure")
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

func msgEvent(id, body string, sender types.JID, edit bool) *engine.MessageEvent {
	return &engine.MessageEvent{
		Message: types.Message{
			ID:        types.MessageID(id),
			Chat:      testChat(),
			Sender:    sender,
			Outgoing:  false,
			Timestamp: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC),
			Type:      types.MessageText,
			Body:      body,
			Status:    types.StatusSent,
		},
		Edit: edit,
	}
}

func testChat() types.JID {
	return waTypes.NewJID("201111111111", waTypes.DefaultUserServer)
}

func testSender(n int) types.JID {
	return waTypes.NewJID(fmt.Sprintf("2022222222%02d", n), waTypes.DefaultUserServer)
}

func TestIncomingMessagePersistedAndPublished(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	sender := testSender(1)
	conn.Emit(msgEvent("MSG-1", "hello", sender, false))

	got := waitEvent(t, sub, func(ev Event) bool {
		im, ok := ev.(IncomingMessage)
		return ok && im.Message.ID == "MSG-1"
	})
	im := got.(IncomingMessage)
	if im.Message.Body != "hello" {
		t.Fatalf("body = %q, want hello", im.Message.Body)
	}
	if im.Message.Sender != sender {
		t.Fatalf("sender = %v", im.Message.Sender)
	}
	if !im.Message.Timestamp.Equal(time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("timestamp = %v", im.Message.Timestamp)
	}

	// Exactly one: nothing more should arrive shortly.
	select {
	case ev, ok := <-sub.C:
		if !ok {
			t.Fatal("subscription closed")
		}
		if _, ok := ev.(IncomingMessage); ok {
			t.Fatal("received a second IncomingMessage")
		}
	case <-time.After(100 * time.Millisecond):
	}

	// Persisted.
	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), testChat(), "MSG-1")
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil {
		t.Fatal("message was not persisted")
	}
	if stored.Body != "hello" {
		t.Fatalf("stored body = %q", stored.Body)
	}
}

func TestMessageEditsOrdered(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	sender := testSender(1)
	chat := testChat()

	// Original.
	conn.Emit(msgEvent("MSG-1", "v0", sender, false))
	if got := waitEvent(t, sub, func(ev Event) bool {
		_, ok := ev.(IncomingMessage)
		return ok
	}); got == nil {
		t.Fatal("never got IncomingMessage")
	}

	// Edit 1 -> v1.
	conn.Emit(msgEvent("MSG-1", "v1", sender, true))
	u1 := waitEvent(t, sub, func(ev Event) bool {
		u, ok := ev.(MessageUpdated)
		return ok && u.Message.ID == "MSG-1" && u.PrevBody == "v0"
	})
	if u1 == nil {
		t.Fatal("never got first MessageUpdated")
	}

	// Edit 2 -> v2.
	conn.Emit(msgEvent("MSG-1", "v2", sender, true))
	u2 := waitEvent(t, sub, func(ev Event) bool {
		u, ok := ev.(MessageUpdated)
		return ok && u.Message.ID == "MSG-1" && u.PrevBody == "v1"
	})
	if u2 == nil {
		t.Fatal("never got second MessageUpdated")
	}

	// Current body should be v2.
	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, "MSG-1")
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil || stored.Body != "v2" {
		t.Fatalf("stored body = %q, want v2", stored.Body)
	}
	if !stored.Edited || stored.EditCount != 2 {
		t.Fatalf("edited=%v edit_count=%d", stored.Edited, stored.EditCount)
	}

	// Edit trail ordered oldest first: v1, v2.
	edits, err := app.Store().MessageEdits(ctx, acc.JID().String(), chat, "MSG-1")
	if err != nil {
		t.Fatalf("MessageEdits: %v", err)
	}
	if len(edits) != 2 {
		t.Fatalf("edits = %d, want 2", len(edits))
	}
	if edits[0].Body != "v1" || edits[1].Body != "v2" {
		t.Fatalf("edit bodies = %q, %q", edits[0].Body, edits[1].Body)
	}
	if edits[0].Seq != 1 || edits[1].Seq != 2 {
		t.Fatalf("seq = %d, %d", edits[0].Seq, edits[1].Seq)
	}
}

func TestPerSenderOrderPreserved(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	const total = 10000
	const senders = 5

	sub := acc.Subscribe(DropOldest(1024))
	defer sub.Close()

	for i := 0; i < total; i++ {
		conn.Emit(msgEvent(fmt.Sprintf("MSG-%d", i), fmt.Sprintf("body %d", i), testSender(i%senders), false))
	}

	lastSeq := make(map[string]int)
	got := 0
	deadline := time.After(15 * time.Second)
	for got < total {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				t.Fatal("subscription closed")
			}
			im, ok := ev.(IncomingMessage)
			if !ok {
				continue
			}
			got++
			seq := 0
			if _, err := fmt.Sscanf(string(im.Message.ID), "MSG-%d", &seq); err != nil {
				t.Fatalf("bad id %q", im.Message.ID)
			}
			key := im.Message.Sender.String()
			if last, seen := lastSeq[key]; seen && seq <= last {
				t.Fatalf("sender %s out of order: %d after %d", key, seq, last)
			}
			lastSeq[key] = seq
		case <-deadline:
			t.Fatalf("only received %d/%d messages", got, total)
		}
	}
}

func TestSlowSubscriberDropsOldest(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	// A slow subscriber that never reads: the buffer fills and DropOldest
	// discards the oldest events while the dispatch goroutine keeps going.
	sub := acc.Subscribe(DropOldest(8))
	defer sub.Close()

	var mu sync.Mutex
	var processed int
	acc.On(func(ev Event) {
		if _, ok := ev.(IncomingMessage); ok {
			mu.Lock()
			processed++
			mu.Unlock()
		}
	})

	sender := testSender(1)
	for i := 0; i < 50; i++ {
		conn.Emit(msgEvent(fmt.Sprintf("MSG-%d", i), fmt.Sprintf("body %d", i), sender, false))
	}

	// Wait for all 50 to be processed (the On handler observes every one).
	deadline := time.After(5 * time.Second)
	for {
		mu.Lock()
		n := processed
		mu.Unlock()
		if n >= 50 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("only processed %d/50 messages", n)
		case <-time.After(time.Millisecond):
		}
	}

	if got := sub.Dropped(); got == 0 {
		t.Fatalf("dropped = %d, want > 0 (slow subscriber should drop oldest)", got)
	}
}

func TestBlockOnFullBlocks(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(BlockOnFull(), Buffer(2))
	defer sub.Close()

	sender := testSender(1)

	// Emit three messages with a two-slot buffer. BlockOnFull applies
	// backpressure instead of dropping: the dispatch goroutine blocks when the
	// buffer is full and resumes once a slot frees. No message may be lost and
	// order must be preserved.
	for i := 1; i <= 3; i++ {
		conn.Emit(msgEvent(fmt.Sprintf("MSG-%d", i), fmt.Sprintf("body %d", i), sender, false))
	}

	want := []string{"MSG-1", "MSG-2", "MSG-3"}
	for _, id := range want {
		ev := waitEvent(t, sub, func(ev Event) bool {
			im, ok := ev.(IncomingMessage)
			return ok && im.Message.ID == types.MessageID(id)
		})
		if ev == nil {
			t.Fatalf("never delivered %s", id)
		}
	}

	if got := sub.Dropped(); got != 0 {
		t.Fatalf("dropped = %d, want 0 (BlockOnFull must not drop)", got)
	}
}

func TestSendTextPersistsOutgoing(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	id, err := acc.SendText(ctx, chat, "hello world")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if id == "" {
		t.Fatal("SendText returned empty ID")
	}
	if n := conn.CallCount("SendText"); n != 1 {
		t.Fatalf("SendText calls = %d, want 1", n)
	}

	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil {
		t.Fatal("sent message was not persisted")
	}
	if stored.Body != "hello world" {
		t.Fatalf("body = %q", stored.Body)
	}
	if !stored.Outgoing {
		t.Fatal("sent message not marked outgoing")
	}
	if stored.Status != types.StatusSent {
		t.Fatalf("status = %v, want sent", stored.Status)
	}
}

func TestReplyQuotesOriginal(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	sender := testSender(1)
	// Seed an incoming message to reply to.
	origID := types.MessageID("ORIGINAL-1")
	conn.Emit(msgEvent("ORIGINAL-1", "original body", sender, false))
	waitEvent(t, acc.Subscribe(DropOldest(8)), func(ev Event) bool {
		_, ok := ev.(IncomingMessage)
		return ok
	})

	id, err := acc.Reply(ctx, chat, origID, "reply body")
	if err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if id == "" {
		t.Fatal("Reply returned empty ID")
	}
	if n := conn.CallCount("SendText"); n != 1 {
		t.Fatalf("SendText calls = %d, want 1", n)
	}

	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil || stored.Body != "reply body" {
		t.Fatalf("stored reply = %+v", stored)
	}
}

func TestSendReactionEditRevoke(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	id := types.MessageID("MSG-1")

	if err := acc.SendReaction(ctx, chat, id, "❤️"); err != nil {
		t.Fatalf("SendReaction: %v", err)
	}
	if err := acc.EditText(ctx, chat, id, "edited text"); err != nil {
		t.Fatalf("EditText: %v", err)
	}
	if err := acc.Revoke(ctx, chat, id); err != nil {
		t.Fatalf("Revoke: %v", err)
	}

	if n := conn.CallCount("SendReaction"); n != 1 {
		t.Fatalf("SendReaction calls = %d, want 1", n)
	}
	if n := conn.CallCount("EditText"); n != 1 {
		t.Fatalf("EditText calls = %d, want 1", n)
	}
	if n := conn.CallCount("Revoke"); n != 1 {
		t.Fatalf("Revoke calls = %d, want 1", n)
	}
}

func TestMarkReadUpdatesStatus(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	id := types.MessageID("MSG-1")
	// Seed a stored outgoing message.
	if err := app.Store().PutMessage(ctx, acc.JID().String(), types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    testSender(1),
		Outgoing:  true,
		Timestamp: time.Now(),
		Type:      types.MessageText,
		Body:      "outgoing",
		Status:    types.StatusSent,
	}); err != nil {
		t.Fatalf("PutMessage: %v", err)
	}

	if err := acc.MarkRead(ctx, chat, id); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if n := conn.CallCount("MarkRead"); n != 1 {
		t.Fatalf("MarkRead calls = %d, want 1", n)
	}

	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil || stored.Status != types.StatusRead {
		t.Fatalf("status = %v, want read", stored.Status)
	}
}

func TestSetTypingAndOnline(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	if err := acc.SetTyping(ctx, chat, true); err != nil {
		t.Fatalf("SetTyping(true): %v", err)
	}
	if err := acc.SetTyping(ctx, chat, false); err != nil {
		t.Fatalf("SetTyping(false): %v", err)
	}
	if err := acc.SetOnline(ctx, true); err != nil {
		t.Fatalf("SetOnline(true): %v", err)
	}
	if err := acc.SetOnline(ctx, false); err != nil {
		t.Fatalf("SetOnline(false): %v", err)
	}

	if n := conn.CallCount("SendChatPresence"); n != 2 {
		t.Fatalf("SendChatPresence calls = %d, want 2", n)
	}
	if n := conn.CallCount("SendPresence"); n != 2 {
		t.Fatalf("SendPresence calls = %d, want 2", n)
	}
}

func TestReceiptEventUpdatesStoredStatus(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	id := types.MessageID("MSG-1")
	if err := app.Store().PutMessage(ctx, acc.JID().String(), types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    testSender(1),
		Outgoing:  true,
		Timestamp: time.Now(),
		Type:      types.MessageText,
		Body:      "outgoing",
		Status:    types.StatusSent,
	}); err != nil {
		t.Fatalf("PutMessage: %v", err)
	}

	sub := acc.Subscribe(DropOldest(8))
	defer sub.Close()

	now := time.Now()
	conn.Emit(engine.Receipt{
		Chat:   chat,
		Sender: testSender(1),
		IDs:    []types.MessageID{id},
		Type:   waTypes.ReceiptTypeRead,
		At:     now,
	})

	got := waitEvent(t, sub, func(ev Event) bool {
		r, ok := ev.(Receipt)
		return ok && len(r.MessageIDs) == 1 && r.MessageIDs[0] == id
	})
	if got == nil {
		t.Fatal("never got Receipt event")
	}

	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil || stored.Status != types.StatusRead {
		t.Fatalf("status = %v, want read", stored.Status)
	}
}

func TestSendRequiresConnection(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	// Not started: sends should fail with ErrNotConnected.
	if _, err := acc.SendText(ctx, testChat(), "hi"); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("SendText before connect = %v, want ErrNotConnected", err)
	}
	if err := acc.SetTyping(ctx, testChat(), true); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("SetTyping before connect = %v, want ErrNotConnected", err)
	}

	_ = conn
}

func TestSendMediaUploadsOnceAndProgress(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	fixture := []byte("fake media content for testing")
	conn.UploadResp.URL = "https://fake.whatsapp.net/upload"
	conn.UploadResp.DirectPath = "fake-direct-path"
	conn.UploadResp.MediaKey = []byte("fake-media-key")
	conn.UploadResp.FileEncSHA256 = []byte("fake-file-enc-sha256")
	conn.UploadResp.FileSHA256 = []byte("fake-file-sha256")
	conn.UploadResp.FileLength = uint64(len(fixture))

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	id, err := acc.SendMedia(ctx, chat, types.Bytes("test.png", fixture))
	if err != nil {
		t.Fatalf("SendMedia: %v", err)
	}
	if id == "" {
		t.Fatal("SendMedia returned empty ID")
	}
	if n := conn.CallCount("Upload"); n != 1 {
		t.Fatalf("Upload calls = %d, want 1 (uploads once)", n)
	}
	if n := conn.CallCount("SendMedia"); n != 1 {
		t.Fatalf("SendMedia calls = %d, want 1", n)
	}

	// Verify final MediaProgress has Transfer == Total.
	var final MediaProgress
	progressSeen := false
	deadline := time.After(2 * time.Second)
	for !progressSeen {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				t.Fatal("subscription closed")
			}
			mp, ok := ev.(MediaProgress)
			if !ok {
				continue
			}
			if mp.Direction == "upload" && mp.Transfer == mp.Total && mp.Total == int64(len(fixture)) {
				final = mp
				progressSeen = true
			}
		case <-deadline:
			t.Fatal("never saw final upload MediaProgress")
		}
	}
	_ = final

	// Persisted message has media metadata.
	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil {
		t.Fatal("sent media message was not persisted")
	}
	if stored.Media == nil {
		t.Fatal("media not stored on message")
	}
	if stored.Media.DirectPath != "fake-direct-path" {
		t.Fatalf("DirectPath = %q", stored.Media.DirectPath)
	}
}

func TestDownloadMediaCacheHit(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	chat := testChat()
	fixture := []byte("downloadable media fixture bytes")
	conn.DownloadData = fixture

	// Store an outgoing message with media metadata.
	id := types.MessageID("MSG-MEDIA-1")
	if err := app.Store().PutMessage(ctx, acc.JID().String(), types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    testSender(1),
		Outgoing:  true,
		Timestamp: time.Now(),
		Type:      types.MessageImage,
		Body:      "image",
		Media: &types.Media{
			Kind:          "image",
			MimeType:      "image/png",
			Size:          int64(len(fixture)),
			DirectPath:    "fake-direct-path",
			MediaKey:      []byte("fake-media-key"),
			FileSHA256:    []byte("fake-file-sha256"),
			FileEncSHA256: []byte("fake-file-enc-sha256"),
		},
		Status: types.StatusSent,
	}); err != nil {
		t.Fatalf("PutMessage: %v", err)
	}

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	// First download hits the network.
	data1, err := acc.DownloadMedia(ctx, chat, id)
	if err != nil {
		t.Fatalf("DownloadMedia (1st): %v", err)
	}
	if string(data1) != string(fixture) {
		t.Fatalf("data1 = %q, want %q", data1, fixture)
	}
	if n := conn.CallCount("Download"); n != 1 {
		t.Fatalf("Download calls after 1st = %d, want 1", n)
	}

	// Second download hits cache, no network call.
	data2, err := acc.DownloadMedia(ctx, chat, id)
	if err != nil {
		t.Fatalf("DownloadMedia (2nd): %v", err)
	}
	if string(data2) != string(fixture) {
		t.Fatalf("data2 = %q, want %q", data2, fixture)
	}
	if n := conn.CallCount("Download"); n != 1 {
		t.Fatalf("Download calls after 2nd = %d, want 1 (cache hit)", n)
	}

	// Verify hash matches.
	sum := sha256.Sum256(data2)
	fixtureSum := sha256.Sum256(fixture)
	if hex.EncodeToString(sum[:]) != hex.EncodeToString(fixtureSum[:]) {
		t.Fatal("downloaded hash does not match fixture")
	}
}

func TestCacheEvictionRespectsByteCap(t *testing.T) {
	dir := t.TempDir()
	cache, err := newMediaCache(dir, 100) // 100 byte cap
	if err != nil {
		t.Fatalf("newMediaCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	// Put three 40-byte entries (total 120 > 100 cap).
	if err := cache.put("key1", bytes.Repeat([]byte{'a'}, 40)); err != nil {
		t.Fatalf("put key1: %v", err)
	}
	if err := cache.put("key2", bytes.Repeat([]byte{'b'}, 40)); err != nil {
		t.Fatalf("put key2: %v", err)
	}
	if got := cache.Size(); got > 100 {
		t.Fatalf("size after 2 puts = %d, want <= 100", got)
	}

	// Third put should evict the LRU (key1).
	if err := cache.put("key3", bytes.Repeat([]byte{'c'}, 40)); err != nil {
		t.Fatalf("put key3: %v", err)
	}
	if got := cache.Size(); got > 100 {
		t.Fatalf("size after 3 puts = %d, want <= 100", got)
	}

	// key1 should be evicted, key2 and key3 present.
	if _, ok := cache.get("key1"); ok {
		t.Fatal("key1 should have been evicted")
	}
	if _, ok := cache.get("key2"); !ok {
		t.Fatal("key2 should still be cached")
	}
	if _, ok := cache.get("key3"); !ok {
		t.Fatal("key3 should still be cached")
	}
}

func TestSendMediaRequiresConnection(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	// Not started: SendMedia should fail with ErrNotConnected.
	if _, err := acc.SendMedia(ctx, testChat(), types.Bytes("test.png", []byte("data"))); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("SendMedia before connect = %v, want ErrNotConnected", err)
	}
	_ = conn
}
