package ewap

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"github.com/ahmedsat/ewap/internal/engine"
	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// Account is one WhatsApp session in an App. Handles are owned by the App and
// are safe for concurrent use.
type Account struct {
	app *App

	mu    sync.RWMutex
	meta  store.AccountRecord
	state types.AccountState
	dev   *store.Device

	// opMu serializes lifecycle operations. It is never held across a wait.
	opMu   sync.Mutex
	conn   engine.Conn
	handle uint32
	runCtx context.Context
	cancel context.CancelFunc

	// workers tracks pairing and reconnect goroutines so Stop can drain them.
	workers *workerSet

	// bus is created with the account and survives restarts. queue and stopCh
	// belong to one session; closeSession tears them down.
	bus    *eventBus
	queue  *eventQueue
	stopCh chan struct{}

	attempts        int
	reconnectActive bool

	// groupCache mirrors group rosters from GroupInfo events and queries for
	// mention expansion. Guarded by mu.
	groupCache map[types.JID][]types.GroupParticipant

	// stateCh is closed and replaced on every state change, waking waiters.
	stateCh chan struct{}
}

// Me returns a snapshot of the account's identity and state.
func (a *Account) Me() types.Account {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return types.Account{
		JID:       parseOrEmpty(a.meta.JID),
		Device:    parseOrEmpty(a.meta.DeviceJID),
		Phone:     a.meta.Phone,
		PushName:  a.meta.PushName,
		Platform:  a.meta.Platform,
		Label:     a.meta.Label,
		Paired:    a.meta.Paired,
		State:     a.state,
		CreatedAt: a.meta.CreatedAt,
		LastSeen:  a.meta.LastConnectedAt,
	}
}

// State reports the current lifecycle state.
func (a *Account) State() types.AccountState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state
}

// JID returns the account's user JID, or the zero JID while unpaired.
func (a *Account) JID() types.JID {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return parseOrEmpty(a.meta.JID)
}

// Label returns the human alias for this account.
func (a *Account) Label() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.meta.Label
}

// Subscribe returns a channel of events for this account. Close the
// subscription when done. Subscriptions are closed by Stop and must be
// re-created after a restart.
func (a *Account) Subscribe(opts ...SubOption) *Subscription {
	return a.bus.subscribe(opts...)
}

// On registers a handler for every event. Handlers survive Stop/Start. The
// returned function unregisters the handler.
func (a *Account) On(handler func(Event)) func() {
	if handler == nil {
		return func() {}
	}
	return a.bus.on(handler)
}

// OnMessage registers a handler for newly stored messages. It is a convenience
// wrapper around On.
func (a *Account) OnMessage(handler func(IncomingMessage)) func() {
	if handler == nil {
		return func() {}
	}
	return a.bus.on(func(ev Event) {
		if msg, ok := ev.(IncomingMessage); ok {
			handler(msg)
		}
	})
}

// requireConnected returns the live connection if the account is authenticated.
func (a *Account) requireConnected() (engine.Conn, context.Context, error) {
	a.mu.RLock()
	conn, runCtx := a.conn, a.runCtx
	state := a.state
	a.mu.RUnlock()
	if conn == nil || runCtx == nil || state != types.AccountConnected {
		return nil, nil, ErrNotConnected
	}
	return conn, runCtx, nil
}

// SendText sends a text message to chat and persists it locally as sent.
func (a *Account) SendText(ctx context.Context, chat types.JID, text string, opts ...types.SendOption) (types.MessageID, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return "", err
	}
	if chat.IsEmpty() {
		return "", ErrInvalidJID
	}

	spec := types.ApplySendOptions(opts...)
	var quote *engine.MessageRef
	if spec.ReplyTo != nil {
		orig, err := a.app.store.GetMessage(context.Background(), a.JID().String(), chat, *spec.ReplyTo)
		if err != nil {
			return "", fmt.Errorf("ewap: load replied message: %w", err)
		}
		if orig == nil {
			return "", ErrChatNotFound
		}
		quote = &engine.MessageRef{Chat: chat, Sender: orig.Sender, ID: *spec.ReplyTo}
	}
	mentions := a.resolveMentions(ctx, chat, spec)

	id, err := conn.SendText(runCtx, chat, text, quote, mentions)
	if err != nil {
		return "", fmt.Errorf("ewap: send text: %w", err)
	}

	msg := types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    a.JID(),
		Outgoing:  true,
		Timestamp: time.Now(),
		Type:      types.MessageText,
		Body:      text,
		Status:    types.StatusSent,
	}
	if err := a.persistOutgoing(msg); err != nil {
		return id, err
	}
	return id, nil
}

// Send sends an outgoing message to chat.
func (a *Account) Send(ctx context.Context, chat types.JID, msg types.OutgoingMessage, opts ...types.SendOption) (types.MessageID, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return "", err
	}
	if chat.IsEmpty() {
		return "", ErrInvalidJID
	}

	spec := types.ApplySendOptions(opts...)
	var quote *engine.MessageRef
	if spec.ReplyTo != nil {
		orig, err := a.app.store.GetMessage(context.Background(), a.JID().String(), chat, *spec.ReplyTo)
		if err != nil {
			return "", fmt.Errorf("ewap: load replied message: %w", err)
		}
		if orig == nil {
			return "", ErrChatNotFound
		}
		quote = &engine.MessageRef{Chat: chat, Sender: orig.Sender, ID: *spec.ReplyTo}
	}
	mentions := a.resolveMentions(ctx, chat, spec)

	switch msg.Type {
	case types.MessageText:
		id, err := conn.SendText(runCtx, chat, msg.Body, quote, mentions)
		if err != nil {
			return "", fmt.Errorf("ewap: send text: %w", err)
		}
		out := types.Message{
			ID:        id,
			Chat:      chat,
			Sender:    a.JID(),
			Outgoing:  true,
			Timestamp: time.Now(),
			Type:      types.MessageText,
			Body:      msg.Body,
			Status:    types.StatusSent,
		}
		return id, a.persistOutgoing(out)
	default:
		return "", ErrUnsupported
	}
}

// Reply sends text as a reply to the message id in chat.
func (a *Account) Reply(ctx context.Context, chat types.JID, to types.MessageID, text string, opts ...types.SendOption) (types.MessageID, error) {
	return a.SendText(ctx, chat, text, append(opts, types.ReplyingTo(to))...)
}

// SendReaction adds or removes a reaction to message id in chat.
func (a *Account) SendReaction(ctx context.Context, chat types.JID, id types.MessageID, emoji string) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	if chat.IsEmpty() {
		return ErrInvalidJID
	}
	if err := conn.SendReaction(runCtx, chat, a.JID(), id, emoji); err != nil {
		return fmt.Errorf("ewap: send reaction: %w", err)
	}
	return nil
}

// EditText replaces the body of message id in chat.
func (a *Account) EditText(ctx context.Context, chat types.JID, id types.MessageID, text string) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	if chat.IsEmpty() {
		return ErrInvalidJID
	}
	if err := conn.EditText(runCtx, chat, id, text); err != nil {
		return fmt.Errorf("ewap: edit text: %w", err)
	}
	return nil
}

// Revoke deletes message id for everyone in chat.
func (a *Account) Revoke(ctx context.Context, chat types.JID, id types.MessageID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	if chat.IsEmpty() {
		return ErrInvalidJID
	}
	if err := conn.Revoke(runCtx, chat, id); err != nil {
		return fmt.Errorf("ewap: revoke: %w", err)
	}
	return nil
}

