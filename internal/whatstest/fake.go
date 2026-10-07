// Package whatstest provides a fake network transport for ewap's tests.
//
// It exists so that package ewap can exercise Start/Stop/Restart/Logout and
// the pairing flow without a socket — and, just as importantly, so that no
// test outside internal/whatslog or internal/ewap has to name whatsmeow
// event types: the Emit* helpers below are the only vocabulary tests need.
package whatstest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"google.golang.org/protobuf/proto"

	ewtypes "github.com/ahmedsat/ewap/types"
)

// Fake is the transport double. The zero value is not usable; call New.
type Fake struct {
	mu       sync.Mutex
	handlers map[uint32]func(any)
	nextID   uint32

	// ConnectErr is returned by ConnectContext when set (use it to drive
	// the reconnect/backoff paths).
	ConnectErr error
	// PairCode is what PairWithCode returns.
	PairCode string
	// PairErr is returned by PairWithCode when set.
	PairErr error

	ConnectCalls int
	Disconnects  int
	Logouts      int
	Connected    bool
	RemovedIDs   []uint32

	// SendErr is returned by SendMessage when set.
	SendErr error
	// UploadErr is returned by Upload when set.
	UploadErr error
	// DownloadErr is returned by DownloadMedia when set.
	DownloadErr error
	// Uploads records every uploaded blob with its kind.
	Uploads []SentUpload
	// Downloads counts DownloadMedia calls (the cache tests assert on it).
	Downloads int
	// DownloadData is what DownloadMedia returns.
	DownloadData []byte
	// Sent records every SendMessage call, in order.
	Sent []SentMessage
	// ReadReceipts records the message ids passed to MarkRead.
	ReadReceipts [][]types.MessageID
	// DisappearingTimers records SetDisappearingTimer calls.
	DisappearingTimers []time.Duration

	// GroupCalls records every group administration call, in order.
	GroupCalls []GroupCall
	// GroupErr, when set, is returned by every group call.
	GroupErr error
	// InviteLink is what GetGroupInviteLink hands back.
	InviteLink string
	// CreatedGroup / JoinedGroup are the JIDs those calls report (zero
	// means "make one up").
	CreatedGroup types.JID
	JoinedGroup  types.JID
	groupInfo    *GroupInfo

	// Presences records SendPresence, Subscribed records SubscribePresence
	// and ChatStates records SendChatPresence, in call order.
	Presences  []types.Presence
	Subscribed []types.JID
	ChatStates []ChatState

	nextSend int
}

// GroupCall is one recorded group administration call. Action is the verb
// ("create", "info", "add", "subject", ...), Arg carries the string
// argument (subject/topic/link code) and IDs the participants.
type GroupCall struct {
	Action string
	Group  types.JID
	Arg    string
	IDs    []types.JID
}

// ChatState is one recorded SendChatPresence: which chat, what state, what
// media kind ("", i.e. text, from ewap's SetTyping).
type ChatState struct {
	Chat  types.JID
	State types.ChatPresence
	Media types.ChatPresenceMedia
}

// GroupMember is one roster entry of a canned GetGroupInfo answer.
type GroupMember struct {
	JID        string
	Admin      bool
	SuperAdmin bool
	Name       string
}

// GroupInfo is the canned GetGroupInfo answer, in test vocabulary rather
// than whatsmeow's (tests outside internal/ must not name upstream types).
type GroupInfo struct {
	Subject              string
	Topic                string
	Owner                string
	Locked               bool
	Announce             bool
	Created              time.Time
	ParticipantVersionID string
	Participants         []GroupMember
}

// SentUpload is one recorded Upload: what left the device and as what kind.
type SentUpload struct {
	Data []byte
	Kind string
}

// SentMessage is one recorded SendMessage: where it went, what it carried,
// and which id the "server" assigned.
type SentMessage struct {
	Chat types.JID
	Msg  *waE2E.Message
	ID   types.MessageID
}

