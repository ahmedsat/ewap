package ewap

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
	"github.com/ahmedsat/ewap/types"
)

var (
	groupChat   = mustJID("120363033333333333@g.us")
	groupMember = mustJID("15550007777@s.whatsapp.net")
)

// TestGroupCallsReachTheTransport walks the whole group surface in order and
// checks the arguments each call carried, plus the typed errors the guards
// produce instead of an IQ round trip.
func TestGroupCallsReachTheTransport(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()

	created, err := c.CreateGroup(ctx, "Crew", []types.JID{sendPeer, groupMember},
		types.WithDisappearingTimer(time.Hour))
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if created.IsEmpty() {
		t.Fatal("CreateGroup returned no JID")
	}
	if !reflect.DeepEqual(fake.DisappearingTimers, []time.Duration{time.Hour}) {
		t.Errorf("disappearing timers = %v, want [1h]", fake.DisappearingTimers)
	}
	// The chat list shows the group before its first message exists.
	if chat, err := c.ChatByJID(ctx, created); err != nil || chat == nil {
		t.Fatalf("created chat = %+v, %v", chat, err)
	} else if chat.Name != "Crew" || chat.Type != types.ChatGroup {
		t.Errorf("created chat = %+v, want name Crew of type group", chat)
	}

	if _, err := c.GetGroupInfo(ctx, groupChat); err != nil {
		t.Errorf("GetGroupInfo: %v", err)
	}
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"add", func() error { return c.AddParticipants(ctx, groupChat, []types.JID{groupMember}) }},
		{"remove", func() error { return c.RemoveParticipants(ctx, groupChat, []types.JID{groupMember}) }},
		{"promote", func() error { return c.PromoteParticipants(ctx, groupChat, []types.JID{groupMember}) }},
		{"demote", func() error { return c.DemoteParticipants(ctx, groupChat, []types.JID{groupMember}) }},
		{"subject", func() error { return c.SetGroupSubject(ctx, groupChat, "Renamed") }},
		{"topic", func() error { return c.SetGroupTopic(ctx, groupChat, "plans") }},
		{"photo", func() error { return c.SetGroupPhoto(ctx, groupChat, []byte{0x89, 'P', 'N', 'G'}) }},
	} {
		if err := tc.run(); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	link, err := c.GetGroupInviteLink(ctx, groupChat)
	if err != nil || link == "" {
		t.Fatalf("GetGroupInviteLink = %q, %v", link, err)
	}
	joined, err := c.JoinGroupWithLink(ctx, link)
	if err != nil || joined.IsEmpty() {
		t.Fatalf("JoinGroupWithLink = %v, %v", joined, err)
	}
	if err := c.LeaveGroup(ctx, groupChat); err != nil {
		t.Errorf("LeaveGroup: %v", err)
	}

	var actions []string
	for _, call := range fake.GroupCalls {
		actions = append(actions, call.Action)
	}
	want := []string{
		"create", "info", "add", "remove", "promote", "demote",
		"subject", "topic", "photo", "invite_link", "join", "leave",
	}
	if !reflect.DeepEqual(actions, want) {
		t.Errorf("group calls = %v, want %v", actions, want)
	}
	if calls := fake.GroupCalls; len(calls) >= 3 {
		if calls[2].Group != groupChat || !reflect.DeepEqual(calls[2].IDs, []types.JID{groupMember}) {
			t.Errorf("add call = %+v, want the group and the member", calls[2])
		}
		if calls[0].Arg != "Crew" || len(calls[0].IDs) != 2 {
			t.Errorf("create call = %+v, want subject Crew and 2 participants", calls[0])
		}
		if calls[10].Action != "join" || calls[10].Arg != link {
			t.Errorf("join call = %+v, want the link we just fetched", calls[10])
		}
	}

	// A phone number where a group belongs fails locally.
	if _, err := c.GetGroupInfo(ctx, sendChat); !errors.Is(err, ErrInvalidJID) {
		t.Errorf("GetGroupInfo on a DM = %v, want ErrInvalidJID", err)
	}
	// A failing server call stays matchable through the wrapper.
	fake.GroupErr = errors.New("server said no")
	if err := c.SetGroupTopic(ctx, groupChat, "x"); !errors.Is(err, fake.GroupErr) {
		t.Errorf("SetGroupTopic = %v, want the transport's error", err)
	}
	fake.GroupErr = nil

	// Stopped clients have no transport to call.
	c.Stop()
	if _, err := c.GetGroupInfo(ctx, groupChat); !errors.Is(err, ErrNotConnected) {
		t.Errorf("GetGroupInfo while stopped = %v, want ErrNotConnected", err)
	}
}

