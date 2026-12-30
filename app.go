package ewap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// Config configures an ewap App.
type Config struct {
	// DBPath is the SQLite file path. Required. The same file holds the
	// WhatsApp session store and ewap's message/metadata tables.
	DBPath string
	// MediaDir is where downloaded media bytes are written. Optional; it
	// defaults to the DB path without its extension plus "_media".
	MediaDir string
	// QROut receives QR codes and actionable login messages. Optional; defaults to os.Stdout.
	QROut io.Writer
}

// Status describes the current app/session state.
type Status struct {
	LoggedIn        bool      `json:"logged_in"`
	Connected       bool      `json:"connected"`
	Device          string    `json:"device,omitempty"`
	Restricted      bool      `json:"restricted"`
	RestrictionEnds time.Time `json:"-"`
}

type statusJSON struct {
	LoggedIn        bool       `json:"logged_in"`
	Connected       bool       `json:"connected"`
	Device          string     `json:"device,omitempty"`
	Restricted      bool       `json:"restricted"`
	RestrictionEnds *time.Time `json:"restriction_ends,omitempty"`
}

// MarshalJSON omits restriction_ends when there is no active restriction.
func (s Status) MarshalJSON() ([]byte, error) {
	out := statusJSON{
		LoggedIn:   s.LoggedIn,
		Connected:  s.Connected,
		Device:     s.Device,
		Restricted: s.Restricted,
	}
	if !s.RestrictionEnds.IsZero() {
		end := s.RestrictionEnds.UTC()
		out.RestrictionEnds = &end
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads the same representation produced by MarshalJSON.
func (s *Status) UnmarshalJSON(data []byte) error {
	var in statusJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	s.LoggedIn = in.LoggedIn
	s.Connected = in.Connected
	s.Device = in.Device
	s.Restricted = in.Restricted
	s.RestrictionEnds = time.Time{}
	if in.RestrictionEnds != nil {
		s.RestrictionEnds = *in.RestrictionEnds
	}
	return nil
}

// SendTextRequest is a request to send a text message.
type SendTextRequest struct {
	To   string
	Text string
}

// SendResult describes a sent message.
type SendResult struct {
	MessageID string
	Timestamp time.Time
}

// Presence is an ewap-owned presence state.
type Presence string

const (
	PresenceAvailable   Presence = "available"
	PresenceUnavailable Presence = "unavailable"
)

// App wraps a WhatsApp client and hides whatsmeow details.
type App struct {
	cfg Config

	mu              sync.RWMutex
	dbStore         *ewapStore
	container       *sqlstore.Container
	client          *whatsmeow.Client
	handlers        *eventHandlers
	closed          bool
	loggedIn        bool
	connected       bool
	device          string
	restricted      bool
	restrictionEnds time.Time
	closeCh         chan struct{}
}

func (a *App) CanSetPresence() bool {
	cli, err := a.requireClient(true)
	if err != nil ||
		cli == nil ||
		(len(cli.Store.PushName) == 0 && cli.MessengerConfig == nil) {
		return false
	}
	panic("unimplemented")
}

// New creates a new App with the given config.
func New(cfg Config) (*App, error) {
	if strings.TrimSpace(cfg.DBPath) == "" {
		return nil, fmt.Errorf("db path is required")
	}
	if cfg.QROut == nil {
		cfg.QROut = os.Stdout
	}
	store, err := openStore(context.Background(), cfg.DBPath, cfg.MediaDir)
	if err != nil {
		return nil, err
	}
	return &App{
		cfg:      cfg,
		dbStore:  store,
		handlers: newEventHandlers(),
		closeCh:  make(chan struct{}),
	}, nil
}

func (a *App) OnMessage(fn func(context.Context, MessageEvent)) func() {
	return a.handlers.message.add(fn)
}
func (a *App) OnQR(fn func(context.Context, QRCodeEvent)) func() { return a.handlers.qr.add(fn) }
func (a *App) OnPairSuccess(fn func(context.Context, PairSuccessEvent)) func() {
	return a.handlers.pairSuccess.add(fn)
}
func (a *App) OnPairError(fn func(context.Context, PairErrorEvent)) func() {
	return a.handlers.pairError.add(fn)
}
func (a *App) OnQRScannedWithoutMultidevice(fn func(context.Context, QRScannedWithoutMultideviceEvent)) func() {
	return a.handlers.qrScannedWithoutMultidevice.add(fn)
}
func (a *App) OnConnected(fn func(context.Context, ConnectedEvent)) func() {
	return a.handlers.connected.add(fn)
}
func (a *App) OnKeepAliveTimeout(fn func(context.Context, KeepAliveTimeoutEvent)) func() {
	return a.handlers.keepAliveTimeout.add(fn)
}
func (a *App) OnKeepAliveRestored(fn func(context.Context, KeepAliveRestoredEvent)) func() {
	return a.handlers.keepAliveRestored.add(fn)
}
func (a *App) OnDisconnected(fn func(context.Context, DisconnectedEvent)) func() {
	return a.handlers.disconnected.add(fn)
}
func (a *App) OnLoggedOut(fn func(context.Context, LoggedOutEvent)) func() {
	return a.handlers.loggedOut.add(fn)
}
func (a *App) OnStreamReplaced(fn func(context.Context, StreamReplacedEvent)) func() {
	return a.handlers.streamReplaced.add(fn)
}
func (a *App) OnTemporaryBan(fn func(context.Context, TemporaryBanEvent)) func() {
	return a.handlers.temporaryBan.add(fn)
}
func (a *App) OnConnectFailure(fn func(context.Context, ConnectFailureEvent)) func() {
	return a.handlers.connectFailure.add(fn)
}
func (a *App) OnClientOutdated(fn func(context.Context, ClientOutdatedEvent)) func() {
	return a.handlers.clientOutdated.add(fn)
}
func (a *App) OnStreamError(fn func(context.Context, StreamErrorEvent)) func() {
	return a.handlers.streamError.add(fn)
}
func (a *App) OnUndecryptableMessage(fn func(context.Context, UndecryptableMessageEvent)) func() {
	return a.handlers.undecryptableMessage.add(fn)
}
func (a *App) OnReceipt(fn func(context.Context, ReceiptEvent)) func() {
	return a.handlers.receipt.add(fn)
}
func (a *App) OnChatPresence(fn func(context.Context, ChatPresenceEvent)) func() {
	return a.handlers.chatPresence.add(fn)
}
func (a *App) OnPresence(fn func(context.Context, PresenceEvent)) func() {
	return a.handlers.presence.add(fn)
}
func (a *App) OnJoinedGroup(fn func(context.Context, JoinedGroupEvent)) func() {
	return a.handlers.joinedGroup.add(fn)
}
func (a *App) OnGroupInfo(fn func(context.Context, GroupInfoEvent)) func() {
	return a.handlers.groupInfo.add(fn)
}
func (a *App) OnPicture(fn func(context.Context, PictureEvent)) func() {
	return a.handlers.picture.add(fn)
}
func (a *App) OnUserAbout(fn func(context.Context, UserAboutEvent)) func() {
	return a.handlers.userAbout.add(fn)
}
func (a *App) OnIdentityChange(fn func(context.Context, IdentityChangeEvent)) func() {
	return a.handlers.identityChange.add(fn)
}
func (a *App) OnPrivacySettings(fn func(context.Context, PrivacySettingsEvent)) func() {
	return a.handlers.privacySettings.add(fn)
}
func (a *App) OnOfflineSyncPreview(fn func(context.Context, OfflineSyncPreviewEvent)) func() {
	return a.handlers.offlineSyncPreview.add(fn)
}
func (a *App) OnOfflineSyncCompleted(fn func(context.Context, OfflineSyncCompletedEvent)) func() {
	return a.handlers.offlineSyncCompleted.add(fn)
}
func (a *App) OnMediaRetry(fn func(context.Context, MediaRetryEvent)) func() {
	return a.handlers.mediaRetry.add(fn)
}
func (a *App) OnBlocklist(fn func(context.Context, BlocklistEvent)) func() {
	return a.handlers.blocklist.add(fn)
}
func (a *App) OnAccountTimelock(fn func(context.Context, AccountTimelockEvent)) func() {
	return a.handlers.accountTimelock.add(fn)
}

// Connect starts the WhatsApp client. It auto-connects and handles QR login if needed.
func (a *App) Connect(ctx context.Context) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrAlreadyClosed
	}
	if a.client != nil {
		a.mu.Unlock()
		return ErrAlreadyConnected
	}
	container := sqlstore.NewWithDB(a.dbStore.db, "sqlite3", waLog.Noop)
	if err := container.Upgrade(ctx); err != nil {
		a.mu.Unlock()
		return fmt.Errorf("upgrade store: %w", err)
	}
	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		a.mu.Unlock()
		return fmt.Errorf("get device: %w", err)
	}
	client := whatsmeow.NewClient(deviceStore, waLog.Noop)
	a.container = container
	a.client = client
	a.loggedIn = client.Store.ID != nil
	if client.Store.ID != nil {
		a.device = client.Store.ID.String()
	}
	a.mu.Unlock()

	client.AddEventHandler(a.handleEvent)

	if client.Store.ID == nil {
		if err := a.connectWithQR(ctx, client); err != nil {
			a.cleanupClient()
			return err
		}
		return nil
	}
	if err := client.Connect(); err != nil {
		a.cleanupClient()
		return fmt.Errorf("connect: %w", err)
	}
	return nil
}