// New builds an empty fake.
func New() *Fake {
	return &Fake{handlers: map[uint32]func(any){}}
}

// ConnectContext records the call and reports the configured error.
func (f *Fake) ConnectContext(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ConnectCalls++
	if f.ConnectErr != nil {
		f.Connected = false
		return f.ConnectErr
	}
	f.Connected = true
	return nil
}

// Disconnect records the call and drops the connected flag. Like the real
// transport it emits no event.
func (f *Fake) Disconnect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Disconnects++
	f.Connected = false
}

// IsConnected reports the fake's connection flag.
func (f *Fake) IsConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Connected
}

// AddEventHandler registers a callback and returns its id.
func (f *Fake) AddEventHandler(fn func(any)) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.handlers[f.nextID] = fn
	return f.nextID
}

// RemoveEventHandler drops a callback by id.
func (f *Fake) RemoveEventHandler(id uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.RemovedIDs = append(f.RemovedIDs, id)
	delete(f.handlers, id)
}

// PairWithCode records the call and returns the configured code/error.
func (f *Fake) PairWithCode(ctx context.Context, phone string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.PairErr != nil {
		return "", f.PairErr
	}
	if f.PairCode == "" {
		return "ABC1-2345", nil
	}
	return f.PairCode, nil
}

// Logout records the call and clears the connected flag.
func (f *Fake) Logout(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Logouts++
	f.Connected = false
	return nil
}

// SendMessage records the call and hands back a deterministic id, so tests can
// assert on the exact protobuf that was about to leave.
func (f *Fake) SendMessage(_ context.Context, to types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SendErr != nil {
		return whatsmeow.SendResponse{}, f.SendErr
	}
	f.nextSend++
	id := types.MessageID(fmt.Sprintf("FAKE-%04d", f.nextSend))
	f.Sent = append(f.Sent, SentMessage{Chat: to, Msg: msg, ID: id})
	return whatsmeow.SendResponse{ID: id, Timestamp: time.Now().UTC()}, nil
}

// Upload records the blob and hands back plausible CDN credentials: the
// content hash really is the hash of the bytes, so a test can verify what
// it would later download against.
func (f *Fake) Upload(_ context.Context, plaintext []byte, kind string) (whatsmeow.UploadResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.UploadErr != nil {
		return whatsmeow.UploadResponse{}, f.UploadErr
	}
	sum := sha256.Sum256(plaintext)
	f.Uploads = append(f.Uploads, SentUpload{Data: append([]byte(nil), plaintext...), Kind: kind})
	return whatsmeow.UploadResponse{
		URL:           "https://mmg.whatsapp.net/fake",
		DirectPath:    fmt.Sprintf("/v/fake-%d", len(f.Uploads)),
		MediaKey:      bytes.Repeat([]byte{0x0a}, 32),
		FileSHA256:    sum[:],
		FileEncSHA256: bytes.Repeat([]byte{0x0b}, 32),
		FileLength:    uint64(len(plaintext)),
	}, nil
}

// DownloadMedia records the call and returns the canned payload.
func (f *Fake) DownloadMedia(_ context.Context, media *ewtypes.Media) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Downloads++
	if f.DownloadErr != nil {
		return nil, f.DownloadErr
	}
	return append([]byte(nil), f.DownloadData...), nil
}

// SetDisappearingTimer records the requested timer.
func (f *Fake) SetDisappearingTimer(_ context.Context, _ types.JID, timer time.Duration, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.DisappearingTimers = append(f.DisappearingTimers, timer)
	return nil
}

// SetGroupInfo installs the canned answer for GetGroupInfo.
func (f *Fake) SetGroupInfo(g GroupInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groupInfo = &g
}

// CreateGroup records the request and invents a group JID.
func (f *Fake) CreateGroup(_ context.Context, req whatsmeow.ReqCreateGroup) (*types.GroupInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return nil, f.GroupErr
	}
	jid := f.CreatedGroup
	if jid.IsEmpty() {
		jid = types.NewJID("120363000000000001", types.GroupServer)
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "create", Group: jid, Arg: req.Name, IDs: req.Participants})
	return &types.GroupInfo{JID: jid, GroupName: types.GroupName{Name: req.Name}}, nil
}

