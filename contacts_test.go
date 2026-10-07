package ewap

import (
	"context"
	"testing"
	"time"
)

func TestPushNameFillsTheContactAndTheChatName(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	// The message creates the chat before anyone knows the contact's name.
	ingest(t, c, fake, histPeer, histPeer, "PN1", "hi")
	chat, err := c.ChatByJID(ctx, histPeer)
	if err != nil || chat == nil || chat.Name != "" {
		t.Fatalf("chat before the push name = %+v, %v; want an unnamed row", chat, err)
	}

	fake.EmitPushName(histPeer.String(), "Zoe Abbot")
	ev, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if ev.User != histPeer || ev.PushName != "Zoe Abbot" {
		t.Errorf("event = %+v, want the new push name", ev)
	}

	// The fold has already happened by the time the event is visible.
	contact, err := c.ContactByJID(ctx, histPeer)
	if err != nil || contact == nil {
		t.Fatalf("contact = %+v, %v", contact, err)
	}
	if contact.Name != "Zoe Abbot" || contact.PushName != "Zoe Abbot" {
		t.Errorf("contact = %+v, want the push name in both fields", contact)
	}
	if got := c.ResolveName(ctx, histPeer); got != "Zoe Abbot" {
		t.Errorf("ResolveName = %q, want the push name", got)
	}
	chat, err = c.ChatByJID(ctx, histPeer)
	if err != nil || chat.Name != "Zoe Abbot" {
		t.Errorf("chat name = %q, %v; want the contact name to catch up", chat.Name, err)
	}
}

func TestChatKnowsANameThatArrivedBeforeItsFirstMessage(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	fake.EmitPushName(histPeer.String(), "Nina Torres")
	ingest(t, c, fake, histPeer, histPeer, "PN0", "hello")

	chat, err := c.ChatByJID(ctx, histPeer)
	if err != nil || chat == nil || chat.Name != "Nina Torres" {
		t.Errorf("chat = %+v, %v; want the name picked up on insert", chat, err)
	}
}

func TestAboutAndBlocklistFoldIntoTheContact(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	fake.EmitUserAbout(histPeer.String(), "making soup")
	aboutEv, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if aboutEv.User != histPeer || aboutEv.About != "making soup" {
		t.Errorf("about event = %+v", aboutEv)
	}
	contact, err := c.ContactByJID(ctx, histPeer)
	if err != nil || contact.About != "making soup" {
		t.Errorf("contact = %+v, %v; want the about text folded in", contact, err)
	}

	fake.EmitBlocklistChange(histPeer.String(), true)
	blockedEv, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if blockedEv.User != histPeer || blockedEv.Blocked == nil || !*blockedEv.Blocked {
		t.Errorf("block event = %+v, want blocked=true", blockedEv)
	}
	if contact, _ := c.ContactByJID(ctx, histPeer); contact == nil || !contact.Blocked {
		t.Errorf("contact = %+v, want Blocked", contact)
	}

	fake.EmitBlocklistChange(histPeer.String(), false)
	unblockedEv, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if unblockedEv.Blocked == nil || *unblockedEv.Blocked {
		t.Errorf("unblock event = %+v, want blocked=false", unblockedEv)
	}
	if contact, _ := c.ContactByJID(ctx, histPeer); contact == nil || contact.Blocked {
		t.Errorf("contact = %+v, want unblocked", contact)
	}
}

func TestPictureChangeIsARefreshSignalNotAStoreWrite(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	fake.EmitPicture(histPeer.String(), "3-byte-pic-id", false)
	ev, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if ev.User != histPeer || ev.AvatarID != "3-byte-pic-id" || ev.PictureRemoved {
		t.Errorf("picture event = %+v, want the new picture id", ev)
	}
	// Avatar URLs are the app's cache to fetch: nothing about the picture
	// goes into the store, but the contact row exists so a refetch lands.
	contact, err := c.ContactByJID(ctx, histPeer)
	if err != nil || contact == nil {
		t.Fatalf("contact = %+v, %v; want the row created", contact, err)
	}
	if contact.AvatarURL != "" {
		t.Errorf("AvatarURL = %q, want it left to the app", contact.AvatarURL)
	}

	fake.EmitPicture(histPeer.String(), "", true)
	removed, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if !removed.PictureRemoved || removed.AvatarID != "" {
		t.Errorf("remove event = %+v, want picture_removed", removed)
	}
}

func TestContactFactsSurviveTheNetworkGoingAway(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fake.EmitPushName(histPeer.String(), "Offline Name")
	fake.EmitUserAbout(histPeer.String(), "gone walking")
	fake.EmitBlocklistChange(histPeer.String(), true)
	c.Stop()

	contact, err := c.ContactByJID(ctx, histPeer)
	if err != nil || contact == nil {
		t.Fatalf("contact after Stop = %+v, %v", contact, err)
	}
	if contact.Name != "Offline Name" || contact.About != "gone walking" || !contact.Blocked {
		t.Errorf("contact = %+v, want every fact we folded before stopping", contact)
	}
	all, err := c.Contacts(ctx, ListOptions{})
	if err != nil || len(all) != 1 {
		t.Errorf("Contacts = %v, %v; want the one row", all, err)
	}
}
