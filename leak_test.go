package ewap

import (
	"context"
	"testing"

	"go.uber.org/goleak"

	"github.com/ahmedsat/ewap/internal/engine"
	"github.com/ahmedsat/ewap/types"
)

// M9: Stop must release every goroutine the account started, including the
// event dispatcher, workers and any pending reconnect.
func TestStopLeavesNoGoroutines(t *testing.T) {
	defer goleak.VerifyNone(t)
	app := newTestApp(t)
	useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)
	acc.Stop()
	if err := app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// M9: a reconnect pending when Stop is called must not keep the account alive
// or leave a timer goroutine behind.
func TestStopWithPendingReconnectLeavesNoGoroutines(t *testing.T) {
	defer goleak.VerifyNone(t)
	app := newTestApp(t)
	app.opts.Reconnect.MinBackoff = 1 << 62 // effectively never fires
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	conn.Emit(engine.Disconnected{})
	waitState(t, acc, types.AccountBackoff)
	acc.Stop()
	if err := app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// M9: closing the app with a connected account must release the account's
// goroutines as well.
func TestCloseWithConnectedAccountLeavesNoGoroutines(t *testing.T) {
	defer goleak.VerifyNone(t)
	app := newTestApp(t)
	useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)
	if err := app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// M9: a subscriber must not leak the dispatcher after it is closed.
func TestUnsubscribedAccountClosesBus(t *testing.T) {
	defer goleak.VerifyNone(t)
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(8))
	conn.Emit(msgEvent("LEAK-1", "goroutines, where art thou", testSender(1), false))
	sub.Close()
	acc.Stop()
	if err := app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