// GetGroupInfo records the call and returns the canned roster.
func (f *Fake) GetGroupInfo(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "info", Group: jid})
	if f.GroupErr != nil {
		return nil, f.GroupErr
	}
	info := &types.GroupInfo{JID: jid}
	if f.groupInfo != nil {
		canned := *f.groupInfo
		info.GroupName = types.GroupName{Name: canned.Subject}
		info.GroupTopic = types.GroupTopic{Topic: canned.Topic}
		info.GroupLocked = types.GroupLocked{IsLocked: canned.Locked}
		info.GroupAnnounce = types.GroupAnnounce{IsAnnounce: canned.Announce}
		info.GroupCreated = canned.Created
		info.ParticipantVersionID = canned.ParticipantVersionID
		if canned.Owner != "" {
			info.OwnerJID = parseJID(canned.Owner)
		}
		for _, m := range canned.Participants {
			info.Participants = append(info.Participants, types.GroupParticipant{
				JID:          parseJID(m.JID),
				IsAdmin:      m.Admin,
				IsSuperAdmin: m.SuperAdmin,
				DisplayName:  m.Name,
			})
		}
		info.ParticipantCount = len(info.Participants)
	}
	return info, nil
}

// UpdateGroupParticipants records add/remove/promote/demote requests.
func (f *Fake) UpdateGroupParticipants(_ context.Context, jid types.JID, ids []types.JID, action whatsmeow.ParticipantChange) ([]types.GroupParticipant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return nil, f.GroupErr
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: string(action), Group: jid, IDs: append([]types.JID(nil), ids...)})
	return nil, nil
}

// SetGroupName records a subject change.
func (f *Fake) SetGroupName(_ context.Context, jid types.JID, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return f.GroupErr
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "subject", Group: jid, Arg: name})
	return nil
}

// SetGroupTopic records a topic change.
func (f *Fake) SetGroupTopic(_ context.Context, jid types.JID, _, _, topic string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return f.GroupErr
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "topic", Group: jid, Arg: topic})
	return nil
}

// SetGroupPhoto records a photo change and reports a picture id (or
// "remove" for a nil avatar, like the real transport).
func (f *Fake) SetGroupPhoto(_ context.Context, jid types.JID, avatar []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return "", f.GroupErr
	}
	action := "photo"
	if avatar == nil {
		action = "photo_remove"
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: action, Group: jid})
	if avatar == nil {
		return "remove", nil
	}
	return fmt.Sprintf("fake-picture-%d", len(f.GroupCalls)), nil
}

// GetGroupInviteLink records the call and returns the configured link.
func (f *Fake) GetGroupInviteLink(_ context.Context, jid types.JID, _ bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return "", f.GroupErr
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "invite_link", Group: jid})
	link := f.InviteLink
	if link == "" {
		link = "https://chat.whatsapp.com/fake-invite"
	}
	return link, nil
}

// JoinGroupWithLink records the code and returns the group we "joined".
func (f *Fake) JoinGroupWithLink(_ context.Context, code string) (types.JID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return types.JID{}, f.GroupErr
	}
	jid := f.JoinedGroup
	if jid.IsEmpty() {
		jid = types.NewJID("120363000000000002", types.GroupServer)
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "join", Arg: code})
	return jid, nil
}

// LeaveGroup records the departure.
func (f *Fake) LeaveGroup(_ context.Context, jid types.JID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.GroupErr != nil {
		return f.GroupErr
	}
	f.GroupCalls = append(f.GroupCalls, GroupCall{Action: "leave", Group: jid})
	return nil
}

// SendPresence records the published presence state.
func (f *Fake) SendPresence(_ context.Context, state types.Presence) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Presences = append(f.Presences, state)
	return nil
}