// MarkRead marks the given message IDs in chat as read. With no IDs it marks
// the whole chat read.
func (a *Account) MarkRead(ctx context.Context, chat types.JID, ids ...types.MessageID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	if chat.IsEmpty() {
		return ErrInvalidJID
	}
	if len(ids) == 0 {
		ids, err = a.app.store.ListMessageIDs(context.Background(), a.JID().String(), chat)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
	}
	now := time.Now()
	if err := conn.MarkRead(runCtx, ids, now, chat, types.EmptyJID, waTypes.ReceiptTypeRead); err != nil {
		return fmt.Errorf("ewap: mark read: %w", err)
	}
	// Update local statuses optimistically.
	for _, id := range ids {
		if err := a.app.store.UpdateMessageStatus(context.Background(), a.JID().String(), chat, id, types.StatusRead); err != nil {
			a.app.opts.Logger.Warn("ewap: update message status", "error", err)
		}
	}
	if sid := a.JID().String(); sid != "" {
		if err := a.app.store.IncrementChatUnread(context.Background(), sid, chat, -int64(len(ids))); err != nil {
			a.app.opts.Logger.Warn("ewap: decrement chat unread", "error", err)
		}
	}
	return nil
}

// MarkChatRead marks every message in chat as read.
func (a *Account) MarkChatRead(ctx context.Context, chat types.JID) error {
	if err := a.MarkRead(ctx, chat); err != nil {
		return err
	}
	if sid := a.JID().String(); sid != "" {
		if err := a.app.store.ClearChatUnread(context.Background(), sid, chat); err != nil {
			a.app.opts.Logger.Warn("ewap: clear chat unread", "error", err)
		}
	}
	return nil
}

// SetTyping sends a typing indicator to chat.
func (a *Account) SetTyping(ctx context.Context, chat types.JID, typing bool) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	if chat.IsEmpty() {
		return ErrInvalidJID
	}
	state := types.ChatPresencePaused
	if typing {
		state = types.ChatPresenceComposing
	}
	if err := conn.SendChatPresence(runCtx, chat, waTypes.ChatPresence(state), ""); err != nil {
		return fmt.Errorf("ewap: set typing: %w", err)
	}
	return nil
}

// SetOnline reports the account as online or offline.
func (a *Account) SetOnline(ctx context.Context, online bool) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	state := types.PresenceUnavailable
	if online {
		state = types.PresenceAvailable
	}
	if err := conn.SendPresence(runCtx, waTypes.Presence(state)); err != nil {
		return fmt.Errorf("ewap: set online: %w", err)
	}
	return nil
}

// persistOutgoing stores an outgoing message and updates the chat summary.
func (a *Account) persistOutgoing(msg types.Message) error {
	accountJID := a.JID().String()
	if accountJID == "" {
		return ErrNotPaired
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.app.store.PutMessage(ctx, accountJID, msg); err != nil {
		return fmt.Errorf("ewap: persist outgoing: %w", err)
	}
	if err := a.app.store.UpsertChatFromMessage(ctx, accountJID, msg); err != nil {
		a.app.opts.Logger.Warn("ewap: update chat summary", "error", err)
	}
	return nil
}

// Chats returns the account's chats, ordered by last interaction (newest first).
func (a *Account) Chats(ctx context.Context, opts types.ListOptions) ([]types.Chat, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return nil, ErrNotPaired
	}

	records, err := a.app.store.ListChats(ctx, accountJID)
	if err != nil {
		return nil, err
	}

	out := make([]types.Chat, 0, len(records))
	for _, rec := range records {
		if opts.UnreadOnly && rec.Unread == 0 {
			continue
		}
		chat := types.Chat{
			JID:             rec.JID,
			Name:            rec.Name,
			Type:            rec.Type,
			ParticipantCnt:  rec.ParticipantCnt,
			Unread:          rec.Unread,
			Pinned:          rec.Pinned,
			Muted:           rec.Muted,
			Archived:        rec.Archived,
			LastInteraction: rec.LastInteraction,
			AvatarURL:       rec.AvatarURL,
		}
		if rec.LastMessageID != "" {
			if msg, err := a.app.store.GetMessage(ctx, accountJID, rec.JID, rec.LastMessageID); err == nil && msg != nil {
				chat.LastMessage = msg
			}
		}
		out = append(out, chat)
	}

	// Apply limit/offset.
	if opts.Offset > 0 && opts.Offset < len(out) {
		out = out[opts.Offset:]
	} else if opts.Offset >= len(out) {
		out = nil
	}
	if opts.Limit > 0 && len(out) > opts.Limit {
		out = out[:opts.Limit]
	}
	return out, nil
}

// Chat returns a stored chat for the account, or (nil, nil) when absent.
func (a *Account) Chat(ctx context.Context, jid types.JID) (*types.Chat, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return nil, ErrNotPaired
	}
	if jid.IsEmpty() {
		return nil, ErrInvalidJID
	}

	rec, err := a.app.store.GetChat(ctx, accountJID, jid)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, nil
	}

	chat := &types.Chat{
		JID:             rec.JID,
		Name:            rec.Name,
		Type:            rec.Type,
		ParticipantCnt:  rec.ParticipantCnt,
		Unread:          rec.Unread,
		Pinned:          rec.Pinned,
		Muted:           rec.Muted,
		Archived:        rec.Archived,
		LastInteraction: rec.LastInteraction,
		AvatarURL:       rec.AvatarURL,
	}
	if rec.LastMessageID != "" {
		if msg, err := a.app.store.GetMessage(ctx, accountJID, jid, rec.LastMessageID); err == nil && msg != nil {
			chat.LastMessage = msg
		}
	}
	return chat, nil
}

// Messages returns messages for a chat, newest first, with paging.
func (a *Account) Messages(ctx context.Context, chat types.JID, page types.Page) ([]types.Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return nil, ErrNotPaired
	}
	if chat.IsEmpty() {
		return nil, ErrInvalidJID
	}
	return a.app.store.ListMessages(ctx, accountJID, chat, page)
}

// Message returns a stored message, or (nil, nil) when absent.
func (a *Account) Message(ctx context.Context, chat types.JID, id types.MessageID) (*types.Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return nil, ErrNotPaired
	}
	if chat.IsEmpty() || id == "" {
		return nil, ErrInvalidJID
	}
	return a.app.store.GetMessage(ctx, accountJID, chat, id)
}

// Contacts returns the account's contacts, ordered by name.
func (a *Account) Contacts(ctx context.Context, opts types.ListOptions) ([]types.Contact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return nil, ErrNotPaired
	}

	records, err := a.app.store.ListContacts(ctx, accountJID)
	if err != nil {
		return nil, err
	}

	out := make([]types.Contact, 0, len(records))
	for _, rec := range records {
		out = append(out, types.Contact{
			JID:       rec.JID,
			Name:      rec.Name,
			PushName:  rec.PushName,
			About:     rec.About,
			AvatarURL: rec.AvatarURL,
			Online:    rec.Online,
			LastSeen:  rec.LastSeen,
			Blocked:   rec.Blocked,
		})
	}

	// Apply limit/offset.
	if opts.Offset > 0 && opts.Offset < len(out) {
		out = out[opts.Offset:]
	} else if opts.Offset >= len(out) {
		out = nil
	}
	if opts.Limit > 0 && len(out) > opts.Limit {
		out = out[:opts.Limit]
	}
	return out, nil
}

