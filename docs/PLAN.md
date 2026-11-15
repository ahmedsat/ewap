# ewap — plan

**ewap** = **e**asy **W**hats**A**pp. A Go library that wraps
[`go.mau.fi/whatsmeow`](https://github.com/tulir/whatsmeow) behind an
account-first, offline-first API.

Status: **completed** · Released `v0.1.0`

---

## 1. Vision

A developer should be able to write this:

```go
app, err := ewap.Open(ctx, "wa.db")        // use this file as the database
defer app.Close()

accounts, err := app.Accounts(ctx)         // every account in this file
acc, err := app.Account(ctx, "+201234567890") // use this account
if err := acc.Start(ctx); err != nil { return err } // needed for actions

chats, err := acc.Chats(ctx, ewap.ListOptions{}) // list chats
msgs, err := acc.Messages(ctx, chats[0].JID, ewap.Page{Limit: 50})
acc.MarkRead(ctx, chats[0].JID, msgs[0].ID)    // read this message
acc.Reply(ctx, chats[0].JID, msgs[0].ID, "on it") // reply to it
acc.SendText(ctx, chats[0].JID, "hello")   // send a message
```

…without ever seeing a protobuf, a JID suffix, an event handler, a media key,
or a websocket.

### Design principles

1. **Account-first.** The unit of work is an account, not a low-level client.
   `App` (the database) → `Account` (a phone/session) → chats/messages.
2. **The DB is the workspace.** One SQLite file holds many accounts, their
   sessions, chats, messages, and contacts. "Which accounts use this file?" is
   a query, not a filesystem scan.
3. **Offline-first reads.** `Chats`, `Messages`, and `Contacts` read local
   data. Network is used for actions (send, read, group ops) and for background
   sync.
4. **Closed event set.** Apps react to a small, typed set of per-account
   events. No reflection, no raw whatsmeow events.
5. **whatsmeow is an engine, not the API.** No whatsmeow type leaks into the
   public surface. `Message.RawJSON` is the escape hatch.
6. **Explicit lifecycle.** Open → Start/Pair → use → Stop/Logout → Close. No
   goroutine outlives the object that owns it.
7. **Boring Go.** Contexts everywhere, typed sentinel errors, no panics on bad
   input, safe for concurrent use.

### Non-goals

- Reimplementing the WhatsApp protocol (Noise, Signal, media encryption, app
  state). whatsmeow does that; ewap wraps it.
- A UI toolkit. We ship models and a CLI example; UIs are separate apps.
- Full parity with the official app in v0.1. Newsletters, communities, and
  business catalogs come later as additive APIs.
- Multi-process access to the same database/account. One process owns the file.

---

## 2. The target UX

### Go library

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

### CLI (example consumer, not the product)

```sh
ewap accounts                          # accounts in ./ewap.db
ewap login --phone +201234567890       # prints QR or pairing code
ewap chats                             # pick account if more than one
ewap messages --chat 123@g.us --limit 20
ewap read --chat 123@g.us --last
ewap send --chat 123@g.us --text "hello"
ewap listen                            # JSON lines of events
```

`--db` selects the file (default `./ewap.db`, or `EWAP_DB`). `--account`
selects an account by phone, JID, label, or index.

---

## 3. Architecture

```
            ┌──────────────────────────────────────────┐
  app code  │  ewap.App  →  ewap.Account                │
            │  types.{Account,Chat,Message,Contact,...} │
            └───────────────────┬──────────────────────┘
                                │ public API only
            ┌───────────────────▼──────────────────────┐
            │  internal/engine                          │
            │  · whatsmeow adapter (the only importer)  │
            │  · event translator + message parser      │
            │  · reconnect / sync / media plumbing      │
            └───────┬───────────────────────┬──────────┘
                    │                       │
            ┌───────▼────────┐     ┌────────▼─────────┐
            │  store (SQLite)│     │  go.mau.fi/      │
            │  ewap_* tables │     │  whatsmeow       │
            │  whatsmeow_*   │     │  (engine)        │
            └────────────────┘     └──────────────────┘
```

Rules:

- Public packages (`ewap`, `types`, `store`) never import whatsmeow, with two
  deliberate exceptions: `types.JID`/`types.MessageID` alias whatsmeow's
  types (so advanced users can interoperate), and `store` exposes the device
  container as an advanced escape hatch.
- `internal/engine` is the only place that names whatsmeow types and events.
- The store never imports the root package (no cycles). Paging keys are plain
  strings there.

### Package layout

```
github.com/ahmedsat/ewap
├── app.go            App: Open, Accounts, Account, NewAccount, Close
├── account.go        Account: lifecycle, state, identity
├── pair.go           QR frames, pairing code
├── chats.go          Chats, Chat, ResolveName
├── messages.go       Messages, Message, paging, search
├── send.go           SendText, Send, Reply, SendMedia, options
├── receipts.go       MarkRead, reactions, edits, revoke
├── media.go          Download, DownloadToFile, DownloadToCache
├── contacts.go       Contacts, Contact
├── groups.go         Create/Get/Add/Remove/Promote/Demote/Subject/Invite/Leave
├── presence.go       SetOnline, SetTyping, SubscribePresence
├── events.go         Event union + concrete events
├── eventbus.go       Subscribe, On*, dispatch policy
├── config.go         Options, defaults, reconnect policy
├── state.go          App/Account state machine
├── errors.go         sentinel errors
├── log.go            slog setup
├── types/            pure data models (no whatsmeow imports)
├── store/            SQLite schema + queries
├── internal/engine/  whatsmeow adapter, translator, parser, fake
└── examples/cli/     thin CLI consumer
```

---

## 4. Data model (`package types`)

```go
type JID = waTypes.JID          // alias, so advanced users can interoperate
type MessageID = waTypes.MessageID

type AccountState uint8

const (
    AccountStopped AccountState = iota
    AccountConnecting
    AccountWaitingForPair
    AccountConnected
    AccountBackoff
    AccountLoggedOut
    AccountBanned
)

type Account struct {
    JID       JID        // user JID (phone); zero while unpaired
    Device    JID        // AD-JID (user:device); zero while unpaired
    Phone     string     // "+201234567890"
    PushName  string
    Platform  string
    Label     string     // user-chosen alias ("work", "personal")
    Paired    bool
    State     AccountState
    CreatedAt time.Time
    LastSeen  time.Time
}

type ChatType uint8
const (ChatIndividual ChatType = iota; ChatGroup; ChatBroadcast; ChatNewsletter)

type Chat struct {
    JID             JID
    Name            string
    Type            ChatType
    ParticipantCnt  int
    Unread          int
    Pinned          bool
    Muted           bool
    Archived        bool
    LastMessage     *Message
    LastInteraction time.Time
    AvatarURL       string
}

type MessageType uint8
const (
    MessageUnknown MessageType = iota
    MessageText; MessageImage; MessageVideo; MessageAudio
    MessageDocument; MessageSticker; MessageLocation
    MessageContact; MessagePoll; MessageSystem
)

type MessageStatus uint8
const (StatusPending MessageStatus = iota; StatusSent; StatusDelivered; StatusRead; StatusPlayed; StatusFailed)

type Message struct {
    ID        MessageID
    Chat      JID
    Sender    JID
    Outgoing  bool
    Timestamp time.Time
    Type      MessageType
    Body      string
    Media     *Media
    Location  *Location
    ReplyTo   *MessageID
    Mentions  []JID
    Reactions []Reaction
    Status    MessageStatus
    Edited    bool
    EditCount int
    EditedAt  time.Time
    ViewOnce  bool
    System    bool
    RawJSON   json.RawMessage
}

type Media struct {
    Kind, MimeType, Filename, Caption string
    Size                              int64
    Width, Height                     int
    Duration                          time.Duration
    Thumbnail                         []byte
    DirectPath                        string
    MediaKey, FileSHA256, FileEncSHA256 []byte
}

type Contact struct {
    JID       JID
    Name      string
    PushName  string
    About     string
    AvatarURL string
    Online    bool
    LastSeen  time.Time
    Blocked   bool
}

type PairQR struct {
    Code      string        // raw string to encode as a QR matrix
    Index     int           // 0-based frame index
    Count     int           // total frames in this session
    ExpiresIn time.Duration // how long to display this frame
}

type GroupInfo struct {
    JID          JID
    Subject      string
    Topic        string
    Participants []GroupParticipant
    VersionID    string // roster version, for invalidation
    Announce     bool   // only admins may post
    Locked       bool   // only admins may edit group info
}

type GroupParticipant struct {
    JID   JID
    Admin bool
    Owner bool
}
```

`Message.Download`, `DownloadToFile`, and `DownloadToCache` live on the message
because only it knows its media keys. They check the disk cache first and fail
with `ErrNotConnected` on a cold fetch while stopped.

---

## 5. Public API

### 5.1 App — the database

```go
func Open(ctx context.Context, path string, opts ...Option) (*App, error)
func (a *App) Accounts(ctx context.Context) ([]types.Account, error)
func (a *App) Account(ctx context.Context, ref string) (*Account, error)
func (a *App) NewAccount(ctx context.Context, opts AccountOptions) (*Account, error)
func (a *App) Close() error
func (a *App) Path() string
func (a *App) Store() *store.SQLStore // advanced escape hatch
```

- `ref` accepts a phone number, user JID, device JID, label, or account index.
  Resolution order: exact phone/JID, then label, then index. An ambiguous label
  is an error rather than a guess.
- `NewAccount` returns an **unpaired** handle. It is not persisted until
  pairing succeeds; a restart mid-pairing simply loses the attempt.
- `Open` creates the file (0600), enables WAL, runs whatsmeow migrations, then
  ewap migrations. `:memory:` is supported for tests.

```go
type Option func(*Options)

type Options struct {
    Logger             *slog.Logger
    MediaCacheDir      string        // default: "<db dir>/media"
    MediaCacheMaxBytes int64         // default 512 MiB; negative disables eviction
    MaxUploadSize      int64         // default 100 MiB
    Reconnect          ReconnectPolicy
    ClientName         string        // default "ewap"
    ClientVersion      string        // default module version
}

type AccountOptions struct {
    Label string // optional human alias; defaults to the phone number
}

type ReconnectPolicy struct {
    Enabled     bool          // default true
    MinBackoff  time.Duration // default 1s
    MaxBackoff  time.Duration // default 2m
    MaxAttempts int           // 0 = unlimited
}

type Subscription struct{ C <-chan Event }
func (s *Subscription) Close()

type SubOption func(*subConfig)
func DropOldest(max int) SubOption // default
func BlockOnFull() SubOption
```

### 5.2 Account — the session

```go
// Lifecycle
// Start connects. A paired account blocks until Connected (or a fatal error /
// ctx cancellation). An unpaired account enters WaitingForPair and returns
// nil; call PairQR or PairPhone next.
func (a *Account) Start(ctx context.Context) error
func (a *Account) Stop()
func (a *Account) Restart(ctx context.Context) error
func (a *Account) Logout(ctx context.Context) error  // unlink device, delete session
func (a *Account) State() types.AccountState
func (a *Account) Me() types.Account
func (a *Account) WaitForState(ctx context.Context, states ...types.AccountState) (types.AccountState, error)

// Pairing (unpaired accounts only). Both calls start the client if needed.
func (a *Account) PairQR(ctx context.Context) (<-chan types.PairQR, error)
func (a *Account) PairPhone(ctx context.Context, phone string) (code string, expires time.Time, err error)
func (a *Account) WaitPaired(ctx context.Context) error // blocks until Connected; ErrPairingFailed if the link ends unpaired

// Reads (local)
func (a *Account) Chats(ctx context.Context, opts ListOptions) ([]types.Chat, error)
func (a *Account) Chat(ctx context.Context, jid types.JID) (*types.Chat, error)
func (a *Account) Messages(ctx context.Context, chat types.JID, page Page) ([]types.Message, error)
func (a *Account) Message(ctx context.Context, chat types.JID, id types.MessageID) (*types.Message, error)
func (a *Account) Contacts(ctx context.Context, opts ListOptions) ([]types.Contact, error)
func (a *Account) Contact(ctx context.Context, jid types.JID) (*types.Contact, error)
func (a *Account) ResolveName(ctx context.Context, jid types.JID) string

// Writes
func (a *Account) SendText(ctx context.Context, chat types.JID, text string, opts ...SendOption) (types.MessageID, error)
func (a *Account) Send(ctx context.Context, chat types.JID, msg OutgoingMessage, opts ...SendOption) (types.MessageID, error)
func (a *Account) Reply(ctx context.Context, chat types.JID, to types.MessageID, text string, opts ...SendOption) (types.MessageID, error)
func (a *Account) SendMedia(ctx context.Context, chat types.JID, src MediaSource, opts ...SendOption) (types.MessageID, error)
func (a *Account) SendReaction(ctx context.Context, chat types.JID, id types.MessageID, emoji string) error
func (a *Account) EditText(ctx context.Context, chat types.JID, id types.MessageID, text string) error
func (a *Account) Revoke(ctx context.Context, chat types.JID, id types.MessageID) error
func (a *Account) MarkRead(ctx context.Context, chat types.JID, ids ...types.MessageID) error
func (a *Account) MarkChatRead(ctx context.Context, chat types.JID) error
func (a *Account) SetTyping(ctx context.Context, chat types.JID, typing bool) error

// Presence
func (a *Account) SetOnline(ctx context.Context, online bool) error
func (a *Account) SubscribePresence(ctx context.Context, user types.JID) error

// Groups
func (a *Account) CreateGroup(ctx context.Context, subject string, participants []types.JID) (types.JID, error)
func (a *Account) GroupInfo(ctx context.Context, group types.JID) (*types.GroupInfo, error)
func (a *Account) AddParticipants(ctx context.Context, group types.JID, ids []types.JID) error
func (a *Account) RemoveParticipants(ctx context.Context, group types.JID, ids []types.JID) error
func (a *Account) Promote(ctx context.Context, group types.JID, ids []types.JID) error
func (a *Account) Demote(ctx context.Context, group types.JID, ids []types.JID) error
func (a *Account) SetGroupSubject(ctx context.Context, group types.JID, subject string) error
func (a *Account) SetGroupPhoto(ctx context.Context, group types.JID, png []byte) error
func (a *Account) GroupInviteLink(ctx context.Context, group types.JID) (string, error)
func (a *Account) JoinGroup(ctx context.Context, code string) (types.JID, error)
func (a *Account) LeaveGroup(ctx context.Context, group types.JID) error

// Events
func (a *Account) Subscribe(opts ...SubOption) *Subscription
func (a *Account) On(handler func(Event)) func()
func (a *Account) OnMessage(h func(IncomingMessage)) func()
// ... OnUpdated, OnReceipt, OnTyping, OnPresence, OnGroup, OnState, OnQR, OnMedia
```

### 5.3 Send options and paging

```go
type SendOption func(*sendSpec)
func ReplyingTo(id types.MessageID) SendOption
func WithMentions(ids ...types.JID) SendOption
func MentionEveryone() SendOption
func WithDisappearingTimer(d time.Duration) SendOption

type MediaSource struct {
    Filename, MimeType string
    Data               []byte
    Reader             io.Reader
    Caption            string   // optional caption for image/video
    Thumbnail          []byte
}
func File(path string) MediaSource // convenience
func Bytes(name string, b []byte) MediaSource

type Page struct {
    Limit  int              // default 50
    Before *types.MessageID // older than this
    After  *types.MessageID // newer than this
}

type ListOptions struct {
    Limit, Offset int
    Query         string
    UnreadOnly    bool
}
```

`Messages` returns newest first. `Before` walks older; `After` means strictly
newer than the anchor. `MarkRead()` with no IDs marks the whole chat read.

### 5.4 Events

One closed `Event` interface per account:

```go
type Event interface{ isEvent() }

type StateChanged      struct{ From, To types.AccountState; Reason error }
type Connected         struct{}
type Disconnected      struct{ Reason error; WillReconnect bool }
type LoggedOut         struct{ Reason string; Permanent bool }
type QRReceived        struct{ QR types.PairQR }
type PairSuccess       struct{ Phone string }
type PairFailed        struct{ Err error; Retryable bool }
type IncomingMessage   struct{ Message types.Message }
type MessageUpdated    struct{ Message types.Message; PrevBody string }
type MessageRevoked    struct{ Chat types.JID; ID types.MessageID; Sender types.JID }
type Receipt           struct{ Chat, Sender types.JID; MessageIDs []types.MessageID; Status types.MessageStatus; At time.Time }
type Typing            struct{ Chat, Sender types.JID; Typing bool }
type PresenceChanged   struct{ User types.JID; Online bool; LastSeen time.Time }
type GroupChanged      struct{ Group types.JID; Kind GroupChangeKind; Subject, Topic string; Participants []types.JID; Sender types.JID; At time.Time; Announce, Locked *bool }
type ContactChanged    struct{ User types.JID; PushName, About, AvatarID string; PictureRemoved bool; Blocked *bool }
type MediaProgress     struct{ Direction, Kind string; Transfer, Total int64 }
type HistorySyncProgress struct{ Total, Synced int }
type HistorySyncDone   struct{ Count int }
```

Dispatch rules:

- One dispatch goroutine per account reads whatsmeow events, translates,
  persists, then fans out.
- Subscribers get a buffered channel (default 256). Default policy drops the
  oldest event when full (`BlockOnFull` opts into backpressure). Drops are
  counted and logged.
- After `Stop`, every subscription channel is closed and no handler runs.
  Handlers registered with `On*` survive a restart; subscriptions must be
  re-created.

---

## 6. Storage

One SQLite file, two table families:

- `whatsmeow_*` — owned by whatsmeow's `sqlstore.Container`. Holds device
  credentials, Signal sessions, app state, etc.
- `ewap_*` — owned by us. Holds local history and app metadata.

Every ewap row is keyed by `account_jid` so accounts cannot collide:

```sql
ewap_accounts(
  jid TEXT PRIMARY KEY, phone TEXT, label TEXT,
  push_name TEXT, platform TEXT,
  created_at INTEGER, last_connected_at INTEGER
)

ewap_chats(
  account_jid TEXT, jid TEXT,
  name TEXT, type INTEGER,
  unread INTEGER, pinned INTEGER, muted INTEGER, archived INTEGER,
  last_message_id TEXT, last_ts INTEGER, avatar_url TEXT,
  PRIMARY KEY (account_jid, jid)
)

ewap_messages(
  account_jid TEXT, chat_jid TEXT, id TEXT,
  sender_jid TEXT, ts INTEGER, outgoing INTEGER,
  type INTEGER, body TEXT, media_json BLOB, location_json BLOB,
  reply_to TEXT, mentions_json BLOB, status INTEGER,
  edited INTEGER, edit_count INTEGER, edited_at INTEGER,
  view_once INTEGER, system INTEGER, raw_json BLOB,
  PRIMARY KEY (account_jid, chat_jid, id)
)

ewap_message_edits(
  account_jid TEXT, chat_jid TEXT, message_id TEXT, seq INTEGER,
  body TEXT, edited_at INTEGER,
  PRIMARY KEY (account_jid, chat_jid, message_id, seq)
)

ewap_reactions(
  account_jid TEXT, chat_jid TEXT, message_id TEXT, sender_jid TEXT,
  emoji TEXT, ts INTEGER,
  PRIMARY KEY (account_jid, chat_jid, message_id, sender_jid)
)

ewap_contacts(
  account_jid TEXT, jid TEXT,
  name TEXT, push_name TEXT, about TEXT, avatar_url TEXT,
  online INTEGER, last_seen INTEGER, blocked INTEGER,
  PRIMARY KEY (account_jid, jid)
)

ewap_kv(account_jid TEXT, key TEXT, value BLOB, PRIMARY KEY (account_jid, key))
```

Indices: `(account_jid, last_ts DESC)` on chats, `(account_jid, chat_jid, ts DESC)`
on messages, `(account_jid, name)` on contacts.

Notes:

- `media_json` is self-contained: kind, mime, size, filename, caption,
  dimensions, duration, thumbnail, and the CDN credentials needed to download
  later. Downloads work long after the event that carried them.
- `raw_json` is always populated — the escape hatch for anything the model
  does not cover yet.
- Edit trails are capped (default: keep the latest 50 versions per message).
- `ewap_accounts` is an overlay: `jid` is the **user** JID
  (`device.ID.ToNonAD()`), while `whatsmeow_device.jid` is the AD-JID.
  Account list = `container.GetAllDevices()` left-joined with this table, so a
  device restored from elsewhere still shows up.

---

## 7. Engine boundary (`internal/engine`)

The seam that makes the library testable without a phone:

```go
type Conn interface {
    Connect(ctx context.Context) error
    Disconnect()
    Logout(ctx context.Context) error
    IsConnected() bool
    IsLoggedIn() bool

    PairQR(ctx context.Context) (<-chan PairQR, error)
    PairPhone(ctx context.Context, phone string) (string, time.Time, error)

    SendMessage(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...wa.SendRequestExtra) (wa.SendResponse, error)
    MarkRead(ctx context.Context, ids []types.MessageID, ts time.Time, chat, sender types.JID) error
    SendChatPresence(ctx context.Context, chat types.JID, state waTypes.ChatPresence) error
    SendPresence(ctx context.Context, state waTypes.Presence) error
    SubscribePresence(ctx context.Context, user types.JID) error

    Download(ctx context.Context, m Downloadable) ([]byte, error)
    // group ops ...
    AddEventHandler(handler func(any)) uint32
    RemoveEventHandler(id uint32)
}
```

- `realConn` wraps `*whatsmeow.Client`.
- `fakeConn` (`internal/engine/fake`) records calls and lets tests inject
  canned events.
- `translator.go` maps every whatsmeow event to zero or more ewap events and
  store writes (see §9).
- `parse.go` normalizes `waE2E.Message` into `types.Message` (type detection,
  captions, replies, mentions, reactions, view-once, raw JSON).
- `reconnect.go` owns backoff: exponential + jitter, floored at `MinBackoff`,
  optional `MaxAttempts`, stopped by `Stop`/`Logout`.

---

## 8. Lifecycle and concurrency contract

### States

```
Stopped ──Start──▶ Connecting ──socket──▶ Connected
                      │
                      ├── no session ──▶ WaitingForPair ──paired──▶ Connected
                      └── error ───────▶ Backoff ──▶ Connecting

Connected ──socket loss──▶ Backoff ──▶ Connecting
Connected ──Stop─────────▶ Stopped
Connected ──Logout/ban───▶ LoggedOut | Banned
```

### Rules

- `App` owns at most one `*Account` per account JID. `Account()` returns the
  same handle for repeated calls; connecting it twice is not possible.
- Different accounts may be connected at the same time. Each has its own
  `whatsmeow.Client` and its own device row.
- One account must never have two live `whatsmeow.Client`s, even across
  processes. Documented; a file lock in `Open` can enforce it later.
- `Account.Stop` is idempotent and safe from any goroutine, including inside a
  handler.
- `App.Close` stops all accounts, then closes the store. Safe to call twice.
- All work derives from a context owned by the `Account`; `Stop` cancels it.
- Store methods are safe for concurrent use. Multi-row writes are
  transactional.
- No goroutine outlives `Stop`/`Close` (verified with `goleak`).

---

## 9. whatsmeow → ewap mapping

| whatsmeow event | ewap behavior |
|---|---|
| `events.QR` / QR channel | `QRReceived`; frames streamed through `PairQR` |
| `events.PairSuccess` | `PairSuccess`, state → Connecting, persist account overlay |
| `events.PairError` | `PairFailed`, stay WaitingForPair |
| `events.Connected` | `Connected`, state → Connected |
| `events.Disconnected` | `Disconnected{WillReconnect}`, state → Backoff |
| `events.LoggedOut` | `LoggedOut`, state → LoggedOut, stop reconnect |
| `events.StreamReplaced` | `LoggedOut` ("stream replaced"), stop |
| `events.TemporaryBan` | state → Banned, `LoggedOut{Permanent:false}` |
| `events.Message` | normalize → persist → `IncomingMessage`; edits append an edit row and emit `MessageUpdated{PrevBody}` |
| `events.Receipt` | update statuses, emit `Receipt` |
| `events.ChatPresence` | `Typing` |
| `events.Presence` | `PresenceChanged`, update contact online/last-seen |
| `events.GroupInfo` | fan out one `GroupChanged` per change (join/leave/promote/demote/subject/topic/settings/photo) |
| `events.JoinedGroup` | `GroupChanged{Kind: GroupJoin}` |
| `events.PushName` | update contact + chat name, `ContactChanged` |
| `events.Picture` / `events.UserAbout` | group picture → `GroupChanged`; else update contact, `ContactChanged` |
| `events.Blocklist` | update blocked flags, `ContactChanged` |
| `events.HistorySync` | fold batch into store; emit progress/done; never publish the raw batch |
| `events.UndecryptableMessage` | `IncomingMessage{Type: MessageUnknown, Body: "decryption failed"}` |
| `events.MediaRetry` | handled inside `Download` |

History sync is **phone-driven**: after pairing the phone volunteers batches.
whatsmeow has no "download everything" call, so `Chats`/`Messages` grow from
what arrives. On-demand backfill (`BuildHistorySyncRequest`) anchors on a
message we already have and is a later enhancement.

---

## 10. Errors

```go
var (
    ErrNotConnected   = errors.New("ewap: client is not connected")
    ErrNotPaired      = errors.New("ewap: account is not paired")
    ErrAlreadyPaired  = errors.New("ewap: account is already paired")
    ErrAccountNotFound = errors.New("ewap: account not found")
    ErrAccountInUse   = errors.New("ewap: account is already connected")
    ErrChatNotFound   = errors.New("ewap: chat not found")
    ErrInvalidJID     = errors.New("ewap: invalid JID")
    ErrMediaTooLarge  = errors.New("ewap: media exceeds MaxUploadSize")
    ErrMediaUpload    = errors.New("ewap: media upload failed")
    ErrMediaDownload  = errors.New("ewap: media download failed")
    ErrUnsupported    = errors.New("ewap: not supported by this client")
    ErrStoreClosed    = errors.New("ewap: store is closed")
    ErrAppClosed      = errors.New("ewap: app is closed")
)
```

Wrap with `%w`; never panic. whatsmeow errors remain reachable with
`errors.Is` where it matters (e.g. `whatsmeow.ErrIQForbidden`).

---

## 11. CLI example

`examples/cli` is a thin consumer that proves the UX. It does not contain
library logic.

```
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

---

## 12. Milestones

| # | Milestone | Delivers |
|---|---|---|
| M0 | Skeleton | module layout, docs, CI, Makefile, lint config |
| M1 | Store + App | `Open`, schema, accounts list/select/new, migrations |
| M2 | Lifecycle + pairing | state machine, Start/Stop/Logout, QR + phone pairing, reconnect |
| M3 | Event bus + ingest | event union, subscriptions, translator, message normalization, persistence |
| M4 | Send + receipts | text send, reply, read, reactions, edits, revoke, typing |
| M5 | Media | upload/download, progress, disk cache, `SendMedia` |
| M6 | Reads + sync | chats/messages/contacts queries, history sync folding, name resolution |
| M7 | Groups + presence | group ops/events, presence, mention expansion |
| M8 | CLI | `examples/cli` covering the common flows | ✅ |
| M9 | Hardening | race/goleak, fuzz parsers, docs, `v0.1.0` | ✅

### Acceptance criteria

**M0** — `go build ./...`, `go vet ./...`, `go test ./...` clean on the
skeleton; `docs/PLAN.md` committed.

**M1** — `Open(":memory:")` migrates; `NewAccount` + `Accounts` round-trip;
`Account(ref)` resolves phone/JID/label/index; `Close` is idempotent; two
accounts in one file do not collide.

**M2** — unpaired `Start` enters WaitingForPair; `PairQR` emits frames;
`PairPhone` returns a code; state graph unit-tested with a fake conn;
`Stop` leaks no goroutines; backoff honors `MinBackoff`/`MaxAttempts`.

**M3** — canned `events.Message` produces the documented `types.Message`,
persists it, and emits exactly one `IncomingMessage`; two edits produce an
ordered `EditHistory` and `MessageUpdated`; 10k synthetic events preserve
per-sender order; slow subscriber drops oldest, `BlockOnFull` blocks.

**M4** — `SendText` builds the right protobuf; `Reply` sets `ContextInfo`;
`MarkRead` sends the right IDs; receipts update stored status; reactions and
edits round-trip through the store.

**M5** — `SendMedia` uploads once and emits a final `MediaProgress{Transfer:
Total}`; download returns bytes matching the fixture hash; a second download
hits the cache without a network call; cache eviction respects the byte cap.

**M6** — ingest N messages across 3 chats → `Chats` ordered by recency;
`Messages` paging walks backward without duplicates; offline reads still work;
history batches fold in with progress events.

**M7** — group calls hit the right engine methods; canned `events.GroupInfo`
fans out per change; `MentionEveryone` expands from the roster; typing and
presence map correctly.

**M8** — ✅ **Met.** `accounts`, `login`, `chats`, `messages`, `send`, `read`, `listen`, `groups` work against a real session. Offline reads (`chats`, `messages`) need no live session; network commands (`login`, `send`, `reply`, `send-file`, `read`, `listen`, `groups`) call `acc.Start` then `Stop`. Interactive account prompt when `--account` omitted and multiple exist. Data on stdout, auto-select/log/input on stderr. `text/tabwriter` tables. `listen` prints flat JSON lines per event kind.

**M9** — ✅ **Met.** `go test ./... -race` and `goleak` clean; fuzz targets (`ParseJID`, `NormalizePhone`, `ParseUserJID`, `MessageParser`, `MediaMessage`, `MediaTypeFromMime`) never panic; minimized regression corpus committed; `README.md` and `docs/PLAN.md` match the code; tagged `v0.1.0`.

---

## 13. Testing strategy

- **Store:** `:memory:` SQLite; schema migration, round-trips, paging,
  multi-account isolation, edit trails, cache eviction.
- **Engine fake:** `internal/engine/fake` implements `Conn`, records calls,
  and injects canned whatsmeow events. All lifecycle, send, and translation
  tests use it — no network.
- **Black-box API tests:** exercise `ewap.Open` → `Account` → store reads.
- **Concurrency:** `-race` plus `goleak` around `Stop`/`Close`.
- **Fuzz:** JID parsing, message parser, media payload parser.
- **Live smoke (optional):** gated by `EWAP_LIVE=1`; pairs a real account and
  sends a message to a test chat.

---

## 14. Risks and open questions

| Risk | Mitigation |
|---|---|
| History sync is phone-driven and incomplete | Document it; add anchored backfill later; never promise "full history" |
| whatsmeow API drift | Pin a version; isolate every import in `internal/engine`; upgrade behind tests |
| One DB, many accounts, multiple processes | Document one-process ownership; add a file lock if needed |
| Unpaired accounts have no JID | Keep them in memory only; persist after `PairSuccess` |
| Message IDs collide across accounts/chats | Composite keys include `account_jid` and `chat_jid` |
| SQLite write contention | WAL + `busy_timeout`; single writer goroutine per account for ingest |
| Media cache growth | Byte cap with oldest-first eviction |
| Bans / rate limits | Backoff, no aggressive retries, surface `Banned` state |
| Sensitive data at rest | Create DB 0600; document backup/encryption expectations |
| Duplicate sends on retry | Not solved in v0.1; consider an outbox/idempotency key later |

Open for later:

- Newsletters, communities, business catalogs.
- Full-text search over messages.
- Message send queue/outbox with retry.
- Optional HTTP/JSON daemon on top of the library.
- Account avatars and media thumbnails beyond the embedded preview.

---

## 15. Decisions log

| Date | Decision |
|---|---|
| 2026-11-11 | Primary interface: Go library + example CLI (not CLI-first, not an agent-tool surface). |
| 2026-11-11 | One DB file, many accounts (whatsmeow's container supports multiple devices). |
| 2026-11-11 | Persist chats/messages/contacts locally; reads are offline-first. |
| 2026-11-11 | whatsmeow is wrapped, never forked. No protocol reimplementation. |

---

## 16. First steps

1. Review this plan; settle any open questions in §14.
2. M0: create the package skeleton, `Makefile`, CI, lint config.
3. M1: implement `store` schema and `App` account listing/selection.
4. M2: wire the real whatsmeow adapter behind `engine.Conn` and pair a test
   account.