// SubscribePresence records who we asked the server to watch.
func (f *Fake) SubscribePresence(_ context.Context, jid types.JID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Subscribed = append(f.Subscribed, jid)
	return nil
}

// SendChatPresence records the chat-state node we would have sent.
func (f *Fake) SendChatPresence(_ context.Context, jid types.JID, state types.ChatPresence, media types.ChatPresenceMedia) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ChatStates = append(f.ChatStates, ChatState{Chat: jid, State: state, Media: media})
	return nil
}

// BuildRevoke fabricates a revocation. The real transport defers to
// whatsmeow's builder; here only the shape a test asserts on matters.
func (f *Fake) BuildRevoke(chat, sender types.JID, id types.MessageID) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		Key:  messageKey(chat, sender, id),
	}}
}

// BuildReaction fabricates a reaction targeting id.
func (f *Fake) BuildReaction(chat, sender types.JID, id types.MessageID, reaction string) *waE2E.Message {
	return &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key:  messageKey(chat, sender, id),
		Text: proto.String(reaction),
	}}
}

// BuildEdit wraps newContent as an edit of id.
func (f *Fake) BuildEdit(chat types.JID, id types.MessageID, newContent *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key:           messageKey(chat, types.JID{}, id),
			EditedMessage: newContent,
		}},
	}}
}

// MarkRead records the ids it was given.
func (f *Fake) MarkRead(_ context.Context, ids []types.MessageID, _ time.Time, _, _ types.JID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ReadReceipts = append(f.ReadReceipts, append([]types.MessageID(nil), ids...))
	return nil
}

// SentMessages returns a copy of the send log (safe to read while the client
// is running).
func (f *Fake) SentMessages() []SentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SentMessage(nil), f.Sent...)
}

// messageKey mirrors the key the real builders produce for our own messages.
func messageKey(chat, sender types.JID, id types.MessageID) *waCommon.MessageKey {
	key := &waCommon.MessageKey{
		FromMe:    proto.Bool(true),
		ID:        proto.String(string(id)),
		RemoteJID: proto.String(chat.String()),
	}
	if !sender.IsEmpty() && sender.User != chat.User {
		key.Participant = proto.String(sender.ToNonAD().String())
	}
	return key
}

// Calls reports how many times ConnectContext ran (the reconnect tests
// assert on it).
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ConnectCalls
}

// Emit delivers a raw event to every registered handler, synchronously.
func (f *Fake) Emit(evt any) {
	f.mu.Lock()
	handlers := make([]func(any), 0, len(f.handlers))
	for _, fn := range f.handlers {
		handlers = append(handlers, fn)
	}
	f.mu.Unlock()
	for _, fn := range handlers {
		fn(evt)
	}
}

// EmitConnected pretends the socket came up.
func (f *Fake) EmitConnected() { f.Emit(&events.Connected{}) }

// EmitDisconnected pretends the socket dropped.
func (f *Fake) EmitDisconnected() { f.Emit(&events.Disconnected{}) }

// EmitQR feeds one QR rotation with the given codes.
func (f *Fake) EmitQR(codes ...string) { f.Emit(&events.QR{Codes: codes}) }

// EmitPairSuccess pretends the phone scanned a QR for phone.
func (f *Fake) EmitPairSuccess(phone string) {
	f.Emit(&events.PairSuccess{ID: types.NewJID(phone, types.DefaultUserServer)})
}

// EmitLoggedOut pretends the server invalidated the session.
func (f *Fake) EmitLoggedOut() {
	f.Emit(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})
}

// EmitStreamReplaced pretends another device took the connection.
func (f *Fake) EmitStreamReplaced() { f.Emit(&events.StreamReplaced{}) }

// EmitTemporaryBan pretends the account was temporarily banned.
func (f *Fake) EmitTemporaryBan(dur time.Duration) {
	f.Emit(&events.TemporaryBan{Code: events.TempBanReason(2), Expire: dur})
}

