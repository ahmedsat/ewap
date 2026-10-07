package ewap

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// connectedFakeClient pairs a client against the fake transport and returns
// once the lifecycle reports StateConnected, which is the state every send
// and receipt test below assumes.
func connectedFakeClient(t *testing.T) (*Client, *whatstest.Fake) {
	t.Helper()
	c, fake := newFakeClient(t)
	seedSession(t, c)

	// Start blocks until Connected, so it has to run off the test goroutine.
	errCh := make(chan error, 1)
	go func() { errCh <- c.Start(context.Background()) }()
	wantState(t, c, types.StateConnecting, 2*time.Second)
	fake.EmitConnected()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after Connected")
	}
	wantState(t, c, types.StateConnected, time.Second)
	return c, fake
}

// waitEvent reads from a subscription until an event of the wanted type
// shows up or the timeout passes. Events the subscriber does not care about
// are skipped rather than treated as failures — the bus is shared.
func waitEvent[T Event](t *testing.T, s *Subscription, timeout time.Duration) (T, bool) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-s.C:
			if !ok {
				var zero T
				return zero, false
			}
			if v, ok := ev.(T); ok {
				return v, true
			}
		case <-deadline:
			var zero T
			t.Fatalf("no %T arrived within %s", zero, timeout)
			return zero, false
		}
	}
}

// ingest delivers one incoming text message through the fake transport and
// waits until the pipeline has translated, persisted and published it. It
// returns the message id and the stored row.
func ingest(t *testing.T, c *Client, fake *whatstest.Fake, chat, sender types.JID, id, text string) types.Message {
	t.Helper()
	sub := c.Subscribe()
	defer sub.Close()
	fake.EmitTextMessage(chat.String(), sender.String(), id, text)
	in, ok := waitEvent[IncomingMessage](t, sub, time.Second)
	if !ok {
		t.Fatalf("%s never arrived", id)
	}
	stored, err := c.cfg.Store.GetMessage(context.Background(), chat, types.MessageID(id))
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil {
		t.Fatalf("%s was published but not stored", id)
	}
	return in.Message
}

// mustJID parses a full JID once for the package's fixtures; a bad fixture
// is a compile-time-ish mistake and panicking there keeps every test short.
func mustJID(s string) types.JID {
	jid, err := types.ParseJID(s)
	if err != nil {
		panic(err)
	}
	return jid
}

var (
	sendChat = mustJID("15550009999@s.whatsapp.net")
	sendPeer = mustJID("15550008888@s.whatsapp.net")
	// ownSender mirrors the identity seedSession installs.
	ownSender = mustJID("1234567890@s.whatsapp.net")
)

func TestSendTextBuildsConversationAndStoresRow(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	id, err := c.SendText(ctx, sendChat, "hello there")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}

	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	if sent[0].Chat != sendChat {
		t.Errorf("chat = %s, want %s", sent[0].Chat, sendChat)
	}
	if got := sent[0].Msg.GetConversation(); got != "hello there" {
		t.Errorf("payload = %q, want plain conversation text", got)
	}
	if sent[0].Msg.GetExtendedTextMessage() != nil {
		t.Error("a plain send must not travel as extended text")
	}

	row, err := c.cfg.Store.GetMessage(ctx, sendChat, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if row == nil {
		t.Fatal("the message we just sent is not in the store")
	}
	if !row.Outgoing || row.Body != "hello there" || row.Status != types.StatusSent {
		t.Errorf("row = %+v, want outgoing/sent/hello there", row)
	}
	if len(row.RawJSON) == 0 {
		t.Error("RawJSON is empty for a message we recorded ourselves")
	}
	if row.Sender != ownSender {
		t.Errorf("sender = %s, want our own JID %s", row.Sender, ownSender)
	}

	chat, err := c.cfg.Store.GetChat(ctx, sendChat)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if chat == nil || chat.LastMessage == nil || chat.LastMessage.ID != id {
		t.Errorf("chat was not touched by the send: %+v", chat)
	}
}

