package engine

import (
	"testing"

	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
)

func jid(user string) waTypes.JID {
	return waTypes.NewJID(user, waTypes.DefaultUserServer)
}

func id(s string) waTypes.MessageID {
	return waTypes.MessageID(s)
}

func TestBuildTextMessagePlain(t *testing.T) {
	msg := buildTextMessage("hello", nil, nil)
	if msg.GetConversation() != "hello" {
		t.Fatalf("conversation = %q", msg.GetConversation())
	}
	if msg.GetExtendedTextMessage() != nil {
		t.Fatal("plain text should use Conversation, not ExtendedTextMessage")
	}
}

func TestBuildTextMessageReply(t *testing.T) {
	quote := &MessageRef{Chat: jid("201111111111"), Sender: jid("202222222222"), ID: id("ORIGINAL")}
	msg := buildTextMessage("v2", quote, nil)
	ext := msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "v2" {
		t.Fatalf("extended text = %+v", ext)
	}
	ctx := ext.GetContextInfo()
	if ctx == nil {
		t.Fatal("context info missing")
	}
	if ctx.GetStanzaID() != "ORIGINAL" {
		t.Fatalf("stanza ID = %q", ctx.GetStanzaID())
	}
	if ctx.GetParticipant() != "202222222222@s.whatsapp.net" {
		t.Fatalf("participant = %q", ctx.GetParticipant())
	}
}

func TestBuildTextMessageMentions(t *testing.T) {
	msg := buildTextMessage("hi @all", nil, []waTypes.JID{jid("201111111111"), jid("202222222222")})
	ext := msg.GetExtendedTextMessage()
	if ext == nil {
		t.Fatal("mentions should use ExtendedTextMessage")
	}
	ctx := ext.GetContextInfo()
	if len(ctx.GetMentionedJID()) != 2 {
		t.Fatalf("mentioned = %v", ctx.GetMentionedJID())
	}
}

func TestBuildEditMessage(t *testing.T) {
	msg := buildEditMessage(jid("201111111111"), id("MSG-1"), "edited")
	protoMsg := msg.GetProtocolMessage()
	if protoMsg == nil {
		t.Fatal("expected protocol message")
	}
	if protoMsg.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT {
		t.Fatalf("type = %v", protoMsg.GetType())
	}
	if protoMsg.GetKey().GetID() != "MSG-1" {
		t.Fatalf("key id = %q", protoMsg.GetKey().GetID())
	}
	if protoMsg.GetKey().GetRemoteJID() != "201111111111@s.whatsapp.net" {
		t.Fatalf("key remote = %q", protoMsg.GetKey().GetRemoteJID())
	}
	if protoMsg.GetEditedMessage().GetExtendedTextMessage().GetText() != "edited" {
		t.Fatalf("edited text = %q", protoMsg.GetEditedMessage().GetExtendedTextMessage().GetText())
	}
}

func TestBuildRevokeMessage(t *testing.T) {
	msg := buildRevokeMessage(jid("201111111111"), id("MSG-1"))
	protoMsg := msg.GetProtocolMessage()
	if protoMsg == nil {
		t.Fatal("expected protocol message")
	}
	if protoMsg.GetType() != waE2E.ProtocolMessage_REVOKE {
		t.Fatalf("type = %v", protoMsg.GetType())
	}
	if protoMsg.GetKey().GetID() != "MSG-1" {
		t.Fatalf("key id = %q", protoMsg.GetKey().GetID())
	}
}