// Contact returns a stored contact for the account, or (nil, nil) when absent.
func (a *Account) Contact(ctx context.Context, jid types.JID) (*types.Contact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return nil, ErrNotPaired
	}
	if jid.IsEmpty() {
		return nil, ErrInvalidJID
	}

	rec, err := a.app.store.GetContact(ctx, accountJID, jid)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, nil
	}
	return &types.Contact{
		JID:       rec.JID,
		Name:      rec.Name,
		PushName:  rec.PushName,
		About:     rec.About,
		AvatarURL: rec.AvatarURL,
		Online:    rec.Online,
		LastSeen:  rec.LastSeen,
		Blocked:   rec.Blocked,
	}, nil
}

// ResolveName returns the best-known display name for a JID: contact name,
// push name, or the phone number for user JIDs.
func (a *Account) ResolveName(ctx context.Context, jid types.JID) string {
	if ctx == nil {
		ctx = context.Background()
	}
	if jid.IsEmpty() {
		return ""
	}
	accountJID := a.JID().String()
	if accountJID == "" {
		return types.Phone(jid)
	}
	// Try the contact store first.
	if rec, err := a.app.store.GetContact(ctx, accountJID, jid); err == nil && rec != nil {
		if rec.Name != "" {
			return rec.Name
		}
		if rec.PushName != "" {
			return rec.PushName
		}
	}
	// Fall back to the phone number for user JIDs.
	if jid.Server == waTypes.DefaultUserServer {
		return types.Phone(jid)
	}
	return jid.String()
}

// derefStr returns *p or "" when p is nil.
func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// derefBoolPtr returns *p or false when p is nil.
func derefBoolPtr(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

// cacheRoster stores a group's roster for later mention expansion and
// returns the normalized roster. A nil roster means "no data", leaving any
// previously cached value in place.
func (a *Account) cacheRoster(group types.JID, parts []*engine.GroupParticipant) []types.GroupParticipant {
	if len(parts) == 0 {
		return nil
	}
	roster := make([]types.GroupParticipant, 0, len(parts))
	for _, p := range parts {
		if p == nil {
			continue
		}
		roster = append(roster, types.GroupParticipant{JID: p.JID, Admin: p.Admin, Owner: p.Owner})
	}
	a.mu.Lock()
	a.groupCache[group] = roster
	a.mu.Unlock()
	return roster
}

// CreateGroup creates a new group with the given subject and participants and
// returns the new group JID.
func (a *Account) CreateGroup(ctx context.Context, subject string, participants []types.JID) (types.JID, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return types.EmptyJID, err
	}
	if subject == "" {
		return types.EmptyJID, fmt.Errorf("ewap: group subject is required")
	}
	jid, err := conn.CreateGroup(runCtx, subject, participants)
	if err != nil {
		return types.EmptyJID, fmt.Errorf("ewap: create group: %w", err)
	}
	return jid, nil
}

// GroupInfo returns the current metadata and roster for a group.
func (a *Account) GroupInfo(ctx context.Context, group types.JID) (*types.GroupInfo, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return nil, err
	}
	if group.IsEmpty() {
		return nil, ErrInvalidJID
	}
	info, err := conn.GetGroupInfo(runCtx, group)
	if err != nil {
		return nil, fmt.Errorf("ewap: get group info: %w", err)
	}
	participants := a.cacheRoster(group, info.Participants)
	return &types.GroupInfo{
		JID:          info.JID,
		Subject:      derefStr(info.Subject),
		Topic:        derefStr(info.Topic),
		Participants: participants,
		VersionID:    info.VersionID,
		Announce:     derefBoolPtr(info.Announce),
		Locked:       derefBoolPtr(info.Locked),
	}, nil
}

// JoinGroup joins a group through an invite code.
func (a *Account) JoinGroup(ctx context.Context, code string) (types.JID, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return types.EmptyJID, err
	}
	jid, err := conn.JoinGroup(runCtx, code)
	if err != nil {
		return types.EmptyJID, fmt.Errorf("ewap: join group: %w", err)
	}
	return jid, nil
}

// LeaveGroup leaves a group.
func (a *Account) LeaveGroup(ctx context.Context, group types.JID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.LeaveGroup(runCtx, group)
}

// SetGroupSubject sets the group subject (name).
func (a *Account) SetGroupSubject(ctx context.Context, group types.JID, subject string) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.SetGroupSubject(runCtx, group, subject)
}

// SetGroupPhoto sets the group photo.
func (a *Account) SetGroupPhoto(ctx context.Context, group types.JID, png []byte) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.SetGroupPhoto(runCtx, group, png)
}

// GroupInviteLink returns the group's invite link.
func (a *Account) GroupInviteLink(ctx context.Context, group types.JID) (string, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return "", err
	}
	return conn.GroupInviteLink(runCtx, group)
}

// AddParticipants adds participants to a group.
func (a *Account) AddParticipants(ctx context.Context, group types.JID, ids []types.JID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.AddParticipants(runCtx, group, ids)
}

// RemoveParticipants removes participants from a group.
func (a *Account) RemoveParticipants(ctx context.Context, group types.JID, ids []types.JID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.RemoveParticipants(runCtx, group, ids)
}

// Promote promotes participants in a group.
func (a *Account) Promote(ctx context.Context, group types.JID, ids []types.JID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.Promote(runCtx, group, ids)
}

// Demote demotes participants in a group.
func (a *Account) Demote(ctx context.Context, group types.JID, ids []types.JID) error {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return err
	}
	return conn.Demote(runCtx, group, ids)
}

// resolveMentions expands MentionEveryone from the cached group roster.
func (a *Account) resolveMentions(ctx context.Context, chat types.JID, spec types.SendSpec) []types.JID {
	if !spec.MentionEveryone {
		return spec.Mentions
	}
	a.mu.Lock()
	roster := a.groupCache[chat]
	a.mu.Unlock()
	mentions := make([]types.JID, 0, len(roster))
	for _, p := range roster {
		mentions = append(mentions, p.JID)
	}
	return mentions
}

// mediaTypeFromMime maps a MIME type to whatsmeow's media classification.
// MIME types are case-insensitive; the comparison is done on the lowercased,
// trimmed type with any parameters ("image/png; q=0.5") dropped.
func mediaTypeFromMime(mime string) whatsmeow.MediaType {
	if i := strings.IndexByte(mime, ';'); i != -1 {
		mime = mime[:i]
	}
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/heic", "image/heif":
		return whatsmeow.MediaImage
	case "video/mp4", "video/quicktime", "video/3gp", "video/x-msvideo":
		return whatsmeow.MediaVideo
	case "audio/ogg", "audio/mpeg", "audio/wav", "audio/mp4", "audio/amr", "audio/aac":
		return whatsmeow.MediaAudio
	default:
		return whatsmeow.MediaDocument
	}
}

// mediaKindFromType returns the media kind string for a whatsmeow MediaType.
func mediaKindFromType(mediaType whatsmeow.MediaType) string {
	switch mediaType {
	case whatsmeow.MediaImage:
		return "image"
	case whatsmeow.MediaVideo:
		return "video"
	case whatsmeow.MediaAudio:
		return "audio"
	case whatsmeow.MediaDocument:
		return "document"
	default:
		return "document"
	}
}

