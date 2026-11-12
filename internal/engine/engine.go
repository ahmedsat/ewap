// Package engine is the only package that imports whatsmeow. It exposes the
// small, testable seam ewap uses to drive a session, and translates whatsmeow's
// event structs into engine-owned events so no whatsmeow type leaks upward.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"time"

	"go.mau.fi/whatsmeow"
	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waWeb "go.mau.fi/whatsmeow/proto/waWeb"
	waStore "go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"google.golang.org/protobuf/proto"

	"github.com/ahmedsat/ewap/internal/whatslog"
)

// MessageRef identifies a message for quoting (reply) or targeting (edit/revoke).
type MessageRef struct {
	Chat, Sender waTypes.JID
	ID           waTypes.MessageID
}

// QRItem is one frame (or terminal status) from the pairing channel.
type QRItem struct {
	Event   string
	Code    string
	Timeout time.Duration
	Error   error
}

// QR channel events, mirroring whatsmeow's string values.
const (
	QREventCode    = "code"
	QREventError   = "error"
	QREventSuccess = "success"
	QREventTimeout = "timeout"
)

// PairingCodeTTL is the documented lifetime of a phone pairing code. WhatsApp
// closes the login websocket after roughly 160 seconds, so the code cannot be
// used after that.
const PairingCodeTTL = 160 * time.Second

// Engine events. The account layer consumes these instead of whatsmeow events.
type (
	Connected      struct{}
	Disconnected   struct{}
	StreamReplaced struct{}
	LoggedOut      struct {
		OnConnect bool
		Reason    string
	}
	TemporaryBan struct {
		Code   int
		Expire time.Duration
	}
	PairSuccess struct {
		ID       waTypes.JID
		LID      waTypes.JID
		Platform string
	}
	PairError struct {
		Err error
	}
	QR struct {
		Codes []string
	}
	// UndecryptableMessage is a message whose ciphertext could not be opened.
	// It is surfaced as an unknown message instead of being dropped.
	UndecryptableMessage struct {
		Chat          waTypes.JID
		Sender        waTypes.JID
		ID            waTypes.MessageID
		Timestamp     time.Time
		IsFromMe      bool
		IsUnavailable bool
	}

	// Receipt reports delivery/read status for one or more messages.
	Receipt struct {
		Chat   waTypes.JID
		Sender waTypes.JID
		IDs    []waTypes.MessageID
		Type   waTypes.ReceiptType
		At     time.Time
	}

	// ChatPresence is a typing state update for a chat.
	ChatPresence struct {
		Chat   waTypes.JID
		Sender waTypes.JID
		State  waTypes.ChatPresence
		Media  waTypes.ChatPresenceMedia
	}

	// Presence is a contact's online/offline state.
	Presence struct {
		From        waTypes.JID
		Unavailable bool
		LastSeen    time.Time
	}

	// HistorySyncMessage is one pre-parse message inside a history batch.
	HistorySyncMessage struct {
		WebMsg *waWeb.WebMessageInfo
	}

	// HistorySyncConversation is one chat within a history-sync batch.
	HistorySyncConversation struct {
		JID      waTypes.JID
		Messages []*HistorySyncMessage
	}

	// HistorySync is a batch of historical messages folded into local storage.
	HistorySync struct {
		Conversations []HistorySyncConversation
	}

	// HistorySyncProgress is emitted while folding a history batch.
	HistorySyncProgress struct {
		Total  int
		Synced int
	}

	// HistorySyncDone is emitted when a history batch finishes folding.
	HistorySyncDone struct {
		Count int
	}
)

