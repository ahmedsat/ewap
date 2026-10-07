package ewap

import (
	"errors"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// TestTranslateQR covers the one-to-many mapping: a single upstream QR event
// becomes one QRReceived per code, in order, with the rotation metadata the
// renderer needs.
func TestTranslateQR(t *testing.T) {
	got := Translate(&events.QR{Codes: []string{"a", "b", "c"}})
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	for i, ev := range got {
		qr, ok := ev.(QRReceived)
		if !ok {
			t.Fatalf("event %d = %T, want QRReceived", i, ev)
		}
		if qr.QR.Index != i || qr.QR.Count != 3 {
			t.Errorf("frame %d: index=%d count=%d", i, qr.QR.Index, qr.QR.Count)
		}
		if qr.QR.Code != string(rune('a'+i)) {
			t.Errorf("frame %d: code = %q", i, qr.QR.Code)
		}
		if qr.QR.ExpiresIn <= 0 {
			t.Errorf("frame %d: ExpiresIn = %v", i, qr.QR.ExpiresIn)
		}
	}

	// An empty rotation produces nothing rather than an empty frame: the
	// client must not wake subscribers for a QR that does not exist.
	if got := Translate(&events.QR{}); len(got) != 0 {
		t.Errorf("empty QR produced %d events", len(got))
	}
}

func TestTranslateLifecycle(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want Event
	}{
		{"connected", &events.Connected{}, ConnectedEvent{}},
		{"disconnected", &events.Disconnected{}, DisconnectedEvent{}},
		{"stream_replaced", &events.StreamReplaced{},
			DisconnectedEvent{Reason: ErrStreamReplaced}},
		{"pair_success", &events.PairSuccess{ID: types.NewJID("1234567890", types.DefaultUserServer)},
			PairSuccess{Phone: "1234567890"}},
		{"logged_out_stream", &events.LoggedOut{Reason: events.ConnectFailureGeneric},
			LoggedOutEvent{Reason: "stream:error", Permanent: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Translate(tc.in)
			if len(got) != 1 {
				t.Fatalf("len = %d, want 1", len(got))
			}
			if !eventEqual(got[0], tc.want) {
				t.Errorf("got %#v, want %#v", got[0], tc.want)
			}
		})
	}

	// The connect-time logout is checked by prefix only: its Reason embeds
	// upstream's human-readable text, which is not part of our contract.
	t.Run("logged_out_connect", func(t *testing.T) {
		got := Translate(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})
		if len(got) != 1 {
			t.Fatalf("len = %d", len(got))
		}
		lo, ok := got[0].(LoggedOutEvent)
		if !ok {
			t.Fatalf("event = %T, want LoggedOutEvent", got[0])
		}
		if !strings.HasPrefix(lo.Reason, "connect failure: 401") {
			t.Errorf("Reason = %q, want prefix %q", lo.Reason, "connect failure: 401")
		}
		if !lo.Permanent {
			t.Error("Permanent = false, want true")
		}
	})
}

// TestTranslateBanIsStructured matters: a ban must arrive as a BanError the
// lifecycle can errors.As, not as a string it would have to compare.
func TestTranslateBanIsStructured(t *testing.T) {
	for _, raw := range []any{
		&events.TemporaryBan{Code: events.TempBanReason(2), Expire: time.Hour},
		&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureTempBanned},
		&events.ConnectFailure{Reason: events.ConnectFailureTempBanned, Message: "nope"},
	} {
		got := Translate(raw)
		if len(got) != 1 {
			t.Fatalf("%T: len = %d", raw, len(got))
		}
		de, ok := got[0].(DisconnectedEvent)
		if !ok {
			t.Fatalf("%T: event = %T, want DisconnectedEvent", raw, got[0])
		}
		var ban *BanError
		if !errors.As(de.Reason, &ban) {
			t.Errorf("%T: reason = %v, want BanError", raw, de.Reason)
		}
	}
}

