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

func TestGroupInfoEventFansOutJoin(t *testing.T) {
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

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	member := waTypes.NewJID("202222222200", waTypes.DefaultUserServer)
	conn.Emit(engine.GroupInfo{JID: group, Join: []waTypes.JID{member}, Timestamp: time.Now()})

	got := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupJoin && gc.Group == group && len(gc.Participants) == 1 && gc.Participants[0] == member
	})
	gc := got.(GroupChanged)
	if gc.Group != group || gc.Kind != GroupJoin {
		t.Fatalf("GroupChanged = %+v", gc)
	}
}

func TestGroupInfoEventFansOutMembershipChanges(t *testing.T) {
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

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	leavee := waTypes.NewJID("222222222200", waTypes.DefaultUserServer)
	promotee := waTypes.NewJID("232222222200", waTypes.DefaultUserServer)

	conn.Emit(engine.GroupInfo{JID: group, Leave: []waTypes.JID{leavee}})
	leaveEv := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupLeave && gc.Group == group
	})
	if leaveEv.(GroupChanged).Kind != GroupLeave {
		t.Fatalf("expected GroupLeave, got %v", leaveEv)
	}

	conn.Emit(engine.GroupInfo{JID: group, Promote: []waTypes.JID{promotee}})
	promoteEv := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupPromote && gc.Group == group
	})
	if promoteEv.(GroupChanged).Kind != GroupPromote {
		t.Fatalf("expected GroupPromote, got %v", promoteEv)
	}
}

func TestGroupInfoEventFansOutSubjectTopicSettings(t *testing.T) {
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

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	subject := "project-x"
	topic := "release train"

	conn.Emit(engine.GroupInfo{JID: group, Subject: &subject, Timestamp: time.Now()})
	subjectEv := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupSubject && gc.Group == group
	})
	if got := subjectEv.(GroupChanged).Subject; got != subject {
		t.Fatalf("subject = %q, want %q", got, subject)
	}

	conn.Emit(engine.GroupInfo{JID: group, Topic: &topic, Timestamp: time.Now()})
	topicEv := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupTopic && gc.Group == group
	})
	if got := topicEv.(GroupChanged).Topic; got != topic {
		t.Fatalf("topic = %q, want %q", got, topic)
	}

	// Admin-only-messaging toggled off: a settings change whose new value is
	// false must still fan out.
	conn.Emit(engine.GroupInfo{JID: group, Announce: engine.Ptr(false), Timestamp: time.Now()})
	settingsEv := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupSettings && gc.Group == group
	})
	if got := settingsEv.(GroupChanged).Announce; got == nil || *got != false {
		t.Fatalf("announce = %v, want pointer to false", got)
	}

	conn.Emit(engine.GroupInfo{JID: group, Locked: engine.Ptr(true), Timestamp: time.Now()})
	lockedEv := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupSettings && gc.Group == group
	})
	if got := lockedEv.(GroupChanged).Locked; got == nil || *got != true {
		t.Fatalf("locked = %v, want pointer to true", got)
	}
}

func TestJoinedGroupEmitsGroupJoin(t *testing.T) {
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

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	conn.Emit(engine.JoinedGroup{GroupInfo: engine.GroupInfo{JID: group}, Reason: "invite", Type: "new"})

	got := waitEvent(t, sub, func(ev Event) bool {
		gc, ok := ev.(GroupChanged)
		return ok && gc.Kind == GroupJoin && gc.Group == group
	})
	if got.(GroupChanged).Kind != GroupJoin {
		t.Fatalf("expected GroupJoin, got %v", got)
	}
}