// buildMediaMessage constructs a whatsmeow media message from an upload
// response and source metadata. It fills all CDN fields needed for later
// download.
func buildMediaMessage(src types.MediaSource, mediaType whatsmeow.MediaType, resp whatsmeow.UploadResponse, quote *engine.MessageRef, mentions []types.JID) *waE2E.Message {
	switch mediaType {
	case whatsmeow.MediaVideo:
		v := &waE2E.VideoMessage{
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
			Mimetype:      proto.String(src.MimeType),
			Caption:       proto.String(src.Caption),
		}
		if len(src.Thumbnail) > 0 {
			v.JPEGThumbnail = src.Thumbnail
		}
		if quote != nil || len(mentions) > 0 {
			v.ContextInfo = engine.BuildContextInfo(quote, mentions)
		}
		return &waE2E.Message{VideoMessage: v}
	case whatsmeow.MediaAudio:
		v := &waE2E.AudioMessage{
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
			Mimetype:      proto.String(src.MimeType),
		}
		if quote != nil || len(mentions) > 0 {
			v.ContextInfo = engine.BuildContextInfo(quote, mentions)
		}
		return &waE2E.Message{AudioMessage: v}
	case whatsmeow.MediaDocument:
		v := &waE2E.DocumentMessage{
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
			Mimetype:      proto.String(src.MimeType),
			FileName:      proto.String(src.Filename),
		}
		if quote != nil || len(mentions) > 0 {
			v.ContextInfo = engine.BuildContextInfo(quote, mentions)
		}
		return &waE2E.Message{DocumentMessage: v}
	case whatsmeow.MediaImage:
		v := &waE2E.ImageMessage{
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
			Mimetype:      proto.String(src.MimeType),
			Caption:       proto.String(src.Caption),
		}
		if len(src.Thumbnail) > 0 {
			v.JPEGThumbnail = src.Thumbnail
		}
		if quote != nil || len(mentions) > 0 {
			v.ContextInfo = engine.BuildContextInfo(quote, mentions)
		}
		return &waE2E.Message{ImageMessage: v}
	default:
		v := &waE2E.DocumentMessage{
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
			Mimetype:      proto.String(src.MimeType),
			FileName:      proto.String(src.Filename),
		}
		if quote != nil || len(mentions) > 0 {
			v.ContextInfo = engine.BuildContextInfo(quote, mentions)
		}
		return &waE2E.Message{DocumentMessage: v}
	}
}

// SendMedia uploads src, sends it as a media message to chat, and persists the
// outgoing message locally. It emits MediaProgress events for the upload.
func (a *Account) SendMedia(ctx context.Context, chat types.JID, src types.MediaSource, opts ...types.SendOption) (types.MessageID, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return "", err
	}
	if chat.IsEmpty() {
		return "", ErrInvalidJID
	}

	spec := types.ApplySendOptions(opts...)

	// Read all source data.
	var data []byte
	if len(src.Data) > 0 {
		data = src.Data
	} else if src.Reader != nil {
		data, err = io.ReadAll(src.Reader)
		if err != nil {
			return "", fmt.Errorf("ewap: read media source: %w", err)
		}
	} else {
		return "", fmt.Errorf("ewap: media source has no data")
	}

	if a.app.opts.MaxUploadSize > 0 && int64(len(data)) > a.app.opts.MaxUploadSize {
		return "", ErrMediaTooLarge
	}

	mediaType := mediaTypeFromMime(src.MimeType)
	if mediaType == whatsmeow.MediaDocument && src.MimeType == "" {
		mediaType = whatsmeow.MediaDocument
	}

	a.emit(MediaProgress{
		Direction: "upload",
		Kind:      mediaKindFromType(mediaType),
		Transfer:  0,
		Total:     int64(len(data)),
	})

	resp, err := conn.Upload(runCtx, data, mediaType)
	if err != nil {
		return "", fmt.Errorf("ewap: upload media: %w", err)
	}

	a.emit(MediaProgress{
		Direction: "upload",
		Kind:      mediaKindFromType(mediaType),
		Transfer:  int64(len(data)),
		Total:     int64(len(data)),
	})

	var quote *engine.MessageRef
	if spec.ReplyTo != nil {
		orig, err := a.app.store.GetMessage(context.Background(), a.JID().String(), chat, *spec.ReplyTo)
		if err != nil {
			return "", fmt.Errorf("ewap: load replied message: %w", err)
		}
		if orig == nil {
			return "", ErrChatNotFound
		}
		quote = &engine.MessageRef{Chat: chat, Sender: orig.Sender, ID: *spec.ReplyTo}
	}

	msg := buildMediaMessage(src, mediaType, resp, quote, a.resolveMentions(ctx, chat, spec))

	id, err := conn.SendMedia(runCtx, chat, msg)
	if err != nil {
		return "", fmt.Errorf("ewap: send media: %w", err)
	}

	out := types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    a.JID(),
		Outgoing:  true,
		Timestamp: time.Now(),
		Type:      mediaTypeToMessageType(mediaType),
		Body:      src.Caption,
		Media: &types.Media{
			Kind:          mediaKindFromType(mediaType),
			MimeType:      src.MimeType,
			Size:          int64(len(data)),
			Filename:      src.Filename,
			Caption:       src.Caption,
			DirectPath:    resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileSHA256:    resp.FileSHA256,
			FileEncSHA256: resp.FileEncSHA256,
		},
		Status: types.StatusSent,
	}
	if len(src.Thumbnail) > 0 {
		out.Media.Thumbnail = append([]byte(nil), src.Thumbnail...)
	}
	if err := a.persistOutgoing(out); err != nil {
		return id, err
	}
	return id, nil
}

// DownloadMedia downloads the media for message id in chat, using the on-disk
// cache when possible. A second download for the same media hits the cache
// without a network call.
func (a *Account) DownloadMedia(ctx context.Context, chat types.JID, id types.MessageID) ([]byte, error) {
	conn, runCtx, err := a.requireConnected()
	if err != nil {
		return nil, err
	}
	if chat.IsEmpty() {
		return nil, ErrInvalidJID
	}

	stored, err := a.app.store.GetMessage(context.Background(), a.JID().String(), chat, id)
	if err != nil {
		return nil, fmt.Errorf("ewap: get message: %w", err)
	}
	if stored == nil || stored.Media == nil {
		return nil, ErrChatNotFound
	}
	if stored.Media.DirectPath == "" {
		return nil, fmt.Errorf("ewap: message has no downloadable media")
	}

	mediaType := mediaTypeFromMime(stored.Media.MimeType)
	key := keyFor(stored.Media.MediaKey, stored.Media.DirectPath)

	// Check cache first.
	if a.app.mediaCache != nil {
		if data, ok := a.app.mediaCache.get(key); ok {
			a.emit(MediaProgress{
				Direction: "download",
				Kind:      mediaKindFromType(mediaType),
				Transfer:  int64(len(data)),
				Total:     int64(len(data)),
			})
			return data, nil
		}
	}

	a.emit(MediaProgress{
		Direction: "download",
		Kind:      mediaKindFromType(mediaType),
		Transfer:  0,
		Total:     int64(stored.Media.Size),
	})

	data, err := conn.Download(runCtx, stored.Media.DirectPath, stored.Media.MediaKey, stored.Media.FileEncSHA256, stored.Media.FileSHA256, mediaType)
	if err != nil {
		return nil, fmt.Errorf("ewap: download media: %w", err)
	}

	a.emit(MediaProgress{
		Direction: "download",
		Kind:      mediaKindFromType(mediaType),
		Transfer:  int64(len(data)),
		Total:     int64(len(data)),
	})

	if a.app.mediaCache != nil {
		_ = a.app.mediaCache.put(key, data)
	}
	return data, nil
}