func (a *App) connectWithQR(ctx context.Context, client *whatsmeow.Client) error {
	qrChan, err := client.GetQRChannel(ctx)
	if err != nil {
		return fmt.Errorf("get qr channel: %w", err)
	}
	if err := client.Connect(); err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	go func() {
		for evt := range qrChan {
			switch evt.Event {
			case whatsmeow.QRChannelEventCode:
				emit(a.handlers.qr, context.Background(), QRCodeEvent{Code: evt.Code, Timeout: evt.Timeout})
				qrterminal.GenerateHalfBlock(evt.Code, qrterminal.L, a.cfg.QROut)
			default:
				// Pairing success, timeout and passkey states are handled as events.
			}
		}
	}()
	return nil
}

func (a *App) cleanupClient() {
	a.mu.Lock()
	client := a.client
	a.client = nil
	a.container = nil
	a.connected = false
	a.loggedIn = false
	a.device = ""
	a.mu.Unlock()
	if client != nil {
		client.Disconnect()
	}
}

func (a *App) handleEvent(evt any) {
	ctx := context.Background()
	switch v := evt.(type) {
	case *events.QR:
		if len(v.Codes) > 0 {
			emit(a.handlers.qr, ctx, QRCodeEvent{Code: v.Codes[len(v.Codes)-1], Timeout: 20 * time.Second})
		}
	case *events.RotateADVSecret, *events.PairPasskeyRequest, *events.PairPasskeyError,
		*events.PairPasskeyConfirmation, *events.ManualLoginReconnect, *events.CATRefreshError,
		*events.HistorySync, *events.NewsletterMessageMeta, *events.MediaRetryError,
		*events.BlocklistChange, *events.MexNotificationData, *events.NewsletterJoin,
		*events.NewsletterLeave, *events.NewsletterMuteChange, *events.NewsletterMilestone,
		*events.NewsletterLiveUpdate:
		// Internal-only in v1.
	case *events.PairSuccess:
		a.mu.Lock()
		a.loggedIn = true
		a.device = v.ID.String()
		a.mu.Unlock()
		emit(a.handlers.pairSuccess, ctx, PairSuccessEvent{
			Device:       v.ID.String(),
			LID:          jidString(v.LID),
			BusinessName: v.BusinessName,
			Platform:     v.Platform,
		})
	case *events.PairError:
		errText := ""
		if v.Error != nil {
			errText = v.Error.Error()
		}
		fmt.Fprintf(os.Stderr, "ewap: pairing failed: %s\n", errText)
		emit(a.handlers.pairError, ctx, PairErrorEvent{
			Device:       v.ID.String(),
			LID:          jidString(v.LID),
			BusinessName: v.BusinessName,
			Platform:     v.Platform,
			Error:        errText,
		})
	case *events.QRScannedWithoutMultidevice:
		fmt.Fprintln(a.cfg.QROut, "QR code scanned, but multidevice is not enabled on the phone. Enable multidevice and rescan the code.")
		emit(a.handlers.qrScannedWithoutMultidevice, ctx, QRScannedWithoutMultideviceEvent{})
	case *events.Connected:
		a.mu.Lock()
		a.connected = true
		if a.client != nil && a.client.Store != nil && a.client.Store.ID != nil {
			a.loggedIn = true
			a.device = a.client.Store.ID.String()
		}
		a.mu.Unlock()
		emit(a.handlers.connected, ctx, ConnectedEvent{})
	case *events.KeepAliveTimeout:
		emit(a.handlers.keepAliveTimeout, ctx, KeepAliveTimeoutEvent{ErrorCount: v.ErrorCount, LastSuccess: v.LastSuccess})
	case *events.KeepAliveRestored:
		emit(a.handlers.keepAliveRestored, ctx, KeepAliveRestoredEvent{})
	case *events.Disconnected:
		a.setConnected(false)
		emit(a.handlers.disconnected, ctx, DisconnectedEvent{})
	case *events.StreamReplaced:
		a.setConnected(false)
		emit(a.handlers.disconnected, ctx, DisconnectedEvent{Err: fmt.Errorf("stream replaced")})
		emit(a.handlers.streamReplaced, ctx, StreamReplacedEvent{})
	case *events.LoggedOut:
		a.mu.Lock()
		a.connected = false
		a.loggedIn = false
		a.device = ""
		a.mu.Unlock()
		emit(a.handlers.loggedOut, ctx, LoggedOutEvent{Reason: v.Reason.String(), OnConnect: v.OnConnect})
	case *events.TemporaryBan:
		a.setConnected(false)
		emit(a.handlers.temporaryBan, ctx, TemporaryBanEvent{Code: v.Code.String(), Expire: v.Expire})
	case *events.ConnectFailure:
		a.setConnected(false)
		emit(a.handlers.connectFailure, ctx, ConnectFailureEvent{Reason: v.Reason.String(), Message: v.Message})
	case *events.ClientOutdated:
		a.setConnected(false)
		emit(a.handlers.clientOutdated, ctx, ClientOutdatedEvent{})
	case *events.StreamError:
		a.setConnected(false)
		emit(a.handlers.streamError, ctx, StreamErrorEvent{Code: v.Code})
	case *events.UndecryptableMessage:
		emit(a.handlers.undecryptableMessage, ctx, UndecryptableMessageEvent{
			ID:              string(v.Info.ID),
			Chat:            v.Info.Chat.String(),
			From:            v.Info.Sender.String(),
			Timestamp:       v.Info.Timestamp,
			IsUnavailable:   v.IsUnavailable,
			UnavailableType: string(v.UnavailableType),
			DecryptFailMode: string(v.DecryptFailMode),
		})
	case *events.Message:
		a.handleMessageEvent(ctx, v)
	case *events.FBMessage:
		a.handleFBMessage(ctx, v)
	case *events.Receipt:
		a.handleReceipt(ctx, v)
	case *events.ChatPresence:
		emit(a.handlers.chatPresence, ctx, ChatPresenceEvent{
			Chat:  v.Chat.String(),
			From:  jidString(v.Sender),
			State: string(v.State),
			Media: string(v.Media),
		})
	case *events.Presence:
		emit(a.handlers.presence, ctx, PresenceEvent{
			From:        v.From.String(),
			Unavailable: v.Unavailable,
			LastSeen:    v.LastSeen,
		})
	case *events.JoinedGroup:
		a.handleJoinedGroup(ctx, v)
	case *events.GroupInfo:
		a.handleGroupInfo(ctx, v)
	case *events.Picture:
		evt := PictureEvent{
			JID:       v.JID.String(),
			Author:    jidString(v.Author),
			Timestamp: v.Timestamp,
			Removed:   v.Remove,
			PictureID: v.PictureID,
		}
		if err := a.dbStore.upsertPicture(ctx, evt); err != nil {
			a.logError("store picture: %v", err)
		}
		emit(a.handlers.picture, ctx, evt)
	case *events.UserAbout:
		evt := UserAboutEvent{JID: v.JID.String(), Status: v.Status, Timestamp: v.Timestamp}
		if err := a.dbStore.upsertUserAbout(ctx, evt); err != nil {
			a.logError("store user about: %v", err)
		}
		emit(a.handlers.userAbout, ctx, evt)
	case *events.IdentityChange:
		emit(a.handlers.identityChange, ctx, IdentityChangeEvent{
			JID:       v.JID.String(),
			Timestamp: v.Timestamp,
			Implicit:  v.Implicit,
		})
	case *events.PrivacySettings:
		emit(a.handlers.privacySettings, ctx, privacySettingsEvent(v))
	case *events.OfflineSyncPreview:
		emit(a.handlers.offlineSyncPreview, ctx, OfflineSyncPreviewEvent{
			Total:          v.Total,
			AppDataChanges: v.AppDataChanges,
			Messages:       v.Messages,
			Notifications:  v.Notifications,
			Receipts:       v.Receipts,
		})
	case *events.OfflineSyncCompleted:
		emit(a.handlers.offlineSyncCompleted, ctx, OfflineSyncCompletedEvent{Count: v.Count})
	case *events.MediaRetry:
		a.handleMediaRetry(ctx, v)
	case *events.Blocklist:
		a.handleBlocklist(ctx, v)
	case *events.NotifyAccountReachoutTimelock:
		evt := AccountTimelockEvent{
			EnforcementType:     v.EnforcementType,
			IsActive:            v.IsActive,
			TimeEnforcementEnds: v.TimeEnforcementEnds.Time,
		}
		a.mu.Lock()
		a.restricted = v.IsActive
		a.restrictionEnds = evt.TimeEnforcementEnds
		a.mu.Unlock()
		emit(a.handlers.accountTimelock, ctx, evt)
	default:
		// Unknown future events are accepted and ignored.
	}
}

