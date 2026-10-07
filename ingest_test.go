package ewap

import (
	"context"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// These tests drive ingest the way production does: a raw event leaves the
// transport, and translate → react → persist → emit must all have happened
// before the caller (here, Emit returning) can look at the store.

func TestIngestPersistsIncomingMessageAndBumpsChat(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	fake.EmitTextMessage(sendChat.String(), sendPeer.String(), "MSG1", "on my way")

	in, _ := waitEvent[IncomingMessage](t, sub, time.Second)
	if in.Message.Body != "on my way" || in.Message.Type != types.MessageText {
		t.Errorf("event = %+v, want the text as published", in.Message)
	}

	row := storedRow(t, c, sendChat, "MSG1")
	if row.Outgoing || row.Sender != sendPeer {
		t.Errorf("row = %+v, want an incoming line from the peer", row)
	}
	if row.Status != types.StatusPending {
		t.Errorf("status = %s, want pending until a receipt arrives", row.Status)
	}

	chat := mustChat(t, c, sendChat)
	if chat.Unread != 1 {
		t.Errorf("unread = %d, want 1", chat.Unread)
	}
	if chat.LastMessage == nil || chat.LastMessage.ID != "MSG1" || chat.LastMessage.Body != "on my way" {
		t.Errorf("last message = %+v, want the line we just ingested", chat.LastMessage)
	}
	if chat.LastInteraction.IsZero() {
		t.Error("chat interaction time was not touched")
	}
}

func TestIngestEditAppendsToTheTrail(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "original")
	fake.EmitEditedTextMessage(sendChat.String(), sendPeer.String(), "MSG1", "edited once")

	upd, _ := waitEvent[MessageUpdated](t, sub, time.Second)
	if upd.Message.Body != "edited once" || upd.Message.EditCount != 1 {
		t.Errorf("event = %+v, want the first edit", upd.Message)
	}

	row := storedRow(t, c, sendChat, "MSG1")
	if row.Body != "edited once" || !row.Edited || row.EditCount != 1 {
		t.Errorf("row = %s/%v/%d, want edited once/edited/1", row.Body, row.Edited, row.EditCount)
	}
	history, err := c.cfg.Store.EditHistory(context.Background(), sendChat, "MSG1")
	if err != nil {
		t.Fatalf("EditHistory: %v", err)
	}
	if len(history) != 1 || history[0].Body != "original" {
		t.Errorf("trail = %+v, want the single pre-edit body", history)
	}
}

func TestTwoIncomingEditsProduceTheFullTrail(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "original")
	for _, body := range []string{"after-edit-1", "after-edit-2"} {
		fake.EmitEditedTextMessage(sendChat.String(), sendPeer.String(), "MSG1", body)
		if upd, _ := waitEvent[MessageUpdated](t, sub, time.Second); upd.Message.Body != body {
			t.Fatalf("published body = %q, want %q", upd.Message.Body, body)
		}
	}

	row := storedRow(t, c, sendChat, "MSG1")
	if row.Body != "after-edit-2" || row.EditCount != 2 || !row.Edited {
		t.Errorf("row = %q/%d/%v, want the newest body with two edits", row.Body, row.EditCount, row.Edited)
	}

	history, err := c.cfg.Store.EditHistory(ctx, sendChat, "MSG1")
	if err != nil {
		t.Fatalf("EditHistory: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history has %d rows, want 2", len(history))
	}
	if history[0].Seq != 1 || history[0].Body != "original" {
		t.Errorf("history[0] = %+v, want seq 1 with the original body", history[0])
	}
	if history[1].Seq != 2 || history[1].Body != "after-edit-1" {
		t.Errorf("history[1] = %+v, want seq 2 with the first edit", history[1])
	}
}

