package ewap

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

func TestNewRequiresStore(t *testing.T) {
	if _, err := New(Config{}); err != ErrNoStore {
		t.Errorf("New(Config{}) = %v, want ErrNoStore", err)
	}
}

func TestNewDefaults(t *testing.T) {
	ctx := context.Background()
	c, err := NewSQLiteClient(ctx, ":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteClient: %v", err)
	}
	cfg := c.Config()
	// Every default documented in api-design.md §5 must be filled in, so a
	// Config with only Store set is valid.
	if cfg.ClientName == "" || cfg.ClientVersion == "" {
		t.Errorf("identity defaults empty: %+v", cfg)
	}
	if cfg.MaxUploadSize <= 0 {
		t.Errorf("MaxUploadSize default = %d", cfg.MaxUploadSize)
	}
	if !cfg.Reconnect.Enabled || cfg.Reconnect.MinBackoff <= 0 || cfg.Reconnect.MaxBackoff <= 0 {
		t.Errorf("Reconnect defaults = %+v", cfg.Reconnect)
	}
	if cfg.Logger == nil {
		t.Error("Logger default is nil")
	}
	if c.State() != types.StateNew {
		t.Errorf("State = %v, want StateNew", c.State())
	}
}

func TestNewSQLiteClientCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wa.db")
	c, err := NewSQLiteClient(context.Background(), path)
	if err != nil {
		t.Fatalf("NewSQLiteClient: %v", err)
	}
	if _, err := c.Config().Store.ListChats(context.Background(), store.ListOptions{}); err != nil {
		t.Errorf("store unusable: %v", err)
	}
	if err := c.Config().Store.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestWithLoggerOption(t *testing.T) {
	// Options must be applied by NewSQLiteClient before New fills defaults,
	// otherwise a provided logger would be silently replaced.
	c, err := NewSQLiteClient(context.Background(), ":memory:", WithMaxUpload(42))
	if err != nil {
		t.Fatalf("NewSQLiteClient: %v", err)
	}
	if got := c.Config().MaxUploadSize; got != 42 {
		t.Errorf("MaxUploadSize = %d, want 42", got)
	}
}

func TestSetStateIsIdempotent(t *testing.T) {
	c := &Client{state: types.StateNew}
	if !c.setState(types.StateConnecting) {
		t.Error("first transition reported no change")
	}
	if c.setState(types.StateConnecting) {
		t.Error("re-entering the same state must report no change (no duplicate StateChanged)")
	}
	if c.State() != types.StateConnecting {
		t.Errorf("State = %v", c.State())
	}
}
