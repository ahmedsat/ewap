package ewap

import (
	"log/slog"
	"sync"
	"sync/atomic"
)

// Subscription is a stream of account events. Close it when done; it is safe to
// close more than once.
type Subscription struct {
	C <-chan Event

	bus *eventBus
	sub *subscriber
}

// Close stops delivery and closes C. It is idempotent.
func (s *Subscription) Close() {
	if s == nil || s.bus == nil {
		return
	}
	s.bus.unsubscribe(s.sub)
}

// Dropped reports how many events were discarded because this subscriber could
// not keep up. It stays zero with BlockOnFull.
func (s *Subscription) Dropped() int64 {
	if s == nil || s.sub == nil {
		return 0
	}
	return s.sub.dropped.Load()
}

type subConfig struct {
	max   int
	block bool
}

// SubOption tunes a subscription.
type SubOption func(*subConfig)

// DropOldest keeps the newest events when a subscriber is slow. This is the
// default. max is the channel buffer; values <= 0 use 256.
func DropOldest(max int) SubOption {
	return func(c *subConfig) {
		c.max = max
		c.block = false
	}
}

// BlockOnFull applies backpressure: publishing waits for the subscriber to
// read. This can stall event processing, so use it only for consumers that
// always drain.
func BlockOnFull() SubOption {
	return func(c *subConfig) {
		c.block = true
	}
}

// Buffer sets the subscriber channel size. It composes with DropOldest and
// BlockOnFull; values <= 0 use 256.
func Buffer(max int) SubOption {
	return func(c *subConfig) {
		c.max = max
	}
}

type subscriber struct {
	ch      chan Event
	block   bool
	log     *slog.Logger
	dropped atomic.Int64

	// closedCh is closed before ch so a blocked publisher wakes up and lets
	// close acquire mu before the channel is closed.
	closedCh  chan struct{}
	closeOnce sync.Once

	// mu guards isClosed and the close of ch. Publishers hold it for reading,
	// so close cannot race a send on a closed channel.
	mu       sync.RWMutex
	isClosed bool
}

// push delivers ev, dropping the oldest queued event when the buffer is full.
// done lets a stopping account unblock a backpressured send.
func (s *subscriber) push(ev Event, done <-chan struct{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.isClosed {
		return
	}

	if s.block {
		select {
		case s.ch <- ev:
		case <-done:
		case <-s.closedCh:
		}
		return
	}

	for {
		select {
		case s.ch <- ev:
			return
		default:
		}
		select {
		case <-s.ch:
			if n := s.dropped.Add(1); n == 1 && s.log != nil {
				s.log.Debug("ewap: event subscriber is slow, dropping oldest events")
			}
		default:
		}
	}
}

// close wakes blocked publishers, then closes the delivery channel.
func (s *subscriber) close() {
	s.closeOnce.Do(func() { close(s.closedCh) })
	s.mu.Lock()
	if !s.isClosed {
		s.isClosed = true
		close(s.ch)
	}
	s.mu.Unlock()
}

// eventBus fans one account's events out to subscribers and persistent
// handlers. It survives Stop; handlers stay registered, subscriptions do not.
type eventBus struct {
	mu       sync.Mutex
	subs     map[*subscriber]struct{}
	handlers map[uint64]func(Event)
	nextID   uint64
	closed   bool
	log      *slog.Logger
}

func newEventBus(logger *slog.Logger) *eventBus {
	return &eventBus{
		subs:     make(map[*subscriber]struct{}),
		handlers: make(map[uint64]func(Event)),
		log:      logger,
	}
}

func (b *eventBus) subscribe(opts ...SubOption) *Subscription {
	cfg := subConfig{max: 256}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.max <= 0 {
		cfg.max = 256
	}
	sub := &subscriber{
		ch:       make(chan Event, cfg.max),
		block:    cfg.block,
		log:      b.log,
		closedCh: make(chan struct{}),
	}
	b.mu.Lock()
	b.subs[sub] = struct{}{}
	b.mu.Unlock()
	return &Subscription{C: sub.ch, bus: b, sub: sub}
}

func (b *eventBus) unsubscribe(sub *subscriber) {
	if sub == nil {
		return
	}
	b.mu.Lock()
	_, ok := b.subs[sub]
	if ok {
		delete(b.subs, sub)
	}
	b.mu.Unlock()
	if ok {
		sub.close()
	}
}

// on registers a handler that survives Stop/Start. The returned function
// removes it.
func (b *eventBus) on(handler func(Event)) func() {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.handlers[id] = handler
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.handlers, id)
		b.mu.Unlock()
	}
}

func (b *eventBus) publish(ev Event, done <-chan struct{}) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	subs := make([]*subscriber, 0, len(b.subs))
	for sub := range b.subs {
		subs = append(subs, sub)
	}
	handlers := make([]func(Event), 0, len(b.handlers))
	for _, h := range b.handlers {
		handlers = append(handlers, h)
	}
	b.mu.Unlock()

	for _, sub := range subs {
		sub.push(ev, done)
	}
	for _, h := range handlers {
		select {
		case <-done:
			return
		default:
		}
		h(ev)
	}
}

// closeAll closes every current subscription and refuses further delivery until
// reopen. Handlers stay registered so On* survives a restart.
func (b *eventBus) closeAll() {
	b.mu.Lock()
	b.closed = true
	subs := b.subs
	b.subs = make(map[*subscriber]struct{})
	b.mu.Unlock()
	for sub := range subs {
		sub.close()
	}
}

func (b *eventBus) reopen() {
	b.mu.Lock()
	b.closed = false
	b.mu.Unlock()
}

// eventQueue is an unbounded FIFO between whatsmeow's dispatch goroutine and the
// account's single publishing goroutine. It is never the place where events are
// dropped: subscriber policy decides that. Closing it discards anything still
// queued, because a stopped account must not run handlers.
type eventQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []any
	closed bool
}

func newEventQueue() *eventQueue {
	q := &eventQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *eventQueue) push(ev any) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.items = append(q.items, ev)
	q.cond.Signal()
	return true
}

func (q *eventQueue) pop() (any, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return nil, false
	}
	ev := q.items[0]
	q.items[0] = nil
	q.items = q.items[1:]
	return ev, true
}

func (q *eventQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.items = nil
	q.cond.Broadcast()
	q.mu.Unlock()
}