// TestGetGroupInfoFlattensTheRoster covers the conversion into the JSON-safe
// model and the name backfill that makes ResolveName work for groups.
func TestGetGroupInfoFlattensTheRoster(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	ingest(t, c, fake, groupChat, sendPeer, "G1", "anyone about?")

	fake.SetGroupInfo(whatstest.GroupInfo{
		Subject:              "Crew of two",
		Topic:                "weekend plans",
		Owner:                sendPeer.String(),
		Announce:             true,
		ParticipantVersionID: "9f2c",
		Participants: []whatstest.GroupMember{
			{JID: ownSender.String(), SuperAdmin: true, Name: "me"},
			{JID: sendPeer.String(), Admin: true},
		},
	})

	info, err := c.GetGroupInfo(ctx, groupChat)
	if err != nil {
		t.Fatalf("GetGroupInfo: %v", err)
	}
	if info.JID != groupChat || info.Subject != "Crew of two" || info.Topic != "weekend plans" {
		t.Errorf("info = %+v, want the canned header fields", info)
	}
	if info.Owner != sendPeer || !info.Announce {
		t.Errorf("owner = %v announce = %v, want the owner and announce mode", info.Owner, info.Announce)
	}
	if info.ParticipantVersionID != "9f2c" || info.ParticipantCount != 2 {
		t.Errorf("version = %q count = %d, want 9f2c and 2", info.ParticipantVersionID, info.ParticipantCount)
	}
	if len(info.Participants) != 2 {
		t.Fatalf("participants = %+v, want 2", info.Participants)
	}
	if !info.Participants[0].Admin || !info.Participants[0].SuperAdmin {
		t.Errorf("participant 0 = %+v, want an admin (super admins are admins)", info.Participants[0])
	}
	if !info.Participants[1].Admin || info.Participants[1].SuperAdmin {
		t.Errorf("participant 1 = %+v, want a plain admin", info.Participants[1])
	}

	chat, err := c.ChatByJID(ctx, groupChat)
	if err != nil || chat == nil {
		t.Fatalf("chat = %+v, %v", chat, err)
	}
	if chat.Name != "Crew of two" {
		t.Errorf("chat name = %q, want the subject to backfill it", chat.Name)
	}
	if chat.Type != types.ChatGroup {
		t.Errorf("chat type = %v, want group: the row was born from a message", chat.Type)
	}
	if got := c.ResolveName(ctx, groupChat); got != "Crew of two" {
		t.Errorf("ResolveName = %q, want the subject", got)
	}
}

func TestMentionEveryoneExpandsTheGroupRoster(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fake.SetGroupInfo(whatstest.GroupInfo{
		Subject: "Crew",
		Participants: []whatstest.GroupMember{
			{JID: sendPeer.String()},
			{JID: groupMember.String()},
			{JID: ownSender.String()},
		},
	})

	if _, err := c.SendText(ctx, groupChat, "hi all", types.MentionEveryone()); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	ext := sent[0].Msg.GetExtendedTextMessage()
	if ext == nil || ext.GetContextInfo() == nil {
		t.Fatalf("message = %v, want an extended text message carrying the mentions", sent[0].Msg)
	}
	mentioned := ext.GetContextInfo().GetMentionedJID()
	if len(mentioned) != 3 {
		t.Errorf("mentioned %v, want the three roster members", mentioned)
	}
	want := map[string]bool{sendPeer.String(): true, groupMember.String(): true, ownSender.String(): true}
	for _, j := range mentioned {
		if !want[j] {
			t.Errorf("mentioned %q, not on the roster", j)
		}
	}
}
