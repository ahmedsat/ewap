// Package fake provides an in-memory engine.Conn for tests. It records calls
// and lets tests inject the engine events that would normally come from
// whatsmeow.
package fake

import (
	"context"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow"
	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waWeb "go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/ahmedsat/ewap/internal/engine"
)

type handler struct {
	id uint32
	fn func(any)
}

// Conn is a scriptable engine.Conn.
type Conn struct {
	mu       sync.Mutex
	handlers []handler
	nextID   uint32
	calls    []string

	// Behavior knobs. Set them before the account starts.
	ConnectErr     error
	LogoutErr      error
	PairErr        error
	PairItems      []engine.QRItem
	PairCode       string
	PairExpires    time.Time
	PairQRBlock    bool // keep the QR channel open until pairing is cancelled
	PairPhoneBlock bool // block PairPhone until the connection context ends
	SuppressEvent  bool // when true, Connect does not emit Connected

	// Send behavior knobs.
	SendErr     error // if set, SendMessage returns this error
	SendResp    waTypes.MessageID
	MarkReadErr error

	// Media behavior knobs.
	UploadErr    error                    // if set, Upload returns this error
	UploadResp   whatsmeow.UploadResponse // custom upload response
	DownloadErr  error                    // if set, Download returns this error
	DownloadData []byte                   // data returned by Download

	// History sync behavior knobs.
	ParseWebMessageErr    error
	ParseWebMessageResult *engine.MessageEvent

	// Group behavior knobs.
	CreateGroupErr        error
	CreateGroupJID        waTypes.JID
	GetGroupInfoErr       error
	GetGroupInfoResult    *engine.GroupInfo
	JoinGroupErr          error
	JoinGroupJID          waTypes.JID
	LeaveGroupErr         error
	SetGroupSubjectErr    error
	SetGroupPhotoErr      error
	AddParticipantsErr    error
	RemoveParticipantsErr error
	PromoteErr            error
	DemoteErr             error
	GroupInviteLinkErr    error
	GroupInviteLinkValue  string

	connected bool
	loggedIn  bool
}

// New returns an empty fake connection.
func New() *Conn {
	return &Conn{
		PairCode: "ABCD-1234",
	}
}

// Calls returns a copy of the recorded method names, in order.
func (c *Conn) Calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.calls))
	copy(out, c.calls)
	return out
}

// CallCount returns how many times method was called.
func (c *Conn) CallCount(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, call := range c.calls {
		if call == method {
			n++
		}
	}
	return n
}

func (c *Conn) record(method string) {
	c.calls = append(c.calls, method)
}

func (c *Conn) Connect(ctx context.Context) error {
	c.mu.Lock()
	c.record("Connect")
	err := c.ConnectErr
	suppress := c.SuppressEvent
	c.mu.Unlock()

	if err != nil {
		return err
	}
	c.mu.Lock()
	c.connected = true
	c.loggedIn = true
	c.mu.Unlock()
	if !suppress {
		c.Emit(engine.Connected{})
	}
	return nil
}

func (c *Conn) Disconnect() {
	c.mu.Lock()
	c.record("Disconnect")
	c.connected = false
	c.mu.Unlock()
}

func (c *Conn) Logout(ctx context.Context) error {
	c.mu.Lock()
	c.record("Logout")
	err := c.LogoutErr
	if err == nil {
		c.connected = false
		c.loggedIn = false
	}
	c.mu.Unlock()
	return err
}

func (c *Conn) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

func (c *Conn) IsLoggedIn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loggedIn
}

func (c *Conn) PairQR(connCtx, pairCtx context.Context) (<-chan engine.QRItem, error) {
	c.mu.Lock()
	c.record("PairQR")
	items := append([]engine.QRItem(nil), c.PairItems...)
	err := c.PairErr
	block := c.PairQRBlock
	c.mu.Unlock()

	if err != nil {
		return nil, err
	}
	ch := make(chan engine.QRItem, len(items))
	for _, item := range items {
		ch <- item
	}
	if block {
		go func() {
			<-pairCtx.Done()
			close(ch)
		}()
		return ch, nil
	}
	close(ch)
	return ch, nil
}

