package ewap

import (
	"testing"
	"time"

	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"google.golang.org/protobuf/proto"

	ewtypes "github.com/ahmedsat/ewap/types"
)

// The tables below pin the canonical translation from a wire shape to the
// exact public record. They are the acceptance test for M4's ingest half: if
// one of these drifts, every app renders something different for the same
// message.

var (
	parseChat  = mustJID("15550001111@s.whatsapp.net")
	parsePeer  = mustJID("15550002222@s.whatsapp.net")
	parseTime  = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	parseGroup = mustJID("120363012345678900@g.us")
)

func mustJID(s string) types.JID {
	jid, err := types.ParseJID(s)
	if err != nil {
		panic(err)
	}
	return jid
}

// msgEvent wraps a protobuf the way whatsmeow hands it over.
func msgEvent(sender types.JID, id string, payload *waE2E.Message, edit bool) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: parseChat, Sender: sender},
			ID:            id,
			Timestamp:     parseTime,
		},
		Message: payload,
		IsEdit:  edit,
	}
}

func TestNormalizeTextMessage(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "MSG1", &waE2E.Message{
		Conversation: proto.String("hello there"),
	}, false))

	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	in, ok := got[0].(IncomingMessage)
	if !ok {
		t.Fatalf("got %T, want IncomingMessage", got[0])
	}
	m := in.Message
	if m.Type != ewtypes.MessageText || m.Body != "hello there" {
		t.Errorf("message = %s/%q, want text/hello there", m.Type, m.Body)
	}
	if m.ID != "MSG1" || m.Chat != parseChat || m.Sender != parsePeer {
		t.Errorf("identity = %s/%s/%s, want MSG1/chat/peer", m.ID, m.Chat, m.Sender)
	}
	if m.Timestamp != parseTime {
		t.Errorf("timestamp = %s, want %s", m.Timestamp, parseTime)
	}
	if m.Outgoing || m.System {
		t.Error("incoming message claims to be outgoing or system")
	}
	if len(m.RawJSON) == 0 {
		t.Error("RawJSON is empty; the web UI reads it for unknown fields")
	}
}

func TestNormalizeExtendedTextCarriesReplyAndMentions(t *testing.T) {
	mentioned := mustJID("15550003333@s.whatsapp.net")
	got := normalizeMessage(msgEvent(parsePeer, "MSG2", &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("agreed @Bob"),
			ContextInfo: &waE2E.ContextInfo{
				StanzaID:      proto.String("MSG0"),
				RemoteJID:     proto.String(parseChat.String()),
				Participant:   proto.String(parsePeer.String()),
				MentionedJID:  []string{mentioned.String(), "not-a-jid"},
				QuotedMessage: &waE2E.Message{Conversation: proto.String("should I?")},
			},
		},
	}, false))

	in, ok := got[0].(IncomingMessage)
	if !ok {
		t.Fatalf("got %T, want IncomingMessage", got[0])
	}
	m := in.Message
	if m.Type != ewtypes.MessageText || m.Body != "agreed @Bob" {
		t.Errorf("message = %s/%q, want text/agreed @Bob", m.Type, m.Body)
	}
	if m.ReplyTo == nil || *m.ReplyTo != "MSG0" {
		t.Errorf("ReplyTo = %v, want MSG0", m.ReplyTo)
	}
	if len(m.Mentions) != 1 || m.Mentions[0] != mentioned {
		// A malformed mention must be skipped, not turn into a zero JID.
		t.Errorf("Mentions = %v, want [%s] only", m.Mentions, mentioned)
	}
}

func TestNormalizeImageMessage(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "IMG1", &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{
			Mimetype:      proto.String("image/jpeg"),
			Caption:       proto.String("the photo"),
			FileLength:    proto.Uint64(4096),
			Width:         proto.Uint32(800),
			Height:        proto.Uint32(600),
			ViewOnce:      proto.Bool(true),
			JPEGThumbnail: []byte{0xff, 0xd8},
		},
	}, false))

	in := got[0].(IncomingMessage)
	m := in.Message
	if m.Type != ewtypes.MessageImage || m.Body != "the photo" {
		t.Errorf("message = %s/%q, want image/the photo", m.Type, m.Body)
	}
	if !m.ViewOnce {
		t.Error("view-once flag lost")
	}
	if m.Media == nil {
		t.Fatal("Media is nil")
	}
	if m.Media.Kind != "image" || m.Media.MimeType != "image/jpeg" || m.Media.Size != 4096 {
		t.Errorf("media = %+v, want image/jpeg/4096", m.Media)
	}
	if m.Media.Width != 800 || m.Media.Height != 600 || len(m.Media.Thumbnail) == 0 {
		t.Errorf("media dims/thumb wrong: %+v", m.Media)
	}
}

