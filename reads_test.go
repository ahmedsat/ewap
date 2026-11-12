package ewap

import (
	"context"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/engine"
	"github.com/ahmedsat/ewap/types"
	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waWeb "go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestChatsOrderedByRecency(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	chatA := testChat()
	chatB := waTypes.NewJID("202222222200", waTypes.DefaultUserServer)
	chatC := waTypes.NewJID("12345678901234", waTypes.GroupServer)

	events := []struct {
		id   string
		body string
		chat types.JID
		ts   time.Time
	}{
		{"A-1", "older", chatA, time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)},
		{"B-1", "newest", chatB, time.Date(2026, 11, 11, 11, 0, 0, 0, time.UTC)},
		{"C-1", "middle", chatC, time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)},
	}
	for _, ev := range events {
		conn.Emit(&engine.MessageEvent{
			Message: types.Message{
				ID:        types.MessageID(ev.id),
				Chat:      ev.chat,
				Sender:    testSender(1),
				Timestamp: ev.ts,
				Type:      types.MessageText,
				Body:      ev.body,
				Status:    types.StatusSent,
			},
		})
		waitEvent(t, sub, func(e Event) bool {
			im, ok := e.(IncomingMessage)
			return ok && im.Message.ID == ev.id
		})
	}

	chats, err := acc.Chats(ctx, types.ListOptions{})
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	if len(chats) != 3 {
		t.Fatalf("Chats returned %d chats, want 3", len(chats))
	}
	if chats[0].JID != chatB {
		t.Fatalf("chats[0].JID = %v, want chat B (newest)", chats[0].JID)
	}
	if chats[1].JID != chatC {
		t.Fatalf("chats[1].JID = %v, want chat C (middle)", chats[1].JID)
	}
	if chats[2].JID != chatA {
		t.Fatalf("chats[2].JID = %v, want chat A (oldest)", chats[2].JID)
	}
	if chats[0].LastMessage == nil || chats[0].LastMessage.ID != "B-1" {
		t.Fatalf("chats[0].LastMessage = %v, want B-1", chats[0].LastMessage)
	}
}

func TestAccountMessagesPaging(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	chat := testChat()
	for i, id := range []string{"P-3", "P-2", "P-1"} {
		ts := time.Date(2026, 11, 11, 9, 0, i, 0, time.UTC)
		conn.Emit(&engine.MessageEvent{
			Message: types.Message{
				ID:        types.MessageID(id),
				Chat:      chat,
				Sender:    testSender(1),
				Timestamp: ts,
				Type:      types.MessageText,
				Body:      "body",
				Status:    types.StatusSent,
			},
		})
		waitEvent(t, sub, func(e Event) bool {
			im, ok := e.(IncomingMessage)
			return ok && im.Message.ID == id
		})
	}

	first, err := acc.Messages(ctx, chat, types.Page{Limit: 2})
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("first page returned %d messages, want 2", len(first))
	}
	if first[0].ID != "P-1" || first[1].ID != "P-2" {
		t.Fatalf("first page IDs = [%s %s], want [P-1 P-2]", first[0].ID, first[1].ID)
	}

	before := first[1].ID
	second, err := acc.Messages(ctx, chat, types.Page{Limit: 2, Before: &before})
	if err != nil {
		t.Fatalf("Messages page 2: %v", err)
	}
	if len(second) != 1 || second[0].ID != "P-3" {
		t.Fatalf("second page IDs = %v, want [P-3]", second)
	}
}

