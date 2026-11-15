package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ahmedsat/ewap"

	qrterminal "github.com/mdp/qrterminal"
)

func cmdLogin(ctx context.Context, dbPath string, args []string) error {
	fs := cmdFlagSet("login", "ewap [--db PATH] login [--phone NUM] [--label NAME]")
	phone := fs.String("phone", "", "phone number with country code; pairs with a code instead of a QR")
	label := fs.String("label", "", "label for the new account (defaults to the phone number)")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "login takes no positional arguments")
	}

	app, err := openApp(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()

	acc, err := app.NewAccount(ctx, ewap.AccountOptions{Label: *label})
	if err != nil {
		return fmt.Errorf("create account: %w", err)
	}
	defer acc.Stop()

	if err := acc.Start(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}

	if *phone != "" {
		code, expiry, err := acc.PairPhone(ctx, *phone)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "pairing code for %s: %s (valid for %s)\n",
			*phone, code, time.Until(expiry).Round(time.Second))
		fmt.Fprintln(os.Stderr, "enter it on your phone: Settings > Linked devices > Link a device > Link with phone number")
		if err := acc.WaitPaired(ctx); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "paired: %s\n", acc.Me().Phone)
		return nil
	}

	// QR pairing. The frame channel closes when the QR link ends, but it
	// only carries QR codes — the outcome (success/failure) is reported on
	// the event bus. Subscribe before PairQR so no event is missed.
	sub := acc.Subscribe(ewap.BlockOnFull())
	defer sub.Close()

	frames, err := acc.PairQR(ctx)
	if err != nil {
		return fmt.Errorf("qr: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		defer close(done)
		for ev := range sub.C {
			switch ev.(type) {
			case ewap.PairSuccess:
				done <- nil
				return
			case ewap.PairFailed:
				done <- ev.(ewap.PairFailed).Err
				return
			case ewap.LoggedOut:
				done <- fmt.Errorf("logged out during pairing")
				return
			}
		}
		done <- fmt.Errorf("pairing ended without success (code expired, rejected, or link closed)")
	}()

	// Render QR frames until the link ends. The frames channel closes on
	// success, failure, timeout, or cancellation.
	for frame := range frames {
		fmt.Fprintf(os.Stderr, "\nscan with WhatsApp > Settings > Linked devices (frame %d, expires in %s)\n\n",
			frame.Index+1, frame.ExpiresIn.Round(time.Second))
		qrterminal.GenerateHalfBlock(frame.Code, qrterminal.M, os.Stdout)
	}

	if err := <-done; err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "paired: %s\n", acc.Me().Phone)
	return nil
}

func cmdLogout(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("logout", "ewap [--db PATH] [--account REF] logout")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "logout takes no arguments")
	}
	app, err := openApp(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()
	acc, err := resolveAccount(ctx, app, ref)
	if err != nil {
		return err
	}
	phone := acc.Me().Phone
	if err := acc.Logout(ctx); err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	fmt.Fprintf(os.Stderr, "unlinked %s\n", phone)
	return nil
}