func TestSendReplyAndMentionsBuildContextInfo(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	// The quoted message has to exist for the reply preview to be filled in.
	ingest(t, c, fake, sendChat, sendPeer, "ORIG", "original question")
	mentioned := mustJID("15550007777@s.whatsapp.net")

	original := types.MessageID("ORIG")
	_, err := c.Send(ctx, sendChat, types.OutgoingMessage{Text: "answering @Bob"}, types.ReplyingTo(original), types.WithMentions(mentioned, sendChat))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	// Only the reply reaches the wire: ingesting the original sends nothing.
	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	ext := sent[0].Msg.GetExtendedTextMessage()
	if ext == nil {
		t.Fatal("a reply must travel as extended text")
	}
	ci := ext.GetContextInfo()
	if ci.GetStanzaID() != "ORIG" {
		t.Errorf("StanzaID = %q, want ORIG", ci.GetStanzaID())
	}
	if ci.GetParticipant() != sendPeer.String() {
		t.Errorf("Participant = %q, want the original sender", ci.GetParticipant())
	}
	if ci.GetQuotedMessage().GetConversation() != "original question" {
		t.Errorf("quoted = %q, want the stored body", ci.GetQuotedMessage().GetConversation())
	}
	// The recipient's own JID is dropped: delivery already pings them.
	if len(ci.GetMentionedJID()) != 1 || ci.GetMentionedJID()[0] != mentioned.String() {
		t.Errorf("mentions = %v, want [%s]", ci.GetMentionedJID(), mentioned)
	}
}

func TestSendLocationBuildsLocationMessage(t *testing.T) {
	c, fake := connectedFakeClient(t)

	_, err := c.Send(context.Background(), sendChat, types.OutgoingMessage{
		Location: &types.Location{Lat: 51.5, Lon: -0.12, Name: "Palace"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	lm := sent[0].Msg.GetLocationMessage()
	if lm == nil {
		t.Fatal("the location did not travel as a location message")
	}
	if lm.GetDegreesLatitude() != 51.5 || lm.GetDegreesLongitude() != -0.12 || lm.GetName() != "Palace" {
		t.Errorf("location = (%v, %v, %q)", lm.GetDegreesLatitude(), lm.GetDegreesLongitude(), lm.GetName())
	}
}

func TestSendAppliesDisappearingTimer(t *testing.T) {
	c, fake := connectedFakeClient(t)

	_, err := c.SendText(context.Background(), sendChat, "vanish", types.WithDisappearingTimer(24*time.Hour))
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if len(fake.DisappearingTimers) != 1 || fake.DisappearingTimers[0] != 24*time.Hour {
		t.Errorf("timers = %v, want one 24h setting", fake.DisappearingTimers)
	}
}

func TestSendRejectsWhatItCannotHonour(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	t.Run("attachments", func(t *testing.T) {
		_, err := c.Send(ctx, sendChat, types.OutgoingMessage{
			Text:        "with file",
			Attachments: []*types.MediaSource{{}},
		})
		if !errors.Is(err, ErrMediaUpload) {
			t.Errorf("err = %v, want ErrMediaUpload", err)
		}
	})
	t.Run("mention everyone outside a group", func(t *testing.T) {
		// Expansion needs a roster, and a 1:1 chat has none: the option has
		// to fail rather than send a message that mentions nobody.
		_, err := c.Send(ctx, sendChat, types.OutgoingMessage{Text: "hi all"}, types.MentionEveryone())
		if !errors.Is(err, ErrInvalidJID) {
			t.Errorf("err = %v, want ErrInvalidJID", err)
		}
	})
	t.Run("empty message", func(t *testing.T) {
		if _, err := c.Send(ctx, sendChat, types.OutgoingMessage{}); !errors.Is(err, errNothingToSend) {
			t.Errorf("err = %v, want errNothingToSend", err)
		}
	})
	if n := len(fake.SentMessages()); n != 0 {
		t.Errorf("%d messages went out that should not have", n)
	}
}

func TestSendRequiresALiveTransport(t *testing.T) {
	c, _ := newFakeClient(t) // never started: no transport at all

	if _, err := c.SendText(context.Background(), sendChat, "hi"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("err = %v, want ErrNotConnected", err)
	}
}

func TestSendPropagatesTransportFailure(t *testing.T) {
	c, fake := connectedFakeClient(t)
	fake.SendErr = errors.New("boom")

	if _, err := c.SendText(context.Background(), sendChat, "hi"); !errors.Is(err, fake.SendErr) {
		t.Errorf("err = %v, want the transport error wrapped", err)
	}
	rows, err := c.cfg.Store.ListMessages(context.Background(), sendChat, store.PageOptions{Limit: 50})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("a failed send still stored %d messages", len(rows))
	}
}
