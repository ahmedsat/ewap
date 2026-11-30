package ewap

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func newTestStore(t *testing.T) *ewapStore {
	t.Helper()
	dir := t.TempDir()
	s, err := openStore(context.Background(), filepath.Join(dir, "ewap.db"), filepath.Join(dir, "media"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.close() })
	return s
}

func TestStoreMessageVersionsAndQueries(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	ts := time.Unix(100, 0).UTC()
	base := StoredMessage{
		ID:        "msg-1",
		Chat:      "chat@s.whatsapp.net",
		From:      "sender@s.whatsapp.net",
		Direction: DirectionIncoming,
		Type:      MessageTypeText,
		Text:      "original",
		Status:    MessageStatusReceived,
		Timestamp: ts,
	}

	if _, err := s.saveMessage(ctx, base, internalMedia{}); err != nil {
		t.Fatal(err)
	}
	edited := base
	edited.Text = "edited"
	if _, err := s.saveMessage(ctx, edited, internalMedia{}); err != nil {
		t.Fatal(err)
	}
	deleted := base
	deleted.Type = MessageTypeDeleted
	deleted.Status = MessageStatusDeleted
	deleted.Text = ""
	if _, err := s.saveMessage(ctx, deleted, internalMedia{}); err != nil {
		t.Fatal(err)
	}

	got, err := s.getMessage(ctx, "msg-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 3 || got.Type != MessageTypeDeleted || got.Status != MessageStatusDeleted {
		t.Fatalf("unexpected latest message: %+v", got)
	}

	versions, err := s.messageVersions(ctx, "msg-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 3 {
		t.Fatalf("versions=%d, want 3", len(versions))
	}
	if versions[0].Text != "original" || versions[1].Text != "edited" || versions[2].Type != MessageTypeDeleted {
		t.Fatalf("unexpected versions: %+v", versions)
	}

	list, err := s.listMessages(ctx, MessageQuery{Chat: "chat@s.whatsapp.net", Direction: DirectionIncoming, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Version != 3 {
		t.Fatalf("unexpected list: %+v", list)
	}
	filtered, err := s.listMessages(ctx, MessageQuery{Type: MessageTypeText, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 0 {
		t.Fatalf("text filter should not match deleted latest version: %+v", filtered)
	}
	if _, err := s.getMessage(ctx, "missing"); err != ErrNotFound {
		t.Fatalf("get missing: %v, want ErrNotFound", err)
	}
}

func TestStoreReceiptStatusIsMonotonic(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	ts := time.Unix(100, 0).UTC()
	if _, err := s.saveMessage(ctx, StoredMessage{
		ID: "out-1", Chat: "chat@s.whatsapp.net", Direction: DirectionOutgoing,
		Type: MessageTypeText, Status: MessageStatusSent, Timestamp: ts,
	}, internalMedia{}); err != nil {
		t.Fatal(err)
	}

	for _, status := range []MessageStatus{MessageStatusDelivered, MessageStatusRead} {
		if err := s.applyReceipt(ctx, []string{"out-1"}, status); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.applyReceipt(ctx, []string{"out-1"}, MessageStatusDelivered); err != nil {
		t.Fatal(err)
	}
	got, err := s.getMessage(ctx, "out-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != MessageStatusRead {
		t.Fatalf("status=%s, want read", got.Status)
	}

	if _, err := s.saveMessage(ctx, StoredMessage{
		ID: "del-1", Chat: "chat@s.whatsapp.net", Direction: DirectionIncoming,
		Type: MessageTypeDeleted, Status: MessageStatusDeleted, Timestamp: ts,
	}, internalMedia{}); err != nil {
		t.Fatal(err)
	}
	if err := s.applyReceipt(ctx, []string{"del-1"}, MessageStatusRead); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.getMessage(ctx, "del-1")
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Status != MessageStatusDeleted {
		t.Fatalf("deleted status=%s, want deleted", deleted.Status)
	}
}

func TestStoreMediaMetadataHidesInternals(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	internal := internalMedia{
		MediaKey:   []byte("internal-media-key"),
		EncSHA256:  []byte("internal-enc-sha"),
		SHA256:     []byte("internal-file-sha"),
		MediaType:  "image",
		DirectPath: "/internal/direct/path",
	}
	msg := StoredMessage{
		ID: "img-1", Chat: "chat@s.whatsapp.net", Direction: DirectionIncoming,
		Type: MessageTypeImage, Status: MessageStatusReceived, Timestamp: time.Unix(100, 0).UTC(),
		Media: &MediaInfo{MimeType: "image/jpeg", Filename: "photo.jpg", Size: 123, Status: MediaStatusPending},
	}
	if _, err := s.saveMessage(ctx, msg, internal); err != nil {
		t.Fatal(err)
	}
	stored := MediaInfo{
		Path: filepath.Join(s.mediaDir, "img-1-1-image.jpg"), MimeType: "image/jpeg",
		Filename: "photo.jpg", Size: 42, SHA256: "deadbeef", Status: MediaStatusStored,
	}
	if err := s.updateMedia(ctx, "img-1", 1, stored, &internalMedia{DirectPath: "/updated/path"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.getMessage(ctx, "img-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Media == nil || got.Media.Status != MediaStatusStored || got.Media.Path != stored.Path || got.Media.SHA256 != "deadbeef" {
		t.Fatalf("unexpected media: %+v", got.Media)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"internal-media-key", "internal-enc-sha", "internal-file-sha", "/internal/direct/path", "/updated/path"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("public message leaked internal value %q: %s", secret, b)
		}
	}

	if err := s.updateMedia(ctx, "img-1", 1, MediaInfo{Status: MediaStatusFailed, Error: "download failed"}, nil); err != nil {
		t.Fatal(err)
	}
	failed, err := s.getMessage(ctx, "img-1")
	if err != nil {
		t.Fatal(err)
	}
	if failed.Type != MessageTypeImage || failed.Media == nil || failed.Media.Status != MediaStatusFailed {
		t.Fatalf("download failure changed message type or media status: %+v", failed)
	}
}

func TestClassifyMessage(t *testing.T) {
	tests := []struct {
		name string
		msg  *waE2E.Message
		typ  MessageType
		text string
	}{
		{name: "nil", msg: nil, typ: MessageTypeFailed, text: "message content is empty"},
		{name: "conversation", msg: &waE2E.Message{Conversation: proto.String("hello")}, typ: MessageTypeText, text: "hello"},
		{name: "extended text", msg: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("extended")}}, typ: MessageTypeText, text: "extended"},
		{name: "image", msg: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("photo caption"), Mimetype: proto.String("image/jpeg")}}, typ: MessageTypeImage, text: "photo caption"},
		{name: "video", msg: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: proto.String("video caption")}}, typ: MessageTypeVideo, text: "video caption"},
		{name: "audio", msg: &waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}, typ: MessageTypeAudio},
		{name: "document", msg: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("doc.pdf"), Caption: proto.String("docs")}}, typ: MessageTypeDocument, text: "docs"},
		{name: "sticker", msg: &waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}, typ: MessageTypeSticker},
		{name: "location", msg: &waE2E.Message{LocationMessage: &waE2E.LocationMessage{Name: proto.String("home"), Address: proto.String("main st")}}, typ: MessageTypeLocation, text: "home main st"},
		{name: "contact", msg: &waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String("Ada")}}, typ: MessageTypeContact, text: "Ada"},
		{name: "poll", msg: &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{}}, typ: MessageTypePoll},
		{name: "reaction", msg: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}, typ: MessageTypeReaction, text: "👍"},
		{name: "revoke", msg: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum()}}, typ: MessageTypeDeleted},
		{name: "protocol", msg: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum()}}, typ: MessageTypeUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classifyMessage(tt.msg)
			if got.Type != tt.typ || got.Text != tt.text {
				t.Fatalf("classify=%+v, want type=%s text=%q", got, tt.typ, tt.text)
			}
		})
	}
}