// Conn is the session interface the account layer drives. It is deliberately
// narrow: everything here can be implemented by a fake in tests.
type Conn interface {
	Connect(ctx context.Context) error
	Disconnect()
	Logout(ctx context.Context) error
	IsConnected() bool
	IsLoggedIn() bool

	PairQR(connCtx, pairCtx context.Context) (<-chan QRItem, error)
	PairPhone(connCtx context.Context, phone string) (string, time.Time, error)

	AddEventHandler(handler func(any)) uint32
	RemoveEventHandler(id uint32)

	// Sending
	GenerateMessageID() waTypes.MessageID
	BuildMessageKey(chat, sender waTypes.JID, id waTypes.MessageID) *waCommon.MessageKey
	BuildReaction(chat, sender waTypes.JID, id waTypes.MessageID, reaction string) *waE2E.Message
	SendMessage(ctx context.Context, to waTypes.JID, message *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (waTypes.MessageID, error)

	// Media transfer
	Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	Download(ctx context.Context, directPath string, mediaKey, fileEncSHA256, fileSHA256 []byte, mediaType whatsmeow.MediaType) ([]byte, error)

	// Send helpers that build whatsmeow protos internally.
	SendText(ctx context.Context, chat waTypes.JID, text string, quote *MessageRef, mentions []waTypes.JID) (waTypes.MessageID, error)
	SendMedia(ctx context.Context, chat waTypes.JID, msg *waE2E.Message) (waTypes.MessageID, error)
	SendReaction(ctx context.Context, chat, sender waTypes.JID, id waTypes.MessageID, emoji string) error
	EditText(ctx context.Context, chat waTypes.JID, id waTypes.MessageID, text string) error
	Revoke(ctx context.Context, chat waTypes.JID, id waTypes.MessageID) error

	// Receipts and presence
	MarkRead(ctx context.Context, ids []waTypes.MessageID, timestamp time.Time, chat, sender waTypes.JID, receiptType ...waTypes.ReceiptType) error
	SendChatPresence(ctx context.Context, jid waTypes.JID, state waTypes.ChatPresence, media waTypes.ChatPresenceMedia) error
	SendPresence(ctx context.Context, state waTypes.Presence) error

	// History sync folding
	ParseWebMessage(chatJID waTypes.JID, webMsg *waWeb.WebMessageInfo) (*MessageEvent, error)
}

// New wraps a whatsmeow device in a Conn. Automatic reconnection is disabled:
// ewap owns the reconnect policy and state machine.
func New(device *waStore.Device, logger *slog.Logger) (Conn, error) {
	if device == nil {
		return nil, errors.New("ewap: engine: nil device")
	}
	cli := whatsmeow.NewClient(device, whatslog.New(logger))
	cli.EnableAutoReconnect = false
	cli.InitialAutoReconnect = false
	return &realConn{cli: cli}, nil
}

type realConn struct {
	cli *whatsmeow.Client
}

func (c *realConn) Connect(ctx context.Context) error {
	if err := c.cli.ConnectContext(ctx); err != nil && !errors.Is(err, whatsmeow.ErrAlreadyConnected) {
		return err
	}
	return nil
}

func (c *realConn) Disconnect() { c.cli.Disconnect() }

func (c *realConn) Logout(ctx context.Context) error { return c.cli.Logout(ctx) }

func (c *realConn) IsConnected() bool { return c.cli.IsConnected() }

func (c *realConn) IsLoggedIn() bool { return c.cli.IsLoggedIn() }

func (c *realConn) AddEventHandler(handler func(any)) uint32 {
	return c.cli.AddEventHandler(func(raw any) {
		if ev := translate(raw); ev != nil {
			handler(ev)
		}
	})
}

func (c *realConn) RemoveEventHandler(id uint32) { c.cli.RemoveEventHandler(id) }

func (c *realConn) GenerateMessageID() waTypes.MessageID { return c.cli.GenerateMessageID() }

func (c *realConn) BuildReaction(chat, sender waTypes.JID, id waTypes.MessageID, reaction string) *waE2E.Message {
	return c.cli.BuildReaction(chat, sender, id, reaction)
}

func (c *realConn) BuildMessageKey(chat, sender waTypes.JID, id waTypes.MessageID) *waCommon.MessageKey {
	return c.cli.BuildMessageKey(chat, sender, id)
}

func (c *realConn) SendMessage(ctx context.Context, to waTypes.JID, message *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (waTypes.MessageID, error) {
	resp, err := c.cli.SendMessage(ctx, to, message, extra...)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *realConn) MarkRead(ctx context.Context, ids []waTypes.MessageID, timestamp time.Time, chat, sender waTypes.JID, receiptType ...waTypes.ReceiptType) error {
	return c.cli.MarkRead(ctx, ids, timestamp, chat, sender, receiptType...)
}

func (c *realConn) SendChatPresence(ctx context.Context, jid waTypes.JID, state waTypes.ChatPresence, media waTypes.ChatPresenceMedia) error {
	return c.cli.SendChatPresence(ctx, jid, state, media)
}

func (c *realConn) SendPresence(ctx context.Context, state waTypes.Presence) error {
	return c.cli.SendPresence(ctx, state)
}

func (c *realConn) ParseWebMessage(chatJID waTypes.JID, webMsg *waWeb.WebMessageInfo) (*MessageEvent, error) {
	evt, err := c.cli.ParseWebMessage(chatJID, webMsg)
	if err != nil {
		return nil, err
	}
	return NewMessageEvent(evt), nil
}

func (c *realConn) SendText(ctx context.Context, chat waTypes.JID, text string, quote *MessageRef, mentions []waTypes.JID) (waTypes.MessageID, error) {
	return c.SendMessage(ctx, chat, buildTextMessage(text, quote, mentions))
}

func (c *realConn) SendReaction(ctx context.Context, chat, sender waTypes.JID, id waTypes.MessageID, emoji string) error {
	msg := c.cli.BuildReaction(chat, sender, id, emoji)
	_, err := c.cli.SendMessage(ctx, chat, msg)
	return err
}

func (c *realConn) EditText(ctx context.Context, chat waTypes.JID, id waTypes.MessageID, text string) error {
	_, err := c.cli.SendMessage(ctx, chat, buildEditMessage(chat, id, text))
	return err
}

func (c *realConn) Revoke(ctx context.Context, chat waTypes.JID, id waTypes.MessageID) error {
	_, err := c.cli.SendMessage(ctx, chat, buildRevokeMessage(chat, id))
	return err
}

func (c *realConn) Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	return c.cli.Upload(ctx, data, mediaType)
}

func (c *realConn) Download(ctx context.Context, directPath string, mediaKey, fileEncSHA256, fileSHA256 []byte, mediaType whatsmeow.MediaType) ([]byte, error) {
	return c.cli.DownloadMediaWithPath(ctx, directPath, fileEncSHA256, fileSHA256, mediaKey, mediaType, mediaTypeToMMSType(mediaType), false)
}

func (c *realConn) SendMedia(ctx context.Context, chat waTypes.JID, msg *waE2E.Message) (waTypes.MessageID, error) {
	resp, err := c.cli.SendMessage(ctx, chat, msg)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

// mediaTypeToMMSType maps a whatsmeow MediaType to its MMS type string. It
// mirrors whatsmeow's internal map so the seam stays self-contained.
func mediaTypeToMMSType(mediaType whatsmeow.MediaType) string {
	switch mediaType {
	case whatsmeow.MediaImage:
		return "image"
	case whatsmeow.MediaVideo:
		return "video"
	case whatsmeow.MediaAudio:
		return "audio"
	case whatsmeow.MediaDocument:
		return "document"
	case whatsmeow.MediaStickerPack:
		return "sticker-pack"
	default:
		return ""
	}
}

// buildTextMessage builds a text message, using ExtendedTextMessage with
// ContextInfo when quoting or mentioning, otherwise Conversation.
func buildTextMessage(text string, quote *MessageRef, mentions []waTypes.JID) *waE2E.Message {
	if quote != nil || len(mentions) > 0 {
		return &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(text),
				ContextInfo: BuildContextInfo(quote, mentions),
			},
		}
	}
	return &waE2E.Message{Conversation: proto.String(text)}
}

