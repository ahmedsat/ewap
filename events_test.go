package ewap

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/util/jsontime"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	a, err := New(Config{
		DBPath:   filepath.Join(t.TempDir(), "ewap.db"),
		MediaDir: filepath.Join(t.TempDir(), "media"),
		QROut:    io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestHandleEventMapsTypesAndPersists(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	chat := types.JID{User: "chat", Server: types.GroupServer}
	sender := types.JID{User: "sender", Server: types.DefaultUserServer}
	device := types.JID{User: "device", Server: types.DefaultUserServer}
	ts := time.Unix(100, 0).UTC()

	gotPair := make(chan PairSuccessEvent, 1)
	a.OnPairSuccess(func(_ context.Context, evt PairSuccessEvent) { gotPair <- evt })
	a.handleEvent(&events.PairSuccess{ID: device, LID: sender, BusinessName: "Biz", Platform: "android"})
	select {
	case evt := <-gotPair:
		if evt.Device != device.String() || evt.BusinessName != "Biz" || evt.Platform != "android" {
			t.Fatalf("unexpected pair event: %+v", evt)
		}
	default:
		t.Fatal("no pair success event")
	}
	if status := a.Status(); !status.LoggedIn || status.Device != device.String() {
		t.Fatalf("unexpected status after pair: %+v", status)
	}

	gotConnected := make(chan ConnectedEvent, 1)
	a.OnConnected(func(_ context.Context, evt ConnectedEvent) { gotConnected <- evt })
	a.handleEvent(&events.Connected{})
	select {
	case <-gotConnected:
	default:
		t.Fatal("no connected event")
	}
	if !a.Status().Connected {
		t.Fatal("status should be connected")
	}

	gotMessage := make(chan MessageEvent, 1)
	a.OnMessage(func(_ context.Context, evt MessageEvent) { gotMessage <- evt })
	a.handleEvent(&events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender},
			ID:            "msg-1",
			Timestamp:     ts,
		},
		Message: &waE2E.Message{Conversation: proto.String("hello")},
	})
	select {
	case evt := <-gotMessage:
		if evt.ID != "msg-1" || evt.Text != "hello" || evt.Direction != DirectionIncoming || evt.From != sender.String() {
			t.Fatalf("unexpected message event: %+v", evt)
		}
	default:
		t.Fatal("no message event")
	}
	stored, err := a.GetMessage(ctx, "msg-1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Text != "hello" || stored.Type != MessageTypeText {
		t.Fatalf("unexpected stored message: %+v", stored)
	}

	gotReceipt := make(chan ReceiptEvent, 1)
	a.OnReceipt(func(_ context.Context, evt ReceiptEvent) { gotReceipt <- evt })
	a.handleEvent(&events.Receipt{
		MessageSource: types.MessageSource{Chat: chat, Sender: sender},
		MessageIDs:    []types.MessageID{"msg-1"},
		Timestamp:     ts,
		Type:          types.ReceiptTypeRead,
	})
	select {
	case evt := <-gotReceipt:
		if evt.Type != string(types.ReceiptTypeRead) || len(evt.MessageIDs) != 1 || evt.MessageIDs[0] != "msg-1" {
			t.Fatalf("unexpected receipt event: %+v", evt)
		}
	default:
		t.Fatal("no receipt event")
	}
	stored, err = a.GetMessage(ctx, "msg-1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != MessageStatusRead {
		t.Fatalf("status=%s, want read", stored.Status)
	}

	gotPicture := make(chan PictureEvent, 1)
	a.OnPicture(func(_ context.Context, evt PictureEvent) { gotPicture <- evt })
	a.handleEvent(&events.Picture{JID: sender, Author: sender, Timestamp: ts, Remove: true, PictureID: "pic-1"})
	select {
	case evt := <-gotPicture:
		if evt.JID != sender.String() || !evt.Removed || evt.PictureID != "pic-1" {
			t.Fatalf("unexpected picture event: %+v", evt)
		}
	default:
		t.Fatal("no picture event")
	}

	gotBlocklist := make(chan BlocklistEvent, 1)
	a.OnBlocklist(func(_ context.Context, evt BlocklistEvent) { gotBlocklist <- evt })
	a.handleEvent(&events.Blocklist{Changes: []events.BlocklistChange{{
		JID:    sender,
		Action: events.BlocklistChangeActionBlock,
	}}})
	select {
	case evt := <-gotBlocklist:
		if len(evt.Changes) != 1 || evt.Changes[0].Action != "block" || evt.Changes[0].JID != sender.String() {
			t.Fatalf("unexpected blocklist event: %+v", evt)
		}
	default:
		t.Fatal("no blocklist event")
	}

	ends := ts.Add(time.Hour)
	gotTimelock := make(chan AccountTimelockEvent, 1)
	a.OnAccountTimelock(func(_ context.Context, evt AccountTimelockEvent) { gotTimelock <- evt })
	a.handleEvent(&events.NotifyAccountReachoutTimelock{
		EnforcementType:     "test",
		IsActive:            true,
		TimeEnforcementEnds: jsontime.UnixString{Time: ends},
	})
	select {
	case evt := <-gotTimelock:
		if !evt.IsActive || !evt.TimeEnforcementEnds.Equal(ends) {
			t.Fatalf("unexpected timelock event: %+v", evt)
		}
	default:
		t.Fatal("no timelock event")
	}
	status := a.Status()
	if !status.Restricted || !status.RestrictionEnds.Equal(ends) {
		t.Fatalf("unexpected restricted status: %+v", status)
	}
}

func TestStatusJSONRestriction(t *testing.T) {
	end := time.Unix(200, 0).UTC()
	in := Status{LoggedIn: true, Connected: true, Device: "1@s.whatsapp.net", Restricted: true, RestrictionEnds: end}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Status
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Restricted || !out.RestrictionEnds.Equal(end) {
		t.Fatalf("unexpected round trip: %s -> %+v", b, out)
	}
	b2, err := json.Marshal(Status{LoggedIn: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b2), "restriction_ends") {
		t.Fatalf("inactive restriction should omit ends: %s", b2)
	}
}

func TestSafeCallbackDispatch(t *testing.T) {
	a := newTestApp(t)
	called := false
	stop := a.OnConnected(func(context.Context, ConnectedEvent) { panic("handler failed") })
	defer stop()
	a.OnConnected(func(context.Context, ConnectedEvent) { called = true })
	a.handleEvent(&events.Connected{})
	if !called {
		t.Fatal("panic in one handler prevented other handlers")
	}
}
