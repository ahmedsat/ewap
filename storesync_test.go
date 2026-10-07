package ewap

import (
	"context"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
	"github.com/ahmedsat/ewap/types"
)

// TestHistorySyncChunkFillsTheStoreAndReportsProgress is the M6 restore
// case: one chunk, both conversations in the store, progress then a final
// count — and no flood of per-message events on the bus.
func TestHistorySyncChunkFillsTheStoreAndReportsProgress(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()
	base := time.Now().UTC().Add(-24 * time.Hour)

	fake.EmitHistorySync(
		whatstest.HistorySeed{
			Chat:   histChatA.String(),
			Name:   "Alice Renner",
			Unread: 2,
			Pinned: true,
			Messages: []whatstest.HistoryLine{
				{ID: "H1", Body: "the old question", At: base},
				{ID: "H2", FromMe: true, Body: "the old answer", At: base.Add(time.Minute)},
			},
		},
		whatstest.HistorySeed{
			Chat:     histGroup.String(),
			Sender:   histPeer.String(),
			Name:     "Crew",
			Messages: []whatstest.HistoryLine{{ID: "H3", Body: "morning", At: base}},
		},
	)

	p1, _ := waitEvent[HistorySyncProgress](t, sub, time.Second)
	p2, _ := waitEvent[HistorySyncProgress](t, sub, time.Second)
	done, _ := waitEvent[HistorySyncDone](t, sub, time.Second)
	if p1.Total != 2 || p1.Synced != 1 {
		t.Errorf("progress 1 = %+v, want 1/2", p1)
	}
	if p2.Total != 2 || p2.Synced != 2 {
		t.Errorf("progress 2 = %+v, want 2/2", p2)
	}
	if done.Count != 3 {
		t.Errorf("done count = %d, want the 3 imported messages", done.Count)
	}
	if _, ok := readEvent[IncomingMessage](t, sub); ok {
		t.Error("a restore leaked per-message events; apps are told about progress, not flooded")
	}

	chats, err := c.Chats(ctx, ListOptions{})
	if err != nil || len(chats) != 2 {
		t.Fatalf("Chats = %v, %v; want the two restored conversations", chats, err)
	}
	if chats[0].JID != histChatA {
		t.Errorf("newest chat = %s, want the conversation with the later message", chats[0].JID)
	}
	restored, err := c.ChatByJID(ctx, histChatA)
	if err != nil || restored == nil {
		t.Fatalf("chat = %+v, %v", restored, err)
	}
	if restored.Name != "Alice Renner" || !restored.Pinned || restored.Unread != 2 {
		t.Errorf("chat = %+v, want the snapshot's name, pin and unread count", restored)
	}
	if restored.LastMessage == nil || restored.LastMessage.Body != "the old answer" {
		t.Errorf("last message = %+v, want the newest restored line", restored.LastMessage)
	}
	group, err := c.ChatByJID(ctx, histGroup)
	if err != nil || group == nil || group.Type != types.ChatGroup {
		t.Fatalf("group chat = %+v, %v; want it typed as a group", group, err)
	}

	msgs, err := c.Messages(ctx, histChatA, PageOptions{})
	if err != nil || len(msgs) != 2 {
		t.Fatalf("Messages = %d, %v; want the two restored rows", len(msgs), err)
	}
	if msgs[0].ID != "H2" || !msgs[0].Outgoing || msgs[0].Body != "the old answer" {
		t.Errorf("newest = %+v, want my restored reply", msgs[0])
	}
	if msgs[1].ID != "H1" || msgs[1].Outgoing || msgs[1].Body != "the old question" {
		t.Errorf("oldest = %+v, want their restored line", msgs[1])
	}
	gotGroup, err := c.Messages(ctx, histGroup, PageOptions{})
	if err != nil || len(gotGroup) != 1 {
		t.Fatalf("group messages = %v, %v", gotGroup, err)
	}
	if gotGroup[0].Sender != histPeer {
		t.Errorf("group sender = %s, want %s", gotGroup[0].Sender, histPeer)
	}
}

// TestHistoryLeavesAChatTheUserIsUsingAlone pins down the merge rule: a
// chat row that already exists speaks for itself, and the snapshot from the
// phone only fills in what we do not know yet.
func TestHistoryLeavesAChatTheUserIsUsingAlone(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	ingest(t, c, fake, histChatB, histPeer, "L1", "live line")
	before, err := c.ChatByJID(ctx, histChatB)
	if err != nil || before == nil || before.Unread != 1 {
		t.Fatalf("chat before restore = %+v, %v; want the live row with unread 1", before, err)
	}

	fake.EmitHistorySync(whatstest.HistorySeed{
		Chat:     histChatB.String(),
		Name:     "Bea Orth",
		Unread:   9,
		Pinned:   true,
		Messages: []whatstest.HistoryLine{{ID: "H9", Body: "from the past", At: time.Now().UTC().Add(-48 * time.Hour)}},
	})
	done, _ := waitEvent[HistorySyncDone](t, sub, time.Second)
	if done.Count != 1 {
		t.Fatalf("done count = %d, want 1", done.Count)
	}

	after, err := c.ChatByJID(ctx, histChatB)
	if err != nil || after == nil {
		t.Fatalf("chat after restore = %+v, %v", after, err)
	}
	if after.Unread != 1 {
		t.Errorf("unread = %d, want 1: the live counter outranks the snapshot", after.Unread)
	}
	if after.Name != "Bea Orth" {
		t.Errorf("name = %q, want the snapshot's name to fill the gap", after.Name)
	}
	if after.Pinned {
		t.Error("the snapshot pinned a chat the user is actively using")
	}
	msgs, err := c.Messages(ctx, histChatB, PageOptions{})
	if err != nil || len(msgs) != 2 {
		t.Errorf("Messages = %v, %v; want the live line and the restored one", msgs, err)
	}
}

func TestHistorySyncFoldsContactNames(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	fake.EmitHistorySyncWithNames(
		map[string]string{histChatC.String(): "Mara Vine"},
		whatstest.HistorySeed{
			Chat:     histChatC.String(),
			Messages: []whatstest.HistoryLine{{ID: "N1", Body: "hi there"}},
		},
	)
	if done, _ := waitEvent[HistorySyncDone](t, sub, time.Second); done.Count != 1 {
		t.Fatalf("done count = %d, want 1", done.Count)
	}

	contact, err := c.ContactByJID(ctx, histChatC)
	if err != nil || contact == nil || contact.PushName != "Mara Vine" || contact.Name != "Mara Vine" {
		t.Errorf("contact = %+v, %v; want the restored push name", contact, err)
	}
	chat, err := c.ChatByJID(ctx, histChatC)
	if err != nil || chat == nil || chat.Name != "Mara Vine" {
		t.Errorf("chat = %+v, %v; want the restored name on the chat too", chat, err)
	}
	if got := c.ResolveName(ctx, histChatC); got != "Mara Vine" {
		t.Errorf("ResolveName = %q, want the restored name", got)
	}
}