// buildEditMessage builds a ProtocolMessage of type MESSAGE_EDIT whose key
// targets id and whose edited message carries the new text.
func buildEditMessage(chat waTypes.JID, id waTypes.MessageID, text string) *waE2E.Message {
	return &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Key: &waCommon.MessageKey{
				RemoteJID: proto.String(chat.String()),
				FromMe:    proto.Bool(true),
				ID:        proto.String(string(id)),
			},
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			EditedMessage: &waE2E.Message{
				ExtendedTextMessage: &waE2E.ExtendedTextMessage{
					Text: proto.String(text),
				},
			},
		},
	}
}

// buildRevokeMessage builds a ProtocolMessage of type REVOKE targeting id.
func buildRevokeMessage(chat waTypes.JID, id waTypes.MessageID) *waE2E.Message {
	return &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Key: &waCommon.MessageKey{
				RemoteJID: proto.String(chat.String()),
				FromMe:    proto.Bool(true),
				ID:        proto.String(string(id)),
			},
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		},
	}
}

// BuildContextInfo turns ewap-level send options into a whatsmeow ContextInfo.
func BuildContextInfo(quote *MessageRef, mentions []waTypes.JID) *waE2E.ContextInfo {
	ctx := &waE2E.ContextInfo{}
	if quote != nil {
		ctx.StanzaID = proto.String(string(quote.ID))
		ctx.Participant = proto.String(quote.Sender.String())
	}
	if len(mentions) > 0 {
		jids := make([]string, 0, len(mentions))
		for _, j := range mentions {
			if !j.IsEmpty() {
				jids = append(jids, j.String())
			}
		}
		ctx.MentionedJID = jids
	}
	return ctx
}

