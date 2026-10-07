package ewap

import (
	"context"
	"time"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// persist writes an event to the store and may enrich or drop it before it is
// published. It runs on the event goroutine between react and emit (see
// handleEvents), so a subscriber that reads the store after seeing an event
// finds the row already there.
//
// It returns ok=false when the event should not be published at all — the
// only case today is a reaction whose target message never entered the store,
// where inventing a row would show the app a phantom message.
func (c *Client) persist(ev Event) (Event, bool) {
	st := c.cfg.Store
	if st == nil {
		return ev, true
	}
	ctx := c.persistContext()

	switch e := ev.(type) {
	case IncomingMessage:
		if err := c.saveMessage(ctx, st, e.Message); err != nil {
			c.cfg.Logger.Warn("store: ingest message", "chat", e.Message.Chat, "err", err)
		}
		return ev, true

	case MessageUpdated:
		// The translator marks a reaction update by leaving the content
		// fields empty (it only knows the target and the change); an edit
		// always carries a typed payload.
		if e.Message.Type == types.MessageUnknown && e.Message.Body == "" {
			return c.applyReaction(ctx, e)
		}
		return c.applyEdit(ctx, e)

	case Receipt:
		// Receipts routinely name messages this client never stored (they
		// arrived while it was offline, or belong to another device's
		// session), and the store skips unknown IDs on purpose.
		if err := st.SetMessageStatusBatch(ctx, e.Chat, e.MessageIDs, e.Status); err != nil {
			c.cfg.Logger.Warn("store: receipt status", "chat", e.Chat, "err", err)
		}
		return ev, true

	case PresenceChanged:
		if err := touchContact(ctx, st, e); err != nil {
			c.cfg.Logger.Warn("store: presence", "user", e.User, "err", err)
		}
		return ev, true

	case ContactChanged:
		if err := foldContact(ctx, st, e); err != nil {
			c.cfg.Logger.Warn("store: contact", "user", e.User, "err", err)
		}
		return ev, true

	case GroupChanged:
		// Only the subject lands in the store: membership and settings are
		// what GetGroupInfo re-reads when an app asks, while the display
		// name is on the hot path of every chat list render.
		if e.Kind == GroupSubject && e.Subject != "" {
			if err := st.FillChatName(ctx, e.Group, e.Subject); err != nil {
				c.cfg.Logger.Warn("store: group subject", "group", e.Group, "err", err)
			}
		}
		return ev, true
	}
	return ev, true
}

// persistContext is cancelled by Stop, so a shutdown cannot leave a write
// hanging on a closed database. Store writes are local and short, so this is
// only ever about ownership, not timeouts.
func (c *Client) persistContext() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bgCtx != nil {
		return c.bgCtx
	}
	return context.Background()
}

// saveMessage stores a freshly arrived message and bumps its chat's activity.
// The unread counter only moves for lines the user could actually read —
// and never for a line that arrived as part of a history restore.
func (c *Client) saveMessage(ctx context.Context, st *store.SQLStore, m types.Message) error {
	if err := st.UpsertMessage(ctx, &m); err != nil {
		return err
	}
	unread := 0
	// A restore imports the phone's own unread count afterwards; bumping
	// the counter per historical line would drown it.
	if !m.Outgoing && !m.System && !c.historyFold.Load() {
		unread = 1
	}
	return st.TouchChat(ctx, m.Chat, &m, unread)
}

// applyReaction merges one reaction into the stored target message and
// republishes the whole record, so subscribers never have to re-read the row
// to render it.
func (c *Client) applyReaction(ctx context.Context, e MessageUpdated) (Event, bool) {
	if len(e.Message.Reactions) == 0 {
		return e, true // a reaction event without a vote says nothing
	}
	target, ok, err := mergeReaction(ctx, c.cfg.Store, e.Message.Chat, e.Message.ID, e.Message.Reactions[0])
	if err != nil {
		c.cfg.Logger.Warn("store: reaction", "chat", e.Message.Chat, "err", err)
		return e, true
	}
	if !ok {
		return e, false
	}
	return MessageUpdated{Message: *target}, true
}

