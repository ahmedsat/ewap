package ewap

import (
	"context"
	"log/slog"

	"go.mau.fi/whatsmeow"
	waStore "go.mau.fi/whatsmeow/store"

	"github.com/ahmedsat/ewap/internal/whatslog"
)

// transport is the slice of the whatsmeow client the lifecycle actually uses.
// Keeping it narrow is what lets Start/Stop/PairWithCode be tested without a
// socket: package internal/whatstest provides a fake, and the real adapter
// below is a one-liner over *whatsmeow.Client.
type transport interface {
	ConnectContext(ctx context.Context) error
	Disconnect()
	IsConnected() bool
	AddEventHandler(func(any)) uint32
	RemoveEventHandler(id uint32)
	// PairWithCode drives the "link a phone" code flow and returns the code
	// the user types into WhatsApp. The adapter owns the whatsmeow-specific
	// arguments so callers never see them.
	PairWithCode(ctx context.Context, phone string) (string, error)
	Logout(ctx context.Context) error
}

// waTransport adapts *whatsmeow.Client to transport.
type waTransport struct{ *whatsmeow.Client }

// AddEventHandler adapts the plain func to whatsmeow's named type: the
// upstream signature takes its own EventHandler defined type, so the simple
// method promotion of the embedded client does not satisfy transport.
func (t waTransport) AddEventHandler(fn func(any)) uint32 {
	return t.Client.AddEventHandler(whatsmeow.EventHandler(fn))
}

// RemoveEventHandler drops a handler by id; whatsmeow reports whether it was
// found, which nobody here needs (a double Stop is already idempotent).
func (t waTransport) RemoveEventHandler(id uint32) {
	_ = t.Client.RemoveEventHandler(id)
}

// PairWithCode maps to whatsmeow's PairPhone. showPushNotification is true
// because the whole point of the flow is that the phone buzzes; the display
// name is the app's identity from Config.
func (t waTransport) PairWithCode(ctx context.Context, phone string) (string, error) {
	return t.PairPhone(ctx, phone, true, whatsmeow.PairClientUnknown, "")
}

// newWATransport builds the production transport. whatsmeow's own automatic
// reconnection is turned off here: ewap owns the backoff policy
// (Config.Reconnect), and two reconnect loops fighting over one socket would
// show up as duplicate StateChanged storms.
func newWATransport(dev *waStore.Device, log *slog.Logger) transport {
	c := whatsmeow.NewClient(dev, whatslog.New(log))
	c.EnableAutoReconnect = false
	c.InitialAutoReconnect = false
	return waTransport{Client: c}
}

// Compile-time proof that the adapter satisfies the seam (a signature drift
// upstream would otherwise surface only at Start).
var _ transport = waTransport{}