// TestTranslateLogoutsAreTerminal: the two connect failures that mean "the
// session is gone" must surface as LoggedOutEvent so the state machine lands
// in StateLoggedOut, not in a retry loop.
func TestTranslateLogoutsAreTerminal(t *testing.T) {
	for _, reason := range []events.ConnectFailureReason{
		events.ConnectFailureLoggedOut,
		events.ConnectFailureMainDeviceGone,
	} {
		got := Translate(&events.ConnectFailure{Reason: reason, Message: "gone"})
		if len(got) != 1 {
			t.Fatalf("len = %d", len(got))
		}
		lo, ok := got[0].(LoggedOutEvent)
		if !ok {
			t.Fatalf("event = %T, want LoggedOutEvent", got[0])
		}
		if !lo.Permanent {
			t.Errorf("%v: Permanent = false, want true", reason)
		}
	}
}

// TestTranslateIgnoresUnknown: whatsmeow emits dozens of event types we do
// not surface; they must vanish rather than become "unknown" noise.
// TestTranslateContactFacts covers the profile facts that end up folded
// into the contact table (docs/api-design.md §14).
func TestTranslateContactFacts(t *testing.T) {
	wantContact := func(t *testing.T, raw any, check func(ContactChanged) bool) ContactChanged {
		t.Helper()
		got := Translate(raw)
		if len(got) != 1 {
			t.Fatalf("Translate(%T) = %d events, want 1", raw, len(got))
		}
		cc, ok := got[0].(ContactChanged)
		if !ok {
			t.Fatalf("event = %T, want ContactChanged", got[0])
		}
		if cc.User != parsePeer {
			t.Errorf("user = %s, want %s", cc.User, parsePeer)
		}
		if !check(cc) {
			t.Errorf("event = %+v, unexpected fields", cc)
		}
		return cc
	}

	wantContact(t, &events.PushName{JID: parsePeer, NewPushName: "Zoe"},
		func(cc ContactChanged) bool { return cc.PushName == "Zoe" })
	wantContact(t, &events.UserAbout{JID: parsePeer, Status: "soup"},
		func(cc ContactChanged) bool { return cc.About == "soup" })
	wantContact(t, &events.Picture{JID: parsePeer, PictureID: "pic-1"},
		func(cc ContactChanged) bool { return cc.AvatarID == "pic-1" && !cc.PictureRemoved })
	wantContact(t, &events.Picture{JID: parsePeer, Remove: true},
		func(cc ContactChanged) bool { return cc.PictureRemoved && cc.AvatarID == "" })
	wantContact(t, &events.Blocklist{Changes: []events.BlocklistChange{
		{JID: parsePeer, Action: events.BlocklistChangeActionBlock},
	}}, func(cc ContactChanged) bool { return cc.Blocked != nil && *cc.Blocked })
	wantContact(t, &events.Blocklist{Changes: []events.BlocklistChange{
		{JID: parsePeer, Action: events.BlocklistChangeActionUnblock},
	}}, func(cc ContactChanged) bool { return cc.Blocked != nil && !*cc.Blocked })

	// A "modify" action means whatsmeow re-requests the whole list; it
	// carries no entries, so it must not surface as a refresh for anyone.
	if got := Translate(&events.Blocklist{Action: events.BlocklistActionModify}); len(got) != 0 {
		t.Errorf("modify action = %v events, want none", len(got))
	}
}

func TestTranslateIgnoresUnknown(t *testing.T) {
	if got := Translate(&events.HistorySync{}); got != nil {
		t.Errorf("HistorySync translated to %#v, want nil", got)
	}
	if got := Translate(struct{}{}); got != nil {
		t.Errorf("arbitrary value translated to %#v, want nil", got)
	}
	if got := Translate(nil); got != nil {
		t.Errorf("nil translated to %#v, want nil", got)
	}
}

// eventEqual compares two events for the cases above: a deep-equal would
// also work but would silently start passing for the wrong reason if a field
// were added later, so the switch is explicit on purpose.
func eventEqual(a, b Event) bool {
	switch x := a.(type) {
	case ConnectedEvent:
		_, ok := b.(ConnectedEvent)
		return ok
	case DisconnectedEvent:
		y, ok := b.(DisconnectedEvent)
		return ok && errors.Is(x.Reason, y.Reason)
	case LoggedOutEvent:
		y, ok := b.(LoggedOutEvent)
		return ok && x.Reason == y.Reason && x.Permanent == y.Permanent
	case PairSuccess:
		y, ok := b.(PairSuccess)
		return ok && x.Phone == y.Phone
	default:
		return false
	}
}

