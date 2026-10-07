package ewap

import (
	"errors"
	"fmt"
	"time"

	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/ahmedsat/ewap/types"
)

// This file is the only one in the whole repository allowed to name whatsmeow
// event types (AGENTS.md). Everything above it deals in the ewap event union
// defined in events.go.

// qrTTL is how long a single QR frame should stay on screen before the next
// one replaces it. whatsmeow rotates through Codes; the phone accepts any
// frame that has not expired, so showing them in sequence is enough.
const qrTTL = 20 * time.Second

// BanError carries a temporary ban through DisconnectedEvent.Reason so the
// lifecycle can land in StateBanned instead of StateDisconnected. It is the
// one case where a "disconnect" is not retryable, so the reason has to stay
// structured rather than a string.
type BanError struct {
	Reason string
	Expire time.Duration
}

func (e *BanError) Error() string {
	if e.Expire == 0 {
		return "ewap: temporarily banned: " + e.Reason
	}
	return fmt.Sprintf("ewap: temporarily banned for %v: %s", e.Expire, e.Reason)
}

// ErrStreamReplaced means another device took over the connection. Retrying
// on this box would just steal the socket back and forth, so the lifecycle
// treats it as terminal for the reconnect loop.
var ErrStreamReplaced = errors.New("ewap: stream replaced by another device")

// Translate folds one raw whatsmeow event into zero or more ewap events. It
// is pure — no I/O, no client state — so the caller decides what anything
// means (see Client.handleEvents). Unhandled upstream event types return nil
// and are silently ignored, which is deliberate: whatsmeow emits far more
// event types than this library surfaces.
func Translate(raw any) []Event {
	switch v := raw.(type) {
	case *events.QR:
		return translateQR(v)
	case *events.PairSuccess:
		return []Event{PairSuccess{Phone: v.ID.User}}
	case *events.PairError:
		return []Event{PairFailed{Err: v.Error, Retryable: true}}
	case *events.Connected:
		return []Event{ConnectedEvent{}}
	case *events.Disconnected:
		return []Event{DisconnectedEvent{}}
	case *events.LoggedOut:
		return translateLoggedOut(v)
	case *events.ConnectFailure:
		return translateConnectFailure(v)
	case *events.TemporaryBan:
		return []Event{DisconnectedEvent{
			Reason: &BanError{Reason: v.Code.String(), Expire: v.Expire},
		}}
	case *events.StreamReplaced:
		return []Event{DisconnectedEvent{Reason: ErrStreamReplaced}}
	case *events.Message:
		return normalizeMessage(v)
	case *events.UndecryptableMessage:
		return translateUndecryptable(v)
	case *events.Receipt:
		return translateReceipt(v)
	case *events.ChatPresence:
		return []Event{Typing{
			Chat:   v.Chat,
			Sender: v.Sender,
			Typing: v.State == waTypes.ChatPresenceComposing,
		}}
	case *events.Presence:
		return []Event{PresenceChanged{
			User:     v.From,
			Online:   !v.Unavailable,
			LastSeen: v.LastSeen,
		}}
	case *events.PushName:
		return []Event{ContactChanged{User: v.JID, PushName: v.NewPushName}}
	case *events.UserAbout:
		return []Event{ContactChanged{User: v.JID, About: v.Status}}
	case *events.Picture:
		// A group photo change is group news, not contact news: the chat
		// row owns the avatar there.
		if v.JID.Server == waTypes.GroupServer {
			return []Event{GroupChanged{
				Group:     v.JID,
				Kind:      GroupPhoto,
				Sender:    v.Author,
				Timestamp: v.Timestamp,
			}}
		}
		if v.Remove {
			return []Event{ContactChanged{User: v.JID, PictureRemoved: true}}
		}
		return []Event{ContactChanged{User: v.JID, AvatarID: v.PictureID}}
	case *events.JoinedGroup:
		// We joined (were added, created it, or used a link). The wire
		// carries no timestamp for this one, so it stays zero rather than
		// pretending arrival time is when it happened.
		return []Event{GroupChanged{
			Group:  v.JID,
			Kind:   GroupJoin,
			Sender: derefJID(v.Sender),
		}}
	case *events.GroupInfo:
		return translateGroupInfo(v)
	case *events.Blocklist:
		return translateBlocklist(v)
	case *events.HistorySync:
		if v.Data == nil {
			return nil
		}
		return []Event{HistorySyncBatch{Data: v.Data}}
	default:
		return nil
	}
}

// translateBlocklist turns one entry per change into one event per change.
// An "modify" action carries no entries (whatsmeow re-requests the list
// itself), so it surfaces as no events rather than a bogus refresh.
func translateBlocklist(v *events.Blocklist) []Event {
	out := make([]Event, 0, len(v.Changes))
	for _, ch := range v.Changes {
		blocked := ch.Action == events.BlocklistChangeActionBlock
		out = append(out, ContactChanged{User: ch.JID, Blocked: &blocked})
	}
	return out
}