func (c *Conn) PairPhone(connCtx context.Context, phone string) (string, time.Time, error) {
	c.mu.Lock()
	c.record("PairPhone")
	code, expires, err := c.PairCode, c.PairExpires, c.PairErr
	block := c.PairPhoneBlock
	c.mu.Unlock()
	if block {
		<-connCtx.Done()
		return "", time.Time{}, connCtx.Err()
	}
	if err != nil {
		return "", time.Time{}, err
	}
	if expires.IsZero() {
		expires = time.Now().Add(engine.PairingCodeTTL)
	}
	return code, expires, nil
}

func (c *Conn) AddEventHandler(fn func(any)) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	c.handlers = append(c.handlers, handler{id: c.nextID, fn: fn})
	return c.nextID
}

func (c *Conn) RemoveEventHandler(id uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.handlers {
		if c.handlers[i].id == id {
			c.handlers = append(c.handlers[:i], c.handlers[i+1:]...)
			return
		}
	}
}

// Emit delivers ev to every registered handler, in registration order.
func (c *Conn) Emit(ev any) {
	c.mu.Lock()
	handlers := make([]func(any), len(c.handlers))
	for i, h := range c.handlers {
		handlers[i] = h.fn
	}
	c.mu.Unlock()
	for _, h := range handlers {
		h(ev)
	}
}

// HandlerCount reports how many handlers are currently registered.
func (c *Conn) HandlerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.handlers)
}

// GenerateMessageID returns a random message ID.
func (c *Conn) GenerateMessageID() waTypes.MessageID {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record("GenerateMessageID")
	if c.SendResp != "" {
		return c.SendResp
	}
	return waTypes.MessageID("fake-msg-id")
}

// BuildReaction builds a reaction message for testing.
func (c *Conn) BuildReaction(chat, sender waTypes.JID, id waTypes.MessageID, reaction string) *waE2E.Message {
	c.mu.Lock()
	c.record("BuildReaction")
	c.mu.Unlock()
	return &waE2E.Message{
		ReactionMessage: &waE2E.ReactionMessage{
			Key:               c.BuildMessageKey(chat, sender, id),
			Text:              new(reaction),
			SenderTimestampMS: new(time.Now().UnixMilli()),
		},
	}
}

// BuildMessageKey builds a message key for testing.
func (c *Conn) BuildMessageKey(chat, sender waTypes.JID, id waTypes.MessageID) *waCommon.MessageKey {
	c.mu.Lock()
	c.record("BuildMessageKey")
	c.mu.Unlock()
	return &waCommon.MessageKey{
		RemoteJID: proto.String(chat.String()),
		FromMe:    proto.Bool(true),
		ID:        proto.String(string(id)),
	}
}

