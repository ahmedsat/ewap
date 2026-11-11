// Package ewap is an easy, account-first WhatsApp library built on top of
// go.mau.fi/whatsmeow.
//
// Open a database, pick an account, and read or send messages:
//
//	app, err := ewap.Open(ctx, "wa.db")
//	if err != nil { return err }
//	defer app.Close()
//
//	acc, err := app.Account(ctx, "+201234567890")
//	if err != nil { return err }
//
//	chats, err := acc.Chats(ctx, ewap.ListOptions{})
//
// Reads come from the local store; actions go to WhatsApp. See docs/PLAN.md
// for the full design.
package ewap