// mediaTypeToMessageType maps a whatsmeow MediaType to an ewap MessageType.
func mediaTypeToMessageType(mediaType whatsmeow.MediaType) types.MessageType {
	switch mediaType {
	case whatsmeow.MediaImage:
		return types.MessageImage
	case whatsmeow.MediaVideo:
		return types.MessageVideo
	case whatsmeow.MediaAudio:
		return types.MessageAudio
	case whatsmeow.MediaDocument:
		return types.MessageDocument
	default:
		return types.MessageDocument
	}
}

// Start connects a paired account and waits until it is authenticated. An
// unpaired account has no session to connect: Start moves it to
// WaitingForPair and returns nil, and PairQR or PairPhone performs the link.
func (a *Account) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return err
	}

	a.opMu.Lock()
	switch a.State() {
	case types.AccountLoggedOut:
		a.opMu.Unlock()
		return ErrLoggedOut
	case types.AccountBanned:
		a.opMu.Unlock()
		return ErrBanned
	}
	a.mu.RLock()
	running := a.cancel != nil
	a.mu.RUnlock()
	if running {
		paired := a.Me().Paired
		a.opMu.Unlock()
		if !paired {
			return nil
		}
		return a.waitConnected(ctx)
	}
	if !a.Me().Paired {
		a.setState(types.AccountWaitingForPair)
		a.opMu.Unlock()
		return nil
	}
	if err := a.setupLocked(ctx); err != nil {
		a.opMu.Unlock()
		return err
	}
	a.mu.RLock()
	conn, runCtx := a.conn, a.runCtx
	a.mu.RUnlock()
	a.setState(types.AccountConnecting)
	a.opMu.Unlock()

	if err := conn.Connect(runCtx); err != nil {
		a.opMu.Lock()
		a.teardownLocked()
		a.setState(types.AccountStopped)
		a.opMu.Unlock()
		return fmt.Errorf("ewap: connect account: %w", err)
	}
	return a.waitConnected(ctx)
}

// Stop disconnects the account and stops its reconnect loop. It is idempotent.
func (a *Account) Stop() {
	a.opMu.Lock()
	a.teardownLocked()
	if state := a.State(); state != types.AccountLoggedOut && state != types.AccountBanned {
		a.setState(types.AccountStopped)
	}
	a.workers.close()
	a.opMu.Unlock()
	a.workers.wait()
}

// Restart stops and starts the account again.
func (a *Account) Restart(ctx context.Context) error {
	a.Stop()
	return a.Start(ctx)
}

// Logout unlinks the device from WhatsApp and deletes its local session. If the
// account is offline, the local session is deleted without contacting WhatsApp.
func (a *Account) Logout(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return err
	}

	a.opMu.Lock()
	me := a.Me()
	if !me.Paired {
		a.teardownLocked()
		a.setState(types.AccountLoggedOut)
		a.workers.close()
		a.opMu.Unlock()
		a.workers.wait()
		return nil
	}
	if err := a.resolveDeviceLocked(ctx); err != nil {
		a.opMu.Unlock()
		return err
	}

	conn := a.connSnapshot()
	if conn != nil && conn.IsLoggedIn() {
		if err := conn.Logout(ctx); err != nil {
			a.opMu.Unlock()
			return fmt.Errorf("ewap: logout account: %w", err)
		}
	}
	// The engine usually deletes the device as part of Logout. Delete it again
	// so the offline path and test engines behave the same way.
	if dev := a.deviceSnapshot(); dev != nil {
		if err := a.app.store.DeleteDevice(ctx, dev); err != nil {
			a.opMu.Unlock()
			return err
		}
	}
	a.teardownLocked()
	a.setState(types.AccountLoggedOut)
	a.workers.close()
	a.opMu.Unlock()
	a.workers.wait()

	if !me.JID.IsEmpty() {
		if err := a.app.store.DeleteAccountMeta(ctx, me.JID.String()); err != nil {
			return err
		}
		a.app.unregisterAccount(me.JID.String(), a)
	}
	return nil
}

// WaitForState blocks until the account reaches one of states. With no states,
// it returns the current state immediately.
func (a *Account) WaitForState(ctx context.Context, states ...types.AccountState) (types.AccountState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		a.mu.RLock()
		current := a.state
		ch := a.stateCh
		a.mu.RUnlock()

		if len(states) == 0 || containsState(states, current) {
			return current, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return current, ctx.Err()
		}
	}
}

// WaitPaired blocks until the account is connected, then returns nil.
func (a *Account) WaitPaired(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return a.waitConnected(ctx)
}

// PairQR starts the QR link flow and streams frames until the code is scanned,
// the code expires, the account is stopped, or ctx is cancelled.
func (a *Account) PairQR(ctx context.Context) (<-chan types.PairQR, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return nil, err
	}

	a.opMu.Lock()
	if a.Me().Paired {
		a.opMu.Unlock()
		return nil, ErrAlreadyPaired
	}
	if err := a.setupLocked(ctx); err != nil {
		a.opMu.Unlock()
		return nil, err
	}
	a.mu.RLock()
	conn, runCtx := a.conn, a.runCtx
	a.mu.RUnlock()
	a.setState(types.AccountConnecting)
	// Register the stream worker while opMu is held: Stop cannot begin its
	// closeAndWait until we release it, so the Add is never racing a Wait.
	a.workers.add()
	a.opMu.Unlock()

	pairCtx, pairCancel := context.WithCancel(runCtx)
	stopLink := context.AfterFunc(ctx, pairCancel)

	items, err := conn.PairQR(runCtx, pairCtx)
	if err != nil {
		a.workers.done()
		stopLink()
		pairCancel()
		a.endPairing()
		return nil, fmt.Errorf("ewap: start QR pairing: %w", err)
	}

	out := make(chan types.PairQR)
	go func() {
		defer a.workers.done()
		defer close(out)
		defer stopLink()
		defer pairCancel()

		// On success the session must stay live so the Connected event can
		// arrive. Calling endPairing on the success path races
		// handlePairSuccess (it persists Paired=true on the dispatch
		// goroutine), so the connection could be torn down before the account
		// is marked paired and waitConnected would block forever.
		paired := false
		defer func() {
			if !paired {
				a.endPairing()
			}
		}()

		index := 0
	frames:
		for item := range items {
			switch item.Event {
			case engine.QREventCode:
				frame := types.PairQR{
					Code:      item.Code,
					Index:     index,
					ExpiresIn: item.Timeout,
				}
				index++
				select {
				case out <- frame:
				case <-ctx.Done():
					return
				case <-runCtx.Done():
					return
				}
			case engine.QREventSuccess:
				// Pairing succeeded: stop sending frames. The frames channel
				// closes and the session stays live so handlePairSuccess can
				// mark the account paired and Connected can follow.
				paired = true
				break frames
			case engine.QREventTimeout, engine.QREventError:
				// Pairing failed/expired: stop the frame loop. The frames
				// channel closes and the deferred endPairing tears the
				// connection down and returns the account to
				// WaitingForPair so it can be linked again.
				break frames
			default:
				// Unexpected events (passkey request, client outdated, ...):
				// ignore.
				continue
			}
		}
	}()
	return out, nil
}

