package ewap

import (
	"context"
	"sync"
	"time"
)

// MessageEvent is emitted after an incoming or outgoing message has been stored.
type MessageEvent = StoredMessage

// QRCodeEvent is emitted when WhatsApp requires QR code login.
type QRCodeEvent struct {
	Code    string
	Timeout time.Duration
}

// PairSuccessEvent is emitted after QR pairing completes.
type PairSuccessEvent struct {
	Device       string
	LID          string
	BusinessName string
	Platform     string
}

// PairErrorEvent is emitted when pairing fails locally after a pair-success node.
type PairErrorEvent struct {
	Device       string
	LID          string
	BusinessName string
	Platform     string
	Error        string
}

// QRScannedWithoutMultideviceEvent is emitted when the phone scanned the QR code
// but has not enabled WhatsApp multidevice.
type QRScannedWithoutMultideviceEvent struct{}

// ConnectedEvent is emitted when the client is authenticated and connected.
type ConnectedEvent struct{}

// KeepAliveTimeoutEvent is emitted when a keepalive ping times out.
type KeepAliveTimeoutEvent struct {
	ErrorCount  int
	LastSuccess time.Time
}

// KeepAliveRestoredEvent is emitted when keepalive pings recover.
type KeepAliveRestoredEvent struct{}

// DisconnectedEvent is emitted when the client disconnects.
type DisconnectedEvent struct {
	Err error
}

// LoggedOutEvent is emitted when the WhatsApp session is logged out.
type LoggedOutEvent struct {
	Reason    string
	OnConnect bool
}

// StreamReplacedEvent is emitted when another client replaces this session's stream.
type StreamReplacedEvent struct{}

// TemporaryBanEvent is emitted when WhatsApp temporarily bans the account.
type TemporaryBanEvent struct {
	Code   string
	Expire time.Duration
}

// ConnectFailureEvent is emitted for unhandled connection failure reasons.
type ConnectFailureEvent struct {
	Reason  string
	Message string
}

// ClientOutdatedEvent is emitted when WhatsApp rejects the client as outdated.
type ClientOutdatedEvent struct{}

// StreamErrorEvent is emitted for unhandled stream error codes.
type StreamErrorEvent struct {
	Code string
}

// UndecryptableMessageEvent is emitted when an incoming message cannot be decrypted.
type UndecryptableMessageEvent struct {
	ID              string
	Chat            string
	From            string
	Timestamp       time.Time
	IsUnavailable   bool
	UnavailableType string
	DecryptFailMode string
}

// ReceiptEvent is emitted for delivery/read receipts.
type ReceiptEvent struct {
	Chat          string
	From          string
	MessageIDs    []string
	Timestamp     time.Time
	Type          string
	MessageSender string
}

// ChatPresenceEvent is emitted for typing notifications.
type ChatPresenceEvent struct {
	Chat  string
	From  string
	State string
	Media string
}

// PresenceEvent is emitted for a subscribed user's presence update.
type PresenceEvent struct {
	From        string
	Unavailable bool
	LastSeen    time.Time
}

// JoinedGroupEvent is emitted when the account joins a group.
type JoinedGroupEvent struct {
	Group     string
	Reason    string
	Type      string
	CreateKey string
	Sender    string
	Notify    string
	Name      string
	Topic     string
	Timestamp time.Time
}

// GroupInfoEvent is emitted when group metadata changes.
type GroupInfoEvent struct {
	Group                  string
	Sender                 string
	Notify                 string
	Timestamp              time.Time
	Name                   string
	Topic                  string
	Locked                 bool
	Announce               bool
	Ephemeral              bool
	MembershipApprovalMode bool
	Join                   []string
	Leave                  []string
	Promote                []string
	Demote                 []string
	Deleted                bool
	Suspended              bool
	Unsuspended            bool
	InviteLink             string
}

// PictureEvent is emitted when a user or group picture changes.
type PictureEvent struct {
	JID       string
	Author    string
	Timestamp time.Time
	Removed   bool
	PictureID string
}

// UserAboutEvent is emitted when a user's about/status text changes.
type UserAboutEvent struct {
	JID       string
	Status    string
	Timestamp time.Time
}

// IdentityChangeEvent is emitted when another user changes their primary device.
type IdentityChangeEvent struct {
	JID       string
	Timestamp time.Time
	Implicit  bool
}

// PrivacySettingsEvent contains current privacy setting values and changed flags.
type PrivacySettingsEvent struct {
	GroupAdd            string
	LastSeen            string
	Status              string
	Profile             string
	ReadReceipts        string
	CallAdd             string
	Online              string
	Messages            string
	Defense             string
	Stickers            string
	GroupAddChanged     bool
	LastSeenChanged     bool
	StatusChanged       bool
	ProfileChanged      bool
	ReadReceiptsChanged bool
	OnlineChanged       bool
	CallAddChanged      bool
	MessagesChanged     bool
	DefenseChanged      bool
	StickersChanged     bool
}

// OfflineSyncPreviewEvent reports how many missed events the server will send.
type OfflineSyncPreviewEvent struct {
	Total          int
	AppDataChanges int
	Messages       int
	Notifications  int
	Receipts       int
}

// OfflineSyncCompletedEvent reports that missed-event delivery finished.
type OfflineSyncCompletedEvent struct {
	Count int
}

// MediaRetryEvent is emitted after a media retry response is handled.
type MediaRetryEvent struct {
	MessageID string
	Chat      string
	Sender    string
	Timestamp time.Time
	Result    string
	ErrorCode int
}

// BlocklistChangeEvent is one block/unblock change.
type BlocklistChangeEvent struct {
	JID    string
	Action string
}

