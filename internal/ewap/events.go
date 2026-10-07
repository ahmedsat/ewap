package ewap

import (
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/ahmedsat/ewap/types"
)

// Event is every object the client's bus / Subscribe channel can deliver.
// The marker lives on a tiny embedded struct so the library can type-switch
// on events cheaply and so apps get compile-time checkouts.
type Event interface{ isEvent() }

type eventBase struct{}

func (eventBase) isEvent() {}

// EventName maps an Event to its stable wire/SSE name. These names are part
// of the public contract (see docs/web-ui.md) and must not change between
// releases.
func EventName(e Event) string {
	switch e.(type) {
	case StateChanged:
		return "state"
	case ConnectedEvent:
		return "connected"
	case DisconnectedEvent:
		return "disconnected"
	case LoggedOutEvent:
		return "logged_out"
	case QRReceived:
		return "qr"
	case PairSuccess:
		return "pair_success"
	case PairFailed:
		return "pair_failed"
	case IncomingMessage:
		return "message"
	case MessageUpdated:
		return "updated"
	case MessageRevoked:
		return "revoked"
	case Receipt:
		return "receipt"
	case Typing:
		return "typing"
	case PresenceChanged:
		return "presence"
	case GroupChanged:
		return "group"
	case ContactChanged:
		return "contact"
	case MediaProgress:
		return "media"
	case HistorySyncProgress:
		return "hist_sync"
	case HistorySyncDone:
		return "hist_sync"
	default:
		return "unknown"
	}
}

// PairQR is one QR frame. whatsmeow cycles codes; the library just forwards
// them in order along with which index we're at.
type PairQR struct {
	Code      string        `json:"code"`       // the raw string to encode as a QR matrix
	Index     int           `json:"index"`      // 0-based
	Count     int           `json:"count"`      // total codes in this session
	ExpiresIn time.Duration `json:"expires_in"` // how long to display this frame
}

// GroupChangeKind is the payload discriminator for GroupChanged.
type GroupChangeKind int

const (
	GroupJoin GroupChangeKind = iota
	GroupLeave
	GroupPromote
	GroupDemote
	GroupSubject
	GroupPhoto
	GroupSettings
	// GroupTopic is appended after the original seven so their positions
	// (and any value a UI already parsed) stay stable.
	GroupTopic
)

// String returns a stable lowercase name used as the "kind" payload of
// GroupChanged events; part of the wire contract.
func (k GroupChangeKind) String() string {
	switch k {
	case GroupJoin:
		return "join"
	case GroupLeave:
		return "leave"
	case GroupPromote:
		return "promote"
	case GroupDemote:
		return "demote"
	case GroupSubject:
		return "subject"
	case GroupPhoto:
		return "photo"
	case GroupSettings:
		return "settings"
	case GroupTopic:
		return "topic"
	default:
		return "unknown"
	}
}

// StateChanged fires on every Client lifecycle transition.
type StateChanged struct {
	eventBase
	From   types.ClientState `json:"from"`
	To     types.ClientState `json:"to"`
	Reason error             `json:"-"`
}

// ConnectedEvent fires once the socket is up and events start flowing.
type ConnectedEvent struct {
	eventBase
}

// DisconnectedEvent fires when the socket drops. If WillReconnect the client
// schedules the reconnect backoff itself.
type DisconnectedEvent struct {
	eventBase
	Reason        error `json:"-"`
	WillReconnect bool  `json:"will_reconnect"`
}

// LoggedOutEvent fires when the device is removed from the account servers
// (or a multi-device revoke). The session should be deleted locally.
type LoggedOutEvent struct {
	eventBase
	Reason    string `json:"reason"`
	Permanent bool   `json:"permanent"`
}

// QRReceived carries a fresh pairing QR. The client is in StateWaitingForPair.
type QRReceived struct {
	eventBase
	QR PairQR `json:"qr"`
}

// PairSuccess fires once the QR is scanned and the session is stored.
type PairSuccess struct {
	eventBase
	Phone string `json:"phone"`
}

// PairFailed fires when a pairing attempt fails (bad/expired QR, server
// reject). If Retryable a new QRReceived may follow.
type PairFailed struct {
	eventBase
	Err       error `json:"-"`
	Retryable bool  `json:"retryable"`
}

