# ewap — implementation plan

**Status:** normative · **Applies to:** the library at the module root
(`package ewap`) and its support packages · **Related:** `api-design.md` is
the target API; follow `style-guide.md` for every line of code.

This plan is the ordered, verifiable path from the current prototype (root
`package main` files) to the library described in `api-design.md`. Each
milestone has **acceptance criteria** — concrete `go test`-able outcomes — and
a **"definition of done"** list. Do not skip verification.

---

## 0. Recap: where we are

- Repo root is a **prototype**: `main.go`, `client.go`, `logger.go`,
  `utils.go` in `package main`.
- `go.mod` pins `github.com/mdp/qrterminal/v3`, `gioui.org` (GUI experiment,
  to be removed), `github.com/mattn/go-sqlite3`, and a local `replace` of
  `go.mau.fi/whatsmeow => ../whatsmeow`.
- The prototype's `Client` wraps whatsmeow directly, prints raw events, dumps
  unknown events to JSON files, and has no reconnect/pairing UX.

Everything below replaces that.

---

## 1. Milestones at a glance

| # | Milestone | Delivers | Depends on |
|---|---|---|---|
| M0 | Restructure repository | Clean tree, CI green | — |
| M1 | Store + config bootstrap | SQLite store, config, constructor, `NewSQLiteClient` | M0 |
| M2 | Lifecycle + pairing | State machine, Start/Stop, reconnect, QR & pairing-code | M1 |
| M3 | Event bus | `Event` set, `Subscribe`, `On*`, dispatch loop, whatsmeow translator | M2 |
| M4 | Message ingest + text send | `types.Message` normalization, `SendText`, receipts | M3 |
| M5 | Media | Upload/download pipeline, `SendMedia`, `MediaProgress`, cache | M4 |
| M6 | History & contacts | Chat list, message paging, contacts, offline cache | M4 |
| M7 | Groups + presence | Group ops, typing, presence, read receipts | M5 |
| M8 | Robustness & observability | Backoff hardening, slog→waLog, tests, benchmarks | M7 |
| M9 | Example CLI | `examples/cli` mirroring today's usage on the new API | M8 |
| M10 | Prep for v1 | CHANGELOG, README, API freeze check | M9 |

Web UI milestones are separate — see `web-ui.md`.

---

## 2. Prerequisites and environment

- Go ≥ 1.26 (current `go.mod` declares `go 1.26.3`).
- whatsmeow checkout at `../whatsmeow` (local replace). **We may patch it**;
  each upstream change must: (a) be a small, self-contained addition we need
  for an API, (b) follow upstream's own style, (c) be listed in
  `docs/implementation-plan.md` §"Upstream patches" below.
