package ewap

// presence.go publishes ours (SetOnline), subscribes to theirs
// (SubscribePresence), and announces typing. Nothing here touches the store:
// presence is ephemeral by nature, so the events it causes are the whole
// result.

import (
	"context"
	"fmt"

	waTypes "go.mau.fi/whatsmeow/types"

	"github.com/ahmedsat/ewap/types"
)

// SetOnline publishes (or withdraws) this client's online presence.
func (c *Client) SetOnline(ctx context.Context, online bool) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	state := waTypes.PresenceUnavailable
	if online {
		state = waTypes.PresenceAvailable
	}
	if err := tr.SendPresence(ctx, state); err != nil {
		return fmt.Errorf("ewap: set presence: %w", err)
	}
	return nil
}

// SubscribePresence asks the server to stream user's presence updates; each
// one arrives as PresenceChanged. WhatsApp only sends presence for people
// we asked about, so this has to be called per contact.
func (c *Client) SubscribePresence(ctx context.Context, user types.JID) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	if err := tr.SubscribePresence(ctx, user); err != nil {
		return fmt.Errorf("ewap: subscribe presence: %w", err)
	}
	return nil
}

// SetTyping tells chat whether we are composing. The media kind is text:
// our API reports typing, not the voice-recording indicator, because the
// latter only ever accompanies an attachment send.
func (c *Client) SetTyping(ctx context.Context, chat types.JID, typing bool) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	state := waTypes.ChatPresencePaused
	if typing {
		state = waTypes.ChatPresenceComposing
	}
	if err := tr.SendChatPresence(ctx, chat, state, waTypes.ChatPresenceMediaText); err != nil {
		return fmt.Errorf("ewap: set typing: %w", err)
	}
	return nil
}