func TestGroupOpsHitEngine(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	member := waTypes.NewJID("202222222200", waTypes.DefaultUserServer)

	if _, err := acc.CreateGroup(ctx, "new group", []types.JID{member}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if n := conn.CallCount("CreateGroup"); n != 1 {
		t.Fatalf("CreateGroup calls = %d, want 1", n)
	}
	if _, err := acc.JoinGroup(ctx, "CODE"); err != nil {
		t.Fatalf("JoinGroup: %v", err)
	}
	if n := conn.CallCount("JoinGroup"); n != 1 {
		t.Fatalf("JoinGroup calls = %d, want 1", n)
	}
	if err := acc.LeaveGroup(ctx, group); err != nil {
		t.Fatalf("LeaveGroup: %v", err)
	}
	if n := conn.CallCount("LeaveGroup"); n != 1 {
		t.Fatalf("LeaveGroup calls = %d, want 1", n)
	}
	if err := acc.SetGroupSubject(ctx, group, "new subject"); err != nil {
		t.Fatalf("SetGroupSubject: %v", err)
	}
	if n := conn.CallCount("SetGroupSubject"); n != 1 {
		t.Fatalf("SetGroupSubject calls = %d, want 1", n)
	}
	if err := acc.SetGroupPhoto(ctx, group, []byte("png")); err != nil {
		t.Fatalf("SetGroupPhoto: %v", err)
	}
	if n := conn.CallCount("SetGroupPhoto"); n != 1 {
		t.Fatalf("SetGroupPhoto calls = %d, want 1", n)
	}
	if err := acc.AddParticipants(ctx, group, []types.JID{member}); err != nil {
		t.Fatalf("AddParticipants: %v", err)
	}
	if n := conn.CallCount("AddParticipants"); n != 1 {
		t.Fatalf("AddParticipants calls = %d, want 1", n)
	}
	if err := acc.RemoveParticipants(ctx, group, []types.JID{member}); err != nil {
		t.Fatalf("RemoveParticipants: %v", err)
	}
	if n := conn.CallCount("RemoveParticipants"); n != 1 {
		t.Fatalf("RemoveParticipants calls = %d, want 1", n)
	}
	if err := acc.Promote(ctx, group, []types.JID{member}); err != nil {
		t.Fatalf("Promote: %v", err)
	}
	if n := conn.CallCount("Promote"); n != 1 {
		t.Fatalf("Promote calls = %d, want 1", n)
	}
	if err := acc.Demote(ctx, group, []types.JID{member}); err != nil {
		t.Fatalf("Demote: %v", err)
	}
	if n := conn.CallCount("Demote"); n != 1 {
		t.Fatalf("Demote calls = %d, want 1", n)
	}
	if _, err := acc.GroupInviteLink(ctx, group); err != nil {
		t.Fatalf("GroupInviteLink: %v", err)
	}
	if n := conn.CallCount("GroupInviteLink"); n != 1 {
		t.Fatalf("GroupInviteLink calls = %d, want 1", n)
	}
}

func TestTypingAndPresenceMapFromEngineEvents(t *testing.T) {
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

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	member := waTypes.NewJID("202222222200", waTypes.DefaultUserServer)

	conn.Emit(engine.ChatPresence{Chat: group, Sender: member, State: waTypes.ChatPresenceComposing})
	tp := waitEvent(t, sub, func(ev Event) bool {
		t, ok := ev.(Typing)
		return ok && t.Typing
	})
	if tp.(Typing).Typing != true {
		t.Fatalf("Typing = %+v, want composing", tp)
	}

	conn.Emit(engine.Presence{From: member, Unavailable: false, LastSeen: time.Now()})
	pp := waitEvent(t, sub, func(ev Event) bool {
		p, ok := ev.(PresenceChanged)
		return ok && p.User == member && p.Online
	})
	if pp.(PresenceChanged).Online != true {
		t.Fatalf("PresenceChanged = %+v, want online", pp)
	}
}

func TestMentionEveryoneExpandsFromRoster(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t)
	conn := useFake(t, app)
	acc := seedPaired(t, app, "201111111111", "work")

	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, acc, types.AccountConnected)

	group := waTypes.NewJID("12345678901234", waTypes.GroupServer)
	member := waTypes.NewJID("202222222200", waTypes.DefaultUserServer)
	conn.GetGroupInfoResult = &engine.GroupInfo{JID: group, Subject: engine.Ptr("team"), Participants: []*engine.GroupParticipant{{JID: member}}}

	info, err := acc.GroupInfo(ctx, group)
	if err != nil {
		t.Fatalf("GroupInfo: %v", err)
	}
	if info == nil || info.Subject != "team" {
		t.Fatalf("GroupInfo = %+v", info)
	}
	if len(info.Participants) != 1 || info.Participants[0].JID != member {
		t.Fatalf("GroupInfo participants = %+v", info.Participants)
	}

	spec := types.SendSpec{MentionEveryone: true}
	mentions := acc.resolveMentions(ctx, group, spec)
	if len(mentions) != 1 || mentions[0] != member {
		t.Fatalf("mentions = %v, want [%v]", mentions, member)
	}

	explicit := types.SendSpec{Mentions: []types.JID{member}}
	if got := acc.resolveMentions(ctx, group, explicit); len(got) != 1 || got[0] != member {
		t.Fatalf("explicit mentions = %v", got)
	}
}

func TestLiveMessageBumpsUnreadAndMarkChatReadClears(t *testing.T) {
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

	sender := testSender(1)
	conn.Emit(msgEvent("MSG-U1", "unread one", sender, false))
	waitEvent(t, sub, func(ev Event) bool {
		im, ok := ev.(IncomingMessage)
		return ok && im.Message.ID == "MSG-U1"
	})
	conn.Emit(msgEvent("MSG-U2", "unread two", sender, false))
	waitEvent(t, sub, func(ev Event) bool {
		im, ok := ev.(IncomingMessage)
		return ok && im.Message.ID == "MSG-U2"
	})

	chats, err := acc.Chats(ctx, types.ListOptions{})
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	if len(chats) != 1 {
		t.Fatalf("Chats returned %d chats, want 1", len(chats))
	}
	if chats[0].Unread != 2 {
		t.Fatalf("unread = %d, want 2", chats[0].Unread)
	}

	if err := acc.MarkChatRead(ctx, testChat()); err != nil {
		t.Fatalf("MarkChatRead: %v", err)
	}
	chats, err = acc.Chats(ctx, types.ListOptions{})
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	if chats[0].Unread != 0 {
		t.Fatalf("unread = %d after MarkChatRead, want 0", chats[0].Unread)
	}
}

func TestOutgoingMessageDoesNotBumpUnread(t *testing.T) {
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

	conn.Emit(&engine.MessageEvent{
		Message: types.Message{
			ID:        "MSG-OUT",
			Chat:      testChat(),
			Sender:    acc.JID(),
			Outgoing:  true,
			Timestamp: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC),
			Type:      types.MessageText,
			Body:      "sent from another device",
			Status:    types.StatusSent,
		},
	})
	waitEvent(t, sub, func(ev Event) bool {
		im, ok := ev.(IncomingMessage)
		return ok && im.Message.ID == "MSG-OUT"
	})

	chats, err := acc.Chats(ctx, types.ListOptions{UnreadOnly: true})
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	if len(chats) != 0 {
		t.Fatalf("unread chats = %d, want 0", len(chats))
	}
}