// EmitTextMessage pretends a text message arrived in chat.
func (f *Fake) EmitTextMessage(chat, sender, id, text string) {
	f.Emit(&events.Message{
		Info:    messageInfo(chat, sender, id),
		Message: &waE2E.Message{Conversation: proto.String(text)},
	})
}

// EmitImageMessage pretends an image arrived, carrying the credentials a
// later download needs. data is the plaintext the message claims to hold;
// its hash becomes the stored FileSHA256 so tests can tie ingest to download.
func (f *Fake) EmitImageMessage(chat, sender, id, caption, directPath string, data []byte) {
	sum := sha256.Sum256(data)
	f.Emit(&events.Message{
		Info: messageInfo(chat, sender, id),
		Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			Mimetype:      proto.String("image/jpeg"),
			Caption:       proto.String(caption),
			FileLength:    proto.Uint64(uint64(len(data))),
			DirectPath:    proto.String(directPath),
			MediaKey:      bytes.Repeat([]byte{0x0a}, 32),
			FileSHA256:    sum[:],
			FileEncSHA256: bytes.Repeat([]byte{0x0b}, 32),
			JPEGThumbnail: []byte{0xff, 0xd8, 0xff, 0xd9},
		}},
	})
}

// EmitEditedTextMessage pretends the sender edited an existing message.
// EmitTextMessageAt is EmitTextMessage with a caller-chosen timestamp:
// ordering and pagination tests need to know which message is newer.
func (f *Fake) EmitTextMessageAt(chat, sender, id, text string, ts time.Time) {
	info := messageInfo(chat, sender, id)
	info.Timestamp = ts.UTC()
	f.Emit(&events.Message{
		Info:    info,
		Message: &waE2E.Message{Conversation: proto.String(text)},
	})
}

func (f *Fake) EmitEditedTextMessage(chat, sender, id, text string) {
	f.Emit(&events.Message{
		Info:    messageInfo(chat, sender, id),
		Message: &waE2E.Message{Conversation: proto.String(text)},
		IsEdit:  true,
	})
}

// EmitReaction pretends sender reacted to targetID with emoji ("" removes).
func (f *Fake) EmitReaction(chat, sender, targetID, emoji string) {
	f.Emit(&events.Message{
		Info: messageInfo(chat, sender, "REACT-"+targetID),
		Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
			Key:  messageKey(parseJID(chat), parseJID(sender), types.MessageID(targetID)),
			Text: proto.String(emoji),
		}},
	})
}

// EmitRevoke pretends sender revoked (deleted for everyone) targetID.
func (f *Fake) EmitRevoke(chat, sender, targetID string) {
	f.Emit(&events.Message{
		Info: messageInfo(chat, sender, "REVOKE-"+targetID),
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key:  messageKey(parseJID(chat), parseJID(sender), types.MessageID(targetID)),
		}},
	})
}

// EmitReadReceipt pretends the chat peer read the given messages.
func (f *Fake) EmitReadReceipt(chat, sender string, ids ...string) {
	f.EmitReceipt(chat, sender, types.ReceiptTypeRead, ids...)
}

// EmitDeliveryReceipt pretends the messages reached the peer's device.
func (f *Fake) EmitDeliveryReceipt(chat, sender string, ids ...string) {
	f.EmitReceipt(chat, sender, types.ReceiptTypeDelivered, ids...)
}

// EmitReceipt emits a receipt of an arbitrary type.
func (f *Fake) EmitReceipt(chat, sender string, kind types.ReceiptType, ids ...string) {
	msgIDs := make([]types.MessageID, 0, len(ids))
	for _, id := range ids {
		msgIDs = append(msgIDs, types.MessageID(id))
	}
	f.Emit(&events.Receipt{
		MessageSource: types.MessageSource{
			Chat:   parseJID(chat),
			Sender: parseJID(sender),
		},
		MessageIDs:    msgIDs,
		Timestamp:     time.Now().UTC(),
		Type:          kind,
		MessageSender: parseJID(sender),
	})
}

