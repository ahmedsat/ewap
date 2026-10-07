package ewap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	waE2E "go.mau.fi/whatsmeow/proto/waE2E"

	iewap "github.com/ahmedsat/ewap/internal/ewap"
	"github.com/ahmedsat/ewap/types"
)

// errNothingToSend rejects an OutgoingMessage with no content. It is a
// programming mistake, not a runtime condition, so it stays unexported.
var errNothingToSend = errors.New("ewap: message has no content")

// ownJID is the identity this client speaks as. It is empty before the first
// pair, which is exactly when nothing here can send anyway.
func (c *Client) ownJID() types.JID {
	if c.cfg.Store == nil {
		return types.JID{}
	}
	if dev := c.cfg.Store.Device(); dev != nil && dev.ID != nil {
		return *dev.ID
	}
	return types.JID{}
}

// Send builds and delivers one outgoing message and returns the id the server
// assigned. The returned id is also written to the store, so an app can look
// the message up before any receipt arrives.
func (c *Client) Send(ctx context.Context, chat types.JID, m types.OutgoingMessage, opts ...types.SendOption) (types.MessageID, error) {
	tr := c.transport()
	if tr == nil {
		return "", ErrNotConnected
	}
	if len(m.Attachments) > 1 {
		// WhatsApp carries one attachment per message. Sending several would
		// mean several messages, and Send returns a single id — say no
		// instead of pretending otherwise.
		return "", fmt.Errorf("ewap: %d attachments: %w", len(m.Attachments), ErrUnsupported)
	}
	params := types.ApplySendOptions(opts)
	if params.MentionEveryone {
		// Expanding the option needs the group roster, so it costs one
		// GetGroupInfo round trip; a silent no-op would ping nobody.
		known := make(map[types.JID]bool, len(params.Mentions))
		for _, j := range params.Mentions {
			known[j] = true
		}
		ids, err := c.groupParticipants(ctx, chat)
		if err != nil {
			return "", fmt.Errorf("ewap: MentionEveryone: %w", err)
		}
		for _, id := range ids {
			if !known[id] {
				params.Mentions = append(params.Mentions, id)
				known[id] = true
			}
		}
	}
	if params.DisappearingTimer > 0 {
		// The timer is a chat setting, not a field on the message, so it is
		// applied before the send (and applies to later messages too).
		if err := tr.SetDisappearingTimer(ctx, chat, params.DisappearingTimer, time.Now().UTC()); err != nil {
			return "", fmt.Errorf("ewap: disappearing timer: %w", err)
		}
	}

	msg, media, err := c.buildOutgoing(ctx, chat, m, params)
	if err != nil {
		return "", err
	}
	resp, err := tr.SendMessage(ctx, chat, msg)
	if err != nil {
		return "", fmt.Errorf("ewap: send: %w", err)
	}
	id := types.MessageID(resp.ID)
	sentAt := resp.Timestamp
	if sentAt.IsZero() {
		sentAt = time.Now().UTC()
	}
	c.recordOutgoing(ctx, chat, m, params, c.outgoingSender(resp.Sender, chat), id, sentAt, media)
	return id, nil
}

// SendText is Send for the common case.
func (c *Client) SendText(ctx context.Context, chat types.JID, text string, opts ...types.SendOption) (types.MessageID, error) {
	return c.Send(ctx, chat, types.OutgoingMessage{Text: text}, opts...)
}