// BlocklistEvent is emitted when the authenticated account's blocklist changes.
type BlocklistEvent struct {
	Action  string
	Changes []BlocklistChangeEvent
}

// AccountTimelockEvent is emitted when an account enforcement/timelock changes.
type AccountTimelockEvent struct {
	EnforcementType     string
	IsActive            bool
	TimeEnforcementEnds time.Time
}

type handlerSet[T any] struct {
	mu       sync.RWMutex
	nextID   uint64
	handlers map[uint64]func(context.Context, T)
}

func newHandlerSet[T any]() *handlerSet[T] {
	return &handlerSet[T]{handlers: make(map[uint64]func(context.Context, T))}
}

func (h *handlerSet[T]) add(fn func(context.Context, T)) func() {
	if fn == nil {
		return func() {}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	h.handlers[id] = fn
	return func() { h.remove(id) }
}

func (h *handlerSet[T]) remove(id uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.handlers, id)
}

func (h *handlerSet[T]) snapshot() []func(context.Context, T) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]func(context.Context, T), 0, len(h.handlers))
	for _, fn := range h.handlers {
		out = append(out, fn)
	}
	return out
}

func emit[T any](h *handlerSet[T], ctx context.Context, evt T) {
	for _, fn := range h.snapshot() {
		fnCopy := fn
		safeCall(func() { fnCopy(ctx, evt) })
	}
}

type eventHandlers struct {
	message                     *handlerSet[MessageEvent]
	qr                          *handlerSet[QRCodeEvent]
	pairSuccess                 *handlerSet[PairSuccessEvent]
	pairError                   *handlerSet[PairErrorEvent]
	qrScannedWithoutMultidevice *handlerSet[QRScannedWithoutMultideviceEvent]
	connected                   *handlerSet[ConnectedEvent]
	keepAliveTimeout            *handlerSet[KeepAliveTimeoutEvent]
	keepAliveRestored           *handlerSet[KeepAliveRestoredEvent]
	disconnected                *handlerSet[DisconnectedEvent]
	loggedOut                   *handlerSet[LoggedOutEvent]
	streamReplaced              *handlerSet[StreamReplacedEvent]
	temporaryBan                *handlerSet[TemporaryBanEvent]
	connectFailure              *handlerSet[ConnectFailureEvent]
	clientOutdated              *handlerSet[ClientOutdatedEvent]
	streamError                 *handlerSet[StreamErrorEvent]
	undecryptableMessage        *handlerSet[UndecryptableMessageEvent]
	receipt                     *handlerSet[ReceiptEvent]
	chatPresence                *handlerSet[ChatPresenceEvent]
	presence                    *handlerSet[PresenceEvent]
	joinedGroup                 *handlerSet[JoinedGroupEvent]
	groupInfo                   *handlerSet[GroupInfoEvent]
	picture                     *handlerSet[PictureEvent]
	userAbout                   *handlerSet[UserAboutEvent]
	identityChange              *handlerSet[IdentityChangeEvent]
	privacySettings             *handlerSet[PrivacySettingsEvent]
	offlineSyncPreview          *handlerSet[OfflineSyncPreviewEvent]
	offlineSyncCompleted        *handlerSet[OfflineSyncCompletedEvent]
	mediaRetry                  *handlerSet[MediaRetryEvent]
	blocklist                   *handlerSet[BlocklistEvent]
	accountTimelock             *handlerSet[AccountTimelockEvent]
}

func newEventHandlers() *eventHandlers {
	return &eventHandlers{
		message:                     newHandlerSet[MessageEvent](),
		qr:                          newHandlerSet[QRCodeEvent](),
		pairSuccess:                 newHandlerSet[PairSuccessEvent](),
		pairError:                   newHandlerSet[PairErrorEvent](),
		qrScannedWithoutMultidevice: newHandlerSet[QRScannedWithoutMultideviceEvent](),
		connected:                   newHandlerSet[ConnectedEvent](),
		keepAliveTimeout:            newHandlerSet[KeepAliveTimeoutEvent](),
		keepAliveRestored:           newHandlerSet[KeepAliveRestoredEvent](),
		disconnected:                newHandlerSet[DisconnectedEvent](),
		loggedOut:                   newHandlerSet[LoggedOutEvent](),
		streamReplaced:              newHandlerSet[StreamReplacedEvent](),
		temporaryBan:                newHandlerSet[TemporaryBanEvent](),
		connectFailure:              newHandlerSet[ConnectFailureEvent](),
		clientOutdated:              newHandlerSet[ClientOutdatedEvent](),
		streamError:                 newHandlerSet[StreamErrorEvent](),
		undecryptableMessage:        newHandlerSet[UndecryptableMessageEvent](),
		receipt:                     newHandlerSet[ReceiptEvent](),
		chatPresence:                newHandlerSet[ChatPresenceEvent](),
		presence:                    newHandlerSet[PresenceEvent](),
		joinedGroup:                 newHandlerSet[JoinedGroupEvent](),
		groupInfo:                   newHandlerSet[GroupInfoEvent](),
		picture:                     newHandlerSet[PictureEvent](),
		userAbout:                   newHandlerSet[UserAboutEvent](),
		identityChange:              newHandlerSet[IdentityChangeEvent](),
		privacySettings:             newHandlerSet[PrivacySettingsEvent](),
		offlineSyncPreview:          newHandlerSet[OfflineSyncPreviewEvent](),
		offlineSyncCompleted:        newHandlerSet[OfflineSyncCompletedEvent](),
		mediaRetry:                  newHandlerSet[MediaRetryEvent](),
		blocklist:                   newHandlerSet[BlocklistEvent](),
		accountTimelock:             newHandlerSet[AccountTimelockEvent](),
	}
}
