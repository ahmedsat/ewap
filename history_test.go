package ewap

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
	"github.com/ahmedsat/ewap/types"
)

var (
	histChatA = mustJID("15550000001@s.whatsapp.net")
	histChatB = mustJID("15550000002@s.whatsapp.net")
	histChatC = mustJID("15550000003@s.whatsapp.net")
	histPeer  = mustJID("15550000099@s.whatsapp.net")
	histGroup = mustJID("120363098765432100@g.us")
)

// seedConversation fills three chats with timestamps the tests can reason
// about: chat A holds the long thread, B and C one message each that are
// newer than everything in A.
func seedConversation(t *testing.T, fake *whatstest.Fake) (base time.Time) {
	t.Helper()
	base = time.Now().UTC().Add(-2 * time.Hour)
	for i := 0; i < 12; i++ {
		fake.EmitTextMessageAt(histChatA.String(), histPeer.String(),
			fmt.Sprintf("A%02d", i), fmt.Sprintf("thread line %d", i),
			base.Add(time.Duration(i)*time.Second))
	}
	fake.EmitTextMessageAt(histChatB.String(), histPeer.String(), "B00", "b is newer", base.Add(20*time.Second))
	fake.EmitTextMessageAt(histChatC.String(), histPeer.String(), "C00", "c is newest", base.Add(30*time.Second))
	return base
}

