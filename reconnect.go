package ewap

import (
	"context"
	"math/rand"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// backoffDelay returns how long to wait before retry `attempt` (1-based).
//
// The delay doubles from MinBackoff up to MaxBackoff and is then jittered
// into [delay/2, delay): without jitter, every client that lost the same
// tower would come back in lockstep and knock it over again; the lower half
// of the window keeps a single client responsive.
func backoffDelay(p ReconnectPolicy, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := p.MinBackoff
	if d <= 0 {
		d = time.Second
	}
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= p.MaxBackoff {
			d = p.MaxBackoff
			break
		}
	}
	if p.MaxBackoff > 0 && d > p.MaxBackoff {
		d = p.MaxBackoff
	}
	if d <= 1 {
		return d
	}
	// Equal jitter: [d/2, d).
	return d/2 + time.Duration(rand.Int63n(int64(d/2))) //nolint:gosec // jitter, not crypto
}

// reconnectLoop owns reconnection for one Start: it waits for a disconnect
// signal, then retries with backoff until the socket comes back, the policy
// gives up, or the background context is cancelled (Stop, logout, ban).
func (c *Client) reconnectLoop(ctx context.Context, ch <-chan error) {
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-ch:
			c.retryUntilUp(ctx, reason)
		}
	}
}

// retryUntilUp runs one outage's retry cycle. It returns when the connection
// is back, the policy is exhausted, or ctx is cancelled — never on a
// transient failure, which just counts as another attempt.
func (c *Client) retryUntilUp(ctx context.Context, reason error) {
	p := c.cfg.Reconnect
	for attempt := 1; ; attempt++ {
		if p.MaxAttempts > 0 && attempt > p.MaxAttempts {
			// Give up on this outage but keep watching: a later disconnect
			// (after a manual Restart) should still be handled.
			c.setState(types.StateDisconnected, reason)
			return
		}

		c.setState(types.StateBackoff, reason)
		delay := backoffDelay(p, attempt)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}

		c.setState(types.StateConnecting, nil)
		tr := c.transport()
		if tr == nil {
			return // Stop() won the race; nothing left to reconnect
		}
		if err := tr.ConnectContext(ctx); err != nil {
			c.cfg.Logger.Warn("reconnect attempt failed",
				"attempt", attempt, "delay", delay, "err", err)
			continue
		}
		// Connected: events.Connected moves us to StateConnected and the
		// loop goes back to waiting for the next outage.
		return
	}
}

// transport returns the live transport, or nil while stopped.
func (c *Client) transport() transport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tr
}