// IncomingMessage is a fully-formed message from the network (or a message
// that was received while offline and is now restored).
type IncomingMessage struct {
	eventBase
	Message types.Message `json:"message"`
}

// MessageUpdated announces an edit (or, for status flips, a status change).
// Message is the newest revision; PrevBody holds the body being replaced
// ("" if the library had no prior version stored) so the UI can diff without
// a round trip.
type MessageUpdated struct {
	eventBase
	Message  types.Message `json:"message"`
	PrevBody string        `json:"prev_body,omitempty"`
}

// MessageRevoked announces a deletion/revocation.
type MessageRevoked struct {
	eventBase
	Chat         types.JID       `json:"chat"`
	MessageID    types.MessageID `json:"message_id"`
	Sender       types.JID       `json:"sender"`
	ViewOnceOnly bool            `json:"-"`
}

// Receipt announces a delivery/read state change for one or more messages.
type Receipt struct {
	eventBase
	Chat       types.JID           `json:"chat"`
	Sender     types.JID           `json:"sender,omitempty"`
	MessageIDs []types.MessageID   `json:"message_ids"`
	Status     types.MessageStatus `json:"status"`
	Timestamp  time.Time           `json:"timestamp,omitempty"`
}

// Typing announces that Sender started/stopped typing in Chat.
type Typing struct {
	eventBase
	Chat   types.JID `json:"chat"`
	Sender types.JID `json:"sender"`
	Typing bool      `json:"typing"`
}

// PresenceChanged is a contact's online state change in a direct chat.
type PresenceChanged struct {
	eventBase
	User     types.JID `json:"user"`
	Online   bool      `json:"online"`
	LastSeen time.Time `json:"last_seen,omitempty"`
}

// GroupChanged is any membership/subject/icon/settings change in a group.
type GroupChanged struct {
	eventBase
	Group        types.JID       `json:"group"`
	Kind         GroupChangeKind `json:"kind"`
	Subject      string          `json:"subject,omitempty"`      // for GroupSubject
	Topic        string          `json:"topic,omitempty"`        // for GroupTopic
	Participants []types.JID     `json:"participants,omitempty"` // for GroupJoin/Leave/Promote/Demote
	Sender       types.JID       `json:"sender,omitempty"`
	Timestamp    time.Time       `json:"timestamp,omitempty"`
}

// ContactChanged fires when a cached contact needs refreshing: a profile
// name, about text, picture or block state changed (or the contact simply
// became known through a message or presence). Fields that did not change
// stay zero, so a handler switches on what it cares about; User alone is
// enough to refetch the row.
type ContactChanged struct {
	eventBase
	User           types.JID `json:"user"`
	PushName       string    `json:"push_name,omitempty"`       // new push name
	About          string    `json:"about,omitempty"`           // new about text ("" means unchanged, not cleared)
	AvatarID       string    `json:"avatar_id,omitempty"`       // picture now has this id
	PictureRemoved bool      `json:"picture_removed,omitempty"` // picture was cleared
	Blocked        *bool     `json:"blocked,omitempty"`         // nil when the block state did not change
}

// MediaProgress reports transfer progress for uploads/downloads. Direction is
// "upload" or "download"; Kind is the ewap MessageType name, e.g. "image".
type MediaProgress struct {
	eventBase
	Direction string `json:"direction"`
	Kind      string `json:"kind"`
	Transfer  int64  `json:"transfer,omitempty"` // bytes so far
	Total     int64  `json:"total,omitempty"`    // expected bytes; 0 if unknown
}

// HistorySyncProgress tracks the restore of recent history after a new
// pairing (synced count out of total).
type HistorySyncProgress struct {
	eventBase
	Total  int `json:"total"`
	Synced int `json:"synced"`
}

// HistorySyncBatch carries one downloaded history-sync blob to the store.
// It never reaches subscribers: a batch is work to do, not a notification —
// apps see HistorySyncProgress and HistorySyncDone instead (the raw blob is
// a whatsmeow protobuf, which apps are never handed).
type HistorySyncBatch struct {
	eventBase
	Data *waHistorySync.HistorySync
}

// HistorySyncDone announces the restore is complete. Count is the number of
// messages the batch contributed.
type HistorySyncDone struct {
	eventBase
	Count int `json:"count"`
}