// PairPhone requests an alphanumeric pairing code for phone, to be entered on
// the primary device. It returns the code and its expiry.
func (a *Account) PairPhone(ctx context.Context, phone string) (string, time.Time, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.app.checkOpen(); err != nil {
		return "", time.Time{}, err
	}
	user, err := types.NormalizePhone(phone)
	if err != nil {
		return "", time.Time{}, err
	}

	a.opMu.Lock()
	if a.Me().Paired {
		a.opMu.Unlock()
		return "", time.Time{}, ErrAlreadyPaired
	}
	if err := a.setupLocked(ctx); err != nil {
		a.opMu.Unlock()
		return "", time.Time{}, err
	}
	a.mu.RLock()
	conn, runCtx := a.conn, a.runCtx
	a.mu.RUnlock()
	a.setState(types.AccountConnecting)
	a.workers.add()
	a.opMu.Unlock()

	type result struct {
		code    string
		expires time.Time
		err     error
	}
	done := make(chan result, 1)
	go func() {
		defer a.workers.done()
		code, expires, err := conn.PairPhone(runCtx, user)
		done <- result{code: code, expires: expires, err: err}
	}()

	select {
	case r := <-done:
		if r.err != nil {
			a.endPairing()
			return "", time.Time{}, fmt.Errorf("ewap: request pairing code: %w", r.err)
		}
		return r.code, r.expires, nil
	case <-ctx.Done():
		a.endPairing()
		return "", time.Time{}, ctx.Err()
	}
}

func (a *Account) update(rec store.AccountRecord) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.meta = rec
}

func (a *Account) setState(state types.AccountState) {
	a.mu.Lock()
	if a.state == state {
		a.mu.Unlock()
		return
	}
	from := a.state
	a.state = state
	close(a.stateCh)
	a.stateCh = make(chan struct{})
	a.mu.Unlock()
	a.emit(StateChanged{From: from, To: state})
}

// emit publishes ev to the account's bus. It is safe before Start, during
// Stop, and after the session ended; delivery is simply skipped when no
// session is live.
func (a *Account) emit(ev Event) {
	a.mu.RLock()
	bus, done := a.bus, a.stopCh
	a.mu.RUnlock()
	if bus == nil {
		return
	}
	bus.publish(ev, done)
}

// closeSession stops the dispatch goroutine and closes every subscription. It
// is idempotent: the queue and stop channel are cleared the first time.
func (a *Account) closeSession() {
	if a.bus != nil {
		a.bus.closeAll()
	}
	a.mu.Lock()
	q := a.queue
	stop := a.stopCh
	a.queue = nil
	a.stopCh = make(chan struct{})
	a.mu.Unlock()

	if stop != nil {
		close(stop)
	}
	if q != nil {
		q.close()
	}
}

// dispatch is the single goroutine that consumes one session's events. All
// persistence and fan-out happens here, in arrival order.
func (a *Account) dispatch(q *eventQueue) {
	defer a.workers.done()
	for {
		raw, ok := q.pop()
		if !ok {
			return
		}
		a.processEvent(raw)
	}
}

func containsState(states []types.AccountState, want types.AccountState) bool {
	for _, state := range states {
		if state == want {
			return true
		}
	}
	return false
}

func (a *Account) waitConnected(ctx context.Context) error {
	state, err := a.WaitForState(ctx,
		types.AccountConnected,
		types.AccountLoggedOut,
		types.AccountBanned,
		types.AccountStopped,
		types.AccountWaitingForPair,
	)
	switch state {
	case types.AccountConnected:
		return nil
	case types.AccountLoggedOut:
		return ErrLoggedOut
	case types.AccountBanned:
		return ErrBanned
	case types.AccountWaitingForPair:
		// Pairing failed, expired, or the server rejected the code.
		return ErrPairingFailed
	case types.AccountStopped:
		if err != nil {
			return err
		}
		return ErrNotConnected
	}
	return err
}

// setupLocked creates the engine connection and event handler if they are not
// already live. The caller must hold opMu.
func (a *Account) setupLocked(ctx context.Context) error {
	a.mu.RLock()
	live := a.conn != nil
	a.mu.RUnlock()
	if live {
		return nil
	}
	// A previous Stop closed the worker set; this session starts a new one.
	a.workers.reopen()
	if err := a.resolveDeviceLocked(ctx); err != nil {
		return err
	}
	dev := a.deviceSnapshot()
	runCtx, cancel := context.WithCancel(context.Background())
	conn, err := a.app.newConn(dev)
	if err != nil {
		cancel()
		return err
	}
	handle := conn.AddEventHandler(a.handleEvent)

	a.mu.Lock()
	a.runCtx = runCtx
	a.cancel = cancel
	a.conn = conn
	a.handle = handle
	a.queue = newEventQueue()
	a.stopCh = make(chan struct{})
	a.attempts = 0
	a.reconnectActive = false
	q := a.queue
	a.mu.Unlock()

	a.bus.reopen()
	a.workers.add()
	go a.dispatch(q)
	return nil
}

func (a *Account) resolveDeviceLocked(ctx context.Context) error {
	if a.deviceSnapshot() != nil {
		return nil
	}
	a.mu.RLock()
	user := parseOrEmpty(a.meta.JID)
	a.mu.RUnlock()
	if user.IsEmpty() {
		return ErrNotPaired
	}
	dev, err := a.app.store.DeviceByUser(ctx, user)
	if err != nil {
		return err
	}
	if dev == nil {
		return ErrAccountNotFound
	}
	a.mu.Lock()
	if a.dev == nil {
		a.dev = dev
	}
	a.mu.Unlock()
	return nil
}

func (a *Account) deviceSnapshot() *store.Device {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.dev
}

func (a *Account) connSnapshot() engine.Conn {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.conn
}

// teardownLocked disconnects and forgets the engine connection. It is safe to
// call concurrently and must not be run inside a whatsmeow event handler,
// because removing a handler from within dispatch deadlocks.
func (a *Account) teardownLocked() {
	a.mu.Lock()
	cancel, conn, handle := a.cancel, a.conn, a.handle
	a.cancel = nil
	a.runCtx = nil
	a.conn = nil
	a.handle = 0
	a.attempts = 0
	a.reconnectActive = false
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		conn.Disconnect()
		if handle != 0 {
			conn.RemoveEventHandler(handle)
		}
	}
	a.closeSession()
}

// haltLocked drops the connection without calling back into the engine
// synchronously. It is used for fatal server events, where the engine may be
// inside its own event dispatch and must not be asked to remove the handler.
func (a *Account) haltLocked() {
	a.mu.Lock()
	cancel, conn, handle := a.cancel, a.conn, a.handle
	a.cancel = nil
	a.runCtx = nil
	a.conn = nil
	a.handle = 0
	a.attempts = 0
	a.reconnectActive = false
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	a.closeSession()
	if conn == nil {
		return
	}
	cleanup := func() {
		conn.Disconnect()
		if handle != 0 {
			conn.RemoveEventHandler(handle)
		}
	}
	if a.workers.add() {
		go func() {
			defer a.workers.done()
			cleanup()
		}()
		return
	}
	go cleanup()
}

