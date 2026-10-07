package ewap

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// storedRow re-reads a message, failing the test when it is missing.
func storedRow(t *testing.T, c *Client, chat types.JID, id types.MessageID) *types.Message {
	t.Helper()
	row, err := c.cfg.Store.GetMessage(context.Background(), chat, id)
	if err != nil {
		t.Fatalf("GetMessage(%s): %v", id, err)
	}
	if row == nil {
		t.Fatalf("message %s is not in the store", id)
	}
	return row
}

func TestMarkReadAcknowledgesAndClearsUnread(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "ping")

	if got := mustChat(t, c, sendChat).Unread; got != 1 {
		t.Fatalf("unread after ingest = %d, want 1", got)
	}
	if err := c.MarkRead(ctx, sendChat, "MSG1"); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}

	if len(fake.ReadReceipts) != 1 || len(fake.ReadReceipts[0]) != 1 || fake.ReadReceipts[0][0] != "MSG1" {
		t.Errorf("receipts = %v, want one read for MSG1", fake.ReadReceipts)
	}
	if got := storedRow(t, c, sendChat, "MSG1").Status; got != types.StatusRead {
		t.Errorf("status = %s, want read", got)
	}
	if got := mustChat(t, c, sendChat).Unread; got != 0 {
		t.Errorf("unread after MarkRead = %d, want 0", got)
	}
}

func TestMarkReadWithNoIDsUsesTheNewestMessage(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "first")
	ingest(t, c, fake, sendChat, sendPeer, "MSG2", "second")

	if err := c.MarkRead(ctx, sendChat); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if len(fake.ReadReceipts) != 1 || len(fake.ReadReceipts[0]) != 1 || fake.ReadReceipts[0][0] != "MSG2" {
		t.Errorf("receipts = %v, want one read for the newest message MSG2", fake.ReadReceipts)
	}
}

func TestMarkReadOnEmptyChatIsANoop(t *testing.T) {
	c, fake := connectedFakeClient(t)
	if err := c.MarkRead(context.Background(), sendChat); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if len(fake.ReadReceipts) != 0 {
		t.Errorf("sent a receipt for a chat with no messages: %v", fake.ReadReceipts)
	}
}

func TestSendReactionVotesAndPublishes(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	sub := c.Subscribe()
	defer sub.Close()
	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "nice one")

	if err := c.SendReaction(ctx, sendChat, "MSG1", "👍"); err != nil {
		t.Fatalf("SendReaction: %v", err)
	}

	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	if got := sent[0].Msg.GetReactionMessage().GetText(); got != "👍" {
		t.Errorf("reaction = %q, want 👍", got)
	}
	if key := sent[0].Msg.GetReactionMessage().GetKey(); key.GetID() != "MSG1" || key.GetParticipant() != sendPeer.String() {
		t.Errorf("reaction key = %v, want MSG1 from the original author", key)
	}

	row := storedRow(t, c, sendChat, "MSG1")
	if len(row.Reactions) != 1 || row.Reactions[0].Emoji != "👍" || row.Reactions[0].Sender != ownSender {
		t.Errorf("stored reactions = %+v, want our 👍 vote", row.Reactions)
	}
	upd, _ := waitEvent[MessageUpdated](t, sub, time.Second)
	if upd.Message.ID != "MSG1" || len(upd.Message.Reactions) != 1 {
		t.Errorf("published update = %+v, want the refreshed row for MSG1", upd.Message)
	}

	// An empty emoji withdraws the vote; the row must end up clean again.
	if err := c.SendReaction(ctx, sendChat, "MSG1", ""); err != nil {
		t.Fatalf("SendReaction(withdraw): %v", err)
	}
	if got := storedRow(t, c, sendChat, "MSG1").Reactions; len(got) != 0 {
		t.Errorf("reactions after withdraw = %+v, want none", got)
	}
}

func TestRevokeMessagePublishesTheDeletion(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	sub := c.Subscribe()
	defer sub.Close()
	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "oops")

	if err := c.RevokeMessage(ctx, sendChat, "MSG1"); err != nil {
		t.Fatalf("RevokeMessage: %v", err)
	}
	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	pm := sent[0].Msg.GetProtocolMessage()
	if pm == nil || pm.GetType() != 0 /* REVOKE is the enum's zero value */ {
		t.Errorf("payload = %v, want a revocation", pm)
	}
	if pm.GetKey().GetID() != "MSG1" {
		t.Errorf("revoked id = %q, want MSG1", pm.GetKey().GetID())
	}

	rev, _ := waitEvent[MessageRevoked](t, sub, time.Second)
	if rev.Chat != sendChat || rev.MessageID != "MSG1" || rev.Sender != sendPeer {
		t.Errorf("event = %+v, want chat/MSG1/sent-by-peer", rev)
	}
}

