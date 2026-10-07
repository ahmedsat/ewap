package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// openMem opens an in-memory store for the test. t.Helper because every test
// below shares the same setup and failure point should be the caller.
func openMem(t *testing.T) *SQLStore {
	t.Helper()
	s, err := OpenSQLite(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func jid(t *testing.T, s string) types.JID {
	t.Helper()
	j, err := types.ParseJID(s)
	if err != nil {
		t.Fatalf("ParseJID(%q): %v", s, err)
	}
	return j
}

func TestOpenSQLiteMigratesAndReopens(t *testing.T) {
	ctx := context.Background()
	// A file-backed DB (not :memory:) proves the schema survives close/reopen.
	dir := t.TempDir()
	path := dir + "/ewap.db"

	s, err := OpenSQLite(ctx, path, nil)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	if s.Device() != nil {
		t.Errorf("fresh DB should have no device, got %v", s.Device())
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	s2, err := OpenSQLite(ctx, path, nil)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()

	// The schema must be idempotent: a second upgrade+apply must not fail.
	if _, err := s2.ListChats(ctx, ListOptions{}); err != nil {
		t.Errorf("list chats after reopen: %v", err)
	}
	// Close twice must be safe (defer discipline in apps).
	if err := s2.Close(); err != nil {
		t.Errorf("second close: %v", err)
	}
}

func TestMessageRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)

	chat := jid(t, "1234567890@s.whatsapp.net")
	sender := jid(t, "0987654321@s.whatsapp.net")
	replyTo := types.MessageID("parent-1")
	m := &types.Message{
		ID:        "msg-1",
		Chat:      chat,
		Sender:    sender,
		Outgoing:  false,
		Timestamp: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC),
		Type:      types.MessageText,
		Body:      "hello",
		Status:    types.StatusDelivered,
		ReplyTo:   &replyTo,
		Mentions:  []types.JID{sender},
		Reactions: []types.Reaction{{Emoji: "👍", Sender: sender, Timestamp: time.Now().UTC()}},
		Media:     &types.Media{Kind: "image", MimeType: "image/jpeg", Size: 1234},
	}
	if err := s.UpsertMessage(ctx, m); err != nil {
		t.Fatalf("UpsertMessage: %v", err)
	}

	got, err := s.GetMessage(ctx, chat, "msg-1")
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got == nil {
		t.Fatal("GetMessage returned nil row")
	}
	if got.Body != "hello" || got.Type != types.MessageText || got.Status != types.StatusDelivered {
		t.Errorf("core fields mismatch: %+v", got)
	}
	if got.ReplyTo == nil || *got.ReplyTo != replyTo {
		t.Errorf("ReplyTo = %v, want %v", got.ReplyTo, replyTo)
	}
	if got.Media == nil || got.Media.Kind != "image" || got.Media.Size != 1234 {
		t.Errorf("Media = %+v", got.Media)
	}
	if len(got.Reactions) != 1 || got.Reactions[0].Emoji != "👍" {
		t.Errorf("Reactions = %+v", got.Reactions)
	}
	if len(got.Mentions) != 1 || got.Mentions[0] != sender {
		t.Errorf("Mentions = %+v", got.Mentions)
	}
	if len(got.RawJSON) == 0 {
		t.Error("RawJSON contract broken: empty after write")
	}

	// Unknown message must be (nil, nil), not an error.
	missing, err := s.GetMessage(ctx, chat, "nope")
	if err != nil || missing != nil {
		t.Errorf("missing message = (%v, %v), want (nil, nil)", missing, err)
	}

	// Upsert must update in place, not duplicate (one row per chat/id).
	m.Body = "edited body"
	if err := s.UpsertMessage(ctx, m); err != nil {
		t.Fatalf("UpsertMessage 2: %v", err)
	}
	got, _ = s.GetMessage(ctx, chat, "msg-1")
	if got == nil || got.Body != "edited body" {
		t.Errorf("after upsert Body = %v", got)
	}
	page, err := s.ListMessages(ctx, chat, PageOptions{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(page) != 1 {
		t.Errorf("page len = %d, want 1", len(page))
	}
}

func TestAppendEditIsAtomicAndPruned(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	chat := jid(t, "1234567890@s.whatsapp.net")

	base := &types.Message{
		ID: "m", Chat: chat, Timestamp: time.Now().UTC(),
		Type: types.MessageText, Body: "v0",
	}
	if err := s.UpsertMessage(ctx, base); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// One append: replaced body recorded, current body updated.
	if err := s.AppendEdit(ctx, chat, "m", "v0", "v1", time.Now().UTC()); err != nil {
		t.Fatalf("AppendEdit: %v", err)
	}
	got, _ := s.GetMessage(ctx, chat, "m")
	if got.Body != "v1" || !got.Edited || got.EditCount != 1 {
		t.Errorf("after edit: Body=%q Edited=%v Count=%d", got.Body, got.Edited, got.EditCount)
	}
	hist, err := s.EditHistory(ctx, chat, "m")
	if err != nil {
		t.Fatalf("EditHistory: %v", err)
	}
	if len(hist) != 1 || hist[0].Body != "v0" {
		t.Errorf("history = %+v, want one row v0", hist)
	}

	// Retention: append well past editRetention; history stays bounded at
	// editRetention and the current body is always the newest value.
	for i := 1; i <= editRetention+20; i++ {
		prev := fmt.Sprintf("v%d", i)
		next := fmt.Sprintf("v%d", i+1)
		if err := s.AppendEdit(ctx, chat, "m", prev, next, time.Now().UTC()); err != nil {
			t.Fatalf("AppendEdit %d: %v", i, err)
		}
	}
	got, _ = s.GetMessage(ctx, chat, "m")
	if got.Body != fmt.Sprintf("v%d", editRetention+21) {
		t.Errorf("Body = %q", got.Body)
	}
	hist, _ = s.EditHistory(ctx, chat, "m")
	if len(hist) > editRetention {
		t.Errorf("history len = %d, want <= %d", len(hist), editRetention)
	}

	// Unknown message edit must not create rows out of thin air (the UPDATE
	// affects 0 rows and we report failure instead of half-writing).
	if err := s.AppendEdit(ctx, chat, "ghost", "a", "b", time.Now().UTC()); err == nil {
		t.Error("AppendEdit on unknown message: want error, got nil")
	}
}

func TestChatsUnreadAndPaging(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	chat := jid(t, "111@s.whatsapp.net")

	if err := s.TouchChat(ctx, chat, nil, 2); err != nil {
		t.Fatalf("TouchChat: %v", err)
	}
	if err := s.TouchChat(ctx, chat, nil, -5); err != nil {
		t.Fatalf("TouchChat negative: %v", err)
	}
	got, err := s.GetChat(ctx, chat)
	if err != nil || got == nil {
		t.Fatalf("GetChat = (%v, %v)", got, err)
	}
	if got.Unread != 0 {
		t.Errorf("unread floored at 0, got %d", got.Unread)
	}

	// Named chat with a last message: ordering must be by recency.
	older := jid(t, "222@s.whatsapp.net")
	if err := s.UpsertChat(ctx, &types.Chat{
		JID: older, Name: "Old", Unread: 1,
		LastInteraction: time.Unix(100, 0).UTC(),
	}); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	if err := s.UpsertChat(ctx, &types.Chat{
		JID: chat, Name: "New", Unread: 3, Pinned: true,
		LastInteraction: time.Unix(200, 0).UTC(),
		LastMessage:     &types.Message{ID: "x", Chat: chat, Body: "hi", Timestamp: time.Unix(200, 0).UTC()},
	}); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}

	all, err := s.ListChats(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("ListChats: %v", err)
	}
	if len(all) != 2 || all[0].JID != chat {
		t.Errorf("chats not ordered by recency: %+v", all)
	}
	if !all[0].Pinned || all[0].LastMessage == nil || all[0].LastMessage.Body != "hi" {
		t.Errorf("chat fields lost: %+v", all[0])
	}

	unread, err := s.ListChats(ctx, ListOptions{UnreadOnly: true})
	if err != nil {
		t.Fatalf("ListChats unread: %v", err)
	}
	for _, c := range unread {
		if c.Unread == 0 {
			t.Errorf("UnreadOnly leaked chat %s", c.JID)
		}
	}

	// Query filter matches name substring. (SQLite LIKE is ASCII
	// case-insensitive, so we pick a token that is not a substring of
	// "s.whatsapp.net" or it would match every JID.)
	q, err := s.ListChats(ctx, ListOptions{Query: "New"})
	if err != nil {
		t.Fatalf("ListChats query: %v", err)
	}
	if len(q) != 1 || q[0].JID != chat {
		t.Errorf("query result = %+v", q)
	}
}

func TestContacts(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	c := &types.Contact{
		JID: jid(t, "333@s.whatsapp.net"),
		// Empty name on insert, non-empty later: UPSERT must not clobber a
		// known name with an empty one (event handlers send partial rows).
		Name: "Alice",
	}
	if err := s.UpsertContact(ctx, c); err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	if err := s.UpsertContact(ctx, &types.Contact{JID: c.JID}); err != nil {
		t.Fatalf("UpsertContact partial: %v", err)
	}
	got, err := s.GetContact(ctx, c.JID)
	if err != nil || got == nil {
		t.Fatalf("GetContact = (%v, %v)", got, err)
	}
	if got.Name != "Alice" {
		t.Errorf("empty name clobbered a known one: %q", got.Name)
	}

	if err := s.SetContactBlocked(ctx, c.JID, true); err != nil {
		t.Fatalf("SetContactBlocked: %v", err)
	}
	got, _ = s.GetContact(ctx, c.JID)
	if !got.Blocked {
		t.Error("blocked flag not persisted")
	}
}

func TestMessageStatus(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	chat := jid(t, "444@s.whatsapp.net")
	m := &types.Message{ID: "m1", Chat: chat, Timestamp: time.Now().UTC(), Type: types.MessageText}
	if err := s.UpsertMessage(ctx, m); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := s.SetMessageStatus(ctx, chat, "m1", types.StatusRead); err != nil {
		t.Fatalf("SetMessageStatus: %v", err)
	}
	if err := s.SetMessageStatusBatch(ctx, chat, []types.MessageID{"m1"}, types.StatusPlayed); err != nil {
		t.Fatalf("batch: %v", err)
	}
	got, _ := s.GetMessage(ctx, chat, "m1")
	if got.Status != types.StatusPlayed {
		t.Errorf("status = %v, want %v", got.Status, types.StatusPlayed)
	}
	// Missing message must be reported, not silently swallowed.
	if err := s.SetMessageStatus(ctx, chat, "ghost", types.StatusRead); err == nil {
		t.Error("status on unknown message: want error")
	}
}

func TestListMessagesPagingAndHasMessages(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	chat := jid(t, "555@s.whatsapp.net")

	has, err := s.HasMessages(ctx)
	if err != nil || has {
		t.Errorf("HasMessages = (%v, %v), want (false, nil)", has, err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		m := &types.Message{
			ID: fmt.Sprintf("m%02d", i), Chat: chat,
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Type:      types.MessageText,
		}
		if err := s.UpsertMessage(ctx, m); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	newest, err := s.ListMessages(ctx, chat, PageOptions{Limit: 3})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(newest) != 3 || newest[0].ID != "m09" || newest[2].ID != "m07" {
		t.Errorf("newest page = %v", ids(newest))
	}

	// Before-page: strictly older than m07, no overlap with the last page.
	older, err := s.ListMessages(ctx, chat, PageOptions{Limit: 3, BeforeID: "m07"})
	if err != nil {
		t.Fatalf("Before page: %v", err)
	}
	if len(older) != 3 || older[0].ID != "m06" {
		t.Errorf("older page = %v", ids(older))
	}

	// After = strictly newer than the anchor, still newest-first (the store
	// keeps one ordering for every page so the UI never has to sort).
	after, err := s.ListMessages(ctx, chat, PageOptions{Limit: 3, AfterID: "m04"})
	if err != nil {
		t.Fatalf("After page: %v", err)
	}
	if len(after) != 3 || after[0].ID != "m09" || after[2].ID != "m07" {
		t.Errorf("after page = %v", ids(after))
	}

	has, _ = s.HasMessages(ctx)
	if !has {
		t.Error("HasMessages = false after seeding")
	}
}

func TestClosedStoreGuards(t *testing.T) {
	ctx := context.Background()
	s, err := OpenSQLite(ctx, ":memory:", nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	chat := jid(t, "666@s.whatsapp.net")

	// Every method must report the closed state instead of panicking on the
	// freed *sql.DB.
	if err := s.UpsertMessage(ctx, &types.Message{ID: "x", Chat: chat}); err == nil {
		t.Error("UpsertMessage on closed store: want error")
	}
	if _, err := s.GetMessage(ctx, chat, "x"); err == nil {
		t.Error("GetMessage on closed store: want error")
	}
	if _, err := s.ListChats(ctx, ListOptions{}); err == nil {
		t.Error("ListChats on closed store: want error")
	}
	if _, err := s.ListContacts(ctx, ListOptions{}); err == nil {
		t.Error("ListContacts on closed store: want error")
	}
	if _, err := s.EditHistory(ctx, chat, "x"); err == nil {
		t.Error("EditHistory on closed store: want error")
	}
}

func TestKV(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)

	got, err := s.GetKV(ctx, "history-cursor")
	if err != nil || got != nil {
		t.Errorf("missing key = (%v, %v), want (nil, nil)", got, err)
	}
	if err := s.SetKV(ctx, "history-cursor", []byte("abc")); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	if got, _ = s.GetKV(ctx, "history-cursor"); string(got) != "abc" {
		t.Errorf("value = %q", got)
	}
	// Overwrite, then nil (which must store an empty blob, not fail).
	if err := s.SetKV(ctx, "history-cursor", []byte("def")); err != nil {
		t.Fatalf("SetKV overwrite: %v", err)
	}
	if err := s.SetKV(ctx, "history-cursor", nil); err != nil {
		t.Fatalf("SetKV nil: %v", err)
	}
	if got, _ = s.GetKV(ctx, "history-cursor"); len(got) != 0 {
		t.Errorf("nil value stored as %q, want empty", got)
	}
}

// ids renders message IDs for readable failure output.
func ids(ms []types.Message) []string {
	out := make([]string, len(ms))
	for i := range ms {
		out[i] = string(ms[i].ID)
	}
	return out
}
