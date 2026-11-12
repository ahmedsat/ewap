package ewap

import (
	"time"

	"github.com/ahmedsat/ewap/types"
)

// Event is one thing that happened to an account. The concrete types below are
// the complete event union; new fields are only ever added, so a type switch
// with a default branch stays forward compatible.
type Event interface{ isEvent() }

// StateChanged is emitted whenever the lifecycle state moves. It is delivered
// before the event that caused the move (Connected, Disconnected, ...).
type StateChanged struct {
	From   types.AccountState
	To     types.AccountState
	Reason error
}

// Connected means the session is authenticated and ready for actions.
type Connected struct{}

// Disconnected means the socket was lost. WillReconnect reports whether the
// account's reconnect policy will try again.
type Disconnected struct {
	Reason        error
	WillReconnect bool
}

// LoggedOut means the session can no longer be used. Permanent is false for a
// temporary ban, where the device may recover later.
type LoggedOut struct {
	Reason    string
	Permanent bool
}

// QRReceived carries one QR frame. PairQR streams the same frames.
type QRReceived struct {
	QR types.PairQR
}

// PairSuccess means the device was linked.
type PairSuccess struct {
	Phone string
}

// PairFailed means a linking attempt failed. Retryable reports whether another
// attempt may work.
type PairFailed struct {
	Err       error
	Retryable bool
}

// IncomingMessage is a newly stored message. It is emitted after the message is
// persisted, so reads inside the handler see it.
type IncomingMessage struct {
	Message types.Message
}

// MessageUpdated is an edit to an existing message. PrevBody is the body before
// the edit was applied.
type MessageUpdated struct {
	Message  types.Message
	PrevBody string
}

// MessageRevoked means a message was deleted for everyone.
type MessageRevoked struct {
	Chat   types.JID
	ID     types.MessageID
	Sender types.JID
}

// Receipt reports delivery/read status for one or more outgoing messages.
type Receipt struct {
	Chat       types.JID
	Sender     types.JID
	MessageIDs []types.MessageID
	Status     types.MessageStatus
	At         time.Time
}

// Typing reports a chat presence change.
type Typing struct {
	Chat   types.JID
	Sender types.JID
	Typing bool
}

// PresenceChanged reports a contact's online state.
type PresenceChanged struct {
	User     types.JID
	Online   bool
	LastSeen time.Time
}

// GroupChangeKind classifies a group update.
type GroupChangeKind uint8

const (
	GroupJoin GroupChangeKind = iota
	GroupLeave
	GroupPromote
	GroupDemote
	GroupSubject
	GroupTopic
	GroupSettings
	GroupPhoto
)

// GroupChanged reports one group change. Subject, Topic, Announce and
// Locked are set only on the matching Kind; Announce and Locked report the
// new value.
type GroupChanged struct {
	Group        types.JID
	Kind         GroupChangeKind
	Subject      string
	Topic        string
	Participants []types.JID
	Sender       types.JID
	At           time.Time
	Announce     *bool
	Locked       *bool
}

// ContactChanged reports a contact update.
type ContactChanged struct {
	User           types.JID
	PushName       string
	About          string
	AvatarID       string
	PictureRemoved bool
	Blocked        *bool
}

// MediaProgress reports upload/download progress.
type MediaProgress struct {
	Direction string
	Kind      string
	Transfer  int64
	Total     int64
}

// HistorySyncProgress reports how much of a history batch has been folded in.
type HistorySyncProgress struct {
	Total  int
	Synced int
}

// HistorySyncDone means a history batch finished.
type HistorySyncDone struct {
	Count int
}

func (StateChanged) isEvent()        {}
func (Connected) isEvent()           {}
func (Disconnected) isEvent()        {}
func (LoggedOut) isEvent()           {}
func (QRReceived) isEvent()          {}
func (PairSuccess) isEvent()         {}
func (PairFailed) isEvent()          {}
func (IncomingMessage) isEvent()     {}
func (MessageUpdated) isEvent()      {}
func (MessageRevoked) isEvent()      {}
func (Receipt) isEvent()             {}
func (Typing) isEvent()              {}
func (PresenceChanged) isEvent()     {}
func (GroupChanged) isEvent()        {}
func (ContactChanged) isEvent()      {}
func (MediaProgress) isEvent()       {}
func (HistorySyncProgress) isEvent() {}
func (HistorySyncDone) isEvent()     {}
