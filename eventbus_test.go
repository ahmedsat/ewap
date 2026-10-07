package ewap

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// newTestClient builds a Client with only the bus wired, which is all the
// bus tests touch.
func newTestClient() *Client {
	return &Client{bus: newEventBus(nil)}
}

func TestBusFanOutOrder(t *testing.T) {
	c := newTestClient()
	const n = 1000

	subs := []*Subscription{c.Subscribe(), c.Subscribe()}
	var wg sync.WaitGroup
	for i, s := range subs {
		wg.Add(1)
		go func(i int, s *Subscription) {
			defer wg.Done()
			var got []string
			for ev := range s.C {
				got = append(got, ev.(Typing).Chat.Server)
				if len(got) == n {
					break
				}
			}
			// Every subscriber must see exactly the same sequence: the bus
			// preserves emission order per subscriber.
			for k := 0; k < n; k++ {
				if got[k] != strconv.Itoa(k) {
					t.Errorf("sub %d: event %d = %s", i, k, got[k])
					return
				}
			}
		}(i, s)
	}

	for k := 0; k < n; k++ {
		c.emit(Typing{Chat: jidForTest(k)})
	}
	wg.Wait()
}

func TestBusDropOldestUnderPressure(t *testing.T) {
	c := newTestClient()
	// Buffer of 4 with nobody reading: 100 emits must not block, and the
	// subscriber must still be holding the most recent events.
	s := c.Subscribe(DropOldest(4))
	defer s.Close()

	for i := 0; i < 100; i++ {
		done := make(chan struct{})
		go func(i int) {
			c.emit(Typing{Chat: jidForTest(i)})
			close(done)
		}(i)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("emit %d blocked despite the drop policy", i)
		}
	}

	if got := len(s.C); got != 4 {
		t.Errorf("buffered = %d, want 4 (drop-oldest keeps the cap)", got)
	}
	if n := c.bus.dropCount(); n == 0 {
		t.Error("drop counter did not move")
	}
	// What survived must be the tail, not the head.
	last := <-s.C
	if last.(Typing).Chat.Server != "96" {
		t.Errorf("oldest survivor = %s, want 96 (events 0..95 dropped)", last.(Typing).Chat.Server)
	}
}

func TestBusBlockOnFullAppliesBackpressure(t *testing.T) {
	c := newTestClient()
	const n = 50
	s := c.Subscribe(BlockOnFull())
	defer s.Close()

	// Read with BlockOnFull: nothing may be dropped, and every emit must
	// complete even though the consumer is slower than the producer.
	var got []string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ev := range s.C {
			got = append(got, ev.(Typing).Chat.Server)
			if len(got) == n {
				return
			}
		}
	}()

	var wgEmit sync.WaitGroup
	for i := 0; i < n; i++ {
		wgEmit.Add(1)
		go func(i int) {
			defer wgEmit.Done()
			c.emit(Typing{Chat: jidForTest(i)})
		}(i)
	}
	wgEmit.Wait()

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("consumer stuck after %d/%d events", len(got), n)
	}
	if c.bus.dropCount() != 0 {
		t.Errorf("BlockOnFull dropped %d events", c.bus.dropCount())
	}
}

func TestBusCloseSemantics(t *testing.T) {
	c := newTestClient()
	s := c.Subscribe()

	s.Close()
	// Double close must not panic.
	s.Close()

	if _, open := <-s.C; open {
		t.Error("channel still open after Close")
	}
	// Emitting to a closed subscription must be a silent no-op, not a panic.
	c.emit(Typing{})
	c.emit(Typing{})

	// The subscription must be gone from the bus.
	c.bus.mu.RLock()
	n := len(c.bus.subs)
	c.bus.mu.RUnlock()
	if n != 0 {
		t.Errorf("bus still tracks %d subscriptions", n)
	}
}

func TestBusCloseDuringDispatchNoPanic(t *testing.T) {
	c := newTestClient()
	// Hammer Subscribe/Close while emitting: the failure mode this guards
	// is "send on closed channel" inside deliver.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			s := c.Subscribe()
			go func() {
				for range s.C {
				}
			}()
			time.Sleep(time.Microsecond)
			s.Close()
		}
	}()

	for i := 0; i < 5000; i++ {
		c.emit(Typing{Chat: jidForTest(i)})
	}
	close(stop)
	wg.Wait()
}

func TestBusHandlerRegisterAndUnsubscribe(t *testing.T) {
	c := newTestClient()
	var hits atomic.Int64

	un := c.On(func(Event) { hits.Add(1) })
	// Typed helper: must only fire for its own event type.
	onMessage := c.OnMessage(func(IncomingMessage) { hits.Add(100) })

	// Generic On fires for both events (1+1), the typed helper only for
	// IncomingMessage (100): 102 total.
	c.emit(Typing{})
	c.emit(IncomingMessage{})
	if got := hits.Load(); got != 102 {
		t.Errorf("hits = %d, want 102", got)
	}

	un()
	onMessage()
	c.emit(Typing{})
	c.emit(IncomingMessage{})
	if got := hits.Load(); got != 102 {
		t.Errorf("hits after unsubscribe = %d, want 102 (no more callbacks)", got)
	}
}

func TestBusUnsubscribeMidDispatch(t *testing.T) {
	c := newTestClient()
	// A handler that unsubscribes itself while the bus is dispatching must
	// not deadlock (dispatch runs handlers outside the bus lock).
	var once sync.Once
	var off func()
	off = c.On(func(Event) {
		once.Do(off)
	})
	for i := 0; i < 10; i++ {
		done := make(chan struct{})
		go func() { c.emit(Typing{}); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("emit deadlocked with a self-unsubscribing handler")
		}
	}
}

func TestBusShutdownClosesSubscriptions(t *testing.T) {
	c := newTestClient()
	s1 := c.Subscribe()
	s2 := c.Subscribe(BlockOnFull())

	c.bus.shutdown()

	for _, s := range []*Subscription{s1, s2} {
		if _, open := <-s.C; open {
			t.Error("subscription channel open after shutdown")
		}
	}
	// Post-shutdown subscribe returns a closed channel immediately.
	s3 := c.Subscribe()
	if _, open := <-s3.C; open {
		t.Error("subscribe after shutdown returned an open channel")
	}
	// And emit is inert.
	c.emit(Typing{})
}

func TestBus10kEventsSingleConsumer(t *testing.T) {
	c := newTestClient()
	s := c.Subscribe(DropOldest(1024))
	defer s.Close()

	const n = 10000
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		count := 0
		for range s.C {
			count++
		}
		if count > n {
			t.Errorf("received %d events, sent %d", count, n)
		}
	}()

	for i := 0; i < n; i++ {
		c.emit(Typing{Chat: jidForTest(i)})
	}
	s.Close() // terminates the range; no panic on the concurrent emit path
	wg.Wait()
}

// jidForTest builds a JID whose Server field encodes i, so tests can assert
// ordering without adding a counter field to the event payload.
func jidForTest(i int) types.JID { return types.JID{Server: strconv.Itoa(i)} }