- Test commands (used in every milestone's acceptance criteria):

```sh
go build ./...
go vet ./...
go test ./... -race
```

Lint (`golangci-lint run ./...`) is required once configured (M0).

---

## 3. M0 — Restructure repository

**Goals:** turn the prototype repo into a library repo that is buildable and
CI-clean with the future tree already in place.

**Steps**

1. Move the prototype UDP example out of the way:
   `mkdir -p examples/cli` then move `main.go` (becomes
   `examples/cli/main.go`) — the prototype keeps working under `examples/cli`
   with `package main` for the duration of M0, then gets rewritten in M9.
2. Delete root `client.go`, `logger.go`, `utils.go`; create the new package
   skeleton:
   ```
   client.go       package ewap (Client, New, NewSQLiteClient)
   config.go
   state.go
   events.go       (Event interface + closures)
   eventbus.go
   translate.go    (whatsmeow → ewap mapping; moved under internal in M3)
   errors.go
   log.go          (slog adapter to waLog)
   store/store.go  (package store; interfaces + type stubs)
   store/sqlite.go (OpenSQLite, Device())
   types/types.go  (package types; model structs)
   types/jid.go
   ```
3. Prune `go.mod`: drop `gioui.org`, `qrterminal/v3`; add `golang.org/x/net` if
   needed later (proxy/WS). Keep `mattn/go-sqlite3` and the whatsmeow replace.
   Run `go mod tidy`.
4. Configure tooling:
   - `.golangci.yml` (see `style-guide.md` §Linting).
   - `Makefile` targets: `build`, `test`, `lint`, `fmt`.
   - GitHub Actions workflow `ci.yml`: `go vet`, `go test ./... -race`,
     `golangci-lint`.
5. Add `LICENSE` header convention note to `style-guide.md`.

**Definition of done**

- `go build ./...` and `go vet ./...` are clean on an empty skeleton.
- `examples/cli` still builds and runs with today's behavior.

---

## 4. M1 — Store + config bootstrap

**Goals:** a working SQLite store and the `NewSQLiteClient` entry point, so
apps no longer hand-wire `sql.Open` + `sqlstore.NewWithDB` (today's
`main.go` lines 31–40).

**Steps**

1. `store/sqlite.go`: implement `OpenSQLite(ctx, path, logger)`.
   - Open `database/sql` with `?_foreign_keys=on`, `PRAGMA journal_mode=WAL`.
   - Create whatsmeow's container via `sqlstore.NewWithDB`; run
     `container.Upgrade(ctx)`.
   - Run our own `CREATE TABLE IF NOT EXISTS` for `messages`,
     `message_edits`, `chats`, `contacts`, `kv` (schema in `store/schema.go`).
     `message_edits(message_id, seq, body, edited_at)` holds the edit trail
     (see `api-design.md` §4.4/§11).
   - Hold a `*store.Device` for `Device()`.
2. `store/store.go`: define internal interfaces the library depends on
   (see `api-design.md` §11). Implement the SQLite backend for every method.
3. `config.go` + `client.go`: `Config`, `ClientOption`, `New`, and the
   convenience `NewSQLiteClient(ctx, path, opts...)`. Client at this point
   only holds config + store + state; `Start` is stubbed to return
   `ErrNotImplemented` (removed in M2).
4. `log.go`: slog→waLog adapter (`internal/whatslog` if it exists by then, else
   unexported in root). Verify whatsmeow logging shows up under the chosen
   slog level.

**Acceptance criteria**

```sh
go test ./store/... -v   # OpenSQLite on :memory: auto-migrates, kv/messages/chats round-trip,
                        # Device() nil until the first SaveDevice, Close() idempotent
go test ./... -race
```

- `NewSQLiteClient(ctx, "wa.db")` returns a client and creates the file.

---

## 5. M2 — Lifecycle + pairing

**Goals:** the state machine from `api-design.md` §5/§6 with real connection,
QR, and pairing-code flows.

**Steps**

1. `state.go`: `ClientState` constants, `String()`, internal `setState` that
   emits `StateChanged` (bus from M3 — stub a minimal internal notifier here
   you'll replace).
2. `client.go`:
   - `Start`: load/store device; if no device session exists, connect anyway
     and swallow into `StateWaitingForPair` (QR events will arrive). Real
     connect via `whatsmeow.NewClient(store.Device(), log)` and
     `client.ConnectContext(ctx)`.
   - `Stop`: `Disconnect()`, remove event handler, cancel background context.
   - `Restart`, `WaitForState`, `State`.
3. `reconnect.go`: goroutine that, on `events.Disconnected` (and nonfatal
   socket error), transitions `StateConnecting → StateBackoff → StateConnecting`
   with exponential backoff + jitter (policy from `Config.Reconnect`).
   Fatal events (`LoggedOut`, `TemporaryBan`, `StreamReplaced`) transition to
   the terminal states and stop the loop.
4. `pair.go`:
   - `SubscribePairQR(ctx)` → forwards `events.QR` frames as `PairQR`.
   - `PairWithCode(ctx, phone)` → `client.PairPhone`, map errors.
   - Wait on `WaitForState(ctx, StateConnected)` to expose "paired" UX.

**Acceptance criteria**

```go
// integration-ish (live not required): use a fake whatsmeow client later;
// until then, unit tests for the state graph + a manual smoke test.
go test ./...
```

- Manual smoke: delete `wa.db`, `Start`, observe QR frames via
  `SubscribePairQR`, scan with phone, observe `StateConnected`.
- `WaitForState` unblocks on the right state and times out with `ctx.Err()`.

---

## 6. M3 — Event bus

**Goals:** the closed `Event` set, subscriptions, dispatch loop, and the
translator that maps every whatsmeow event to one ewap event.

**Steps**

1. `events.go`: define `Event` + all concrete events from `api-design.md` §7
   (with `EventName()` strings, `JSON`-friendly fields).
   **Landed as `internal/ewap/events.go` + root aliases** — the definition
   has to sit next to the translator (AGENTS.md: `internal/ewap` is the only
   file naming whatsmeow events), otherwise root <-> internal would be an
   import cycle. The public names are unchanged.
2. `eventbus.go`: implement `Subscribe`, `On*` helpers, `Subscription.Close`,
   `DropOldest`/`BlockOnFull`, and the single dispatch goroutine. Enforce
   §7.1 policy. Count dropped events into a logger counter.
3. `internal/ewap/translate.go` (move/rename from root `translate.go`):
   implement the mapping table in `api-design.md` §14. This file is the only
   one that names whatsmeow event types.
4. `persist.go`: as events are translated, upsert into the store (messages,
   receipts→status, contacts, chats) so history stays consistent.
   **Lands with M4 step 1** — until messages exist there is nothing to
   upsert, and the ingest path is where the transaction lives.

**Acceptance criteria**

```go
go test ./... -race    # bus tests: fan-out, drop-oldest, close semantics, order
```

- Test: 10k synthetic events through the bus; assert order per sender, no
  panics on subscriber mid-dispatch unsubscribe, channels close on `Stop`.
- Test: `translate` table unit tests feed a canned whatsmeow event → expect an
  exact ewap event.

---

## 7. M4 — Message ingest + text send

**Goals:** incoming messages become `types.Message`; `SendText` works end to
end, with receipts updating status.

**Steps**

1. Message ingest:
   - Normalizer: `events.Message` (with `UnwrapRaw()`) → `types.Message`
     (type detection, body extraction, caption, reply-to, mentions, reactions,
     view-once, raw JSON). Parsing lives in `internal/ewap/parse.go` — the
     second and only other package allowed to name wire types; the pipeline
     step that calls it is `persist.go` in the root package.
   - `messages.go` wires `types.Resolvers` (EditHistory over the store trail,
     Download stubs until M5).
   - Persistence on ingest (§M3 step 4).
   - **Edit handling:** when `events.Message.IsEdit` is set, transactionally
     (a) insert the *replaced* body into `message_edits` with the next `seq`
     and the edit timestamp, (b) update `messages.body`, (c) bump
     `EditCount`/`EditedAt`. Emit `MessageUpdated{PrevBody}` instead of
     `IncomingMessage`. Implement `Message.EditHistory` over the trail, pruning
     to the store's retention policy (§11 of api-design.md).
   - `Message.Download`/`DownloadToFile` stubs returning `ErrMediaDownload`
     until M5.
2. `send.go`:
   - `Send`/`SendText`: build `waE2E.Message{Conversation: ...}`, optional
     `ContextInfo` for reply/mentions, call whatsmeow `SendMessage`, map
     `SendResponse` → `MessageID`.
   - `SendOption` processing (reply, mentions, disappearing timer).
   - Emit `MediaProgress` (upload) hooks (no-op for text).
3. `receipts.go`:
   - `MarkRead`, `SendReaction`, `RevokeMessage`, `EditText` wrappers over
     whatsmeow (`MarkRead`, `BuildReaction`+`SendMessage`, `BuildRevoke`+send,
     `BuildEdit`+send).
   - Map `events.Receipt` → `Receipt` event + update store status.

**Acceptance criteria**

```go
go test ./... -race
```

- Unit tests with a fake transport (anywhere we talk to whatsmeow, inject a
  minimal interface; see `internal/whatstest` fakes):
  - Text send builds the right protobuf.
  - Ingest of an `events.Message` produces the documented `types.Message`.
  - Reply/mentions set `ContextInfo` fields correctly.
  - Two canned edit events for the same ID → `EditHistory` returns
    `[original, after-edit-1]` oldest→newest with correct `seq`; `Body` holds
    the newest text; `EditCount == 2`; edit+body update committed atomically
    (no partial state on forced failure).
- Manual smoke: receive a friend's message → printed via subscription.

---

## 8. M5 — Media

**Goals:** send and receive images/videos/audio/documents with progress and a
local cache.

**Steps**

1. `media.go`:
   - Attachment detection from `events.Message` fields (image, video, audio,
     document, sticker, contact, location) into `types.Media` + `Message.Type`
     — as in M4 this lives in the ingest normalizer `internal/ewap/parse.go`,
     because that is where the payload is already being read; `media.go` only
     handles the outgoing side.
   - `SendMedia`/`Send` with attachments: read `MediaSource`, `cli.Upload`
     (`MediaImage`/`MediaVideo`/`MediaAudio`/`MediaDocument`/`MediaSticker`),
     build typed message protobuf, send. Emit `MediaProgress` upload.
     One attachment per message; a second entry is `ErrUnsupported`.
2. `download.go`:
   - `Message.Download`: cache-first (reads `Config.MediaCacheDir`, keyed by
     message ID), falling back to whatsmeow `DownloadMediaWithPath`; emit
     `MediaProgress` download. No automatic retry yet — the caller re-issues
     the call (`events.MediaRetry` stays a documented seam for a later
     milestone).
   - `Message.DownloadToFile`; `DownloadToCache` saving under
     `Config.MediaCacheDir` keyed by message ID, with eviction by
     `Config.MediaCacheMaxBytes` (oldest files first).
3. Thumbnails: store `Media.Thumbnail` (from the `JpegThumbnail`/`PngThumbnail`
   fields already in the message — persisted in `media_json`, unlike M4), and
   surface it to UIs. Dedicated `DownloadThumbnail` fetching can follow in
   M9.

**Acceptance criteria**

```go
go test ./... -race
```

- Round-trip test with a fake upload endpoint: `SendMedia` uploads once,
  returns a MessageID, and a produced `MediaProgress{Transfer:Total}` trails
  the upload.
- Download test: an `events.Message` carrying an image → `Message.Download`
  returns bytes whose SHA matches the fixture.
- Cache: two downloads of the same message hit the cache without a second
  network call.

---

## 9. M6 — History & contacts

**Goals:** `Chats()`, `Messages()`, `Contacts()` backed by the store, filled
by live events and (optionally) a history sync.

**Steps**

1. `history.go`: implement paging reads with the `PageOptions` semantics
   (`Before`/`After` on message IDs, default limit 50).
2. `storesync.go`: on first connect, if the store is empty, request a history
   sync from the phone. (Verify the cleanest public path in the local whatsmeow
   build — e.g. `RequestFromPhone`/`ReuploadNeeded` on the device store; if no
   clean hook exists, patch it — see §14 "Upstream patches".) Track progress →
   `HistorySyncProgress` / `HistorySyncDone`.
   - **Verified against the local whatsmeow build:** there is no request hook
     for the initial restore — `RequestFromPhone`/`ReuploadNeeded` do not
     exist, and the only public path is `BuildHistorySyncRequest` +
     `SendPeerMessage`, an on-demand backfill that anchors on a message we
     already have (useless against an empty store). So no patch is needed or
     made: the phone volunteers the initial sync after pairing and whatsmeow
     dispatches `events.HistorySync`. **Upstream patches: none.**
   - What we do implement is the other half: folding those batches in —
     messages re-enter through the normal translate → react → persist
     pipeline (so RawJSON, chat touches and chat metadata behave as they do
     live, with the per-line unread bump suppressed in favour of the
     conversation's own count), conversation metadata fills new chat rows
     only (a live row outranks the snapshot), push names fold into contacts,
     and `HistorySyncProgress`/`HistorySyncDone` are the only events
     published for the batch.
3. `contacts.go`: fold `PushName`, `Picture`/`UserAbout` (avatar URLs deferred
   to UIs), blocklist changes into `contacts`; implement name resolution
   (`ResolveName`).
4. `chats.go`: maintain `chats` as a denormalized "latest snapshot" of every
   chat a message touched, updated on ingest; compute `Unread` from
   receipts/message timestamps.

**Acceptance criteria**

```go
go test ./... -race
```

- Store read tests: ingest N messages across 3 chats → `Chats()` ordered by
  `LastInteraction` desc, `Messages(chat, {Limit:10})` returns newest-first
  within the page window; `Before` pagination walks backward without dupes.
- Offline test: close the network (fake), `Chats()`/`Messages()` still return
  what the store knows.

---

## 10. M7 — Groups + presence

**Goals:** the group and presence surface from `api-design.md` §8/§10.

**Steps**

1. `groups.go`: wrap whatsmeow's group helpers; every call returns typed
   errors; translate `events.GroupInfo`/`events.JoinedGroup` into
   `GroupChanged`.
2. `presence.go`: `SetOnline`, `SubscribePresence`, `SetTyping`;
   `events.Presence`/`events.ChatPresence` → ewap events.
3. `types.GroupInfo` flattened model + conversion from whatsmeow
   `types.GroupInfo` (including `ParticipantVersionID` for invalidation).

**Acceptance criteria**

```go
go test ./...
```

- Fake-transport tests: `SetTyping` sends the right chat-state node;
  `GroupChanged` renders from a canned `events.GroupInfo`.

**Done, with notes**

- `groups.go` covers §10 (create, info, add/remove/promote/demote, subject,
  topic, photo, invite link, join, leave); `presence.go` covers
  `SetOnline`/`SubscribePresence`/`SetTyping`. The transport seam gained the
  matching group/presence methods (whatsmeow's own signatures, so the real
  adapter is promotion only) and the fake records every call.
- Beyond the listed steps: `MentionEveryone` now expands through
  `GetGroupInfo` (§4.5 promised it here), `types.ChatTypeFor` classifies a
  chat from its JID alone, and `TouchChat` uses it so a group row born from
  its first message is no longer typed as a DM.
- Translation fans one `events.GroupInfo` node out into one `GroupChanged`
  per change, adds `GroupTopic` (appended, so the existing kind values stay
  stable), routes group `events.Picture` to `GroupPhoto`, and folds the new
  subject into the store before subscribers see it.

---

## 11. M8 — Robustness & observability

**Goals:** harden the parts that bite users in production.

**Steps**

1. Backoff hardening: honor `MaxAttempts`, surface a `DisconnectedEvent` with
   `WillReconnect=true/false`, and never spin faster than `MinBackoff`.
2. Logger: verify slog levels map to waLog levels 1:1; add `Sub()` support in
   the adapter so whatsmeow's module sub-loggers get dotted prefixes.
3. Fuzz targets (`test/fuzz`): JID parse, message normalizer, media payload
   (must never panic, always produce `types.Message`).
4. Micro-benchmarks: bus fan-out, message normalize, chat paging —
   `benchstat` baseline committed under `docs/benchmarks.md`.
5. Docs/`CHANGELOG.md` milestone update.

**Acceptance criteria**

```sh
go test ./... -race
go vet ./...
# fuzz smoke (run each a few seconds):
go test ./test/fuzz -run=Fuzz -fuzztime=5s
```

---

## 12. M9 — Example CLI

**Goals:** prove the library is pleasant to use; also migrates today's
prototype behavior onto the real API.

**Steps**

1. Rewrite `examples/cli` using ewap:
   - `pair` subcommand: print QR to terminal (`github.com/mdp/qrterminal` can
     return, since the library doesn't render — rendering is the app's job) or
     print pairing code.
   - `send` subcommand: `-chat`, `-text`, `-file` flags.
   - `listen` subcommand: dump incoming messages as JSON lines.
   - `chats` subcommand: iterate `Chats()`.
2. Add a `README` in `examples/cli` (short; this is one of the few places
   READMEs are encouraged).

**Acceptance criteria**

- `go run ./examples/cli pair`, `send`, `chats` work against a real session.

---

## 13. M10 — v1 prep

**Steps**

1. Freeze checklist against `api-design.md`: every symbol in the doc exists
   and is doc-commented; nothing that isn't in the doc is exported from root.
2. `CHANGELOG.md`, module doc comment, `README.md` (short, links docs).
3. Tag `v1.0.0`.

**Definition of done**

- `golangci-lint run ./...` clean; `go test ./... -race` clean; API diff tool
  (`apidiff`) shows zero-with-doc changes.

---

## 14. Upstream patches (whatsmeow)

Allowed only for gaps that block a documented API surface. Known candidates:

- **History sync trigger:** if the local whatsmeow build has no clean public
  way to request history synckt on first connect, add a small exported method
  and note it here.
- **Media retry hook:** exposed `events.MediaRetry` is enough for downloads;
  no patch expected.

Each patch:

1. Tiny diff, upstream style (gofmt, doc comments, `files:` summary).
2. Unit-tested at upstream if the addition has logic.
3. Referenced from this file under "Updated patches", with date + summary.

---

## 15. Open questions

- **History sync trigger API:** confirmed above; verify at M6 before writing
  the patch.
- **Newsletters/communities:** deferred to v1.1. The `Newsletter*` event types
  translate into `GroupChanged`-style events or `MessageType` extensions then;
  no breaking change to existing events is planned.
- **`apps/web` scope:** owned by `web-ui.md`; library milestones must keep
  `apps/web` unblocked (it consumes M0–M9 API).

---

## 16. Definition of done (all milestones)

- Tests are black-box against the public API where possible.
- `go vet`, `go test -race`, `golangci-lint` clean.
- No callbacks run after `Stop`; no goroutine leaks (checked with `goleak` in
  bus tests).
- Docs updated when the API doc changes; cross-references refreshed.