func TestOfflineReadsWorkWithoutConnection(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	acc := seedPaired(t, app, "201111111111", "work")

	chat, err := types.ParseJID("201111111111@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}
	if err := app.Store().PutMessage(ctx, acc.JID().String(), types.Message{
		Chat: chat, ID: "OFF-1", Sender: waTypes.NewJID("202222222200", waTypes.DefaultUserServer),
		Timestamp: time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC), Type: types.MessageText, Body: "offline",
		Status: types.StatusSent,
	}); err != nil {
		t.Fatalf("PutMessage: %v", err)
	}
	if err := app.Store().UpsertChatFromMessage(ctx, acc.JID().String(), types.Message{
		Chat: chat, ID: "OFF-1", Timestamp: time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC), Type: types.MessageText, Body: "offline",
	}); err != nil {
		t.Fatalf("UpsertChatFromMessage: %v", err)
	}

	chats, err := acc.Chats(ctx, types.ListOptions{})
	if err != nil {
		t.Fatalf("Chats without connection: %v", err)
	}
	if len(chats) != 1 {
		t.Fatalf("Chats without connection returned %d chats, want 1", len(chats))
	}
	if chats[0].LastMessage == nil || chats[0].LastMessage.Body != "offline" {
		t.Fatalf("chats[0].LastMessage = %v, want offline", chats[0].LastMessage)
	}

	msgs, err := acc.Messages(ctx, chat, types.Page{})
	if err != nil {
		t.Fatalf("Messages without connection: %v", err)
	}
	if len(msgs) != 1 || msgs[0].ID != "OFF-1" {
		t.Fatalf("Messages without connection returned %d messages, want 1", len(msgs))
	}
}

func TestHistorySyncFoldsBatchWithProgress(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	chat := waTypes.NewJID("202222222200", waTypes.DefaultUserServer)
	webMsg := &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{
			RemoteJID: proto.String(chat.String()),
			ID:        proto.String("HS-1"),
			FromMe:    proto.Bool(false),
		},
		Message:          &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("history hello")}},
		MessageTimestamp: proto.Uint64(1790000000000),
		Participant:      proto.String(chat.String()),
	}
	hs := engine.HistorySync{Conversations: []engine.HistorySyncConversation{
		{JID: chat, Messages: []*engine.HistorySyncMessage{{WebMsg: webMsg}}},
	}}
	conn.Emit(hs)

	incoming := waitEvent(t, sub, func(ev Event) bool {
		im, ok := ev.(IncomingMessage)
		return ok && im.Message.ID == "HS-1"
	})
	if im := incoming.(IncomingMessage); im.Message.Body != "history hello" {
		t.Fatalf("incoming body = %q, want %q", im.Message.Body, "history hello")
	}

	done := waitEvent(t, sub, func(ev Event) bool {
		d, ok := ev.(HistorySyncDone)
		return ok && d.Count == 1
	})
	if got := done.(HistorySyncDone); got.Count != 1 {
		t.Fatalf("HistorySyncDone.Count = %d, want 1", got.Count)
	}

	stored, err := app.Store().GetMessage(ctx, acc.JID().String(), chat, "HS-1")
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored == nil {
		t.Fatal("history message was not persisted")
	}
}

func TestHistorySyncSkipsOutgoingMessages(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	sub := acc.Subscribe(DropOldest(64))
	defer sub.Close()

	chat := testChat()
	webMsg := &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{
			RemoteJID: proto.String(chat.String()),
			ID:        proto.String("HS-OUT"),
			FromMe:    proto.Bool(true),
		},
		Message:          &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("my own")}},
		MessageTimestamp: proto.Uint64(1790000000001),
		Participant:      proto.String(chat.String()),
	}
	conn.Emit(engine.HistorySync{Conversations: []engine.HistorySyncConversation{
		{JID: chat, Messages: []*engine.HistorySyncMessage{{WebMsg: webMsg}}},
	}})

	select {
	case ev, ok := <-sub.C:
		if !ok {
			t.Fatal("subscription closed")
		}
		if _, ok := ev.(IncomingMessage); ok {
			t.Fatalf("own outgoing message was ingested: %v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for events")
	}
}

func TestResolveNameFromContact(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	acc := seedPaired(t, app, "201111111111", "work")

	jid, err := types.ParseJID("202222222200@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}
	if err := app.Store().UpsertContact(ctx, acc.JID().String(), types.Contact{JID: jid, Name: "Alice"}); err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}

	if got := acc.ResolveName(ctx, jid); got != "Alice" {
		t.Fatalf("ResolveName = %q, want %q", got, "Alice")
	}
}
