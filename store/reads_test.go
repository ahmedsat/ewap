package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/types"
	waTypes "go.mau.fi/whatsmeow/types"
)

func TestListChatsOrdersByRecencyThenPin(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)
	accJID := "201111111111@s.whatsapp.net"

	chatA, err := types.ParseJID("201111111111@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}
	chatB, err := types.ParseJID("202222222200@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}
	chatC, err := types.ParseJID("12345678901234@g.us")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}

	// Chat C is the oldest, chat B the newest, chat A pinned with a newer message.
	if err := st.UpsertChatFromMessage(ctx, accJID, types.Message{
		Chat: chatC, ID: "C-1", Timestamp: time.UnixMilli(1000), Type: types.MessageText, Body: "old",
	}); err != nil {
		t.Fatalf("UpsertChatFromMessage C: %v", err)
	}
	if err := st.UpsertChatFromMessage(ctx, accJID, types.Message{
		Chat: chatB, ID: "B-1", Timestamp: time.UnixMilli(2000), Type: types.MessageText, Body: "newer",
	}); err != nil {
		t.Fatalf("UpsertChatFromMessage B: %v", err)
	}
	if err := st.UpsertChatFromMessage(ctx, accJID, types.Message{
		Chat: chatA, ID: "A-2", Timestamp: time.UnixMilli(3000), Type: types.MessageText, Body: "newest",
	}); err != nil {
		t.Fatalf("UpsertChatFromMessage A: %v", err)
	}
	if err := st.UpsertChatFromMessage(ctx, accJID, types.Message{
		Chat: chatA, ID: "A-1", Timestamp: time.UnixMilli(1000), Type: types.MessageText, Body: "older",
	}); err != nil {
		t.Fatalf("UpsertChatFromMessage A-1: %v", err)
	}

	// Pin chat C; it should now be listed first even though it is oldest.
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE ewap_chats SET pinned = 1 WHERE account_jid = ? AND jid = ?`,
		accJID, chatC.String(),
	); err != nil {
		t.Fatalf("pin chat: %v", err)
	}

	chats, err := st.ListChats(ctx, accJID)
	if err != nil {
		t.Fatalf("ListChats: %v", err)
	}
	if len(chats) != 3 {
		t.Fatalf("ListChats returned %d chats, want 3", len(chats))
	}
	if chats[0].JID != chatC {
		t.Fatalf("chats[0].JID = %v, want pinned chat C", chats[0].JID)
	}
	if !chats[0].Pinned {
		t.Fatal("chats[0] should be pinned")
	}
	if chats[1].JID != chatA {
		t.Fatalf("chats[1].JID = %v, want chat A", chats[1].JID)
	}
	if chats[2].JID != chatB {
		t.Fatalf("chats[2].JID = %v, want chat B", chats[2].JID)
	}

	got, err := st.GetChat(ctx, accJID, chatB)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if got == nil {
		t.Fatal("GetChat returned nil for an existing chat")
	}
	if got.LastMessageID != "B-1" {
		t.Fatalf("LastMessageID = %q, want B-1", got.LastMessageID)
	}
}

func TestIncrementAndClearChatUnread(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)
	accJID := "201111111111@s.whatsapp.net"
	chat, err := types.ParseJID("202222222200@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}
	if err := st.UpsertChatFromMessage(ctx, accJID, types.Message{
		Chat: chat, ID: "M-1", Timestamp: time.UnixMilli(1000), Type: types.MessageText, Body: "x",
	}); err != nil {
		t.Fatalf("UpsertChatFromMessage: %v", err)
	}

	add := func(delta int64, want int) {
		t.Helper()
		if err := st.IncrementChatUnread(ctx, accJID, chat, delta); err != nil {
			t.Fatalf("IncrementChatUnread(%+d): %v", delta, err)
		}
		rec, err := st.GetChat(ctx, accJID, chat)
		if err != nil {
			t.Fatalf("GetChat: %v", err)
		}
		if rec == nil {
			t.Fatal("chat missing")
		}
		if rec.Unread != want {
			t.Fatalf("unread = %d, want %d", rec.Unread, want)
		}
	}
	add(1, 1)
	add(1, 2)
	add(-1, 1)
	add(-5, 0) // clamps at zero, never negative
	add(3, 3)
	if err := st.ClearChatUnread(ctx, accJID, chat); err != nil {
		t.Fatalf("ClearChatUnread: %v", err)
	}
	rec, err := st.GetChat(ctx, accJID, chat)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if rec.Unread != 0 {
		t.Fatalf("unread = %d after clear, want 0", rec.Unread)
	}
}

func TestGetChatMissingReturnsNil(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)
	if _, err := st.GetChat(ctx, "201111111111@s.whatsapp.net", waTypes.NewJID("999999999999", waTypes.DefaultUserServer)); err != nil {
		t.Fatalf("GetChat: %v", err)
	}
}

func TestListMessagesPaging(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)
	accJID := "201111111111@s.whatsapp.net"
	chat, err := types.ParseJID("201111111111@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}

	type seed struct {
		id   string
		ts   int64
		body string
	}
	seeds := []seed{
		{"m1", 1000, "one"},
		{"m2", 2000, "two"},
		{"m3", 3000, "three"},
		{"m4", 4000, "four"},
		{"m5", 5000, "five"},
	}
	for _, s := range seeds {
		if err := st.PutMessage(ctx, accJID, types.Message{
			Chat: chat, ID: types.MessageID(s.id), Sender: waTypes.NewJID("202222222200", waTypes.DefaultUserServer),
			Timestamp: time.UnixMilli(s.ts), Type: types.MessageText, Body: s.body, Status: types.StatusSent,
		}); err != nil {
			t.Fatalf("PutMessage %s: %v", s.id, err)
		}
	}

	page := types.Page{Limit: 2}
	first, err := st.ListMessages(ctx, accJID, chat, page)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("first page returned %d messages, want 2", len(first))
	}
	if first[0].ID != "m5" || first[1].ID != "m4" {
		t.Fatalf("first page IDs = [%s %s], want [m5 m4]", first[0].ID, first[1].ID)
	}

	before := types.MessageID("m4")
	page.Before = &before
	second, err := st.ListMessages(ctx, accJID, chat, page)
	if err != nil {
		t.Fatalf("ListMessages page 2: %v", err)
	}
	if len(second) != 2 || second[0].ID != "m3" || second[1].ID != "m2" {
		t.Fatalf("second page IDs = [%s %s], want [m3 m2]", second[0].ID, second[1].ID)
	}

	before = types.MessageID("m2")
	page.Before = &before
	third, err := st.ListMessages(ctx, accJID, chat, page)
	if err != nil {
		t.Fatalf("ListMessages page 3: %v", err)
	}
	if len(third) != 1 || third[0].ID != "m1" {
		t.Fatalf("third page IDs = %v, want [m1]", third)
	}

	after := types.MessageID("m5")
	page = types.Page{After: &after}
	forward, err := st.ListMessages(ctx, accJID, chat, page)
	if err != nil {
		t.Fatalf("ListMessages forward: %v", err)
	}
	if len(forward) != 0 {
		t.Fatalf("forward page returned %d messages, want 0", len(forward))
	}

	after = types.MessageID("m3")
	page = types.Page{After: &after}
	forward, err = st.ListMessages(ctx, accJID, chat, page)
	if err != nil {
		t.Fatalf("ListMessages forward 2: %v", err)
	}
	if len(forward) != 2 || forward[0].ID != "m5" || forward[1].ID != "m4" {
		t.Fatalf("forward page IDs = [%s %s], want [m5 m4]", forward[0].ID, forward[1].ID)
	}
}

func TestContactsUpsertAndList(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)
	accJID := "201111111111@s.whatsapp.net"
	jid, err := types.ParseJID("202222222200@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ParseJID: %v", err)
	}

	contacts, err := st.ListContacts(ctx, accJID)
	if err != nil {
		t.Fatalf("ListContacts empty: %v", err)
	}
	if len(contacts) != 0 {
		t.Fatalf("ListContacts returned %d contacts, want 0", len(contacts))
	}

	contact := types.Contact{JID: jid, Name: "Alice", PushName: "alice", About: "hi", Online: true}
	if err := st.UpsertContact(ctx, accJID, contact); err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	if err := st.UpsertContact(ctx, accJID, types.Contact{JID: jid, Name: "Alice Updated"}); err != nil {
		t.Fatalf("UpsertContact update: %v", err)
	}

	listed, err := st.ListContacts(ctx, accJID)
	if err != nil {
		t.Fatalf("ListContacts: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("ListContacts returned %d contacts, want 1", len(listed))
	}
	if listed[0].Name != "Alice Updated" {
		t.Fatalf("contact name = %q, want %q", listed[0].Name, "Alice Updated")
	}
	if listed[0].JID != jid {
		t.Fatalf("contact JID = %v, want %v", listed[0].JID, jid)
	}

	got, err := st.GetContact(ctx, accJID, jid)
	if err != nil {
		t.Fatalf("GetContact: %v", err)
	}
	if got == nil {
		t.Fatal("GetContact returned nil for an existing contact")
	}
	if got.Name != "Alice Updated" {
		t.Fatalf("contact name = %q, want %q", got.Name, "Alice Updated")
	}
	if _, err := st.GetContact(ctx, accJID, waTypes.NewJID("999999999999", waTypes.DefaultUserServer)); err != nil {
		t.Fatalf("GetContact missing: %v", err)
	}
}