// EmitTyping pretends the peer started (or stopped) typing.
func (f *Fake) EmitTyping(chat, sender string, typing bool) {
	state := types.ChatPresencePaused
	if typing {
		state = types.ChatPresenceComposing
	}
	f.Emit(&events.ChatPresence{
		MessageSource: types.MessageSource{Chat: parseJID(chat), Sender: parseJID(sender)},
		State:         state,
	})
}

// EmitPushName pretends the phone told us a user's display name.
func (f *Fake) EmitPushName(user, name string) {
	f.Emit(&events.PushName{JID: parseJID(user), NewPushName: name})
}

// EmitUserAbout pretends a user's about text changed.
func (f *Fake) EmitUserAbout(user, about string) {
	f.Emit(&events.UserAbout{JID: parseJID(user), Status: about})
}

// EmitPicture pretends a profile picture was set (remove clears it). Only
// the picture id travels: fetching pixels is the app's cache to manage.
func (f *Fake) EmitPicture(user, pictureID string, remove bool) {
	f.Emit(&events.Picture{JID: parseJID(user), PictureID: pictureID, Remove: remove})
}

// EmitBlocklistChange reports one entry joining (blocked) or leaving the
// blocklist.
func (f *Fake) EmitBlocklistChange(user string, blocked bool) {
	action := events.BlocklistChangeActionBlock
	if !blocked {
		action = events.BlocklistChangeActionUnblock
	}
	f.Emit(&events.Blocklist{
		Changes: []events.BlocklistChange{{JID: parseJID(user), Action: action}},
	})
}

// HistorySeed describes one conversation inside a fake history-sync chunk.
type HistorySeed struct {
	Chat     string // JID of the conversation
	Sender   string // sender of the lines below when FromMe is false
	Name     string // group subject / contact name the chunk carries
	Unread   int
	Pinned   bool
	Messages []HistoryLine
}

// HistoryLine is one historical message.
type HistoryLine struct {
	ID     string
	FromMe bool
	Body   string
	At     time.Time
}

// EmitHistorySync delivers one history-sync chunk carrying the given
// conversations, the way the phone sends a restore after pairing.
func (f *Fake) EmitHistorySync(seeds ...HistorySeed) {
	f.EmitHistorySyncWithNames(nil, seeds...)
}

// EmitHistorySyncWithNames is EmitHistorySync plus the contact names a
// restore can carry alongside the messages.
func (f *Fake) EmitHistorySyncWithNames(names map[string]string, seeds ...HistorySeed) {
	convs := make([]*waHistorySync.Conversation, 0, len(seeds))
	for _, seed := range seeds {
		conv := &waHistorySync.Conversation{ID: proto.String(seed.Chat)}
		if seed.Name != "" {
			conv.Name = proto.String(seed.Name)
		}
		if seed.Unread > 0 {
			conv.UnreadCount = proto.Uint32(uint32(seed.Unread))
		}
		if seed.Pinned {
			conv.Pinned = proto.Uint32(1)
		}
		for _, line := range seed.Messages {
			at := line.At
			if at.IsZero() {
				at = time.Now().UTC()
			}
			key := &waCommon.MessageKey{
				RemoteJID: proto.String(seed.Chat),
				FromMe:    proto.Bool(line.FromMe),
				ID:        proto.String(line.ID),
			}
			if !line.FromMe && seed.Sender != "" {
				key.Participant = proto.String(seed.Sender)
			}
			conv.Messages = append(conv.Messages, &waHistorySync.HistorySyncMsg{
				Message: &waWeb.WebMessageInfo{
					Key:              key,
					Message:          &waE2E.Message{Conversation: proto.String(line.Body)},
					MessageTimestamp: proto.Uint64(uint64(at.Unix())),
				},
			})
			conv.LastMsgTimestamp = proto.Uint64(uint64(at.Unix()))
		}
		convs = append(convs, conv)
	}
	var pushnames []*waHistorySync.Pushname
	for jid, name := range names {
		pushnames = append(pushnames, &waHistorySync.Pushname{
			ID:       proto.String(jid),
			Pushname: proto.String(name),
		})
	}
	f.Emit(&events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType:      waHistorySync.HistorySync_FULL.Enum(),
		Conversations: convs,
		Pushnames:     pushnames,
	}})
}

