package whatslog

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
)

// capture wraps a slog logger with a JSON handler writing into a buffer, so
// tests can assert on the records the adapter emits.
func capture(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	return slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

// levels runs the four waLog methods and asserts the adapter forwarded the
// levels and formatted messages 1:1, so one test pins the whole mapping.
func levels(t *testing.T, l Logger) {
	t.Helper()
	log, buf := capture(t)
	l.log = log
	l.Debugf("debug %d", 1)
	l.Infof("info %d", 2)
	l.Warnf("warn %d", 3)
	l.Errorf("error %d", 4)

	// The JSON handler writes one object per line, not an array.
	var recs []struct {
		Level slog.Level `json:"level"`
		Msg   string     `json:"msg"`
	}
	dec := json.NewDecoder(bytes.NewReader(buf.Bytes()))
	for dec.More() {
		var rec struct {
			Level slog.Level `json:"level"`
			Msg   string     `json:"msg"`
		}
		if err := dec.Decode(&rec); err != nil {
			t.Fatalf("decode record: %v", err)
		}
		recs = append(recs, rec)
	}
	if len(recs) != 4 {
		t.Fatalf("records = %d, want 4", len(recs))
	}
	for i, want := range []struct {
		lvl slog.Level
		msg string
	}{{slog.LevelDebug, "debug 1"}, {slog.LevelInfo, "info 2"}, {slog.LevelWarn, "warn 3"}, {slog.LevelError, "error 4"}} {
		if recs[i].Level != want.lvl || recs[i].Msg != want.msg {
			t.Errorf("record %d = %s %q, want %s %q", i, recs[i].Level, recs[i].Msg, want.lvl, want.msg)
		}
	}
}

// TestLevelsMapOneToOne guards the mapping apps rely on to route ewap logs
// through their own slog level filters.
func TestLevelsMapOneToOne(t *testing.T) {
	levels(t, Logger{})
}

func TestSubPrefixesNestedModules(t *testing.T) {
	l := Logger{}
	sub := l.Sub("client").(*Logger)
	inner := sub.Sub("conn").(*Logger)
	if inner.mod != "client/conn" {
		t.Fatalf("mod = %q, want %q", inner.mod, "client/conn")
	}

	// The prefix lands on the message, so a formatter can slice on "] ".
	log, buf := capture(t)
	inner.log = log
	inner.Infof("hello %s", "world")
	var rec struct {
		Msg string `json:"msg"`
	}
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rec.Msg != "[client/conn] hello world" {
		t.Errorf("msg = %q, want %q", rec.Msg, "[client/conn] hello world")
	}
}

// TestNewDefaultsToSlogDefault keeps the nil-logger path honest: a caller
// that passes no logger still gets a usable adapter.
func TestNewDefaultsToSlogDefault(t *testing.T) {
	l, ok := New(nil).(*Logger)
	if !ok || l == nil || l.log == nil {
		t.Fatalf("New(nil) = %#v, want a Logger backed by slog.Default()", l)
	}
}