func TestChatsAndMessagesReadFromTheStore(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	seedConversation(t, fake)

	// Chat list: newest interaction first, with the unread counters the
	// ingest bumped.
	chats, err := c.Chats(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	if len(chats) != 3 {
		t.Fatalf("got %d chats, want 3", len(chats))
	}
	wantOrder := []types.JID{histChatC, histChatB, histChatA}
	for i, want := range wantOrder {
		if chats[i].JID != want {
			t.Errorf("chat[%d] = %s, want %s", i, chats[i].JID, want)
		}
	}
	if chats[2].Unread != 12 || chats[1].Unread != 1 || chats[0].Unread != 1 {
		t.Errorf("unread = %d/%d/%d, want 12/1/1", chats[2].Unread, chats[1].Unread, chats[0].Unread)
	}
	if got := chats[0].LastMessage; got == nil || got.Body != "c is newest" {
		t.Errorf("chat C last message = %+v, want the newest body", got)
	}

	// Newest-first page, then a backward walk that neither repeats nor skips.
	page1, err := c.Messages(ctx, histChatA, PageOptions{Limit: 10})
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(page1) != 10 {
		t.Fatalf("page1 = %d messages, want 10", len(page1))
	}
	if page1[0].ID != "A11" || page1[9].ID != "A02" {
		t.Errorf("page1 spans %s..%s, want A11..A02", page1[0].ID, page1[9].ID)
	}
	assertNewestFirst(t, page1)

	before := page1[len(page1)-1].ID
	page2, err := c.Messages(ctx, histChatA, PageOptions{Limit: 10, Before: &before})
	if err != nil {
		t.Fatalf("Messages(before): %v", err)
	}
	if len(page2) != 2 || page2[0].ID != "A01" || page2[1].ID != "A00" {
		t.Fatalf("page2 = %v, want A01 then A00", ids(page2))
	}
	seen := map[types.MessageID]bool{}
	for _, m := range append(page1, page2...) {
		if seen[m.ID] {
			t.Fatalf("message %s repeated across pages", m.ID)
		}
		seen[m.ID] = true
	}
	assertNewestFirst(t, append(page1, page2...))

	// Forward pagination from an older anchor.
	after := types.MessageID("A05")
	pageFwd, err := c.Messages(ctx, histChatA, PageOptions{Limit: 10, After: &after})
	if err != nil {
		t.Fatalf("Messages(after): %v", err)
	}
	if len(pageFwd) != 6 || pageFwd[0].ID != "A11" || pageFwd[5].ID != "A06" {
		t.Errorf("forward page = %v, want A11..A06", ids(pageFwd))
	}
	assertNewestFirst(t, pageFwd)

	// Filters.
	only, err := c.Chats(ctx, ListOptions{Query: "15550000001"})
	if err != nil || len(only) != 1 || only[0].JID != histChatA {
		t.Errorf("query filter = %v, %v; want just chat A", only, err)
	}
	if err := c.MarkRead(ctx, histChatB); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	unread, err := c.Chats(ctx, ListOptions{UnreadOnly: true})
	if err != nil || len(unread) != 2 {
		t.Errorf("unreadOnly = %v, %v; want the two chats still unread", unread, err)
	}
}

func TestListsStillWorkWithTheNetworkGone(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	seedConversation(t, fake)
	c.Stop() // no transport, no goroutines: the store answers alone

	chats, err := c.Chats(ctx, ListOptions{})
	if err != nil || len(chats) != 3 {
		t.Fatalf("Chats after Stop = %v, %v", chats, err)
	}
	msgs, err := c.Messages(ctx, histChatA, PageOptions{})
	if err != nil || len(msgs) != 12 {
		t.Fatalf("Messages after Stop = %d, %v; want the 12 seeded rows", len(msgs), err)
	}
	// An unknown chat is an empty page, not an error: apps render it as "no
	// messages yet" and must not have to branch on the network.
	unknown := mustJID("15550000004@s.whatsapp.net")
	if msgs, err := c.Messages(ctx, unknown, PageOptions{}); err != nil || len(msgs) != 0 {
		t.Errorf("unknown chat = %v, %v; want an empty page", msgs, err)
	}
	if chat, err := c.ChatByJID(ctx, unknown); err != nil || chat != nil {
		t.Errorf("ChatByJID(unknown) = %v, %v; want nil, nil", chat, err)
	}
}

func TestContactReadsAndNameResolution(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fake.EmitPresence(histPeer.String(), true, time.Now().UTC())

	contact, err := c.ContactByJID(ctx, histPeer)
	if err != nil {
		t.Fatalf("ContactByJID: %v", err)
	}
	if contact == nil || !contact.Online {
		t.Fatalf("contact = %+v, want the presence row", contact)
	}
	all, err := c.Contacts(ctx, ListOptions{})
	if err != nil || len(all) != 1 {
		t.Errorf("Contacts = %v, %v; want one row", all, err)
	}

	// A number we have only ever seen as a chat resolves to its digits, and
	// a group subject (stored on the chat) wins over the raw JID.
	if got := c.ResolveName(ctx, histPeer); got != histPeer.User {
		t.Errorf("ResolveName = %q, want the phone number %q", got, histPeer.User)
	}
	if err := c.cfg.Store.UpsertChat(ctx, &types.Chat{
		JID:  mustJID("123456789-15550000099@g.us"),
		Name: "Project crew",
		Type: types.ChatGroup,
	}); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	group := mustJID("123456789-15550000099@g.us")
	if got := c.ResolveName(ctx, group); got != "Project crew" {
		t.Errorf("ResolveName(group) = %q, want the subject", got)
	}
}

func TestReadsRefuseAMissingStoreInsteadOfPanicking(t *testing.T) {
	c, _ := connectedFakeClient(t)
	c.cfg.Store = nil

	if _, err := c.Chats(context.Background(), ListOptions{}); !errors.Is(err, ErrNoStore) {
		t.Errorf("Chats err = %v, want ErrNoStore", err)
	}
	if _, err := c.Messages(context.Background(), sendChat, PageOptions{}); !errors.Is(err, ErrNoStore) {
		t.Errorf("Messages err = %v, want ErrNoStore", err)
	}
	if _, err := c.Contacts(context.Background(), ListOptions{}); !errors.Is(err, ErrNoStore) {
		t.Errorf("Contacts err = %v, want ErrNoStore", err)
	}
	if _, err := c.ChatByJID(context.Background(), sendChat); !errors.Is(err, ErrNoStore) {
		t.Errorf("ChatByJID err = %v, want ErrNoStore", err)
	}
	if _, err := c.ContactByJID(context.Background(), sendChat); !errors.Is(err, ErrNoStore) {
		t.Errorf("ContactByJID err = %v, want ErrNoStore", err)
	}
	if got := c.ResolveName(context.Background(), sendPeer); got != sendPeer.User {
		t.Errorf("ResolveName without a store = %q, want the raw number", got)
	}
}

func assertNewestFirst(t *testing.T, msgs []types.Message) {
	t.Helper()
	for i := 1; i < len(msgs); i++ {
		if msgs[i].Timestamp.After(msgs[i-1].Timestamp) {
			t.Fatalf("messages are not newest-first at %d: %s after %s",
				i, msgs[i].ID, msgs[i-1].ID)
		}
	}
}

func ids(msgs []types.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = string(m.ID)
	}
	return out
}