// translateGroupInfo fans one metadata event out: a single node can change
// the subject, move several participants, and flip a setting, and an app
// wants each of those as its own renderable fact rather than one blob.
func translateGroupInfo(v *events.GroupInfo) []Event {
	base := GroupChanged{
		Group:     v.JID,
		Sender:    derefJID(v.Sender),
		Timestamp: v.Timestamp,
	}
	out := make([]Event, 0, 6)

	appendKind := func(kind GroupChangeKind, set func(*GroupChanged)) {
		e := base
		e.Kind = kind
		set(&e)
		out = append(out, e)
	}

	if v.Name != nil {
		appendKind(GroupSubject, func(e *GroupChanged) { e.Subject = v.Name.Name })
	}
	if v.Topic != nil {
		appendKind(GroupTopic, func(e *GroupChanged) { e.Topic = v.Topic.Topic })
	}
	if len(v.Join) > 0 {
		appendKind(GroupJoin, func(e *GroupChanged) { e.Participants = v.Join })
	}
	if len(v.Leave) > 0 {
		appendKind(GroupLeave, func(e *GroupChanged) { e.Participants = v.Leave })
	}
	if len(v.Promote) > 0 {
		appendKind(GroupPromote, func(e *GroupChanged) { e.Participants = v.Promote })
	}
	if len(v.Demote) > 0 {
		appendKind(GroupDemote, func(e *GroupChanged) { e.Participants = v.Demote })
	}
	if v.Locked != nil || v.Announce != nil || v.Ephemeral != nil || v.MembershipApprovalMode != nil {
		// Which setting moved is not part of GroupChanged; the kind tells a
		// UI to re-read GetGroupInfo and re-render from the answer.
		appendKind(GroupSettings, func(*GroupChanged) {})
	}
	if v.Delete != nil && v.Delete.Deleted {
		// A deleted group is "gone" in the only vocabulary the union has:
		// the roster went with it, so apps treat it like leaving.
		appendKind(GroupLeave, func(*GroupChanged) {})
	}
	return out
}

// derefJID unwraps the optional sender whatsmeow attaches to group events.
func derefJID(p *waTypes.JID) waTypes.JID {
	if p == nil {
		return waTypes.JID{}
	}
	return *p
}

// translateUndecryptable surfaces a message we could not read as a message
// rather than swallowing it: the app has to show that *something* arrived.
func translateUndecryptable(v *events.UndecryptableMessage) []Event {
	m := types.Message{
		ID:        types.MessageID(v.Info.ID),
		Chat:      v.Info.Chat,
		Sender:    v.Info.Sender,
		Outgoing:  v.Info.IsFromMe,
		Timestamp: v.Info.Timestamp,
		Type:      types.MessageUnknown,
		Body:      "decryption failed",
	}
	SetRawJSON(&m)
	return []Event{IncomingMessage{Message: m}}
}

// translateReceipt maps a delivery/read receipt onto our status enum.
// Anything we do not model ("retry", transport-level notices) returns no
// event: there is no honest status to report for them.
func translateReceipt(v *events.Receipt) []Event {
	status, ok := receiptStatus(v.Type)
	if !ok {
		return nil
	}
	sender := v.MessageSender
	if sender.IsEmpty() {
		sender = v.Sender
	}
	return []Event{Receipt{
		Chat:       v.Chat,
		Sender:     sender,
		MessageIDs: v.MessageIDs,
		Status:     status,
		Timestamp:  v.Timestamp,
	}}
}

// receiptStatus is the whatsmeow-receipt → ewap-status table.
func receiptStatus(t waTypes.ReceiptType) (types.MessageStatus, bool) {
	switch t {
	case waTypes.ReceiptTypeDelivered:
		return types.StatusDelivered, true
	case waTypes.ReceiptTypeSender:
		// The server acked: the message left this device, nothing more.
		return types.StatusSent, true
	case waTypes.ReceiptTypeRead, waTypes.ReceiptTypeReadSelf:
		return types.StatusRead, true
	case waTypes.ReceiptTypePlayed, waTypes.ReceiptTypePlayedSelf:
		return types.StatusPlayed, true
	default:
		return 0, false
	}
}

// translateQR fans one QR event out into a QRReceived per code, so a client
// can render the whole rotation (or just the first frame) from the stream.
func translateQR(v *events.QR) []Event {
	if len(v.Codes) == 0 {
		return nil
	}
	out := make([]Event, 0, len(v.Codes))
	for i, code := range v.Codes {
		out = append(out, QRReceived{QR: PairQR{
			Code:      code,
			Index:     i,
			Count:     len(v.Codes),
			ExpiresIn: qrTTL,
		}})
	}
	return out
}

// translateLoggedOut maps a stream:error or connect-time logout. A connect
// failure that is actually a ban is reported as a ban, not as "logged out",
// so the client ends up in StateBanned rather than StateLoggedOut.
func translateLoggedOut(v *events.LoggedOut) []Event {
	if v.Reason == events.ConnectFailureTempBanned {
		return []Event{DisconnectedEvent{
			Reason: &BanError{Reason: v.Reason.String()},
		}}
	}
	reason := "stream:error"
	if v.OnConnect {
		reason = "connect failure: " + v.Reason.String()
	}
	return []Event{LoggedOutEvent{Reason: reason, Permanent: true}}
}

// translateConnectFailure maps a rejected connection. 401/403 mean the session
// is gone (logout); anything else is a plain failed connect.
func translateConnectFailure(v *events.ConnectFailure) []Event {
	switch v.Reason {
	case events.ConnectFailureLoggedOut, events.ConnectFailureMainDeviceGone:
		return []Event{LoggedOutEvent{
			Reason:    fmt.Sprintf("connect failure: %s (%s)", v.Reason, v.Message),
			Permanent: true,
		}}
	case events.ConnectFailureTempBanned:
		return []Event{DisconnectedEvent{
			Reason: &BanError{Reason: v.Reason.String()},
		}}
	default:
		return []Event{DisconnectedEvent{
			Reason: fmt.Errorf("ewap: connect failure: %s (%s)", v.Reason, v.Message),
		}}
	}
}