// buildOutgoing turns the public message shape into a protobuf. Text with a
// reply or a mention has to travel as ExtendedTextMessage (ContextInfo only
// exists there), which is why the plain Conversation path is kept for the
// simple case.
func (c *Client) buildOutgoing(ctx context.Context, chat types.JID, m types.OutgoingMessage, params types.SendParams) (*waE2E.Message, *types.Media, error) {
	ci := c.outgoingContextInfo(ctx, chat, params)

	if len(m.Attachments) == 1 {
		// The text, when present, is the caption: that is how WhatsApp has
		// always treated a message with both.
		up, err := c.prepareUpload(ctx, m.Attachments[0])
		if err != nil {
			return nil, nil, err
		}
		return up.mediaMessage(m.Text, ci), up.mediaRecord(m.Text), nil
	}

	switch {
	case m.Location != nil:
		lm := &waE2E.LocationMessage{
			DegreesLatitude:  proto.Float64(m.Location.Lat),
			DegreesLongitude: proto.Float64(m.Location.Lon),
		}
		if m.Location.Name != "" {
			lm.Name = proto.String(m.Location.Name)
		}
		if m.Location.URL != "" {
			lm.URL = proto.String(m.Location.URL)
		}
		lm.ContextInfo = ci
		return &waE2E.Message{LocationMessage: lm}, nil, nil

	case m.Text != "":
		if ci == nil {
			return &waE2E.Message{Conversation: proto.String(m.Text)}, nil, nil
		}
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String(m.Text),
			ContextInfo: ci,
		}}, nil, nil

	default:
		return nil, nil, errNothingToSend
	}
}

// outgoingContextInfo builds the reply/mention block, or nil when the message
// needs none. The quoted message body comes from the store so the phone can
// render the reply preview.
func (c *Client) outgoingContextInfo(ctx context.Context, chat types.JID, params types.SendParams) *waE2E.ContextInfo {
	if params.ReplyTo == nil && len(params.Mentions) == 0 {
		return nil
	}
	ci := &waE2E.ContextInfo{}
	if params.ReplyTo != nil {
		ci.StanzaID = proto.String(string(*params.ReplyTo))
		ci.RemoteJID = proto.String(chat.String())
		if c.cfg.Store != nil {
			if prev, err := c.cfg.Store.GetMessage(ctx, chat, *params.ReplyTo); err == nil && prev != nil {
				// The participant is what lets WhatsApp thread the quote in
				// a group; without it the reply renders as unattributed.
				if !prev.Sender.IsEmpty() {
					ci.Participant = proto.String(prev.Sender.ToNonAD().String())
				}
				ci.QuotedMessage = &waE2E.Message{Conversation: proto.String(prev.Body)}
			}
		}
	}
	for _, j := range params.Mentions {
		if j == chat {
			continue // the recipient is already pinged by delivery itself
		}
		ci.MentionedJID = append(ci.MentionedJID, j.String())
	}
	return ci
}

// recordOutgoing stores a message we just handed to the server, so the chat
// shows it without waiting for an echo from the network.
func (c *Client) recordOutgoing(ctx context.Context, chat types.JID, m types.OutgoingMessage, params types.SendParams, sender types.JID, id types.MessageID, sentAt time.Time, media *types.Media) {
	st := c.cfg.Store
	if st == nil {
		return
	}
	msg := types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    sender,
		Outgoing:  true,
		Timestamp: sentAt,
		Type:      types.MessageText,
		Body:      m.Text,
		Status:    types.StatusSent,
		ReplyTo:   params.ReplyTo,
		Mentions:  params.Mentions,
		Media:     media,
	}
	switch {
	case media != nil:
		// A file without a caption has no body: the chat renders it from the
		// type, and inventing a line from the file name would show text the
		// sender never wrote.
		msg.Type = kindToType(media.Kind)
		msg.Body = media.Caption
	case m.Location != nil:
		msg.Type = types.MessageLocation
		msg.Location = m.Location
		msg.Body = m.Location.Name
	}
	iewap.SetRawJSON(&msg)
	if err := c.saveMessage(ctx, st, msg); err != nil {
		c.cfg.Logger.Warn("store: record outgoing", "chat", chat, "err", err)
	}
}

// outgoingSender keeps the identity the server confirmed; when it confirms
// none (most servers do not) our own session identity is still a better
// answer than the peer's, because this line is ours.
func (c *Client) outgoingSender(got, chat types.JID) types.JID {
	if !got.IsEmpty() {
		return got
	}
	if own := c.ownJID(); !own.IsEmpty() {
		return own
	}
	return chat
}
