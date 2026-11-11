package ewap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ahmedsat/ewap"
	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
	waTypes "go.mau.fi/whatsmeow/types"
)

func openApp(t *testing.T) *ewap.App {
	t.Helper()
	app, err := ewap.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app
}

func seedAccount(t *testing.T, app *ewap.App, user, label string) {
	t.Helper()
	ctx := context.Background()
	d, err := app.Store().NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	d.SetJID(waTypes.NewADJID(user, 0, 1))
	if err := app.Store().SaveDevice(ctx, d); err != nil {
		t.Fatalf("SaveDevice: %v", err)
	}
	if err := app.Store().PutAccountMeta(ctx, store.AccountRecord{
		JID:       user + "@s.whatsapp.net",
		Phone:     "+" + user,
		Label:     label,
		CreatedAt: time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("PutAccountMeta: %v", err)
	}
}

func TestAccountsAndResolution(t *testing.T) {
	ctx := context.Background()
	app := openApp(t)
	seedAccount(t, app, "201111111111", "work")
	seedAccount(t, app, "202222222222", "home")

	accounts, err := app.Accounts(ctx)
	if err != nil {
		t.Fatalf("Accounts: %v", err)
	}
	if len(accounts) != 2 {
		t.Fatalf("len(accounts) = %d, want 2", len(accounts))
	}
	if accounts[0].Phone != "+201111111111" {
		t.Fatalf("accounts[0].Phone = %q, want +201111111111", accounts[0].Phone)
	}

	cases := []string{
		"+201111111111",
		"201111111111",
		"201111111111@s.whatsapp.net",
		"work",
		"#1",
		"1",
	}
	for _, ref := range cases {
		acc, err := app.Account(ctx, ref)
		if err != nil {
			t.Fatalf("Account(%q): %v", ref, err)
		}
		if got := acc.Me().Phone; got != "+201111111111" {
			t.Fatalf("Account(%q).Phone = %q", ref, got)
		}
	}

	if _, err := app.Account(ctx, "missing"); !errors.Is(err, ewap.ErrAccountNotFound) {
		t.Fatalf("Account(missing) = %v, want ErrAccountNotFound", err)
	}
	if _, err := app.Account(ctx, "#9"); !errors.Is(err, ewap.ErrAccountNotFound) {
		t.Fatalf("Account(#9) = %v, want ErrAccountNotFound", err)
	}
}

func TestAmbiguousLabel(t *testing.T) {
	ctx := context.Background()
	app := openApp(t)
	seedAccount(t, app, "201111111111", "same")
	seedAccount(t, app, "202222222222", "same")

	if _, err := app.Account(ctx, "same"); !errors.Is(err, ewap.ErrAmbiguousAccount) {
		t.Fatalf("Account(same) = %v, want ErrAmbiguousAccount", err)
	}
}

func TestNewAccountIsUnpairedAndNotListed(t *testing.T) {
	ctx := context.Background()
	app := openApp(t)

	acc, err := app.NewAccount(ctx, ewap.AccountOptions{Label: "new phone"})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	me := acc.Me()
	if me.Paired {
		t.Fatalf("new account is paired")
	}
	if me.State != types.AccountWaitingForPair {
		t.Fatalf("state = %v, want waiting-for-pair", me.State)
	}
	if me.Label != "new phone" {
		t.Fatalf("label = %q, want %q", me.Label, "new phone")
	}
	if !me.JID.IsEmpty() {
		t.Fatalf("JID = %v, want empty", me.JID)
	}

	accounts, err := app.Accounts(ctx)
	if err != nil {
		t.Fatalf("Accounts: %v", err)
	}
	if len(accounts) != 0 {
		t.Fatalf("len(accounts) = %d, want 0 before pairing", len(accounts))
	}
}

func TestClosedApp(t *testing.T) {
	ctx := context.Background()
	app := openApp(t)
	if err := app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := app.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := app.Accounts(ctx); !errors.Is(err, ewap.ErrAppClosed) {
		t.Fatalf("Accounts after Close = %v, want ErrAppClosed", err)
	}
	if _, err := app.Account(ctx, "x"); !errors.Is(err, ewap.ErrAppClosed) {
		t.Fatalf("Account after Close = %v, want ErrAppClosed", err)
	}
}
