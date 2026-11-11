package engine

import (
	"testing"
	"time"

	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	ewapTypes "github.com/ahmedsat/ewap/types"
)

func textEvent(body string) *events.Message {
	chat := waTypes.NewJID("201111111111", waTypes.DefaultUserServer)
	sender := waTypes.NewJID("202222222222", waTypes.DefaultUserServer)
	return &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{Chat: chat, Sender: sender},
			ID:            "MSG-1",
			Timestamp:     time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC),
		},
		Message:    &waE2E.Message{Conversation: proto.String(body)},
		RawMessage: &waE2E.Message{Conversation: proto.String(body)},
	}
}

func TestParseMessageText(t *testing.T) {
	ev := textEvent("hello")
	got := parseMessage(ev)
	if got == nil {
		t.Fatal("parseMessage returned nil")
	}
	if got.Edit {
		t.Fatal("plain message marked as edit")
	}
	msg := got.Message
	if msg.ID != "MSG-1" {
		t.Fatalf("ID = %q", msg.ID)
	}
	if msg.Chat != ev.Info.Chat || msg.Sender != ev.Info.Sender {
		t.Fatalf("chat/sender = %v/%v", msg.Chat, msg.Sender)
	}
	if msg.Type != ewapTypes.MessageText || msg.Body != "hello" {
		t.Fatalf("type/body = %v/%q", msg.Type, msg.Body)
	}
	if msg.Outgoing {
		t.Fatal("incoming message marked outgoing")
	}
	if msg.Status != ewapTypes.StatusSent {
		t.Fatalf("status = %v", msg.Status)
	}
	if !msg.Timestamp.Equal(ev.Info.Timestamp) {
		t.Fatalf("timestamp = %v", msg.Timestamp)
	}
	if len(msg.RawJSON) == 0 || string(msg.RawJSON) == "{}" {
		t.Fatalf("raw JSON was not captured: %s", msg.RawJSON)
	}
}

func TestParseMessageEdit(t *testing.T) {
	ev := textEvent("unused")
	ev.Message = &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Key:           &waCommon.MessageKey{ID: proto.String("ORIGINAL")},
			Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			EditedMessage: &waE2E.Message{Conversation: proto.String("new text")},
		},
	}
	ev.RawMessage = ev.Message

	got := parseMessage(ev)
	if got == nil {
		t.Fatal("parseMessage returned nil")
	}
	if !got.Edit {
		t.Fatal("edit not detected")
	}
	if got.Message.ID != "ORIGINAL" {
		t.Fatalf("target ID = %q, want ORIGINAL", got.Message.ID)
	}
	if got.Message.Body != "new text" {
		t.Fatalf("body = %q", got.Message.Body)
	}
	if got.Message.Type != ewapTypes.MessageText {
		t.Fatalf("type = %v", got.Message.Type)
	}
}

func TestParseMessageIgnoresProtocolTraffic(t *testing.T) {
	ev := textEvent("unused")
	ev.Message = &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Key:  &waCommon.MessageKey{ID: proto.String("ORIGINAL")},
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		},
	}
	ev.RawMessage = ev.Message
	if got := parseMessage(ev); got != nil {
		t.Fatalf("protocol message produced %+v", got)
	}
}

func TestTranslateUndecryptableMessage(t *testing.T) {
	info := waTypes.MessageInfo{
		MessageSource: waTypes.MessageSource{
			Chat:   waTypes.NewJID("201111111111", waTypes.DefaultUserServer),
			Sender: waTypes.NewJID("202222222222", waTypes.DefaultUserServer),
		},
		ID:        "LOST",
		Timestamp: time.Now(),
	}
	got, ok := translate(&events.UndecryptableMessage{Info: info, IsUnavailable: true}).(UndecryptableMessage)
	if !ok {
		t.Fatalf("translate returned %T", translate(&events.UndecryptableMessage{Info: info}))
	}
	if got.ID != "LOST" || got.Chat != info.Chat || !got.IsUnavailable {
		t.Fatalf("translated = %+v", got)
	}
}