func (a *App) handleMessageEvent(ctx context.Context, evt *events.Message) {
	if evt == nil {
		return
	}
	class := classifyMessage(evt.Message)
	direction := DirectionIncoming
	from := evt.Info.Sender.String()
	if evt.Info.IsFromMe {
		direction = DirectionOutgoing
		from = ""
	}
	msg := StoredMessage{
		ID:         string(evt.Info.ID),
		Chat:       evt.Info.Chat.String(),
		From:       from,
		Direction:  direction,
		Type:       class.Type,
		Text:       class.Text,
		Status:     MessageStatusReceived,
		Timestamp:  evt.Info.Timestamp,
		RetryCount: evt.RetryCount,
	}
	internal := internalMediaFrom(class.Downloadable)
	if class.Downloadable != nil {
		msg.Media = &MediaInfo{
			MimeType: class.MimeType,
			Filename: class.Filename,
			Size:     class.Size,
			Status:   MediaStatusPending,
		}
	}
	if class.Type == MessageTypeDeleted {
		if target := deleteTargetID(evt.Message); target != "" {
			msg.ID = target
		}
		msg.Status = MessageStatusDeleted
		msg.Text = ""
		msg.Media = nil
		internal = internalMedia{}
	}
	if class.Type == MessageTypeFailed {
		msg.Status = MessageStatusFailed
		msg.Error = class.Text
		msg.Text = ""
	}
	if msg.ID == "" {
		return
	}
	version, err := a.dbStore.saveMessage(ctx, msg, internal)
	if err != nil {
		a.logError("store message %s: %v", msg.ID, err)
		return
	}
	msg.Version = version
	emit(a.handlers.message, ctx, msg)
	if msg.Media == nil || class.Downloadable == nil || msg.Status == MessageStatusDeleted {
		return
	}
	a.mu.RLock()
	client := a.client
	a.mu.RUnlock()
	if client == nil {
		return
	}
	retryable, err := downloadMedia(ctx, client, a.dbStore, msg, internal, class.Downloadable)
	if err != nil {
		a.logError("download media for %s: %v", msg.ID, err)
		return
	}
	if retryable {
		if err := client.SendMediaRetryReceipt(ctx, &evt.Info, internal.MediaKey); err != nil {
			a.logError("send media retry for %s: %v", msg.ID, err)
		}
	}
}

