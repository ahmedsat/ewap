# ewap

**Easy WhatsApp** — a Go library that wraps
[`go.mau.fi/whatsmeow`](https://github.com/tulir/whatsmeow) behind an
account-first, offline-first API.

```go
app, _ := ewap.Open(ctx, "wa.db")
acc, _ := app.Account(ctx, "+201234567890")
chats, _ := acc.Chats(ctx, ewap.ListOptions{})
```

The design lives in [`docs/PLAN.md`](docs/PLAN.md).

## Status

Completed M0–M9. Released v0.1.0.

**Key features**
- Account‑first API with one SQLite file holding many accounts.
- Offline‑first reads of chats/messages/contacts.
- Wraps [`go.mau.fi/whatsmeow`](https://github.com/tulir/whatsmeow) behind a clean
  event bus (typed `ewap.Event`s). No whatsmeow structs leak into public
  code.
- Real‑world example CLI at `examples/cli` covering pairing, chat lists, sends,
  reads, groups, and live event streaming.
- Rigorous hardening:
  - `go test -race ./...` passes.
  - Leak‑free `Stop`/`Close` (verified with `goleak`).
  - Fuzz targets (`ParseJID`, message parser, media metadata) with regression
    corpus.
  - `golangci‑lint run ./...` passes.

**Getting started**

```go
// Open or create the database.
app, err := ewap.Open(ctx, "wa.db", ewap.WithLogger(logger))
defer app.Close()

// List what is in this file.
for _, a := range app.Accounts(ctx) {
    fmt.Println(a.Phone, a.Label, a.State)
}

// Pick an existing account.
acc, err := app.Account(ctx, "+201234567890")
if err := acc.Start(ctx); err != nil { return err }

// Or pair a new one.
acc, err = app.NewAccount(ctx, ewap.AccountOptions{Label: "work"})
qr, err := acc.PairQR(ctx)              // <-chan types.PairQR
for frame := range qr { render(frame.Code) }
if err := acc.WaitPaired(ctx); err != nil { return err }
// or: code, expires, err := acc.PairPhone(ctx, "+201234567890")

// Reads come from the local store.
chats, _ := acc.Chats(ctx, ewap.ListOptions{UnreadOnly: true})
msgs, _ := acc.Messages(ctx, chatJID, ewap.Page{Limit: 30})

// Actions go to WhatsApp.
acc.MarkRead(ctx, chatJID, msgs[0].ID)
acc.SetTyping(ctx, chatJID, true)
acc.SendText(ctx, chatJID, "hello")
acc.Reply(ctx, chatJID, msgs[0].ID, "got it")
acc.SendMedia(ctx, chatJID, ewap.File("photo.jpg"), ewap.ReplyingTo(msgs[0].ID))

// React to live traffic.
for ev := range acc.Subscribe().C {
    switch e := ev.(type) {
    case ewap.IncomingMessage:
        fmt.Println(e.Message.Sender, e.Message.Body)
    case ewap.Receipt:
        fmt.Println("read:", e.MessageIDs)
    }
}
```

**Example CLI**

`examples/cli` is a thin consumer that proves the UX. It does not contain
library logic.

```sh
ewap [--db PATH] [--account REF] <command>

commands:
  accounts                 list accounts in the DB
  login [--phone NUM]      pair a new account (QR by default)
  logout                   unlink the selected account
  chats [--unread]         list chats
  messages --chat JID      list messages (newest first)
  read --chat JID [--last] mark one or the whole chat read
  send --chat JID --text T send text
  reply --chat JID --id ID --text T
  send-file --chat JID --file PATH [--caption T]
  listen                   print events as JSON lines
  groups ...               group subcommands
```

Default DB: `./ewap.db` or `$EWAP_DB`. If multiple accounts exist and
`--account` is omitted, the CLI prompts.