// TestTranslateGroupChanges covers the fan-out: one group metadata node can
// carry a new subject, a new topic, a join and a settings flip at once, and
// an app wants each as its own event. The group photo branch matters too —
// the same upstream Picture event means different things for a group and a
// person.
func TestTranslateGroupChanges(t *testing.T) {
	group := types.NewJID("120363012345678901", types.GroupServer)
	sender := types.NewJID("15550001234", types.DefaultUserServer)
	at := time.Now().UTC().Truncate(time.Second)

	got := Translate(&events.GroupInfo{
		JID:       group,
		Sender:    &sender,
		Timestamp: at,
		Name:      &types.GroupName{Name: "Crew"},
		Topic:     &types.GroupTopic{Topic: "plans"},
		Join:      []types.JID{sender},
		Announce:  &types.GroupAnnounce{IsAnnounce: true},
	})
	wantKinds := []GroupChangeKind{GroupSubject, GroupTopic, GroupJoin, GroupSettings}
	if len(got) != len(wantKinds) {
		t.Fatalf("len = %d, want %d (%v)", len(got), len(wantKinds), got)
	}
	for i, ev := range got {
		e, ok := ev.(GroupChanged)
		if !ok {
			t.Fatalf("event %d = %T, want GroupChanged", i, ev)
		}
		if e.Kind != wantKinds[i] {
			t.Errorf("event %d kind = %v, want %v", i, e.Kind, wantKinds[i])
		}
		if e.Group != group || e.Sender != sender || !e.Timestamp.Equal(at) {
			t.Errorf("event %d = %+v, want the group, the sender and the wire's timestamp", i, e)
		}
	}
	if subj := got[0].(GroupChanged); subj.Subject != "Crew" {
		t.Errorf("subject = %q, want Crew", subj.Subject)
	}
	if topic := got[1].(GroupChanged); topic.Topic != "plans" {
		t.Errorf("topic = %q, want plans", topic.Topic)
	}
	if join := got[2].(GroupChanged); len(join.Participants) != 1 || join.Participants[0] != sender {
		t.Errorf("join = %+v, want the joining member", join)
	}

	// A deleted group has no vocabulary of its own: "we left" is the
	// closest honest rendering, and it tells an app to refetch the list.
	deleted := Translate(&events.GroupInfo{JID: group, Delete: &types.GroupDelete{Deleted: true}})
	if len(deleted) != 1 {
		t.Fatalf("deleted group produced %d events, want 1", len(deleted))
	}
	if e := deleted[0].(GroupChanged); e.Kind != GroupLeave || e.Group != group {
		t.Errorf("event = %+v, want the group reported as gone", e)
	}

	// Our own join carries no wire timestamp rather than a made-up one.
	joined := Translate(&events.JoinedGroup{
		Reason:    "invite",
		GroupInfo: types.GroupInfo{JID: group},
		Sender:    &sender,
	})
	if len(joined) != 1 {
		t.Fatalf("joined produced %d events, want 1", len(joined))
	}
	if e := joined[0].(GroupChanged); e.Kind != GroupJoin || e.Group != group || e.Sender != sender || !e.Timestamp.IsZero() {
		t.Errorf("event = %+v, want our join with the inviter and no invented timestamp", e)
	}

	photo := Translate(&events.Picture{JID: group, PictureID: "picture-1"})
	if e, ok := photo[0].(GroupChanged); !ok || e.Kind != GroupPhoto {
		t.Errorf("group picture = %#v, want GroupPhoto", photo[0])
	}
	person := Translate(&events.Picture{JID: sender, PictureID: "picture-2"})
	if e, ok := person[0].(ContactChanged); !ok || e.AvatarID != "picture-2" {
		t.Errorf("contact picture = %#v, want ContactChanged with the new id", person[0])
	}
}