func (a *App) handleFBMessage(ctx context.Context, evt *events.FBMessage) {
	if evt == nil {
		return
	}
	direction := DirectionIncoming
	from := evt.Info.Sender.String()
	if evt.Info.IsFromMe {
		direction = DirectionOutgoing
		from = ""
	}
	msg := StoredMessage{
		ID:         string(evt.Info.ID),
		Chat:       evt.Info.Chat.String(),
		From:       from,
		Direction:  direction,
		Type:       MessageTypeFBMessage,
		Status:     MessageStatusUnsupported,
		Timestamp:  evt.Info.Timestamp,
		RetryCount: evt.RetryCount,
		Error:      "FB/Armadillo messages are not decoded in v1",
	}
	if _, err := a.dbStore.saveMessage(ctx, msg, internalMedia{}); err != nil {
		a.logError("store FB message %s: %v", msg.ID, err)
	}
}

func (a *App) handleReceipt(ctx context.Context, evt *events.Receipt) {
	if evt == nil {
		return
	}
	ids := make([]string, 0, len(evt.MessageIDs))
	for _, id := range evt.MessageIDs {
		ids = append(ids, string(id))
	}
	status := receiptStatus(evt.Type)
	if status != "" {
		if err := a.dbStore.applyReceipt(ctx, ids, status); err != nil {
			a.logError("apply receipt: %v", err)
		}
	}
	emit(a.handlers.receipt, ctx, ReceiptEvent{
		Chat:          evt.Chat.String(),
		From:          jidString(evt.Sender),
		MessageIDs:    ids,
		Timestamp:     evt.Timestamp,
		Type:          string(evt.Type),
		MessageSender: jidString(evt.MessageSender),
	})
}

