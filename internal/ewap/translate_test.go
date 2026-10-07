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