func (a *Account) endPairing() {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.mu.RLock()
	cancel := a.cancel
	a.mu.RUnlock()
	if cancel == nil || a.Me().Paired {
		return
	}
	a.teardownLocked()
	a.setState(types.AccountWaitingForPair)
}

// handleEvent is called on whatsmeow's dispatch goroutine. It only enqueues, so
// a slow subscriber can never stall the engine's event loop.
func (a *Account) handleEvent(raw any) {
	a.mu.RLock()
	q, running := a.queue, a.cancel != nil
	a.mu.RUnlock()
	if !running || q == nil {
		return
	}
	q.push(raw)
}

// processEvent runs on the account's single dispatch goroutine. It applies the
// event to the session, persists messages, and then fans out public events.
func (a *Account) processEvent(raw any) {
	switch ev := raw.(type) {
	case engine.Connected:
		a.mu.Lock()
		a.attempts = 0
		a.mu.Unlock()
		// Record LastSeen before announcing Connected so a Start that unblocks
		// on the state change already sees the timestamp.
		a.touch()
		a.setState(types.AccountConnected)
		a.emit(Connected{})
	case engine.Disconnected:
		a.scheduleReconnect()
		a.emit(Disconnected{WillReconnect: a.State() == types.AccountBackoff})
	case engine.PairSuccess:
		a.handlePairSuccess(ev)
		a.emit(PairSuccess{Phone: types.Phone(ev.ID.ToNonAD())})
	case engine.PairError:
		a.app.opts.Logger.Warn("ewap: pairing failed", "error", ev.Err)
		a.setState(types.AccountWaitingForPair)
		a.emit(PairFailed{Err: ev.Err, Retryable: true})
	case engine.LoggedOut:
		a.app.opts.Logger.Warn("ewap: account logged out", "reason", ev.Reason)
		a.setState(types.AccountLoggedOut)
		a.emit(LoggedOut{Reason: ev.Reason, Permanent: true})
		a.shutdownFromEvent()
	case engine.StreamReplaced:
		a.app.opts.Logger.Warn("ewap: session replaced by another client")
		a.setState(types.AccountLoggedOut)
		a.emit(LoggedOut{Reason: "stream replaced", Permanent: true})
		a.shutdownFromEvent()
	case engine.TemporaryBan:
		a.app.opts.Logger.Warn("ewap: account temporarily banned", "code", ev.Code, "expires_in", ev.Expire)
		a.setState(types.AccountBanned)
		a.emit(LoggedOut{Reason: "temporary ban", Permanent: false})
		a.shutdownFromEvent()
	case engine.QR:
		for i, code := range ev.Codes {
			a.emit(QRReceived{QR: types.PairQR{Code: code, Index: i, Count: len(ev.Codes)}})
		}
	case *engine.MessageEvent:
		if ev != nil {
			a.ingestMessage(ev.Message, ev.Edit, true)
		}
	case engine.UndecryptableMessage:
		a.ingestUndecryptable(ev)
	case engine.Receipt:
		a.ingestReceipt(ev)
	case engine.HistorySync:
		a.ingestHistorySync(ev)
	case engine.GroupInfo:
		a.ingestGroupInfo(ev)
	case engine.JoinedGroup:
		a.ingestJoinedGroup(ev)
	case engine.ChatPresence:
		a.ingestTyping(ev)
	case engine.Presence:
		a.ingestPresence(ev)
	}
}

func receiptStatus(rt waTypes.ReceiptType) types.MessageStatus {
	switch rt {
	case waTypes.ReceiptTypeDelivered:
		return types.StatusDelivered
	case waTypes.ReceiptTypeRead, waTypes.ReceiptTypeReadSelf:
		return types.StatusRead
	case waTypes.ReceiptTypePlayed:
		return types.StatusPlayed
	default:
		return types.StatusSent
	}
}

func (a *Account) ingestReceipt(ev engine.Receipt) {
	accountJID := a.JID().String()
	if accountJID == "" {
		return
	}
	status := receiptStatus(ev.Type)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, id := range ev.IDs {
		if err := a.app.store.UpdateMessageStatus(ctx, accountJID, ev.Chat, id, status); err != nil {
			a.app.opts.Logger.Warn("ewap: update receipt status", "error", err)
		}
	}
	a.emit(Receipt{
		Chat:       ev.Chat,
		Sender:     ev.Sender,
		MessageIDs: ev.IDs,
		Status:     status,
		At:         ev.At,
	})
}

// ingestHistorySync folds a history-sync batch into local storage. Every
// message in every conversation is parsed through the engine (which wraps
// whatsmeow) and persisted, then a HistorySyncProgress event is emitted as the
// fold advances and HistorySyncDone closes the batch.
func (a *Account) ingestHistorySync(ev engine.HistorySync) {
	conn := a.connSnapshot()
	if conn == nil {
		return
	}
	var total int
	for _, conv := range ev.Conversations {
		total += len(conv.Messages)
	}
	synced := 0
	for _, conv := range ev.Conversations {
		for _, hm := range conv.Messages {
			synced++
			if mev, err := conn.ParseWebMessage(conv.JID, hm.WebMsg); err == nil && mev != nil && !mev.Message.Outgoing {
				// History is old news: persist it, but do not count it as
				// unread.
				a.ingestMessage(mev.Message, mev.Edit, false)
			}
			a.emit(HistorySyncProgress{Total: total, Synced: synced})
		}
	}
	a.emit(HistorySyncDone{Count: synced})
}

// ingestGroupInfo fans a group metadata update out as GroupChanged events and
// refreshes the cached roster used for mention expansion.
func (a *Account) ingestGroupInfo(ev engine.GroupInfo) {
	group := ev.JID
	for _, jid := range ev.Join {
		a.emit(GroupChanged{Group: group, Kind: GroupJoin, Participants: []types.JID{jid}, Sender: ev.Sender, At: ev.Timestamp})
	}
	for _, jid := range ev.Leave {
		a.emit(GroupChanged{Group: group, Kind: GroupLeave, Participants: []types.JID{jid}, Sender: ev.Sender, At: ev.Timestamp})
	}
	for _, jid := range ev.Promote {
		a.emit(GroupChanged{Group: group, Kind: GroupPromote, Participants: []types.JID{jid}, Sender: ev.Sender, At: ev.Timestamp})
	}
	for _, jid := range ev.Demote {
		a.emit(GroupChanged{Group: group, Kind: GroupDemote, Participants: []types.JID{jid}, Sender: ev.Sender, At: ev.Timestamp})
	}
	if ev.Subject != nil {
		a.emit(GroupChanged{Group: group, Kind: GroupSubject, Subject: *ev.Subject, Sender: ev.Sender, At: ev.Timestamp})
	}
	if ev.Topic != nil {
		a.emit(GroupChanged{Group: group, Kind: GroupTopic, Topic: *ev.Topic, Sender: ev.Sender, At: ev.Timestamp})
	}
	if ev.Announce != nil || ev.Locked != nil {
		a.emit(GroupChanged{Group: group, Kind: GroupSettings, Sender: ev.Sender, At: ev.Timestamp, Announce: ev.Announce, Locked: ev.Locked})
	}
	a.cacheRoster(group, ev.Participants)
}

