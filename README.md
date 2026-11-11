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

Early. The current milestone is M0/M1: package skeleton, SQLite store, and the
`App`/`Account` handles.
