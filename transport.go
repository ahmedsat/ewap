package ewap

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.mau.fi/whatsmeow"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waStore "go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"

	"github.com/ahmedsat/ewap/internal/whatslog"
	"github.com/ahmedsat/ewap/types"
)

// transport is the slice of the whatsmeow client the lifecycle actually uses.
// Keeping it narrow is what lets Start/Stop/PairWithCode be tested without a
// socket: package internal/whatstest provides a fake, and the real adapter
// below is a one-liner over *whatsmeow.Client.
type transport interface {
	ConnectContext(ctx context.Context) error
	Disconnect()
	IsConnected() bool
	AddEventHandler(func(any)) uint32
	RemoveEventHandler(id uint32)
	// PairWithCode drives the "link a phone" code flow and returns the code
	// the user types into WhatsApp. The adapter owns the whatsmeow-specific
	// arguments so callers never see them.
	PairWithCode(ctx context.Context, phone string) (string, error)
	Logout(ctx context.Context) error

	// SendMessage delivers a prepared protobuf and returns the server ack.
	SendMessage(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)
	// SetDisappearingTimer changes the chat's timer (SendOption
	// WithDisappearingTimer), which is a chat setting rather than a property
	// of one message.
	SetDisappearingTimer(ctx context.Context, chat types.JID, timer time.Duration, settingTS time.Time) error
	// Build* wrap whatsmeow's builders: they need the client's own identity
	// to fill the message key, so they live on the transport.
	BuildRevoke(chat, sender types.JID, id types.MessageID) *waE2E.Message
	BuildReaction(chat, sender types.JID, id types.MessageID, reaction string) *waE2E.Message
	BuildEdit(chat types.JID, id types.MessageID, newContent *waE2E.Message) *waE2E.Message
	// MarkRead acknowledges messages. whatsmeow's version takes an optional
	// receipt-type override we never need, so the adapter narrows it.
	MarkRead(ctx context.Context, ids []types.MessageID, timestamp time.Time, chat, sender types.JID) error

	// Upload encrypts and uploads a blob, returning the CDN credentials the
	// receiver needs. kind is the ewap media kind ("image", "video", ...).
	Upload(ctx context.Context, plaintext []byte, kind string) (whatsmeow.UploadResponse, error)
	// DownloadMedia fetches and decrypts a remote attachment described by
	// the credentials stored on the message.
	DownloadMedia(ctx context.Context, media *types.Media) ([]byte, error)

	// Group administration. The signatures deliberately match whatsmeow's
	// so the embedded client satisfies them without adapter shims; the
	// flattened types.GroupInfo apps see is built in groups.go, and the
	// raw upstream struct never leaves this package.
	CreateGroup(ctx context.Context, req whatsmeow.ReqCreateGroup) (*waTypes.GroupInfo, error)
	GetGroupInfo(ctx context.Context, jid types.JID) (*waTypes.GroupInfo, error)
	UpdateGroupParticipants(ctx context.Context, jid types.JID, participants []types.JID, action whatsmeow.ParticipantChange) ([]waTypes.GroupParticipant, error)
	SetGroupName(ctx context.Context, jid types.JID, name string) error
	SetGroupTopic(ctx context.Context, jid types.JID, previousID, newID, topic string) error
	SetGroupPhoto(ctx context.Context, jid types.JID, avatar []byte) (string, error)
	GetGroupInviteLink(ctx context.Context, jid types.JID, reset bool) (string, error)
	JoinGroupWithLink(ctx context.Context, code string) (types.JID, error)
	LeaveGroup(ctx context.Context, jid types.JID) error

	// Presence and chat state.
	SendPresence(ctx context.Context, state waTypes.Presence) error
	SubscribePresence(ctx context.Context, jid types.JID) error
	SendChatPresence(ctx context.Context, jid types.JID, state waTypes.ChatPresence, media waTypes.ChatPresenceMedia) error
}

// waTransport adapts *whatsmeow.Client to transport.
type waTransport struct{ *whatsmeow.Client }

// AddEventHandler adapts the plain func to whatsmeow's named type: the
// upstream signature takes its own EventHandler defined type, so the simple
// method promotion of the embedded client does not satisfy transport.
func (t waTransport) AddEventHandler(fn func(any)) uint32 {
	return t.Client.AddEventHandler(whatsmeow.EventHandler(fn))
}

// RemoveEventHandler drops a handler by id; whatsmeow reports whether it was
// found, which nobody here needs (a double Stop is already idempotent).
func (t waTransport) RemoveEventHandler(id uint32) {
	_ = t.Client.RemoveEventHandler(id)
}

// MarkRead narrows the upstream variadic signature (see the interface).
func (t waTransport) MarkRead(ctx context.Context, ids []types.MessageID, ts time.Time, chat, sender types.JID) error {
	return t.Client.MarkRead(ctx, ids, ts, chat, sender)
}

// mediaTypeFor maps the public kind name onto whatsmeow's key names. The
// key name decides how the media key is derived, so a wrong guess here would
// produce a file nobody can decrypt.
func mediaTypeFor(kind string) (whatsmeow.MediaType, error) {
	switch kind {
	case "image", "sticker": // upstream derives sticker keys from the image key
		return whatsmeow.MediaImage, nil
	case "video":
		return whatsmeow.MediaVideo, nil
	case "audio":
		return whatsmeow.MediaAudio, nil
	case "document":
		return whatsmeow.MediaDocument, nil
	default:
		return "", fmt.Errorf("ewap: media kind %q: %w", kind, ErrUnsupported)
	}
}

// Upload encrypts and uploads through whatsmeow.
func (t waTransport) Upload(ctx context.Context, plaintext []byte, kind string) (whatsmeow.UploadResponse, error) {
	mt, err := mediaTypeFor(kind)
	if err != nil {
		return whatsmeow.UploadResponse{}, err
	}
	return t.Client.Upload(ctx, plaintext, mt)
}

// DownloadMedia fetches the attachment by its stored path and keys.
func (t waTransport) DownloadMedia(ctx context.Context, media *types.Media) ([]byte, error) {
	mt, err := mediaTypeFor(media.Kind)
	if err != nil {
		return nil, err
	}
	// mmsType is derivable from the key name upstream; allowNoHash stays
	// false so a corrupt record fails instead of downloading junk.
	return t.Client.DownloadMediaWithPath(
		ctx, media.DirectPath, media.FileEncSHA256, media.FileSHA256,
		media.MediaKey, mt, "", false,
	)
}

// PairWithCode maps to whatsmeow's PairPhone. showPushNotification is true
// because the whole point of the flow is that the phone buzzes; the display
// name is the app's identity from Config.
func (t waTransport) PairWithCode(ctx context.Context, phone string) (string, error) {
	return t.PairPhone(ctx, phone, true, whatsmeow.PairClientUnknown, "")
}

// newWATransport builds the production transport. whatsmeow's own automatic
// reconnection is turned off here: ewap owns the backoff policy
// (Config.Reconnect), and two reconnect loops fighting over one socket would
// show up as duplicate StateChanged storms.
func newWATransport(dev *waStore.Device, log *slog.Logger) transport {
	c := whatsmeow.NewClient(dev, whatslog.New(log))
	c.EnableAutoReconnect = false
	c.InitialAutoReconnect = false
	return waTransport{Client: c}
}

// Compile-time proof that the adapter satisfies the seam (a signature drift
// upstream would otherwise surface only at Start).
var _ transport = waTransport{}
