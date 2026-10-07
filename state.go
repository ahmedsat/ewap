package ewap

import (
	"context"

	"github.com/ahmedsat/ewap/types"
)

// stateWaiter is one WaitForState caller. ch is buffered (1) so setState
// never blocks on a waiter that has already walked away — it removes itself
// under c.mu on the way out, but only after the select returns.
type stateWaiter struct {
	states map[types.ClientState]struct{}
	ch     chan types.ClientState
}

// setState applies a lifecycle transition and publishes StateChanged. It
// returns false when the target equals the current state, so callers can skip
// emitting a redundant event (docs/api-design.md §5: apps must be able to
// treat states as edge-triggered).
//
// The event is emitted *after* c.mu is released: handlers run inline on this
// goroutine and are free to call State(), Subscribe, or WaitForState without
// deadlocking.
func (c *Client) setState(s types.ClientState, reason error) bool {
	c.mu.Lock()
	if c.state == s {
		c.mu.Unlock()
		return false
	}
	from := c.state
	c.state = s
	waiters := c.waiters
	c.waiters = nil
	c.mu.Unlock()

	for _, w := range waiters {
		if _, ok := w.states[s]; !ok {
			// Not the state this caller asked for: hand the waiter back so
			// later transitions can still wake it.
			c.mu.Lock()
			c.waiters = append(c.waiters, w)
			c.mu.Unlock()
			continue
		}
		select {
		case w.ch <- s:
		default:
		}
	}
	c.emit(StateChanged{From: from, To: s, Reason: reason})
	return true
}

// WaitForState blocks until the client is in one of the given states, or ctx
// is done. An already-current state returns immediately, so callers can use
// it as "ensure connected" without a race window.
func (c *Client) WaitForState(ctx context.Context, states ...types.ClientState) (types.ClientState, error) {
	w := &stateWaiter{
		states: make(map[types.ClientState]struct{}, len(states)),
		ch:     make(chan types.ClientState, 1),
	}
	for _, s := range states {
		w.states[s] = struct{}{}
	}

	c.mu.Lock()
	if _, ok := w.states[c.state]; ok {
		cur := c.state
		c.mu.Unlock()
		return cur, nil
	}
	c.waiters = append(c.waiters, w)
	c.mu.Unlock()

	// Remove ourselves on the way out; done in a defer so a ctx cancellation
	// cannot leak the waiter into the list.
	defer func() {
		c.mu.Lock()
		for i, x := range c.waiters {
			if x == w {
				c.waiters = append(c.waiters[:i], c.waiters[i+1:]...)
				break
			}
		}
		c.mu.Unlock()
	}()

	select {
	case s := <-w.ch:
		return s, nil
	case <-ctx.Done():
		return c.State(), ctx.Err()
	}
}

// State reports the current client state (always safe to call).
func (c *Client) State() types.ClientState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}
