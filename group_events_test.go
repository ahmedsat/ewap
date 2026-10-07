package ewap

import (
	"context"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
)

// TestGroupChangeRendersFromCannedEvent is the M7 acceptance test: one
// group node carrying several changes fans out into one GroupChanged per
// change, and the subject lands in the store before subscribers see it.
func TestGroupChangeRendersFromCannedEvent(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Minute)

	ingest(t, c, fake, groupChat, sendPeer, "G0", "anyone there")

	fake.EmitGroupChange(whatstest.GroupChange{
		Group:    groupChat.String(),
		Sender:   sendPeer.String(),
		Subject:  "Crew of two",
		Topic:    "weekend plans",
		Join:     []string{sendPeer.String()},
		Settings: true,
		At:       at,
	})

	subject, _ := waitEvent[GroupChanged](t, sub, time.Second)
	if subject.Kind != GroupSubject || subject.Subject != "Crew of two" {
		t.Errorf("event = %+v, want the subject change", subject)
	}
	if subject.Group != groupChat || subject.Sender != sendPeer {
		t.Errorf("group = %v sender = %v, want the changed group and who changed it", subject.Group, subject.Sender)
	}
	if !subject.Timestamp.Equal(at) {
		t.Errorf("timestamp = %v, want the wire's %v", subject.Timestamp, at)
	}

	topic, _ := waitEvent[GroupChanged](t, sub, time.Second)
	if topic.Kind != GroupTopic || topic.Topic != "weekend plans" {
		t.Errorf("event = %+v, want the topic change", topic)
	}

	join, _ := waitEvent[GroupChanged](t, sub, time.Second)
	if join.Kind != GroupJoin || len(join.Participants) != 1 || join.Participants[0] != sendPeer {
		t.Errorf("event = %+v, want the join with the member", join)
	}

	settings, _ := waitEvent[GroupChanged](t, sub, time.Second)
	if settings.Kind != GroupSettings {
		t.Errorf("event = %+v, want the settings change", settings)
	}

	chat, err := c.ChatByJID(ctx, groupChat)
	if err != nil || chat == nil {
		t.Fatalf("chat = %+v, %v", chat, err)
	}
	if chat.Name != "Crew of two" {
		t.Errorf("chat name = %q, want the new subject persisted before the event", chat.Name)
	}
}

func TestJoinedGroupAndPhotosBecomeGroupEvents(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	fake.EmitJoinedGroup(groupChat.String(), sendPeer.String(), "invite")
	joined, _ := waitEvent[GroupChanged](t, sub, time.Second)
	if joined.Kind != GroupJoin || joined.Group != groupChat || joined.Sender != sendPeer {
		t.Errorf("event = %+v, want our join with the inviter", joined)
	}

	fake.EmitPicture(groupChat.String(), "picture-1", false)
	photo, _ := waitEvent[GroupChanged](t, sub, time.Second)
	if photo.Kind != GroupPhoto || photo.Group != groupChat {
		t.Errorf("event = %+v, want the group photo change", photo)
	}

	// A person's picture is still contact news, not group news.
	fake.EmitPicture(sendPeer.String(), "picture-2", false)
	contact, _ := waitEvent[ContactChanged](t, sub, time.Second)
	if contact.User != sendPeer || contact.AvatarID != "picture-2" {
		t.Errorf("event = %+v, want the contact's new avatar id", contact)
	}
}