// mergeReaction folds one vote into the stored target. A vote from a sender
// who already voted replaces it; an empty emoji withdraws it. It reports
// found=false when the target row does not exist, which callers turn into a
// dropped event rather than a phantom message.
func mergeReaction(ctx context.Context, st *store.SQLStore, chat types.JID, id types.MessageID, r types.Reaction) (*types.Message, bool, error) {
	target, err := st.GetMessage(ctx, chat, id)
	if err != nil || target == nil {
		return nil, false, err
	}
	merged := target.Reactions[:0:0]
	for _, have := range target.Reactions {
		if have.Sender == r.Sender {
			continue // replaces this sender's previous vote (or removes it)
		}
		merged = append(merged, have)
	}
	if r.Emoji != "" {
		merged = append(merged, r)
	}
	target.Reactions = merged
	if err := st.UpsertMessage(ctx, target); err != nil {
		return target, true, err
	}
	return target, true, nil
}

// applyEdit records one edit: the replaced body goes into the trail and the
// message row is refreshed, in that order, so the trail can never disagree
// with the message table (store.AppendEdit enforces the transaction).
func (c *Client) applyEdit(ctx context.Context, e MessageUpdated) (Event, bool) {
	st := c.cfg.Store
	m := e.Message
	editedAt := m.Timestamp
	if editedAt.IsZero() {
		editedAt = time.Now().UTC()
	}

	prev, err := st.GetMessage(ctx, m.Chat, m.ID)
	if err != nil {
		c.cfg.Logger.Warn("store: edit lookup", "chat", m.Chat, "err", err)
		return e, true
	}
	if prev == nil {
		// The original never entered the store (the client started after it
		// arrived). The trail is best-effort by contract: it begins with the
		// first edit observed while the message is stored, so this becomes
		// the first version rather than a fabricated history entry.
		m.Edited = true
		m.EditCount = 1
		m.EditedAt = editedAt
		if err := st.UpsertMessage(ctx, &m); err != nil {
			c.cfg.Logger.Warn("store: edit insert", "chat", m.Chat, "err", err)
			return e, true
		}
		if err := st.TouchChat(ctx, m.Chat, &m, 0); err != nil {
			c.cfg.Logger.Warn("store: edit touch chat", "chat", m.Chat, "err", err)
		}
		return MessageUpdated{Message: m, PrevBody: ""}, true
	}

	m.Edited = true
	m.EditCount = prev.EditCount + 1
	m.EditedAt = editedAt
	// Fill in what the edit does not carry, so the stored row keeps the
	// identity the message already has (sender, media, status, ...). The
	// event's Timestamp is the *edit* time — it feeds EditedAt above, but the
	// row's own ts must stay the time the message was first sent.
	if m.Sender.IsEmpty() {
		m.Sender = prev.Sender
	}
	m.Timestamp = prev.Timestamp
	if m.Type == types.MessageUnknown {
		m.Type = prev.Type
		m.Media = prev.Media
		m.Location = prev.Location
	}
	if m.Status == types.StatusPending && prev.Status != types.StatusPending {
		m.Status = prev.Status
	}

	if err := st.AppendEdit(ctx, m.Chat, m.ID, prev.Body, m.Body, editedAt); err != nil {
		c.cfg.Logger.Warn("store: edit append", "chat", m.Chat, "err", err)
		return e, true
	}
	// AppendEdit already rewrote body/edited/count; this second write only
	// refreshes the columns an edit legitimately changes elsewhere (RawJSON).
	if err := st.UpsertMessage(ctx, &m); err != nil {
		c.cfg.Logger.Warn("store: edit refresh", "chat", m.Chat, "err", err)
	}
	if err := st.TouchChat(ctx, m.Chat, &m, 0); err != nil {
		c.cfg.Logger.Warn("store: edit touch chat", "chat", m.Chat, "err", err)
	}
	return MessageUpdated{Message: m, PrevBody: prev.Body}, true
}

// touchContact records presence on the contact row. A contact we have never
// seen before is created with just the identity — names arrive with the
// contact sync, not with a presence ping.
func touchContact(ctx context.Context, st *store.SQLStore, e PresenceChanged) error {
	contact, err := st.GetContact(ctx, e.User)
	if err != nil {
		return err
	}
	if contact == nil {
		contact = &types.Contact{JID: e.User}
	}
	contact.Online = e.Online
	if !e.LastSeen.IsZero() {
		contact.LastSeen = e.LastSeen
	}
	return st.UpsertContact(ctx, contact)
}
