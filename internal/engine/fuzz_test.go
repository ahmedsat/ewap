package engine

import (
	"encoding/json"
	"testing"
	"time"

	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// fuzzEvent wraps fuzz-derived content in a minimal well-formed event.
func fuzzEvent(content *waE2E.Message) *events.Message {
	return &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:   waTypes.NewJID("201234567890", waTypes.DefaultUserServer),
				Sender: waTypes.NewJID("202222222200", waTypes.DefaultUserServer),
			},
			ID:        "FUZZ-1",
			Timestamp: time.Unix(1_700_000_000, 0),
		},
		Message: content,
	}
}

// FuzzMessageParser feeds arbitrary bytes to the protobuf decoder and then to
// NewMessageEvent. Neither may panic, whatever the payload contains.
func FuzzMessageParser(f *testing.F) {
	mustMarshal := func(m *waE2E.Message) []byte {
		data, err := proto.Marshal(m)
		if err != nil {
			f.Fatalf("marshal seed: %v", err)
		}
		return data
	}
	f.Add(mustMarshal(&waE2E.Message{Conversation: proto.String("hello")}))
	f.Add(mustMarshal(&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String("rich text"),
		ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("REF-1"), MentionedJID: []string{"201234567890@s.whatsapp.net"}},
	}}))
	f.Add(mustMarshal(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption: proto.String("caption"), Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(0),
	}}))
	f.Add(mustMarshal(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption: proto.String("big"), Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(^uint64(0)),
	}}))
	f.Add(mustMarshal(&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{ID: proto.String("TARGET")},
		EditedMessage: &waE2E.Message{Conversation: proto.String("new body")},
	}}))
	f.Add([]byte{})
	f.Add([]byte{0x00})
	f.Add([]byte{0xff, 0xde, 0xad, 0xbe, 0xef})
	f.Fuzz(func(t *testing.T, data []byte) {
		content := &waE2E.Message{}
		if err := proto.Unmarshal(data, content); err != nil {
			return
		}
		out := NewMessageEvent(fuzzEvent(content))
		if out == nil {
			return
		}
		if len(out.Message.RawJSON) > 0 && !json.Valid(out.Message.RawJSON) {
			t.Fatalf("RawJSON is not valid JSON for payload %x", data)
		}
		if out.Message.ID == "" {
			t.Fatalf("message event without an ID from payload %x", data)
		}
		if out.Message.Media != nil && out.Message.Media.Size < 0 {
			t.Fatalf("negative media size %d from payload %x", out.Message.Media.Size, data)
		}
	})
}

// FuzzMediaMessage feeds arbitrary bytes to the media branch of the message
// translator. Sizes and dimensions derived from the payload must stay sane.
func FuzzMediaMessage(f *testing.F) {
	mustMarshal := func(m *waE2E.Message) []byte {
		data, err := proto.Marshal(m)
		if err != nil {
			f.Fatalf("marshal seed: %v", err)
		}
		return data
	}
	f.Add(mustMarshal(&waE2E.Message{VideoMessage: &waE2E.VideoMessage{
		Caption: proto.String("clip"), Mimetype: proto.String("video/mp4"), Seconds: proto.Uint32(^uint32(0)),
	}}))
	f.Add(mustMarshal(&waE2E.Message{AudioMessage: &waE2E.AudioMessage{
		Mimetype: proto.String("audio/ogg"), Seconds: proto.Uint32(60),
	}}))
	f.Add(mustMarshal(&waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
		FileName: proto.String("report.pdf"), Mimetype: proto.String("application/pdf"), FileLength: proto.Uint64(1 << 40),
	}}))
	f.Add(mustMarshal(&waE2E.Message{StickerMessage: &waE2E.StickerMessage{
		Mimetype: proto.String("image/webp"), Width: proto.Uint32(512), Height: proto.Uint32(512),
	}}))
	f.Fuzz(func(t *testing.T, data []byte) {
		content := &waE2E.Message{}
		if err := proto.Unmarshal(data, content); err != nil {
			return
		}
		out := NewMessageEvent(fuzzEvent(content))
		if out == nil || out.Message.Media == nil {
			return
		}
		m := out.Message.Media
		if m.Size < 0 {
			t.Fatalf("negative media size %d from payload %x", m.Size, data)
		}
		if m.Width < 0 || m.Height < 0 {
			t.Fatalf("negative media dimensions %dx%d from payload %x", m.Width, m.Height, data)
		}
	})
}
