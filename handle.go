package ewap

import (
	"errors"

	iewap "github.com/ahmedsat/ewap/internal/ewap"
	"github.com/ahmedsat/ewap/types"
)

// handleRaw is the whatsmeow callback installed by Start. It only hands the
// raw event to the translator (internal/ewap — the single place allowed to
// name upstream event types) and then runs the result through the lifecycle
// reactions and the bus.
func (c *Client) handleRaw(evt any) {
	c.handleEvents(iewap.Translate(evt))
}

// handleEvents applies each event to the state machine, then to the store,
// then publishes it. Both run before the emit on purpose: a subscriber
// handling StateChanged must already observe the state the reaction
// produced, and one handling IncomingMessage must already find the row —
// otherwise "the event says X but State()/the store says Y" races appear in
// every app.
func (c *Client) handleEvents(evs []Event) {
	for _, ev := range evs {
		// A history batch is work, not a notification: it is folded into
		// the store and reported as progress events, and the protobuf it
		// carries never reaches subscribers.
		if batch, ok := ev.(iewap.HistorySyncBatch); ok {
			c.foldHistorySync(batch)
			continue
		}
		c.ingestOne(ev, true)
	}
}

// ingestOne runs one translated event through the lifecycle reaction and the
// store, and publishes it when asked. Publishing comes last so a subscriber
// always observes the state and the rows the event produced (see the
// handleEvents comment); history imports ask not to publish, because a
// restore is reported as progress, not as thousands of message events.
func (c *Client) ingestOne(ev Event, publish bool) bool {
	ev = c.react(ev)
	ev, ok := c.persist(ev)
	if ok && publish {
		c.emit(ev)
	}
	return ok
}

// react lets the lifecycle respond to one event and may rewrite it (the
// rewritten value is what gets published). It never takes c.lc: it runs on
// whatsmeow's event goroutine, and Start holds c.lc across ConnectContext —
// taking it here would deadlock on the very connect we are reacting to.
func (c *Client) react(ev Event) Event {
	switch e := ev.(type) {
	case ConnectedEvent:
		// Connected is only dispatched after the authenticated handshake
		// (prekeys uploaded), so reaching it means we do have a session now
		// even if the pair itself was just completed.
		c.setSession(true)
		c.setState(types.StateConnected, nil)

	case QRReceived:
		// A QR only exists because there is no session yet, so arriving
		// frames are what actually put the client in WaitingForPair.
		if !c.hasSession() {
			c.setState(types.StateWaitingForPair, nil)
		}

	case PairSuccess:
		// The phone scanned; whatsmeow still has to finish the handshake,
		// which is a normal connect from here on. From now on the client
		// has a session, so a second pairing attempt reports
		// ErrAlreadyPaired instead of racing the handshake.
		c.setSession(true)
		c.setState(types.StateConnecting, nil)

	case DisconnectedEvent:
		return c.reactDisconnected(e)

	case LoggedOutEvent:
		c.setState(types.StateLoggedOut, errors.New(e.Reason))
		c.cancelBackground()

	}
	return ev
}

// reactDisconnected decides between "retry with backoff" and "terminal". It
// rewrites WillReconnect so subscribers learn the decision from the event
// itself rather than having to re-read Config later.
func (c *Client) reactDisconnected(e DisconnectedEvent) Event {
	var ban *iewap.BanError
	switch {
	case errors.As(e.Reason, &ban):
		// A ban is not a network blip: retrying would hammer a server that
		// just told us to go away.
		e.WillReconnect = false
		c.setState(types.StateBanned, e.Reason)
		c.cancelBackground()
		return e

	case errors.Is(e.Reason, iewap.ErrStreamReplaced):
		e.WillReconnect = false
		c.setState(types.StateDisconnected, e.Reason)
		c.cancelBackground()
		return e
	}

	e.WillReconnect = c.scheduleReconnect(e.Reason)
	if !e.WillReconnect {
		// Reconnection is disabled (or already given up): land on
		// Disconnected now instead of leaving the client in Connecting.
		c.setState(types.StateDisconnected, e.Reason)
	}
	return e
}

// scheduleReconnect pokes the reconnect loop, reporting whether it did. The
// channel is buffered with a "keep the latest" send: several disconnects in
// a row describe one outage, so dropping the older ones is correct.
func (c *Client) scheduleReconnect(reason error) bool {
	if !c.cfg.Reconnect.Enabled {
		return false
	}
	ch := c.discCh()
	if ch == nil {
		return false
	}
	select {
	case ch <- reason:
		return true
	default:
		// A retry is already pending; the loop owns this outage.
		return true
	}
}

// cancelBackground stops the reconnect loop and any other work derived from
// the background context. Safe to call twice and from the event goroutine.
func (c *Client) cancelBackground() {
	c.mu.Lock()
	cancel := c.bgCancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// hasSession reports whether the client has a stored session (i.e. pairing
// is pointless).
func (c *Client) hasSession() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// setSession flips the paired flag (set on a successful pair, cleared on
// Logout).
func (c *Client) setSession(v bool) {
	c.mu.Lock()
	c.session = v
	c.mu.Unlock()
}

// discCh returns the reconnect signal channel, or nil when the client is not
// running (in which case there is nothing to reconnect).
func (c *Client) discCh() chan<- error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reconnectCh
}
