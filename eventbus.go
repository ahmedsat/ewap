package ewap

import (
	"log/slog"
	"sync"
	"sync/atomic"
)

// defaultSubBuffer is the default subscription buffer documented in
// docs/api-design.md §7 (Subscription "default buffer 256").
const defaultSubBuffer = 256

// dropLogInterval is how often (in dropped events) the bus repeats its
// `bus.dropped` warning. Logging every drop would itself become the
// incident; logging never would hide one.
const dropLogInterval = 1000

// SubOption configures a Subscription.
type SubOption func(*subConfig)

type subConfig struct {
	buffer int
	block  bool
}

// DropOldest sets the drop policy (the default): when the buffer is full the
// oldest queued event is discarded to make room. max <= 0 keeps the default
// buffer of 256.
func DropOldest(max int) SubOption {
	return func(c *subConfig) {
		if max > 0 {
			c.buffer = max
		}
		c.block = false
	}
}

// BlockOnFull switches the subscription to backpressure: emit blocks until
// the consumer catches up instead of dropping (see docs/api-design.md §7.1).
func BlockOnFull() SubOption {
	return func(c *subConfig) { c.block = true }
}

// Subscription is a buffered live stream of events. Events arrive in the
// order the bus emitted them; Close unregisters it and closes C so a
// `for ev := range sub.C` loop terminates.
type Subscription struct {
	// C is the delivery channel. B is the configured buffer size.
	C <-chan Event
	B int

	bus    *eventBus
	ch     chan Event
	abort  chan struct{} // closed by Close to release a blocked emit
	block  bool          // BlockOnFull policy (see SubOption)
	mu     sync.RWMutex  // guards closed + serializes sends against close(ch)
	closed bool
	once   sync.Once
}

// Close unregisters the subscription and closes C. It is idempotent and safe
// to call concurrently with the bus emitting — including after the bus itself
// already closed this subscription on Stop.
func (s *Subscription) Close() { s.closeOnce() }

// closeOnce is Close's body, named so the subscribe-while-stopped path can
// consume the same sync.Once (and therefore leave Close as a no-op) instead
// of closing the channels a second time.
func (s *Subscription) closeOnce() {
	s.once.Do(func() {
		// abort first: a deliver() that is blocked in BlockOnFull mode must
		// wake up before we can take the write lock and close the channel.
		close(s.abort)
		s.bus.mu.Lock()
		delete(s.bus.subs, s)
		s.bus.mu.Unlock()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.ch)
		s.bus.logDrops()
	})
}

// deliver hands one event to the subscription. It never blocks forever: in
// BlockOnFull mode the send races with abort, so a closed subscription cannot
// wedge the dispatch loop.
func (s *Subscription) deliver(ev Event) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return
	}
	if s.block {
		select {
		case s.ch <- ev:
		case <-s.abort:
		}
		s.mu.RUnlock()
		return
	}
	select {
	case s.ch <- ev:
	default:
		// Buffer full: free the oldest slot, then retry once. The retry's
		// default branch only fires when a concurrent consumer already
		// refilled the slot, in which case dropping this event is correct.
		select {
		case <-s.ch:
			s.bus.countDrop()
		default:
		}
		select {
		case s.ch <- ev:
		default:
			s.bus.countDrop()
		}
	}
	s.mu.RUnlock()
}

// busHandler is a callback registered through On. id makes unsubscribe O(1)
// without caring whether the caller already ran it.
type busHandler struct {
	id uint64
	fn func(Event)
}

// eventBus fans one event out to every subscription and handler. It is the
// only place that owns the subscriber set; dispatch never holds a lock while
// delivering, so a slow or vanished subscriber cannot stall the others.
type eventBus struct {
	log *slog.Logger

	mu       sync.RWMutex
	subs     map[*Subscription]struct{}
	handlers map[uint64]func(Event)
	nextID   uint64
	closed   bool

	dropped atomic.Int64
}

func newEventBus(log *slog.Logger) *eventBus {
	if log == nil {
		log = slog.Default()
	}
	return &eventBus{
		log:      log,
		subs:     make(map[*Subscription]struct{}),
		handlers: make(map[uint64]func(Event)),
	}
}

// subscribe registers a new subscription. A bus that was already shut down
// hands back an already-closed subscription, so callers do not need a
// separate "client stopped" branch.
func (b *eventBus) subscribe(cfg subConfig) *Subscription {
	s := &Subscription{
		B:     cfg.buffer,
		bus:   b,
		ch:    make(chan Event, cfg.buffer),
		abort: make(chan struct{}),
		block: cfg.block,
	}
	s.C = s.ch

	b.mu.Lock()
	if !b.closed {
		b.subs[s] = struct{}{}
		b.mu.Unlock()
		return s
	}
	b.mu.Unlock()
	// Shutting down: hand back a subscription that is already closed and
	// whose Once is spent, so the caller's deferred Close stays harmless.
	s.closeOnce()
	return s
}

