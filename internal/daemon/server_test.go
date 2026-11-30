package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ahmedsat/ewap"
)

type fakeApp struct {
	status   ewap.Status
	send     func(context.Context, ewap.SendTextRequest) (ewap.SendResult, error)
	logout   func(context.Context) error
	message  ewap.StoredMessage
	messages []ewap.StoredMessage
	versions []ewap.StoredMessage
	query    ewap.MessageQuery
	err      error
}

func (f *fakeApp) Status() ewap.Status { return f.status }
func (f *fakeApp) SendText(ctx context.Context, req ewap.SendTextRequest) (ewap.SendResult, error) {
	if f.send != nil {
		return f.send(ctx, req)
	}
	return ewap.SendResult{}, nil
}
func (f *fakeApp) Logout(ctx context.Context) error {
	if f.logout != nil {
		return f.logout(ctx)
	}
	return nil
}
func (f *fakeApp) GetMessage(context.Context, string) (ewap.StoredMessage, error) {
	return f.message, f.err
}
func (f *fakeApp) ListMessages(_ context.Context, query ewap.MessageQuery) ([]ewap.StoredMessage, error) {
	f.query = query
	return f.messages, f.err
}
func (f *fakeApp) MessageVersions(context.Context, string) ([]ewap.StoredMessage, error) {
	return f.versions, f.err
}

func TestStatus(t *testing.T) {
	s := New(Config{Addr: "127.0.0.1:0", App: &fakeApp{status: ewap.Status{LoggedIn: true, Connected: true, Device: "1@s.whatsapp.net"}}})
	r := httptest.NewRequest(http.MethodGet, "/status", nil)
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got ewap.Status
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.LoggedIn || !got.Connected || got.Device != "1@s.whatsapp.net" {
		t.Fatalf("unexpected status: %+v", got)
	}
}

func TestSendTextNotLoggedIn(t *testing.T) {
	s := New(Config{Addr: "127.0.0.1:0", App: &fakeApp{send: func(context.Context, ewap.SendTextRequest) (ewap.SendResult, error) {
		return ewap.SendResult{}, ewap.ErrNotLoggedIn
	}}})
	r := httptest.NewRequest(http.MethodPost, "/send/text", strings.NewReader(`{"to":"123","text":"hi"}`))
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got errorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Code != "not_logged_in" {
		t.Fatalf("unexpected code: %+v", got)
	}
}

func TestSendTextOK(t *testing.T) {
	ts := time.Unix(100, 0).UTC()
	s := New(Config{Addr: "127.0.0.1:0", App: &fakeApp{send: func(_ context.Context, req ewap.SendTextRequest) (ewap.SendResult, error) {
		if req.To != "123" || req.Text != "hi" {
			t.Fatalf("unexpected req: %+v", req)
		}
		return ewap.SendResult{MessageID: "mid", Timestamp: ts}, nil
	}}})
	r := httptest.NewRequest(http.MethodPost, "/send/text", strings.NewReader(`{"to":"123","text":"hi"}`))
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got sendTextResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.MessageID != "mid" || !got.Timestamp.Equal(ts) {
		t.Fatalf("unexpected resp: %+v", got)
	}
}

func TestMessagesEndpoint(t *testing.T) {
	msg := ewap.StoredMessage{
		ID: "m1", Chat: "chat@s.whatsapp.net", Direction: ewap.DirectionIncoming,
		Type: ewap.MessageTypeText, Text: "hello", Status: ewap.MessageStatusReceived,
		Timestamp: time.Unix(100, 0).UTC(),
	}
	app := &fakeApp{messages: []ewap.StoredMessage{msg}}
	s := New(Config{Addr: "127.0.0.1:0", App: app})
	r := httptest.NewRequest(http.MethodGet, "/messages?chat=chat%40s.whatsapp.net&type=text&limit=5&asc=1", nil)
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if app.query.Chat != "chat@s.whatsapp.net" || app.query.Type != ewap.MessageTypeText ||
		app.query.Limit != 5 || !app.query.Ascending {
		t.Fatalf("unexpected query: %+v", app.query)
	}
	var got []ewap.StoredMessage
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "m1" {
		t.Fatalf("unexpected messages: %+v", got)
	}
}

func TestMessageEndpoints(t *testing.T) {
	msg := ewap.StoredMessage{ID: "m1", Type: ewap.MessageTypeText, Text: "hello"}
	app := &fakeApp{message: msg, versions: []ewap.StoredMessage{msg, {ID: "m1", Version: 2, Text: "edited"}}}
	s := New(Config{Addr: "127.0.0.1:0", App: app})

	for _, path := range []string{"/message?id=m1", "/message/versions?id=m1"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		s.server.Handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", path, w.Code, w.Body.String())
		}
	}

	r := httptest.NewRequest(http.MethodGet, "/message", nil)
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing id status=%d body=%s", w.Code, w.Body.String())
	}

	app.err = ewap.ErrNotFound
	r = httptest.NewRequest(http.MethodGet, "/message?id=missing", nil)
	w = httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestMessagesInvalidSince(t *testing.T) {
	s := New(Config{Addr: "127.0.0.1:0", App: &fakeApp{}})
	r := httptest.NewRequest(http.MethodGet, "/messages?since=not-a-time", nil)
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