// SendMessage records the call and returns the configured response.
func (c *Conn) SendMessage(ctx context.Context, to waTypes.JID, message *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (waTypes.MessageID, error) {
	c.mu.Lock()
	c.record("SendMessage")
	err := c.SendErr
	resp := c.SendResp
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	if resp != "" {
		return resp, nil
	}
	return waTypes.MessageID("fake-msg-id"), nil
}

// MarkRead records the call.
func (c *Conn) MarkRead(ctx context.Context, ids []waTypes.MessageID, timestamp time.Time, chat, sender waTypes.JID, receiptType ...waTypes.ReceiptType) error {
	c.mu.Lock()
	c.record("MarkRead")
	err := c.MarkReadErr
	c.mu.Unlock()
	return err
}

// SendChatPresence records the call.
func (c *Conn) SendChatPresence(ctx context.Context, jid waTypes.JID, state waTypes.ChatPresence, media waTypes.ChatPresenceMedia) error {
	c.mu.Lock()
	c.record("SendChatPresence")
	c.mu.Unlock()
	return nil
}

// SendPresence records the call.
func (c *Conn) SendPresence(ctx context.Context, state waTypes.Presence) error {
	c.mu.Lock()
	c.record("SendPresence")
	c.mu.Unlock()
	return nil
}

// SendText records the call and returns the configured response.
func (c *Conn) SendText(ctx context.Context, chat waTypes.JID, text string, quote *engine.MessageRef, mentions []waTypes.JID) (waTypes.MessageID, error) {
	c.mu.Lock()
	c.record("SendText")
	err := c.SendErr
	resp := c.SendResp
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	if resp != "" {
		return resp, nil
	}
	return waTypes.MessageID("fake-msg-id"), nil
}

// SendReaction records the call.
func (c *Conn) SendReaction(ctx context.Context, chat, sender waTypes.JID, id waTypes.MessageID, emoji string) error {
	c.mu.Lock()
	c.record("SendReaction")
	err := c.SendErr
	c.mu.Unlock()
	return err
}

// EditText records the call.
func (c *Conn) EditText(ctx context.Context, chat waTypes.JID, id waTypes.MessageID, text string) error {
	c.mu.Lock()
	c.record("EditText")
	err := c.SendErr
	c.mu.Unlock()
	return err
}

// Revoke records the call.
func (c *Conn) Revoke(ctx context.Context, chat waTypes.JID, id waTypes.MessageID) error {
	c.mu.Lock()
	c.record("Revoke")
	err := c.SendErr
	c.mu.Unlock()
	return err
}

// Upload records the call and returns the configured response.
func (c *Conn) Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	c.mu.Lock()
	c.record("Upload")
	err := c.UploadErr
	resp := c.UploadResp
	c.mu.Unlock()
	if err != nil {
		return whatsmeow.UploadResponse{}, err
	}
	if resp.URL != "" {
		return resp, nil
	}
	return whatsmeow.UploadResponse{
		URL:           "https://fake.whatsapp.net/upload",
		DirectPath:    "fake-direct-path",
		Handle:        "fake-handle",
		ObjectID:      "fake-object-id",
		MediaKey:      []byte("fake-media-key"),
		FileEncSHA256: []byte("fake-file-enc-sha256"),
		FileSHA256:    []byte("fake-file-sha256"),
		FileLength:    uint64(len(data)),
	}, nil
}

// Download records the call and returns the configured data.
func (c *Conn) Download(ctx context.Context, directPath string, mediaKey, fileEncSHA256, fileSHA256 []byte, mediaType whatsmeow.MediaType) ([]byte, error) {
	c.mu.Lock()
	c.record("Download")
	err := c.DownloadErr
	data := c.DownloadData
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if data != nil {
		return data, nil
	}
	return []byte("fake-media-bytes"), nil
}

// SendMedia records the call and returns the configured response.
func (c *Conn) SendMedia(ctx context.Context, chat waTypes.JID, msg *waE2E.Message) (waTypes.MessageID, error) {
	c.mu.Lock()
	c.record("SendMedia")
	err := c.SendErr
	resp := c.SendResp
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	if resp != "" {
		return resp, nil
	}
	return waTypes.MessageID("fake-msg-id"), nil
}

// ParseWebMessage records the call and returns the configured result.
func (c *Conn) ParseWebMessage(chatJID waTypes.JID, webMsg *waWeb.WebMessageInfo) (*engine.MessageEvent, error) {
	c.mu.Lock()
	c.record("ParseWebMessage")
	err := c.ParseWebMessageErr
	result := c.ParseWebMessageResult
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if result != nil {
		return result, nil
	}
	evt := &events.Message{
		SourceWebMsg: webMsg,
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:     chatJID,
				IsFromMe: webMsg.GetKey().GetFromMe(),
				IsGroup:  chatJID.Server == waTypes.GroupServer,
			},
			ID:        waTypes.MessageID(webMsg.GetKey().GetID()),
			Timestamp: time.Unix(int64(webMsg.GetMessageTimestamp()), 0),
		},
		RawMessage: webMsg.GetMessage(),
	}
	return engine.NewMessageEvent(evt), nil
}

