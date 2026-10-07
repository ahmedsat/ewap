package ewap

// The event union is defined in internal/ewap and aliased into this package.
//
// Why: AGENTS.md designates internal/ewap as the only place allowed to name
// whatsmeow event types. Translation (whatsmeow event -> Event) therefore has
// to live there, which means the events it produces must be *reachable from*
// internal/ewap without an import cycle. Defining them there and aliasing
// them here keeps one source of truth, keeps the public names exactly what
// docs/api-design.md §7 promises (`ewap.IncomingMessage`), and — as a bonus —
// closes the union harder than an unexported method in the same package
// could: no code outside internal/ewap can ever implement Event, so the type
// switch in every app stays exhaustive by construction.
import iewap "github.com/ahmedsat/ewap/internal/ewap"

// Event is a closed union of everything the bus can deliver. Use a type
// switch:
//
//	for ev := range sub.C {
//	    switch e := ev.(type) {
//	    case ewap.IncomingMessage: ...
//	    case ewap.Receipt:          ...
//	    }
//	}
type Event = iewap.Event

// EventName maps an Event to its stable wire/SSE name (see docs/web-ui.md).
// These names must not change between releases.
func EventName(e Event) string { return iewap.EventName(e) }

// PairQR is one QR frame of a pairing session.
type PairQR = iewap.PairQR

// GroupChangeKind is the payload discriminator for GroupChanged.
type GroupChangeKind = iewap.GroupChangeKind

// GroupChangeKind constants, in the order docs/api-design.md §7 lists them.
const (
	GroupJoin     = iewap.GroupJoin
	GroupLeave    = iewap.GroupLeave
	GroupPromote  = iewap.GroupPromote
	GroupDemote   = iewap.GroupDemote
	GroupSubject  = iewap.GroupSubject
	GroupPhoto    = iewap.GroupPhoto
	GroupSettings = iewap.GroupSettings
	GroupTopic    = iewap.GroupTopic
)

// --- lifecycle ---

// StateChanged fires on every Client lifecycle transition.
type StateChanged = iewap.StateChanged

// ConnectedEvent fires once the socket is up and events start flowing.
type ConnectedEvent = iewap.ConnectedEvent

// DisconnectedEvent fires when the socket drops.
type DisconnectedEvent = iewap.DisconnectedEvent

// LoggedOutEvent fires when the device is removed from the account servers.
type LoggedOutEvent = iewap.LoggedOutEvent

// --- pairing ---

// QRReceived carries a fresh pairing QR.
type QRReceived = iewap.QRReceived

// PairSuccess fires once the QR is scanned and the session is stored.
type PairSuccess = iewap.PairSuccess

// PairFailed fires when a pairing attempt fails.
type PairFailed = iewap.PairFailed

// --- messaging ---

// IncomingMessage is a fully-formed message from the network.
type IncomingMessage = iewap.IncomingMessage

// MessageUpdated announces an edit or a status flip.
type MessageUpdated = iewap.MessageUpdated

// MessageRevoked announces a deletion/revocation.
type MessageRevoked = iewap.MessageRevoked

// Receipt announces a delivery/read state change for messages.
type Receipt = iewap.Receipt

// --- interaction ---

// Typing announces that Sender started/stopped typing in Chat.
type Typing = iewap.Typing

// PresenceChanged is a contact's online state change.
type PresenceChanged = iewap.PresenceChanged

// GroupChanged is any membership/subject/icon/settings change in a group.
type GroupChanged = iewap.GroupChanged

// ContactChanged fires when a cached contact needs refreshing.
type ContactChanged = iewap.ContactChanged

// --- media & sync ---

// MediaProgress reports transfer progress for uploads/downloads.
type MediaProgress = iewap.MediaProgress

// HistorySyncProgress tracks the restore of recent history.
type HistorySyncProgress = iewap.HistorySyncProgress

// HistorySyncDone announces the restore is complete.
type HistorySyncDone = iewap.HistorySyncDone