func TestEditTextUpdatesBodyAndKeepsTheTrail(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	// Make an outgoing message to edit: only our own messages can be edited.
	id, err := c.SendText(ctx, sendChat, "first wording")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	sentAt := storedRow(t, c, sendChat, id).Timestamp

	if err := c.EditText(ctx, sendChat, id, "second wording"); err != nil {
		t.Fatalf("EditText: %v", err)
	}
	if err := c.EditText(ctx, sendChat, id, "third wording"); err != nil {
		t.Fatalf("EditText: %v", err)
	}

	row := storedRow(t, c, sendChat, id)
	if row.Body != "third wording" || !row.Edited || row.EditCount != 2 {
		t.Errorf("row = %s/%v/%d, want third wording/edited/2", row.Body, row.Edited, row.EditCount)
	}
	if !row.Timestamp.Equal(sentAt) {
		t.Errorf("timestamp moved from %s to %s; an edit must not rewrite send time", sentAt, row.Timestamp)
	}

	history, err := c.cfg.Store.EditHistory(ctx, sendChat, id)
	if err != nil {
		t.Fatalf("EditHistory: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history has %d rows, want 2 (original and first edit)", len(history))
	}
	if history[0].Body != "first wording" || history[1].Body != "second wording" {
		t.Errorf("trail = %q, %q; want oldest → newest", history[0].Body, history[1].Body)
	}

	// The edit itself must have gone on the wire too.
	sent := fake.SentMessages()
	last := sent[len(sent)-1].Msg.GetEditedMessage().GetMessage().GetProtocolMessage()
	if last == nil || last.GetEditedMessage().GetConversation() != "third wording" {
		t.Errorf("last payload = %v, want an edit carrying the new body", last)
	}
}

func TestIncomingReceiptMovesStatusAlongTheTicks(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	id, err := c.SendText(ctx, sendChat, "did you see this?")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}

	fake.EmitDeliveryReceipt(sendChat.String(), sendPeer.String(), string(id))
	if got := storedRow(t, c, sendChat, id).Status; got != types.StatusDelivered {
		t.Errorf("after delivery receipt: status = %s, want delivered", got)
	}

	fake.EmitReadReceipt(sendChat.String(), sendPeer.String(), string(id))
	if got := storedRow(t, c, sendChat, id).Status; got != types.StatusRead {
		t.Errorf("after read receipt: status = %s, want read", got)
	}
}

func TestReceiptForUnknownMessageIsHarmless(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	// No ingest: the client has never seen this id. The event must still
	// surface, and the store must not fail on it.
	fake.EmitDeliveryReceipt(sendChat.String(), sendPeer.String(), "never-stored")

	ev, _ := waitEvent[Receipt](t, sub, time.Second)
	if len(ev.MessageIDs) != 1 || ev.MessageIDs[0] != "never-stored" || ev.Status != types.StatusDelivered {
		t.Errorf("event = %+v, want the unknown id as delivered", ev)
	}
	if len(fake.ReadReceipts) != 0 {
		t.Errorf("unexpected outgoing receipt: %v", fake.ReadReceipts)
	}
}

func TestOutgoingOperationsRequireALiveTransport(t *testing.T) {
	c, _ := newFakeClient(t) // never started
	ctx := context.Background()

	if err := c.MarkRead(ctx, sendChat, "MSG1"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("MarkRead: err = %v, want ErrNotConnected", err)
	}
	if err := c.SendReaction(ctx, sendChat, "MSG1", "👍"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("SendReaction: err = %v, want ErrNotConnected", err)
	}
	if err := c.RevokeMessage(ctx, sendChat, "MSG1"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("RevokeMessage: err = %v, want ErrNotConnected", err)
	}
	if err := c.EditText(ctx, sendChat, "MSG1", "x"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("EditText: err = %v, want ErrNotConnected", err)
	}
}

// mustChat reads a chat row, failing when it does not exist.
func mustChat(t *testing.T, c *Client, chat types.JID) *types.Chat {
	t.Helper()
	row, err := c.cfg.Store.GetChat(context.Background(), chat)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if row == nil {
		t.Fatal("chat row is missing")
	}
	return row
}