func TestNormalizeLocationMessage(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "LOC1", &waE2E.Message{
		LocationMessage: &waE2E.LocationMessage{
			DegreesLatitude:  proto.Float64(51.5),
			DegreesLongitude: proto.Float64(-0.12),
			Name:             proto.String("Buckingham Palace"),
		},
	}, false))

	m := got[0].(IncomingMessage).Message
	if m.Type != ewtypes.MessageLocation || m.Body != "Buckingham Palace" {
		t.Errorf("message = %s/%q, want location/Buckingham Palace", m.Type, m.Body)
	}
	if m.Location == nil || m.Location.Lat != 51.5 || m.Location.Lon != -0.12 {
		t.Errorf("location = %+v, want (51.5, -0.12)", m.Location)
	}
}

func TestNormalizeEditIsMessageUpdated(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "MSG1", &waE2E.Message{
		Conversation: proto.String("new wording"),
	}, true))

	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	upd, ok := got[0].(MessageUpdated)
	if !ok {
		t.Fatalf("got %T, want MessageUpdated", got[0])
	}
	if upd.Message.Body != "new wording" || upd.Message.ID != "MSG1" {
		t.Errorf("update = %+v, want body 'new wording' for MSG1", upd.Message)
	}
}

func TestNormalizeReactionTargetsTheOriginal(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "REACT-MSG1", &waE2E.Message{
		ReactionMessage: &waE2E.ReactionMessage{
			Key: &waCommon.MessageKey{
				FromMe:    proto.Bool(false),
				ID:        proto.String("MSG1"),
				RemoteJID: proto.String(parseChat.String()),
			},
			Text: proto.String("👍"),
		},
	}, false))

	upd, ok := got[0].(MessageUpdated)
	if !ok {
		t.Fatalf("got %T, want MessageUpdated", got[0])
	}
	if upd.Message.ID != "MSG1" {
		t.Errorf("update targets %q, want MSG1", upd.Message.ID)
	}
	if len(upd.Message.Reactions) != 1 {
		t.Fatalf("reactions = %v, want one", upd.Message.Reactions)
	}
	r := upd.Message.Reactions[0]
	if r.Emoji != "👍" || r.Sender != parsePeer {
		t.Errorf("reaction = %+v, want 👍 from peer", r)
	}
	if upd.Message.Type != ewtypes.MessageUnknown || upd.Message.Body != "" {
		// persist() needs these empty to tell a reaction from an edit.
		t.Errorf("reaction update has content (%s/%q), it must not", upd.Message.Type, upd.Message.Body)
	}
}

func TestNormalizeRevoke(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "REVOKE-MSG1", &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key: &waCommon.MessageKey{
				FromMe:    proto.Bool(false),
				ID:        proto.String("MSG1"),
				RemoteJID: proto.String(parseChat.String()),
			},
		},
	}, false))

	rev, ok := got[0].(MessageRevoked)
	if !ok {
		t.Fatalf("got %T, want MessageRevoked", got[0])
	}
	if rev.Chat != parseChat || rev.MessageID != "MSG1" {
		t.Errorf("revocation = %+v, want chat/MSG1", rev)
	}
	if rev.Sender != parsePeer {
		t.Errorf("sender = %s, want the original sender %s", rev.Sender, parsePeer)
	}
}

func TestNormalizeProtocolMessageIsSystem(t *testing.T) {
	got := normalizeMessage(msgEvent(parsePeer, "SYS1", &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		},
	}, false))

	in, ok := got[0].(IncomingMessage)
	if !ok {
		t.Fatalf("got %T, want IncomingMessage", got[0])
	}
	if !in.Message.System || in.Message.Type != ewtypes.MessageSystem {
		t.Errorf("message = %+v, want a system line", in.Message)
	}
	if in.Message.Body != "edit" {
		t.Errorf("body = %q, want the rendered protocol label", in.Message.Body)
	}
}

func TestNormalizeIgnoresEncryptionPlumbing(t *testing.T) {
	if evs := normalizeMessage(msgEvent(parsePeer, "SKD1", &waE2E.Message{
		SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
			GroupID: proto.String("120363012345678900@g.us"),
		},
	}, false)); len(evs) != 0 {
		t.Errorf("got %d events, want none", len(evs))
	}
	if evs := normalizeMessage(nil); len(evs) != 0 {
		t.Errorf("nil event produced %d events, want none", len(evs))
	}
}