func TestExtensionForMIMEUsesCommonExtension(t *testing.T) {
	tests := []struct {
		mimeType string
		want     string
	}{
		{mimeType: "image/jpeg", want: ".jpg"},
		{mimeType: "image/jpeg; charset=utf-8", want: ".jpg"},
		{mimeType: "image/png", want: ".png"},
		{mimeType: "video/mp4", want: ".mp4"},
		{mimeType: "audio/ogg", want: ".ogg"},
		{mimeType: "application/pdf", want: ".pdf"},
		{mimeType: "", want: ""},
	}
	for _, tt := range tests {
		if got := extensionForMIME(tt.mimeType); got != tt.want {
			t.Fatalf("extensionForMIME(%q)=%q, want %q", tt.mimeType, got, tt.want)
		}
	}

	if got := extensionForMedia(MediaInfo{MimeType: "image/jpeg", Filename: "photo.jfif"}); got != ".jpg" {
		t.Fatalf("known MIME should override filename extension: %q", got)
	}
	if got := extensionForMedia(MediaInfo{MimeType: "application/x-custom", Filename: "report.PDF"}); got != ".pdf" {
		t.Fatalf("unknown MIME should use filename extension: %q", got)
	}
	if got := safeFilenameExtension("archive.tar.gz"); got != ".gz" {
		t.Fatalf("safeFilenameExtension=%q, want .gz", got)
	}
	if got := safeFilenameExtension("bad.name$"); got != "" {
		t.Fatalf("unsafe filename extension should be rejected: %q", got)
	}
}