func (a *App) handleJoinedGroup(ctx context.Context, evt *events.JoinedGroup) {
	groupEvt := JoinedGroupEvent{
		Group:     evt.JID.String(),
		Reason:    evt.Reason,
		Type:      evt.Type,
		CreateKey: string(evt.CreateKey),
		Sender:    jidPtrString(evt.Sender),
		Notify:    evt.Notify,
		Name:      evt.Name,
		Topic:     evt.Topic,
		Timestamp: evt.GroupCreated,
	}
	if err := a.dbStore.saveGroupMetadata(ctx, groupEvt.Group, groupEvt.Name, groupEvt.Topic, false, evt.Suspended); err != nil {
		a.logError("store joined group: %v", err)
	}
	emit(a.handlers.joinedGroup, ctx, groupEvt)
}

func (a *App) handleGroupInfo(ctx context.Context, evt *events.GroupInfo) {
	name, topic := "", ""
	if evt.Name != nil {
		name = evt.Name.Name
	}
	if evt.Topic != nil {
		topic = evt.Topic.Topic
	}
	inviteLink := ""
	if evt.NewInviteLink != nil {
		inviteLink = *evt.NewInviteLink
	}
	groupEvt := GroupInfoEvent{
		Group:                  evt.JID.String(),
		Sender:                 jidPtrString(evt.Sender),
		Notify:                 evt.Notify,
		Timestamp:              evt.Timestamp,
		Name:                   name,
		Topic:                  topic,
		Locked:                 evt.Locked != nil && evt.Locked.IsLocked,
		Announce:               evt.Announce != nil && evt.Announce.IsAnnounce,
		Ephemeral:              evt.Ephemeral != nil && evt.Ephemeral.IsEphemeral,
		MembershipApprovalMode: evt.MembershipApprovalMode != nil && evt.MembershipApprovalMode.IsJoinApprovalRequired,
		Join:                   jidStrings(evt.Join),
		Leave:                  jidStrings(evt.Leave),
		Promote:                jidStrings(evt.Promote),
		Demote:                 jidStrings(evt.Demote),
		Deleted:                evt.Delete != nil && evt.Delete.Deleted,
		Suspended:              evt.Suspended && !evt.Unsuspended,
		Unsuspended:            evt.Unsuspended,
		InviteLink:             inviteLink,
	}
	if err := a.dbStore.upsertGroup(ctx, groupEvt); err != nil {
		a.logError("store group info: %v", err)
	}
	emit(a.handlers.groupInfo, ctx, groupEvt)
}