func TestIngestReactionMergesIntoTheStoredRow(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "a fine take")
	fake.EmitReaction(sendChat.String(), sendPeer.String(), "MSG1", "🔥")

	upd, _ := waitEvent[MessageUpdated](t, sub, time.Second)
	if upd.Message.ID != "MSG1" || len(upd.Message.Reactions) != 1 {
		t.Fatalf("event = %+v, want the refreshed row", upd.Message)
	}
	if upd.Message.Reactions[0].Emoji != "🔥" || upd.Message.Reactions[0].Sender != sendPeer {
		t.Errorf("reaction = %+v, want 🔥 from the peer", upd.Message.Reactions[0])
	}
	if upd.Message.Body != "a fine take" {
		// The published record must be the whole row, not the bare change.
		t.Errorf("published body = %q, want the stored text", upd.Message.Body)
	}
	if got := storedRow(t, c, sendChat, "MSG1").Reactions; len(got) != 1 {
		t.Errorf("stored reactions = %+v, want one", got)
	}
}

func TestIngestReactionForUnknownTargetIsDropped(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	fake.EmitReaction(sendChat.String(), sendPeer.String(), "GHOST", "👍")

	// Nothing to merge into: inventing a row would show a phantom message.
	select {
	case ev := <-sub.C:
		t.Fatalf("published %T for a reaction whose target was never stored", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestIngestRevokeSurfacesWithoutTouchingTheRow(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	ingest(t, c, fake, sendChat, sendPeer, "MSG1", "delete me")
	fake.EmitRevoke(sendChat.String(), sendPeer.String(), "MSG1")

	rev, _ := waitEvent[MessageRevoked](t, sub, time.Second)
	if rev.MessageID != "MSG1" || rev.Sender != sendPeer {
		t.Errorf("event = %+v, want MSG1 originally from the peer", rev)
	}
	if got := storedRow(t, c, sendChat, "MSG1").Body; got != "delete me" {
		t.Errorf("body after revoke = %q; the app decides what a deletion means", got)
	}
}

func TestIngestUndecryptableStillReachesTheApp(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	fake.EmitUndecryptable(sendChat.String(), sendPeer.String(), "MSG9")

	in, _ := waitEvent[IncomingMessage](t, sub, time.Second)
	if in.Message.Type != types.MessageUnknown || in.Message.Body == "" {
		t.Errorf("event = %+v, want an unknown message with an explanation", in.Message)
	}
	if storedRow(t, c, sendChat, "MSG9") == nil {
		t.Error("the unreadable message was not stored")
	}
}

func TestIngestPresenceAndTyping(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	fake.EmitTyping(sendChat.String(), sendPeer.String(), true)
	typ, _ := waitEvent[Typing](t, sub, time.Second)
	if !typ.Typing || typ.Sender != sendPeer {
		t.Errorf("typing = %+v, want the peer composing", typ)
	}

	lastSeen := time.Now().UTC().Add(-time.Minute)
	fake.EmitPresence(sendPeer.String(), false, lastSeen)
	pres, _ := waitEvent[PresenceChanged](t, sub, time.Second)
	if pres.Online || pres.User != sendPeer {
		t.Errorf("presence = %+v, want the peer offline", pres)
	}
	if !pres.LastSeen.Equal(lastSeen) {
		t.Errorf("last seen = %s, want %s", pres.LastSeen, lastSeen)
	}
}

func TestIngestUnknownPayloadIsSurfacedNotDropped(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	// A message we cannot describe still has to appear: a silent gap reads
	// as data loss to the person reading the chat.
	fake.EmitUnsupported(sendChat.String(), sendPeer.String(), "MSG8")

	in, _ := waitEvent[IncomingMessage](t, sub, time.Second)
	if in.Message.ID != "MSG8" || in.Message.Type != types.MessageUnknown {
		t.Errorf("event = %+v, want MSG8 as unknown", in.Message)
	}
	if got := storedRow(t, c, sendChat, "MSG8").Type; got != types.MessageUnknown {
		t.Errorf("stored type = %s, want unknown", got)
	}
}
