// Package fake provides an in-memory engine.Conn for tests. It records calls
// and lets tests inject the engine events that would normally come from
// whatsmeow.
package fake

import (
	"context"
	"sync"
	"time"

	"github.com/ahmedsat/ewap/internal/engine"
)

type handler struct {
	id uint32
	fn func(any)
}

// Conn is a scriptable engine.Conn.
type Conn struct {
	mu       sync.Mutex
	handlers []handler
	nextID   uint32
	calls    []string

	// Behavior knobs. Set them before the account starts.
	ConnectErr     error
	LogoutErr      error
	PairErr        error
	PairItems      []engine.QRItem
	PairCode       string
	PairExpires    time.Time
	PairQRBlock    bool // keep the QR channel open until pairing is cancelled
	PairPhoneBlock bool // block PairPhone until the connection context ends
	SuppressEvent  bool // when true, Connect does not emit Connected

	connected bool
	loggedIn  bool
}

// New returns an empty fake connection.
func New() *Conn {
	return &Conn{
		PairCode: "ABCD-1234",
	}
}

// Calls returns a copy of the recorded method names, in order.
func (c *Conn) Calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.calls))
	copy(out, c.calls)
	return out
}

// CallCount returns how many times method was called.
func (c *Conn) CallCount(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, call := range c.calls {
		if call == method {
			n++
		}
	}
	return n
}

func (c *Conn) record(method string) {
	c.calls = append(c.calls, method)
}

func (c *Conn) Connect(ctx context.Context) error {
	c.mu.Lock()
	c.record("Connect")
	err := c.ConnectErr
	suppress := c.SuppressEvent
	c.mu.Unlock()

	if err != nil {
		return err
	}
	c.mu.Lock()
	c.connected = true
	c.loggedIn = true
	c.mu.Unlock()
	if !suppress {
		c.Emit(engine.Connected{})
	}
	return nil
}

func (c *Conn) Disconnect() {
	c.mu.Lock()
	c.record("Disconnect")
	c.connected = false
	c.mu.Unlock()
}

func (c *Conn) Logout(ctx context.Context) error {
	c.mu.Lock()
	c.record("Logout")
	err := c.LogoutErr
	if err == nil {
		c.connected = false
		c.loggedIn = false
	}
	c.mu.Unlock()
	return err
}

func (c *Conn) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

func (c *Conn) IsLoggedIn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loggedIn
}

func (c *Conn) PairQR(connCtx, pairCtx context.Context) (<-chan engine.QRItem, error) {
	c.mu.Lock()
	c.record("PairQR")
	items := append([]engine.QRItem(nil), c.PairItems...)
	err := c.PairErr
	block := c.PairQRBlock
	c.mu.Unlock()

	if err != nil {
		return nil, err
	}
	ch := make(chan engine.QRItem, len(items))
	for _, item := range items {
		ch <- item
	}
	if block {
		go func() {
			<-pairCtx.Done()
			close(ch)
		}()
		return ch, nil
	}
	close(ch)
	return ch, nil
}

func (c *Conn) PairPhone(connCtx context.Context, phone string) (string, time.Time, error) {
	c.mu.Lock()
	c.record("PairPhone")
	code, expires, err := c.PairCode, c.PairExpires, c.PairErr
	block := c.PairPhoneBlock
	c.mu.Unlock()
	if block {
		<-connCtx.Done()
		return "", time.Time{}, connCtx.Err()
	}
	if err != nil {
		return "", time.Time{}, err
	}
	if expires.IsZero() {
		expires = time.Now().Add(engine.PairingCodeTTL)
	}
	return code, expires, nil
}

func (c *Conn) AddEventHandler(fn func(any)) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	c.handlers = append(c.handlers, handler{id: c.nextID, fn: fn})
	return c.nextID
}

func (c *Conn) RemoveEventHandler(id uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.handlers {
		if c.handlers[i].id == id {
			c.handlers = append(c.handlers[:i], c.handlers[i+1:]...)
			return
		}
	}
}

// Emit delivers ev to every registered handler, in registration order.
func (c *Conn) Emit(ev any) {
	c.mu.Lock()
	handlers := make([]func(any), len(c.handlers))
	for i, h := range c.handlers {
		handlers[i] = h.fn
	}
	c.mu.Unlock()
	for _, h := range handlers {
		h(ev)
	}
}

// HandlerCount reports how many handlers are currently registered.
func (c *Conn) HandlerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.handlers)
}