func (a *App) handleMediaRetry(ctx context.Context, evt *events.MediaRetry) {
	if evt == nil {
		return
	}
	result := "failed"
	errorCode := 0
	if evt.Error != nil {
		errorCode = evt.Error.Code
	}
	out := MediaRetryEvent{
		MessageID: string(evt.MessageID),
		Chat:      evt.ChatID.String(),
		Sender:    jidString(evt.SenderID),
		Timestamp: evt.Timestamp,
		Result:    result,
		ErrorCode: errorCode,
	}
	row, err := a.dbStore.latestMessageRow(ctx, out.MessageID)
	if err != nil {
		a.logError("find media retry message %s: %v", out.MessageID, err)
		emit(a.handlers.mediaRetry, ctx, out)
		return
	}
	a.mu.RLock()
	client := a.client
	a.mu.RUnlock()
	if client == nil {
		emit(a.handlers.mediaRetry, ctx, out)
		return
	}
	notif, err := whatsmeow.DecryptMediaRetryNotification(evt, row.internal.MediaKey)
	if err != nil {
		a.markMediaFailed(ctx, row, err.Error())
		emit(a.handlers.mediaRetry, ctx, out)
		return
	}
	out.Result = strings.ToLower(notif.GetResult().String())
	if out.Result != "success" || notif.GetDirectPath() == "" {
		a.markMediaFailed(ctx, row, "media retry result: "+out.Result)
		emit(a.handlers.mediaRetry, ctx, out)
		return
	}
	internal := row.internal
	internal.DirectPath = notif.GetDirectPath()
	data, err := client.DownloadMediaWithPath(ctx, internal.DirectPath, internal.EncSHA256,
		internal.SHA256, internal.MediaKey, whatsmeow.MediaType(internal.MediaType), "", true)
	if err != nil {
		a.markMediaFailed(ctx, row, err.Error())
		emit(a.handlers.mediaRetry, ctx, out)
		return
	}
	media := row.message.Media
	if media == nil {
		media = &MediaInfo{}
	}
	if err := persistMediaBytes(ctx, a.dbStore, row.message, internal, *media, data); err != nil {
		a.logError("persist retried media %s: %v", out.MessageID, err)
	}
	emit(a.handlers.mediaRetry, ctx, out)
}

func (a *App) markMediaFailed(ctx context.Context, row messageRow, errText string) {
	media := row.message.Media
	if media == nil {
		media = &MediaInfo{}
	}
	media.Status = MediaStatusFailed
	media.Error = errText
	if err := a.dbStore.updateMedia(ctx, row.message.ID, row.message.Version, *media, nil); err != nil {
		a.logError("mark media failed %s: %v", row.message.ID, err)
	}
}

func (a *App) handleBlocklist(ctx context.Context, evt *events.Blocklist) {
	if evt == nil {
		return
	}
	out := BlocklistEvent{Action: string(evt.Action)}
	if evt.Action == events.BlocklistActionModify {
		a.mu.RLock()
		client := a.client
		a.mu.RUnlock()
		if client != nil {
			blocklist, err := client.GetBlocklist(ctx, evt.DHash)
			if err != nil {
				a.logError("refresh blocklist: %v", err)
			} else {
				jids := make([]string, 0, len(blocklist.Items))
				for _, item := range blocklist.Items {
					if !item.Active {
						continue
					}
					if !item.LID.IsEmpty() {
						jids = append(jids, item.LID.String())
					} else if !item.PN.IsEmpty() {
						jids = append(jids, item.PN.String())
					}
				}
				if err := a.dbStore.replaceBlocklist(ctx, jids); err != nil {
					a.logError("store refreshed blocklist: %v", err)
				}
			}
		}
		emit(a.handlers.blocklist, ctx, out)
		return
	}
	changes := make([]BlocklistChangeEvent, 0, len(evt.Changes))
	for _, change := range evt.Changes {
		changes = append(changes, BlocklistChangeEvent{JID: change.JID.String(), Action: string(change.Action)})
	}
	if err := a.dbStore.applyBlocklistChanges(ctx, changes); err != nil {
		a.logError("store blocklist changes: %v", err)
	}
	out.Changes = changes
	emit(a.handlers.blocklist, ctx, out)
}