// GroupChange describes one canned group metadata change for
// EmitGroupChange: a single group node can carry several of these fields at
// once, and the translation fans them out into one event per change.
type GroupChange struct {
	Group    string
	Sender   string
	Subject  string
	Topic    string
	Join     []string
	Leave    []string
	Promote  []string
	Demote   []string
	Settings bool // a locked/announce/disappearing flag moved
	At       time.Time
}

// EmitGroupChange delivers one group metadata event.
func (f *Fake) EmitGroupChange(ch GroupChange) {
	evt := &events.GroupInfo{
		JID:       parseJID(ch.Group),
		Timestamp: ch.At,
	}
	if ch.Sender != "" {
		sender := parseJID(ch.Sender)
		evt.Sender = &sender
	}
	if ch.Subject != "" {
		evt.Name = &types.GroupName{Name: ch.Subject}
	}
	if ch.Topic != "" {
		evt.Topic = &types.GroupTopic{Topic: ch.Topic}
	}
	evt.Join = parseJIDs(ch.Join)
	evt.Leave = parseJIDs(ch.Leave)
	evt.Promote = parseJIDs(ch.Promote)
	evt.Demote = parseJIDs(ch.Demote)
	if ch.Settings {
		evt.Announce = &types.GroupAnnounce{IsAnnounce: true}
	}
	f.Emit(evt)
}

// EmitJoinedGroup pretends we were added to (or created) a group. reason is
// what whatsmeow would have seen on the wire ("invite" for link joins).
func (f *Fake) EmitJoinedGroup(group, sender, reason string) {
	evt := &events.JoinedGroup{Reason: reason}
	evt.JID = parseJID(group)
	if sender != "" {
		s := parseJID(sender)
		evt.Sender = &s
	}
	f.Emit(evt)
}

// EmitPresence pretends the user came online (or went away).
func (f *Fake) EmitPresence(user string, online bool, lastSeen time.Time) {
	f.Emit(&events.Presence{
		From:        parseJID(user),
		Unavailable: !online,
		LastSeen:    lastSeen,
	})
}

// EmitUndecryptable pretends a message arrived that could not be decrypted.
func (f *Fake) EmitUndecryptable(chat, sender, id string) {
	f.Emit(&events.UndecryptableMessage{Info: messageInfo(chat, sender, id)})
}

// EmitUnsupported delivers a payload ewap does not describe yet, so tests can
// prove unknown content is surfaced rather than swallowed.
func (f *Fake) EmitUnsupported(chat, sender, id string) {
	f.Emit(&events.Message{
		Info:    messageInfo(chat, sender, id),
		Message: &waE2E.Message{KeepInChatMessage: &waE2E.KeepInChatMessage{}},
	})
}

// messageInfo builds the envelope every synthetic message shares.
func messageInfo(chat, sender, id string) types.MessageInfo {
	return types.MessageInfo{
		MessageSource: types.MessageSource{Chat: parseJID(chat), Sender: parseJID(sender)},
		ID:            types.MessageID(id),
		Timestamp:     time.Now().UTC(),
	}
}

// parseJIDs parses a list, dropping entries that do not parse.
func parseJIDs(ss []string) []types.JID {
	var out []types.JID
	for _, s := range ss {
		if s == "" {
			continue
		}
		out = append(out, parseJID(s))
	}
	return out
}

// parseJID parses a full JID; a bare phone number is accepted for the
// convenience of tests that do not care about the server part.
func parseJID(s string) types.JID {
	if jid, err := types.ParseJID(s); err == nil {
		return jid
	}
	return types.NewJID(s, types.DefaultUserServer)
}