// addHandler registers a callback and returns its id for removal.
func (b *eventBus) addHandler(fn func(Event)) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0
	}
	b.nextID++
	id := b.nextID
	b.handlers[id] = fn
	return id
}

// removeHandler unregisters a callback. Safe to call twice.
func (b *eventBus) removeHandler(id uint64) {
	if id == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.handlers, id)
}

// dispatch fans one event out. Subscribers and handlers are snapshotted under
// the read lock and delivered after releasing it, so handlers are free to
// Subscribe/Close/Unsubscribe without deadlocking.
func (b *eventBus) dispatch(ev Event) {
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return
	}
	subs := make([]*Subscription, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	hs := make([]func(Event), 0, len(b.handlers))
	for _, fn := range b.handlers {
		hs = append(hs, fn)
	}
	b.mu.RUnlock()

	for _, s := range subs {
		s.deliver(ev)
	}
	// Handlers run inline on the dispatch goroutine (docs/api-design.md §7):
	// they are expected to be fast; anything heavier fans out to its own
	// goroutine from here.
	for _, fn := range hs {
		fn(ev)
	}
}

// shutdown stops dispatch and closes every subscription channel so range
// loops in apps terminate (docs/api-design.md §7.1). Handlers registered
// through On are kept: Restart re-arms them, only subscriptions have to be
// created again.
func (b *eventBus) shutdown() {
	b.mu.Lock()
	b.closed = true
	subs := make([]*Subscription, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()

	for _, s := range subs {
		s.Close()
	}
	b.logDrops()
}

// reopen re-arms the bus after shutdown. Existing subscriptions stay closed
// (their channels are gone); new Subscribe calls work again. The dropped
// counter is deliberately preserved — it measures the lifetime of the client,
// not of one connection.
func (b *eventBus) reopen() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = false
}

// countDrop records one discarded event and repeats the warning periodically.
func (b *eventBus) countDrop() {
	n := b.dropped.Add(1)
	if n%dropLogInterval == 0 {
		b.logDrops()
	}
}

// logDrops reports the running drop total under the key the docs promise
// (bus.dropped) and resets nothing — it is a lifetime counter.
func (b *eventBus) logDrops() {
	if n := b.dropped.Load(); n > 0 {
		b.log.Warn("event bus dropped events", "bus.dropped", n)
	}
}

// dropCount is the lifetime drop total, exported to tests only.
func (b *eventBus) dropCount() int64 { return b.dropped.Load() }

// Subscribe registers a new subscription. Events arrive in emission order;
// Close (or Stop) closes the channel. See docs/api-design.md §7.
func (c *Client) Subscribe(opts ...SubOption) *Subscription {
	var cfg subConfig
	cfg.buffer = defaultSubBuffer
	for _, o := range opts {
		o(&cfg)
	}
	return c.bus.subscribe(cfg)
}

// On registers a generic handler and returns an unsubscribe function. The
// handler runs on the dispatch goroutine — keep it fast.
func (c *Client) On(handler func(Event)) func() {
	id := c.bus.addHandler(handler)
	return func() { c.bus.removeHandler(id) }
}

// OnMessage registers a handler for IncomingMessage only.
func (c *Client) OnMessage(h func(IncomingMessage)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(IncomingMessage); ok {
			h(v)
		}
	})
}

// OnUpdated registers a handler for MessageUpdated only.
func (c *Client) OnUpdated(h func(MessageUpdated)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(MessageUpdated); ok {
			h(v)
		}
	})
}

// OnReceipt registers a handler for Receipt only.
func (c *Client) OnReceipt(h func(Receipt)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(Receipt); ok {
			h(v)
		}
	})
}

// OnTyping registers a handler for Typing only.
func (c *Client) OnTyping(h func(Typing)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(Typing); ok {
			h(v)
		}
	})
}

// OnPresence registers a handler for PresenceChanged only.
func (c *Client) OnPresence(h func(PresenceChanged)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(PresenceChanged); ok {
			h(v)
		}
	})
}

// OnGroupUpdate registers a handler for GroupChanged only.
func (c *Client) OnGroupUpdate(h func(GroupChanged)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(GroupChanged); ok {
			h(v)
		}
	})
}

// OnState registers a handler for StateChanged only.
func (c *Client) OnState(h func(StateChanged)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(StateChanged); ok {
			h(v)
		}
	})
}

// OnPairQR registers a handler for QRReceived only.
func (c *Client) OnPairQR(h func(QRReceived)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(QRReceived); ok {
			h(v)
		}
	})
}

// OnMediaProgress registers a handler for MediaProgress only.
func (c *Client) OnMediaProgress(h func(MediaProgress)) func() {
	return c.On(func(ev Event) {
		if v, ok := ev.(MediaProgress); ok {
			h(v)
		}
	})
}

// emit publishes one event to every subscriber and handler. It is the only
// producer the bus ever sees, so ordering rules are enforceable here.
func (c *Client) emit(ev Event) { c.bus.dispatch(ev) }
