package ewap

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
)

// TestSetTypingSendsTheRightChatState is the M7 acceptance test: typing and
// un-typing must reach the transport as composing and paused, for the right
// chat, with the text media kind (not the voice-recording one).
func TestSetTypingSendsTheRightChatState(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	if err := c.SetTyping(ctx, sendChat, true); err != nil {
		t.Fatalf("SetTyping(true): %v", err)
	}
	if err := c.SetTyping(ctx, sendChat, false); err != nil {
		t.Fatalf("SetTyping(false): %v", err)
	}

	want := []whatstest.ChatState{
		{Chat: sendChat, State: "composing", Media: ""},
		{Chat: sendChat, State: "paused", Media: ""},
	}
	if !reflect.DeepEqual(fake.ChatStates, want) {
		t.Errorf("chat states = %+v, want %+v", fake.ChatStates, want)
	}
}

func TestSetOnlineAndSubscribePresence(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	if err := c.SetOnline(ctx, true); err != nil {
		t.Fatalf("SetOnline(true): %v", err)
	}
	if err := c.SetOnline(ctx, false); err != nil {
		t.Fatalf("SetOnline(false): %v", err)
	}
	if err := c.SubscribePresence(ctx, sendPeer); err != nil {
		t.Fatalf("SubscribePresence: %v", err)
	}
	if len(fake.Presences) != 2 || string(fake.Presences[0]) != "available" || string(fake.Presences[1]) != "unavailable" {
		t.Errorf("presences = %v, want available then unavailable", fake.Presences)
	}
	if len(fake.Subscribed) != 1 || fake.Subscribed[0] != sendPeer {
		t.Errorf("subscribed = %v, want [%v]", fake.Subscribed, sendPeer)
	}

	c.Stop()
	if err := c.SetTyping(ctx, sendChat, true); !errors.Is(err, ErrNotConnected) {
		t.Errorf("SetTyping while stopped = %v, want ErrNotConnected", err)
	}
	if err := c.SetOnline(ctx, true); !errors.Is(err, ErrNotConnected) {
		t.Errorf("SetOnline while stopped = %v, want ErrNotConnected", err)
	}
}

// TestIncomingTypingAndPresenceReachSubscribers is the other half: the wire
// side, where a composing flag and a last-seen stamp become our events.
func TestIncomingTypingAndPresenceReachSubscribers(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()

	fake.EmitTyping(sendChat.String(), sendPeer.String(), true)
	typing, _ := waitEvent[Typing](t, sub, time.Second)
	if typing.Chat != sendChat || typing.Sender != sendPeer || !typing.Typing {
		t.Errorf("typing = %+v, want us composing in %v from %v", typing, sendChat, sendPeer)
	}

	seen := time.Now().UTC().Add(-2 * time.Minute)
	fake.EmitPresence(sendPeer.String(), false, seen)
	away, _ := waitEvent[PresenceChanged](t, sub, time.Second)
	if away.User != sendPeer || away.Online {
		t.Errorf("presence = %+v, want %v offline", away, sendPeer)
	}
	if !away.LastSeen.Equal(seen) {
		t.Errorf("last seen = %v, want %v", away.LastSeen, seen)
	}

	fake.EmitPresence(sendPeer.String(), true, time.Time{})
	back, _ := waitEvent[PresenceChanged](t, sub, time.Second)
	if !back.Online || !back.LastSeen.IsZero() {
		t.Errorf("presence = %+v, want online with no last-seen stamp", back)
	}
}