// ingestJoinedGroup reports that this account joined a group and warms the
// roster cache from the embedded group state.
func (a *Account) ingestJoinedGroup(ev engine.JoinedGroup) {
	a.emit(GroupChanged{Group: ev.JID, Kind: GroupJoin, Sender: ev.Sender, At: ev.Timestamp})
	a.cacheRoster(ev.JID, ev.Participants)
}

// ingestTyping maps a whatsmeow chat-presence state to a Typing event.
func (a *Account) ingestTyping(ev engine.ChatPresence) {
	a.emit(Typing{Chat: ev.Chat, Sender: ev.Sender, Typing: ev.State == waTypes.ChatPresenceComposing})
}

// ingestPresence maps a whatsmeow presence snapshot to a PresenceChanged event
// and updates the contact's online state.
func (a *Account) ingestPresence(ev engine.Presence) {
	a.emit(PresenceChanged{User: ev.From, Online: !ev.Unavailable, LastSeen: ev.LastSeen})
	accountJID := a.JID().String()
	if accountJID == "" || ev.From.IsEmpty() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.app.store.UpsertPresence(ctx, accountJID, ev.From, !ev.Unavailable, ev.LastSeen); err != nil {
		a.app.opts.Logger.Warn("ewap: update contact presence", "error", err)
	}
}

// ingestMessage persists a message before publishing it. An edit appends to the
// edit trail and leaves the original row's identity intact. When countUnread
// is set and the message is incoming, the chat's unread counter is bumped.
func (a *Account) ingestMessage(msg types.Message, edit bool, countUnread bool) {
	accountJID := a.JID().String()
	if accountJID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if edit {
		prev, err := a.app.store.AppendMessageEdit(ctx, accountJID, msg, store.DefaultEditHistory)
		if err != nil {
			a.app.opts.Logger.Error("ewap: save message edit", "error", err)
			return
		}
		if prev == msg.Body {
			// Duplicate delivery of the current body; nothing changed.
			return
		}
		if stored, err := a.app.store.GetMessage(ctx, accountJID, msg.Chat, msg.ID); err == nil && stored != nil {
			msg = *stored
		} else {
			msg.Edited = true
			msg.EditedAt = msg.Timestamp
		}
		a.emit(MessageUpdated{Message: msg, PrevBody: prev})
		return
	}

	if err := a.app.store.PutMessage(ctx, accountJID, msg); err != nil {
		a.app.opts.Logger.Error("ewap: save message", "error", err)
		return
	}
	if err := a.app.store.UpsertChatFromMessage(ctx, accountJID, msg); err != nil {
		a.app.opts.Logger.Warn("ewap: update chat summary", "error", err)
	}
	if countUnread && !msg.Outgoing {
		if err := a.app.store.IncrementChatUnread(ctx, accountJID, msg.Chat, 1); err != nil {
			a.app.opts.Logger.Warn("ewap: bump chat unread", "error", err)
		}
	}
	a.emit(IncomingMessage{Message: msg})
}

func (a *Account) ingestUndecryptable(ev engine.UndecryptableMessage) {
	body := "decryption failed"
	if ev.IsUnavailable {
		body = "message unavailable"
	}
	a.ingestMessage(types.Message{
		ID:        ev.ID,
		Chat:      ev.Chat,
		Sender:    ev.Sender,
		Outgoing:  ev.IsFromMe,
		Timestamp: ev.Timestamp,
		Type:      types.MessageUnknown,
		Body:      body,
		Status:    types.StatusSent,
	}, false, true)
}

func (a *Account) shutdownFromEvent() {
	a.haltLocked()
}

func (a *Account) handlePairSuccess(ev engine.PairSuccess) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	user := ev.ID.ToNonAD()
	phone := types.Phone(user)

	a.mu.Lock()
	dev := a.dev
	label := a.meta.Label
	created := a.meta.CreatedAt
	a.mu.Unlock()

	if dev != nil {
		dev.SetJID(ev.ID)
		if err := a.app.store.SaveDevice(ctx, dev); err != nil {
			a.app.opts.Logger.Error("ewap: save paired device", "error", err)
		}
	}
	if created.IsZero() {
		created = time.Now()
	}
	if label == "" {
		label = phone
	}
	rec := store.AccountRecord{
		JID:       user.String(),
		DeviceJID: ev.ID.String(),
		Phone:     phone,
		Label:     label,
		Platform:  ev.Platform,
		Paired:    true,
		CreatedAt: created,
	}
	if dev != nil {
		rec.PushName = dev.PushName()
	}
	if err := a.app.store.PutAccountMeta(ctx, rec); err != nil {
		a.app.opts.Logger.Error("ewap: save paired account", "error", err)
		return
	}

	a.mu.Lock()
	a.meta = rec
	a.mu.Unlock()
	a.app.registerAccount(rec.JID, a)
	a.setState(types.AccountConnecting)
}

func (a *Account) touch() {
	jid := a.JID()
	if jid.IsEmpty() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Now()
	if err := a.app.store.TouchAccount(ctx, jid.String(), now); err != nil {
		a.app.opts.Logger.Warn("ewap: record connection time", "error", err)
	}
	a.mu.Lock()
	a.meta.LastConnectedAt = now
	a.mu.Unlock()
}

func (a *Account) scheduleReconnect() {
	policy := a.app.opts.Reconnect
	if !policy.Enabled {
		a.setState(types.AccountStopped)
		return
	}

	a.mu.Lock()
	if a.cancel == nil || a.reconnectActive {
		a.mu.Unlock()
		return
	}
	if policy.MaxAttempts > 0 && a.attempts >= policy.MaxAttempts {
		a.mu.Unlock()
		a.setState(types.AccountStopped)
		return
	}
	a.attempts++
	attempt := a.attempts
	a.reconnectActive = true
	runCtx := a.runCtx
	if !a.workers.add() {
		a.reconnectActive = false
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	a.setState(types.AccountBackoff)
	delay := backoffDelay(policy, attempt)

	go func() {
		defer a.workers.done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-runCtx.Done():
			a.mu.Lock()
			a.reconnectActive = false
			a.mu.Unlock()
			return
		}

		a.mu.Lock()
		a.reconnectActive = false
		conn, ctx := a.conn, a.runCtx
		a.mu.Unlock()
		if conn == nil || ctx == nil {
			return
		}
		a.setState(types.AccountConnecting)
		if err := conn.Connect(ctx); err != nil {
			a.app.opts.Logger.Warn("ewap: reconnect failed", "error", err)
			a.scheduleReconnect()
		}
	}()
}

func backoffDelay(policy ReconnectPolicy, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := policy.MinBackoff
	for i := 1; i < attempt && delay < policy.MaxBackoff; i++ {
		delay *= 2
		if delay > policy.MaxBackoff {
			delay = policy.MaxBackoff
		}
	}
	// Add upward jitter so many accounts do not reconnect in lockstep. The
	// delay never drops below MinBackoff.
	if quarter := delay / 4; quarter > 0 {
		delay += time.Duration(rand.Int64N(int64(quarter)) + 1)
	}
	if delay > policy.MaxBackoff {
		delay = policy.MaxBackoff
	}
	return delay
}