// CreateGroup records the call and returns the configured group JID.
func (c *Conn) CreateGroup(ctx context.Context, subject string, participants []waTypes.JID) (waTypes.JID, error) {
	c.mu.Lock()
	c.record("CreateGroup")
	err := c.CreateGroupErr
	jid := c.CreateGroupJID
	c.mu.Unlock()
	if err != nil {
		return waTypes.EmptyJID, err
	}
	return jid, nil
}

// GetGroupInfo records the call and returns the configured group info.
func (c *Conn) GetGroupInfo(ctx context.Context, jid waTypes.JID) (*engine.GroupInfo, error) {
	c.mu.Lock()
	c.record("GetGroupInfo")
	err := c.GetGroupInfoErr
	info := c.GetGroupInfoResult
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if info != nil {
		return info, nil
	}
	return &engine.GroupInfo{JID: jid}, nil
}

// JoinGroup records the call and returns the configured group JID.
func (c *Conn) JoinGroup(ctx context.Context, code string) (waTypes.JID, error) {
	c.mu.Lock()
	c.record("JoinGroup")
	err := c.JoinGroupErr
	jid := c.JoinGroupJID
	c.mu.Unlock()
	if err != nil {
		return waTypes.EmptyJID, err
	}
	return jid, nil
}

// LeaveGroup records the call.
func (c *Conn) LeaveGroup(ctx context.Context, jid waTypes.JID) error {
	c.mu.Lock()
	c.record("LeaveGroup")
	err := c.LeaveGroupErr
	c.mu.Unlock()
	return err
}

// SetGroupSubject records the call and returns the configured error.
func (c *Conn) SetGroupSubject(ctx context.Context, jid waTypes.JID, subject string) error {
	c.mu.Lock()
	c.record("SetGroupSubject")
	err := c.SetGroupSubjectErr
	c.mu.Unlock()
	return err
}

// SetGroupPhoto records the call and returns the configured error.
func (c *Conn) SetGroupPhoto(ctx context.Context, jid waTypes.JID, png []byte) error {
	c.mu.Lock()
	c.record("SetGroupPhoto")
	err := c.SetGroupPhotoErr
	c.mu.Unlock()
	return err
}

// AddParticipants records the call and returns the configured error.
func (c *Conn) AddParticipants(ctx context.Context, jid waTypes.JID, ids []waTypes.JID) error {
	c.mu.Lock()
	c.record("AddParticipants")
	err := c.AddParticipantsErr
	c.mu.Unlock()
	return err
}

// RemoveParticipants records the call and returns the configured error.
func (c *Conn) RemoveParticipants(ctx context.Context, jid waTypes.JID, ids []waTypes.JID) error {
	c.mu.Lock()
	c.record("RemoveParticipants")
	err := c.RemoveParticipantsErr
	c.mu.Unlock()
	return err
}

// Promote records the call and returns the configured error.
func (c *Conn) Promote(ctx context.Context, jid waTypes.JID, ids []waTypes.JID) error {
	c.mu.Lock()
	c.record("Promote")
	err := c.PromoteErr
	c.mu.Unlock()
	return err
}

// Demote records the call and returns the configured error.
func (c *Conn) Demote(ctx context.Context, jid waTypes.JID, ids []waTypes.JID) error {
	c.mu.Lock()
	c.record("Demote")
	err := c.DemoteErr
	c.mu.Unlock()
	return err
}

// GroupInviteLink records the call and returns the configured invite link.
func (c *Conn) GroupInviteLink(ctx context.Context, jid waTypes.JID) (string, error) {
	c.mu.Lock()
	c.record("GroupInviteLink")
	link := c.GroupInviteLinkValue
	c.mu.Unlock()
	return link, c.GroupInviteLinkErr
}