func privacySettingsEvent(v *events.PrivacySettings) PrivacySettingsEvent {
	return PrivacySettingsEvent{
		GroupAdd:            string(v.NewSettings.GroupAdd),
		LastSeen:            string(v.NewSettings.LastSeen),
		Status:              string(v.NewSettings.Status),
		Profile:             string(v.NewSettings.Profile),
		ReadReceipts:        string(v.NewSettings.ReadReceipts),
		CallAdd:             string(v.NewSettings.CallAdd),
		Online:              string(v.NewSettings.Online),
		Messages:            string(v.NewSettings.Messages),
		Defense:             string(v.NewSettings.Defense),
		Stickers:            string(v.NewSettings.Stickers),
		GroupAddChanged:     v.GroupAddChanged,
		LastSeenChanged:     v.LastSeenChanged,
		StatusChanged:       v.StatusChanged,
		ProfileChanged:      v.ProfileChanged,
		ReadReceiptsChanged: v.ReadReceiptsChanged,
		OnlineChanged:       v.OnlineChanged,
		CallAddChanged:      v.CallAddChanged,
		MessagesChanged:     v.MessagesChanged,
		DefenseChanged:      v.DefenseChanged,
		StickersChanged:     v.StickersChanged,
	}
}

func receiptStatus(typ types.ReceiptType) MessageStatus {
	switch typ {
	case types.ReceiptTypeDelivered, types.ReceiptTypeSender, types.ReceiptTypeRetry:
		return MessageStatusDelivered
	case types.ReceiptTypeRead, types.ReceiptTypeReadSelf:
		return MessageStatusRead
	case types.ReceiptTypePlayed, types.ReceiptTypePlayedSelf:
		return MessageStatusPlayed
	default:
		return ""
	}
}

func jidString(j types.JID) string {
	if j.IsEmpty() {
		return ""
	}
	return j.String()
}

func jidPtrString(j *types.JID) string {
	if j == nil {
		return ""
	}
	return jidString(*j)
}

func jidStrings(jids []types.JID) []string {
	out := make([]string, 0, len(jids))
	for _, jid := range jids {
		if !jid.IsEmpty() {
			out = append(out, jid.String())
		}
	}
	return out
}

func (a *App) setConnected(connected bool) {
	a.mu.Lock()
	a.connected = connected
	a.mu.Unlock()
}

func (a *App) logError(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ewap: "+format+"\n", args...)
}

func safeCall(fn func()) {
	defer func() { _ = recover() }()
	fn()
}

// Disconnect disconnects the WhatsApp client without logging out.
func (a *App) Disconnect() {
	a.mu.RLock()
	client := a.client
	a.mu.RUnlock()
	if client != nil {
		client.Disconnect()
	}
}

// Close disconnects and releases resources.
func (a *App) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	close(a.closeCh)
	client := a.client
	container := a.container
	a.client = nil
	a.container = nil
	a.connected = false
	a.mu.Unlock()

	if client != nil {
		client.Disconnect()
	}
	if container != nil {
		return container.Close()
	}
	return a.dbStore.close()
}

// Wait blocks until ctx is done or the app is closed.
func (a *App) Wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-a.closeCh:
		return nil
	}
}

// IsLoggedIn reports whether the session is logged in.
func (a *App) IsLoggedIn() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.client != nil && a.client.Store != nil && a.client.Store.ID != nil {
		return true
	}
	return a.loggedIn
}

// Status returns current app status.
func (a *App) Status() Status {
	a.mu.RLock()
	defer a.mu.RUnlock()
	status := Status{
		LoggedIn:        a.loggedIn,
		Connected:       a.connected,
		Device:          a.device,
		Restricted:      a.restricted,
		RestrictionEnds: a.restrictionEnds,
	}
	if a.client != nil && a.client.Store != nil && a.client.Store.ID != nil {
		status.LoggedIn = true
		status.Device = a.client.Store.ID.String()
	}
	if a.client != nil {
		status.Connected = a.client.IsConnected()
	}
	return status
}

func (a *App) requireClient(needLoggedIn bool) (*whatsmeow.Client, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed {
		return nil, ErrAlreadyClosed
	}
	if a.client == nil {
		return nil, ErrNotConnected
	}
	if needLoggedIn && a.client.Store == nil {
		return nil, ErrNotLoggedIn
	}
	if needLoggedIn && a.client.Store.ID == nil && !a.loggedIn {
		return nil, ErrNotLoggedIn
	}
	return a.client, nil
}

