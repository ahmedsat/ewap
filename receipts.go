package ewap

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	waE2E "go.mau.fi/whatsmeow/proto/waE2E"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// messageSender reports who sent a stored message: receipts and reaction keys
// must carry the original sender in groups, and an unknown id falls back to
// ourselves (we are the only author of a message the store has never seen).
func (c *Client) messageSender(ctx context.Context, chat types.JID, id types.MessageID) types.JID {
	if c.cfg.Store == nil {
		return types.JID{}
	}
	prev, err := c.cfg.Store.GetMessage(ctx, chat, id)
	if err != nil || prev == nil {
		return c.ownJID()
	}
	return prev.Sender
}

// MarkRead acknowledges messages as read. With no ids the newest stored
// message is used, which is how "mark this chat read" is expressed. whatsmeow
// wants one receipt per sender, so the ids are grouped before sending.
func (c *Client) MarkRead(ctx context.Context, chat types.JID, ids ...types.MessageID) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	st := c.cfg.Store
	if st == nil {
		return ErrNoStore
	}

	if len(ids) == 0 {
		newest, err := st.ListMessages(ctx, chat, store.PageOptions{Limit: 1})
		if err != nil {
			return fmt.Errorf("ewap: mark read: %w", err)
		}
		if len(newest) == 0 {
			return nil // nothing to acknowledge
		}
		ids = []types.MessageID{newest[0].ID}
	}

	bySender := map[types.JID][]types.MessageID{}
	for _, id := range ids {
		sender := c.messageSender(ctx, chat, id)
		bySender[sender] = append(bySender[sender], id)
	}
	for sender, group := range bySender {
		if err := tr.MarkRead(ctx, group, time.Now().UTC(), chat, sender); err != nil {
			return fmt.Errorf("ewap: mark read: %w", err)
		}
	}

	// The receipt is the source of truth for the wire; the store mirrors it
	// so the app sees the ticks without a round trip back through events.
	if err := st.SetMessageStatusBatch(ctx, chat, ids, types.StatusRead); err != nil {
		c.cfg.Logger.Warn("store: mark read", "chat", chat, "err", err)
	}
	if err := st.SetUnread(ctx, chat, 0); err != nil {
		c.cfg.Logger.Warn("store: clear unread", "chat", chat, "err", err)
	}
	return nil
}

// SendReaction votes on a message with emoji; an empty emoji withdraws the
// vote. The store is updated immediately: reactions are not echoed back to
// their author by the server.
func (c *Client) SendReaction(ctx context.Context, chat types.JID, msgID types.MessageID, emoji string) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	// The reaction key points at the original author (that is what makes it
	// a vote on *that* message in a group); the author of the vote is us.
	target := c.messageSender(ctx, chat, msgID)
	msg := tr.BuildReaction(chat, target, msgID, emoji)
	if _, err := tr.SendMessage(ctx, chat, msg); err != nil {
		return fmt.Errorf("ewap: react: %w", err)
	}
	c.recordReaction(ctx, chat, msgID, emoji, c.ownJID())
	return nil
}

// RevokeMessage deletes a message for everyone in the chat. The deletion is
// published but not written to the store: apps clear revoked rows when they
// see the event, keeping the trail they were told about.
func (c *Client) RevokeMessage(ctx context.Context, chat types.JID, msgID types.MessageID) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	sender := c.messageSender(ctx, chat, msgID)
	msg := tr.BuildRevoke(chat, sender, msgID)
	if _, err := tr.SendMessage(ctx, chat, msg); err != nil {
		return fmt.Errorf("ewap: revoke: %w", err)
	}
	c.emit(MessageRevoked{Chat: chat, MessageID: msgID, Sender: sender})
	return nil
}

// EditText replaces the body of a message we sent. The edit lands in the
// store's trail through the same path an incoming edit takes, so the history
// stays consistent no matter which device made the change.
func (c *Client) EditText(ctx context.Context, chat types.JID, msgID types.MessageID, newText string) error {
	tr := c.transport()
	if tr == nil {
		return ErrNotConnected
	}
	if c.cfg.Store == nil {
		return ErrNoStore
	}
	prev, err := c.cfg.Store.GetMessage(ctx, chat, msgID)
	if err != nil {
		return fmt.Errorf("ewap: edit lookup: %w", err)
	}
	// Always start from a plain text body: WhatsApp only edits text.
	payload := &waE2E.Message{Conversation: proto.String(newText)}

	if _, err := tr.SendMessage(ctx, chat, tr.BuildEdit(chat, msgID, payload)); err != nil {
		return fmt.Errorf("ewap: edit: %w", err)
	}

	// Timestamp carries the edit moment into applyEdit, which splits it into
	// EditedAt and keeps the row's own ts at the original send time.
	edited := types.Message{Chat: chat, ID: msgID, Body: newText, Type: types.MessageText, Timestamp: time.Now().UTC()}
	if prev != nil {
		edited.Sender = prev.Sender
		edited.Outgoing = prev.Outgoing
	}
	ev, ok := c.applyEdit(c.persistContext(), MessageUpdated{Message: edited})
	if ok {
		c.emit(ev)
	}
	return nil
}

// recordReaction applies our own reaction to the store and republishes the
// row. The server does not echo a reaction back to the author, so without
// this the app would only see its own vote after a refresh.
func (c *Client) recordReaction(ctx context.Context, chat types.JID, msgID types.MessageID, emoji string, sender types.JID) {
	st := c.cfg.Store
	if st == nil {
		return
	}
	target, ok, err := mergeReaction(ctx, st, chat, msgID, types.Reaction{
		Emoji:     emoji,
		Sender:    sender,
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		c.cfg.Logger.Warn("store: reaction", "chat", chat, "err", err)
		return
	}
	if ok {
		c.emit(MessageUpdated{Message: *target})
	}
}
