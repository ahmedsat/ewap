package ewap

// storesync.go imports history the phone sends us. whatsmeow downloads the
// history-sync blob and hands it over as an events.HistorySync; this file
// folds its conversations into the store and reports progress, and nothing
// else.
//
// There is no "send me everything" request to make: verified against the
// local whatsmeow build, the only public hook is BuildHistorySyncRequest,
// an on-demand backfill that anchors on a message we already have. The
// initial restore therefore arrives because the phone volunteers it after
// pairing, which is also what a freshly linked companion gets; see
// docs/implementation-plan.md M6 for that finding.

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	iewap "github.com/ahmedsat/ewap/internal/ewap"
	"github.com/ahmedsat/ewap/types"
)

// foldHistorySync imports one downloaded batch. Progress is reported per
// conversation and once at the end, so a UI can show a bar without ever
// seeing the blob itself.
func (c *Client) foldHistorySync(batch iewap.HistorySyncBatch) {
	st := c.cfg.Store
	if st == nil || batch.Data == nil {
		return
	}
	ctx := c.persistContext()

	c.historyFold.Store(true)
	defer c.historyFold.Store(false)

	convs := batch.Data.GetConversations()
	imported := 0
	for i, conv := range convs {
		imported += c.foldConversation(ctx, conv)
		c.emit(HistorySyncProgress{Total: len(convs), Synced: i + 1})
	}
	c.foldPushNames(ctx, batch.Data.GetPushnames())
	c.emit(HistorySyncDone{Count: imported})
}

// foldConversation imports one conversation: its messages first (they ride
// the normal ingest pipeline, so the store, the chat touch and the RawJSON
// escape hatch all behave exactly as they do live), then the conversation's
// own metadata.
func (c *Client) foldConversation(ctx context.Context, conv *waHistorySync.Conversation) int {
	st := c.cfg.Store
	jid, err := waTypes.ParseJID(conv.GetID())
	if err != nil {
		c.cfg.Logger.Warn("history: unusable conversation id", "id", conv.GetID(), "err", err)
		return 0
	}
	known := false
	if chat, err := st.GetChat(ctx, jid); err == nil && chat != nil {
		known = true
	}

	imported := 0
	for _, hsm := range conv.GetMessages() {
		evt := c.historyMessage(jid, hsm)
		if evt == nil {
			continue
		}
		for _, ev := range iewap.Translate(evt) {
			if _, ok := ev.(IncomingMessage); ok {
				imported++
			}
			c.ingestOne(ev, false)
		}
	}

	if known {
		// A chat we already track outranks a snapshot from the phone: only
		// fill in the name if we still do not have one.
		if name := conv.GetName(); name != "" {
			if err := st.FillChatName(ctx, jid, name); err != nil {
				c.cfg.Logger.Warn("history: chat name", "chat", jid, "err", err)
			}
		}
		return imported
	}

	row := &types.Chat{
		JID:             jid,
		Name:            conv.GetName(),
		Type:            historyChatType(jid),
		ParticipantCnt:  len(conv.GetParticipant()),
		Unread:          int(conv.GetUnreadCount()),
		Pinned:          conv.GetPinned() > 0,
		Muted:           conv.GetMuteEndTime() > 0,
		Archived:        conv.GetArchived(),
		LastInteraction: time.Unix(int64(conv.GetLastMsgTimestamp()), 0).UTC(),
	}
	if after, err := st.GetChat(ctx, jid); err == nil && after != nil {
		// The messages above created the row: keep what they wrote (the
		// last message, a name from the contact table) and let the
		// snapshot fill the rest.
		if row.Name == "" {
			row.Name = after.Name
		}
		if row.Unread == 0 {
			row.Unread = after.Unread
		}
		row.LastMessage, row.LastInteraction = after.LastMessage, after.LastInteraction
	}
	if err := st.UpsertChat(ctx, row); err != nil {
		c.cfg.Logger.Warn("history: chat", "chat", jid, "err", err)
	}
	return imported
}

// historyMessage rebuilds the events.Message one history entry would have
// had if it had arrived live, so the import reuses the normalizer, the
// store writes and the chat touch instead of growing a second ingest path.
func (c *Client) historyMessage(fallback waTypes.JID, hsm *waHistorySync.HistorySyncMsg) *events.Message {
	web := hsm.GetMessage()
	if web == nil || web.GetKey() == nil || web.GetMessage() == nil {
		return nil
	}
	key := web.GetKey()

	chat := fallback
	if jid, err := waTypes.ParseJID(key.GetRemoteJID()); err == nil && !jid.IsEmpty() {
		chat = jid
	}
	fromMe := key.GetFromMe()
	sender := chat
	switch {
	case fromMe:
		sender = c.ownJID()
	case key.GetParticipant() != "":
		if jid, err := waTypes.ParseJID(key.GetParticipant()); err == nil && !jid.IsEmpty() {
			sender = jid
		}
	}
	return &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:     chat,
				Sender:   sender,
				IsFromMe: fromMe,
				IsGroup:  chat.Server == waTypes.GroupServer,
			},
			ID: waTypes.MessageID(key.GetID()),
			// History entries carry seconds; the live path carries the same
			// unit in a time.Time.
			Timestamp: time.Unix(int64(web.GetMessageTimestamp()), 0).UTC(),
		},
		Message: web.GetMessage(),
	}
}

// foldPushNames imports the contact names a restore carries alongside the
// messages. It writes silently: names folded in bulk are not news to an app
// (a live rename still emits ContactChanged).
func (c *Client) foldPushNames(ctx context.Context, names []*waHistorySync.Pushname) {
	st := c.cfg.Store
	for _, pn := range names {
		jid, err := waTypes.ParseJID(pn.GetID())
		if err != nil {
			continue
		}
		name := pn.GetPushname()
		if name == "" {
			continue
		}
		contact, err := st.GetContact(ctx, jid)
		if err != nil {
			continue
		}
		if contact == nil {
			contact = &types.Contact{JID: jid}
		}
		if contact.PushName == name {
			continue
		}
		contact.PushName, contact.Name = name, name
		if err := st.UpsertContact(ctx, contact); err != nil {
			c.cfg.Logger.Warn("history: contact name", "jid", jid, "err", err)
			continue
		}
		if err := st.FillChatName(ctx, jid, name); err != nil {
			c.cfg.Logger.Warn("history: chat name", "chat", jid, "err", err)
		}
	}
}

// historyChatType classifies a conversation from its JID alone: the server
// part is the only signal a history entry carries.
func historyChatType(jid waTypes.JID) types.ChatType {
	switch jid.Server {
	case waTypes.GroupServer:
		return types.ChatGroup
	case waTypes.BroadcastServer:
		return types.ChatBroadcast
	case waTypes.NewsletterServer:
		return types.ChatNewsletter
	default:
		return types.ChatIndividual
	}
}
