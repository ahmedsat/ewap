package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
	waTypes "go.mau.fi/whatsmeow/types"
)

func openMemory(t *testing.T) *store.SQLStore {
	t.Helper()
	st, err := store.OpenSQLite(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedDevice(t *testing.T, st *store.SQLStore, user string, device uint8) *store.Device {
	t.Helper()
	ctx := context.Background()
	d, err := st.NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	d.SetJID(waTypes.NewADJID(user, 0, device))
	if err := st.SaveDevice(ctx, d); err != nil {
		t.Fatalf("SaveDevice: %v", err)
	}
	return d
}

func TestOpenMigratesAndCloses(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)

	var version int
	if err := st.DB().QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 1 {
		t.Fatalf("user_version = %d, want 1", version)
	}

	for _, table := range []string{
		"ewap_accounts", "ewap_chats", "ewap_messages",
		"ewap_message_edits", "ewap_reactions", "ewap_contacts", "ewap_kv",
	} {
		var name string
		err := st.DB().QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}

	if err := st.SetKV(ctx, "acct", "cursor", []byte("42")); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	value, err := st.GetKV(ctx, "acct", "cursor")
	if err != nil {
		t.Fatalf("GetKV: %v", err)
	}
	if string(value) != "42" {
		t.Fatalf("GetKV = %q, want 42", value)
	}
	missing, err := st.GetKV(ctx, "acct", "nope")
	if err != nil || missing != nil {
		t.Fatalf("GetKV missing = %v, %v; want nil, nil", missing, err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := st.GetKV(ctx, "acct", "cursor"); !errors.Is(err, store.ErrClosed) {
		t.Fatalf("GetKV after Close = %v, want ErrClosed", err)
	}
}

func TestListAccountsMergesDevicesAndMeta(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)

	seedDevice(t, st, "201111111111", 1)
	seedDevice(t, st, "202222222222", 1)

	created := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	if err := st.PutAccountMeta(ctx, store.AccountRecord{
		JID:       "201111111111@s.whatsapp.net",
		Phone:     "+201111111111",
		Label:     "work",
		CreatedAt: created,
	}); err != nil {
		t.Fatalf("PutAccountMeta: %v", err)
	}

	accounts, err := st.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	if len(accounts) != 2 {
		t.Fatalf("len(accounts) = %d, want 2", len(accounts))
	}
	if accounts[0].Phone != "+201111111111" || accounts[0].Label != "work" {
		t.Fatalf("account[0] = %+v, want work/+201111111111", accounts[0])
	}
	if !accounts[0].Paired {
		t.Fatalf("account[0].Paired = false, want true")
	}
	if !accounts[0].CreatedAt.Equal(created) {
		t.Fatalf("CreatedAt = %v, want %v", accounts[0].CreatedAt, created)
	}
	// The second account has no overlay, so its label falls back to the phone.
	if accounts[1].Label != "+202222222222" {
		t.Fatalf("account[1].Label = %q, want phone fallback", accounts[1].Label)
	}

	userJID, err := types.ParseUserJID("+201111111111")
	if err != nil {
		t.Fatalf("ParseUserJID: %v", err)
	}
	dev, err := st.DeviceByUser(ctx, userJID)
	if err != nil {
		t.Fatalf("DeviceByUser: %v", err)
	}
	if dev == nil || dev.UserJID().String() != "201111111111@s.whatsapp.net" {
		t.Fatalf("DeviceByUser = %v, want user JID", dev)
	}

	if err := st.DeleteAccountMeta(ctx, "201111111111@s.whatsapp.net"); err != nil {
		t.Fatalf("DeleteAccountMeta: %v", err)
	}
	accounts, err = st.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts after delete: %v", err)
	}
	if accounts[0].Label != "+201111111111" {
		t.Fatalf("label after delete = %q, want phone fallback", accounts[0].Label)
	}
}

func TestKVIsIsolatedPerAccount(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)

	if err := st.SetKV(ctx, "a@s.whatsapp.net", "cursor", []byte("1")); err != nil {
		t.Fatalf("SetKV(a): %v", err)
	}
	if err := st.SetKV(ctx, "b@s.whatsapp.net", "cursor", []byte("2")); err != nil {
		t.Fatalf("SetKV(b): %v", err)
	}

	a, err := st.GetKV(ctx, "a@s.whatsapp.net", "cursor")
	if err != nil || string(a) != "1" {
		t.Fatalf("GetKV(a) = %q, %v; want 1", a, err)
	}
	b, err := st.GetKV(ctx, "b@s.whatsapp.net", "cursor")
	if err != nil || string(b) != "2" {
		t.Fatalf("GetKV(b) = %q, %v; want 2", b, err)
	}

	if err := st.DeleteKV(ctx, "a@s.whatsapp.net", "cursor"); err != nil {
		t.Fatalf("DeleteKV(a): %v", err)
	}
	if a, err := st.GetKV(ctx, "a@s.whatsapp.net", "cursor"); err != nil || a != nil {
		t.Fatalf("GetKV(a) after delete = %q, %v; want nil, nil", a, err)
	}
	if b, err := st.GetKV(ctx, "b@s.whatsapp.net", "cursor"); err != nil || string(b) != "2" {
		t.Fatalf("GetKV(b) after deleting a = %q, %v; want 2", b, err)
	}
}

func TestTouchAccount(t *testing.T) {
	ctx := context.Background()
	st := openMemory(t)
	seedDevice(t, st, "201111111111", 1)

	jid := "201111111111@s.whatsapp.net"
	if err := st.PutAccountMeta(ctx, store.AccountRecord{
		JID:       jid,
		Phone:     "+201111111111",
		Label:     "work",
		CreatedAt: time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("PutAccountMeta: %v", err)
	}

	touched := time.Date(2026, 11, 12, 9, 30, 0, 0, time.UTC)
	if err := st.TouchAccount(ctx, jid, touched); err != nil {
		t.Fatalf("TouchAccount: %v", err)
	}
	accounts, err := st.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	if !accounts[0].LastConnectedAt.Equal(touched) {
		t.Fatalf("LastConnectedAt = %v, want %v", accounts[0].LastConnectedAt, touched)
	}
	if !accounts[0].CreatedAt.Equal(time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("CreatedAt changed: %v", accounts[0].CreatedAt)
	}
}

func TestOpenCreatesPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wa.db")
	st, err := store.OpenSQLite(context.Background(), path, nil)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = st.Close() }()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permissions = %o, want 600", perm)
	}

	var mode string
	if err := st.DB().QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}