func (c *realConn) PairQR(connCtx, pairCtx context.Context) (<-chan QRItem, error) {
	ch, err := c.cli.GetQRChannel(pairCtx)
	if err != nil {
		return nil, err
	}
	if err := c.cli.ConnectContext(connCtx); err != nil {
		return nil, fmt.Errorf("ewap: connect for pairing: %w", err)
	}

	out := make(chan QRItem)
	go func() {
		defer close(out)
		for {
			select {
			case item, ok := <-ch:
				if !ok {
					return
				}
				select {
				case out <- QRItem{Event: item.Event, Code: item.Code, Timeout: item.Timeout, Error: item.Error}:
				case <-pairCtx.Done():
					return
				}
			case <-pairCtx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (c *realConn) PairPhone(connCtx context.Context, phone string) (string, time.Time, error) {
	// PairPhone must be sent after the login websocket is ready. whatsmeow
	// signals readiness with the first QR event; wait for it with a temporary
	// handler instead of a QR channel, which would close the socket when its
	// context ends.
	ready := make(chan struct{}, 1)
	handler := c.cli.AddEventHandler(func(raw any) {
		if _, ok := raw.(*events.QR); ok {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	})
	defer c.cli.RemoveEventHandler(handler)

	if err := c.cli.ConnectContext(connCtx); err != nil {
		return "", time.Time{}, fmt.Errorf("ewap: connect for pairing: %w", err)
	}
	select {
	case <-ready:
	case <-connCtx.Done():
		return "", time.Time{}, connCtx.Err()
	}

	code, err := c.cli.PairPhone(connCtx, phone, false, whatsmeow.PairClientChrome, pairDisplayName())
	if err != nil {
		return "", time.Time{}, err
	}
	return code, time.Now().Add(PairingCodeTTL), nil
}

// pairDisplayName returns a browser/OS string WhatsApp accepts for phone
// pairing. The server validates the format, so this cannot be the library name.
func pairDisplayName() string {
	switch runtime.GOOS {
	case "windows":
		return "Chrome (Windows)"
	case "darwin":
		return "Chrome (macOS)"
	default:
		return "Chrome (Linux)"
	}
}

func translate(raw any) any {
	switch ev := raw.(type) {
	case *events.Connected:
		return Connected{}
	case *events.Disconnected:
		return Disconnected{}
	case *events.LoggedOut:
		return LoggedOut{OnConnect: ev.OnConnect, Reason: ev.Reason.String()}
	case *events.StreamReplaced:
		return StreamReplaced{}
	case *events.TemporaryBan:
		return TemporaryBan{Code: int(ev.Code), Expire: ev.Expire}
	case *events.PairSuccess:
		return PairSuccess{ID: ev.ID, LID: ev.LID, Platform: ev.Platform}
	case *events.PairError:
		return PairError{Err: ev.Error}
	case *events.QR:
		return QR{Codes: ev.Codes}
	case *events.Message:
		if msg := parseMessage(ev); msg != nil {
			return msg
		}
		return nil
	case *events.UndecryptableMessage:
		return UndecryptableMessage{
			Chat:          ev.Info.Chat,
			Sender:        ev.Info.Sender,
			ID:            ev.Info.ID,
			Timestamp:     ev.Info.Timestamp,
			IsFromMe:      ev.Info.IsFromMe,
			IsUnavailable: ev.IsUnavailable,
		}
	case *events.Receipt:
		return Receipt{
			Chat:   ev.Chat,
			Sender: ev.Sender,
			IDs:    ev.MessageIDs,
			Type:   ev.Type,
			At:     ev.Timestamp,
		}
	case *events.ChatPresence:
		return ChatPresence{
			Chat:   ev.Chat,
			Sender: ev.Sender,
			State:  ev.State,
			Media:  ev.Media,
		}
	case *events.Presence:
		return Presence{
			From:        ev.From,
			Unavailable: ev.Unavailable,
			LastSeen:    ev.LastSeen,
		}
	case *events.HistorySync:
		var convs []HistorySyncConversation
		if ev.Data != nil {
			for _, conv := range ev.Data.Conversations {
				if conv == nil || conv.ID == nil {
					continue
				}
				cid, err := waTypes.ParseJID(*conv.ID)
				if err != nil {
					continue
				}
				msgs := make([]*HistorySyncMessage, 0, len(conv.Messages))
				for _, hm := range conv.Messages {
					if hm == nil || hm.Message == nil {
						continue
					}
					msgs = append(msgs, &HistorySyncMessage{WebMsg: hm.Message})
				}
				convs = append(convs, HistorySyncConversation{JID: cid, Messages: msgs})
			}
		}
		return HistorySync{Conversations: convs}
	default:
		return nil
	}
}
