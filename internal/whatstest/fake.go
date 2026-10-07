// Package whatstest provides a fake network transport for ewap's tests.
//
// It exists so that package ewap can exercise Start/Stop/Restart/Logout and
// the pairing flow without a socket — and, just as importantly, so that no
// test outside internal/whatslog or internal/ewap has to name whatsmeow
// event types: the Emit* helpers below are the only vocabulary tests need.
package whatstest

import (
	"context"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Fake is the transport double. The zero value is not usable; call New.
type Fake struct {
	mu       sync.Mutex
	handlers map[uint32]func(any)
	nextID   uint32

	// ConnectErr is returned by ConnectContext when set (use it to drive
	// the reconnect/backoff paths).
	ConnectErr error
	// PairCode is what PairWithCode returns.
	PairCode string
	// PairErr is returned by PairWithCode when set.
	PairErr error

	ConnectCalls int
	Disconnects  int
	Logouts      int
	Connected    bool
	RemovedIDs   []uint32
}

// New builds an empty fake.
func New() *Fake {
	return &Fake{handlers: map[uint32]func(any){}}
}

// ConnectContext records the call and reports the configured error.
func (f *Fake) ConnectContext(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ConnectCalls++
	if f.ConnectErr != nil {
		f.Connected = false
		return f.ConnectErr
	}
	f.Connected = true
	return nil
}

// Disconnect records the call and drops the connected flag. Like the real
// transport it emits no event.
func (f *Fake) Disconnect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Disconnects++
	f.Connected = false
}

// IsConnected reports the fake's connection flag.
func (f *Fake) IsConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Connected
}

// AddEventHandler registers a callback and returns its id.
func (f *Fake) AddEventHandler(fn func(any)) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.handlers[f.nextID] = fn
	return f.nextID
}

// RemoveEventHandler drops a callback by id.
func (f *Fake) RemoveEventHandler(id uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.RemovedIDs = append(f.RemovedIDs, id)
	delete(f.handlers, id)
}

// PairWithCode records the call and returns the configured code/error.
func (f *Fake) PairWithCode(ctx context.Context, phone string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.PairErr != nil {
		return "", f.PairErr
	}
	if f.PairCode == "" {
		return "ABC1-2345", nil
	}
	return f.PairCode, nil
}

// Logout records the call and clears the connected flag.
func (f *Fake) Logout(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Logouts++
	f.Connected = false
	return nil
}

// Calls reports how many times ConnectContext ran (the reconnect tests
// assert on it).
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ConnectCalls
}

// Emit delivers a raw event to every registered handler, synchronously.
func (f *Fake) Emit(evt any) {
	f.mu.Lock()
	handlers := make([]func(any), 0, len(f.handlers))
	for _, fn := range f.handlers {
		handlers = append(handlers, fn)
	}
	f.mu.Unlock()
	for _, fn := range handlers {
		fn(evt)
	}
}

// EmitConnected pretends the socket came up.
func (f *Fake) EmitConnected() { f.Emit(&events.Connected{}) }

// EmitDisconnected pretends the socket dropped.
func (f *Fake) EmitDisconnected() { f.Emit(&events.Disconnected{}) }

// EmitQR feeds one QR rotation with the given codes.
func (f *Fake) EmitQR(codes ...string) { f.Emit(&events.QR{Codes: codes}) }

// EmitPairSuccess pretends the phone scanned a QR for phone.
func (f *Fake) EmitPairSuccess(phone string) {
	f.Emit(&events.PairSuccess{ID: types.NewJID(phone, types.DefaultUserServer)})
}

// EmitLoggedOut pretends the server invalidated the session.
func (f *Fake) EmitLoggedOut() {
	f.Emit(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})
}

// EmitStreamReplaced pretends another device took the connection.
func (f *Fake) EmitStreamReplaced() { f.Emit(&events.StreamReplaced{}) }

// EmitTemporaryBan pretends the account was temporarily banned.
func (f *Fake) EmitTemporaryBan(dur time.Duration) {
	f.Emit(&events.TemporaryBan{Code: events.TempBanReason(2), Expire: dur})
}