// SendText sends a text message. It requires a logged-in session.
func (a *App) SendText(ctx context.Context, req SendTextRequest) (SendResult, error) {
	client, err := a.requireClient(true)
	if err != nil {
		return SendResult{}, err
	}
	to, err := parseRecipient(req.To)
	if err != nil {
		return SendResult{}, err
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return SendResult{}, ErrInvalidMessage
	}
	resp, err := client.SendMessage(ctx, to, &waE2E.Message{Conversation: proto.String(text)})
	if err != nil {
		return SendResult{}, fmt.Errorf("send message: %w", err)
	}
	msg := StoredMessage{
		ID:        resp.ID,
		Chat:      to.String(),
		Direction: DirectionOutgoing,
		Type:      MessageTypeText,
		Text:      text,
		Status:    MessageStatusSent,
		Timestamp: resp.Timestamp,
	}
	if version, err := a.dbStore.saveMessage(ctx, msg, internalMedia{}); err != nil {
		a.logError("store sent message %s: %v", resp.ID, err)
	} else {
		msg.Version = version
		emit(a.handlers.message, ctx, msg)
	}
	return SendResult{MessageID: resp.ID, Timestamp: resp.Timestamp}, nil
}

// Logout logs out the WhatsApp session. It does not stop the daemon.
func (a *App) Logout(ctx context.Context) error {
	client, err := a.requireClient(true)
	if err != nil {
		return err
	}
	if err := client.Logout(ctx); err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	a.mu.Lock()
	a.loggedIn = false
	a.connected = false
	a.device = ""
	a.mu.Unlock()
	return nil
}

// SetPresence marks this account online or offline so presence events can be received.
func (a *App) SetPresence(ctx context.Context, presence Presence) error {
	client, err := a.requireClient(true)
	if err != nil {
		return err
	}
	var state types.Presence
	switch presence {
	case PresenceAvailable:
		state = types.PresenceAvailable
	case PresenceUnavailable:
		state = types.PresenceUnavailable
	default:
		return fmt.Errorf("%w: unknown presence %q", ErrInvalidQuery, presence)
	}
	if err := client.SendPresence(ctx, state); err != nil {
		return fmt.Errorf("set presence: %w", err)
	}
	return nil
}

// GoOnline marks this account as available.
func (a *App) GoOnline(ctx context.Context) error { return a.SetPresence(ctx, PresenceAvailable) }

// GoOffline marks this account as unavailable.
func (a *App) GoOffline(ctx context.Context) error { return a.SetPresence(ctx, PresenceUnavailable) }

// SubscribePresence subscribes to a user's presence updates.
func (a *App) SubscribePresence(ctx context.Context, user string) error {
	client, err := a.requireClient(true)
	if err != nil {
		return err
	}
	jid, err := parseRecipient(user)
	if err != nil {
		return err
	}
	if err := client.SubscribePresence(ctx, jid); err != nil {
		return fmt.Errorf("subscribe presence: %w", err)
	}
	return nil
}

// GetMessage returns the latest version of a message.
func (a *App) GetMessage(ctx context.Context, id string) (StoredMessage, error) {
	if err := a.ensureStoreAvailable(); err != nil {
		return StoredMessage{}, err
	}
	return a.dbStore.getMessage(ctx, id)
}

// ListMessages returns the latest version of each matching message.
func (a *App) ListMessages(ctx context.Context, query MessageQuery) ([]StoredMessage, error) {
	if err := a.ensureStoreAvailable(); err != nil {
		return nil, err
	}
	return a.dbStore.listMessages(ctx, query)
}

// MessageVersions returns every stored version of a message, oldest first.
func (a *App) MessageVersions(ctx context.Context, id string) ([]StoredMessage, error) {
	if err := a.ensureStoreAvailable(); err != nil {
		return nil, err
	}
	return a.dbStore.messageVersions(ctx, id)
}

func (a *App) ensureStoreAvailable() error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed {
		return ErrAlreadyClosed
	}
	if a.dbStore == nil {
		return ErrNotConnected
	}
	return nil
}

func parseRecipient(to string) (types.JID, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return types.EmptyJID, ErrInvalidRecipient
	}
	if strings.Contains(to, "@") {
		jid, err := types.ParseJID(to)
		if err != nil {
			return types.EmptyJID, fmt.Errorf("%w: %v", ErrInvalidRecipient, err)
		}
		return jid, nil
	}
	var b strings.Builder
	for _, r := range to {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if digits == "" {
		return types.EmptyJID, ErrInvalidRecipient
	}
	return types.JID{User: digits, Server: types.DefaultUserServer}, nil
}
