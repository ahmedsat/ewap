# ewap API design

This document defines the public API of the ewap library: *what* exists, *why*
it is shaped this way, and *how* each piece maps to the underlying whatsmeow
engine. Code must not be written against whatsmeow directly — every app code
path goes through this API.

---

## 1. Goal and non-goals

**Goal:** an "easy" WhatsApp client library that hides whatsmeow's ceremony
(event handler registration, protobuf construction, media encryption, retry
policy, session management) behind a small, discoverable, boring API. A
developer should go from `go get` to sending a message in < 50 lines.

**Non-goals**

- Not a full WhatsApp protocol implementation (whatsmeow is that).
- Not a full UI toolkit. We ship model types and helpers; UIs are separate apps.
- Not a full feature clone of the official app in v1 — but the API must be
  shaped so newsletters, business features, and communities can be added later
  without breaking callers.

**Design principles**

1. **One `Client`, explicit lifecycle.** Construct → `Start` → react to events
   → `Stop`. No hidden goroutines escaping the context you give.
2. **High-level model, escape hatch.** Apps deal in `types.Message`,
   `types.Chat`, `types.Contact` — not protobufs. When they truly need the raw
   thing, `RawJSON` carries it.
3. **Events are a closed, switchable set.** One `Event` interface, dispatched
   by a type switch or by typed `On*` helpers. No reflection-based string
   routing.
4. **Persistence is part of the library.** The same SQLite store backs the
   whatsmeow session *and* ewap chat/message history, so `Chats()` and
   `Messages()` work offline.
5. **Errors are typed and safe.** Sentinel errors + `%w` wrapping; never panic.
6. **Contexts flow everywhere.** No method keeps you waiting longer than the
   context you pass allows.

---

## 2. Terminology

| Term | Meaning |
|---|---|
| JID | WhatsApp identifier for a chat, user, group, or newsletter (alias of whatsmeow's `types.JID`). |
| Chat | A DM, group, broadcast list, or newsletter the user belongs to. |
| Store | ewap's persistence layer (`ewap/store`), one SQLite database per installation. |
| Client state | The observable high-level state machine: see §5. |
| Outgoing message | What you *build* to send. |
| Event | What the library *emits* to you. |

---

## 3. Module and package layout

```
github.com/ahmedsat/ewap          package ewap      <- the library
github.com/ahmedsat/ewap/types    package types     <- data models (no deps on the lib)
github.com/ahmedsat/ewap/store    package store     <- persistence
examples/cli                      cmd/...           <- example CLI (consumer)
apps/web                          cmd/server        <- web UI backend (consumer)
```

Library internals that must never leak go in `internal/ewap` (whatsmeow event
→ ewap event translation, reconnect scheduler, media pipeline).

A consumer imports only the three public packages:

```go
import (
    "github.com/ahmedsat/ewap"
    "github.com/ahmedsat/ewap/store"
    "github.com/ahmedsat/ewap/types"
)
```

---

## 4. The data model (`package types`)

### 4.1 Identity

```go
// JID is the universal WhatsApp identity. It aliases whatsmeow's JID so apps
// can interoperate freely with upstream packages when needed.
type JID = waTypes.JID

// MessageID aliases whatsmeow's message ID type (usually a base64 string).
type MessageID = waTypes.MessageID

// ParseJID / NewGroupJID etc. are available through the alias; the library
// re-exports its own thin wrappers with friendlier errors:
func ParseJID(s string) (JID, error)
func ParseUserJID(phone string) (JID, error)   // "+201234567890" → JID with @s.whatsapp.net
```

### 4.2 Client state

```go
type ClientState int

const (
    StateNew ClientState = iota        // constructed, never started
    StateDisconnected                   // stopped or not connected
    StateConnecting                     // websocket handshake in progress
    StateWaitingForPair                 // no session: QR / pairing code required
    StateConnected                      // authenticated and live
    StateBackoff                        // reconnect waiting on backoff timer
    StateBanned                         // temporary/permanent ban
    StateLoggedOut                      // session invalidated (from phone or server)
)

func (s ClientState) String() string
```

Transitions (library guarantees; documented for implementers):

```
StateNew ──Start──▶ StateWaitingForPair ──pair scanned──▶ StateConnecting ──▶ StateConnected
      └───────────── StateConnecting (session present)
StateConnected ──socket loss──▶ StateBackoff ──▶ StateConnecting ──▶ StateConnected
StateConnected ──Stop──▶ StateDisconnected
StateConnected ──logged out/ban/stream-replaced──▶ StateLoggedOut | StateBanned
```

### 4.3 Contacts, chats

```go
type Contact struct {
    JID        JID
    Name       string     // display name: push name > verified > phone number
    PushName   string
    About      string
    AvatarURL  string     // served by the caller's avatar cache, empty if unknown
    Online     bool
    LastSeen   time.Time
    Blocked    bool
}

type ChatType int

const (
    ChatIndividual ChatType = iota
    ChatGroup
    ChatBroadcast
    ChatNewsletter
)

type Chat struct {
    JID             JID
    Name            string        // contact name, group subject, or phone fallback
    Type            ChatType
    ParticipantCnt  int
    Unread          int
    Pinned          bool
    Muted           bool
    Archived        bool
    LastMessage     *Message      // nil until the first message is known
    LastInteraction time.Time
    AvatarURL       string
}
```

### 4.4 Messages

```go
type MessageType uint8

const (
    MessageUnknown MessageType = iota
    MessageText
    MessageImage
    MessageVideo
    MessageAudio
    MessageDocument
    MessageSticker
    MessageLocation
    MessageContact
    MessagePoll
    MessageSystem          // group membership, subject change, security alerts, ...
)

type MessageStatus uint8

const (
    StatusPending   MessageStatus = iota // queued locally, send not acked
    StatusSent                           // delivered to WhatsApp server
    StatusDelivered
    StatusRead
    StatusPlayed
    StatusFailed
)

type Reaction struct {
    Emoji     string
    Sender    JID
    Timestamp time.Time
}

// MessageEdit is one previous version of an edited message. Rows are 1-based
// and ordered oldest → newest: seq 1 is the original body as stored, then
// each subsequent row is the body as it read after the previous edit.
type MessageEdit struct {
    Seq      int64     // 1-based edit index; EditCount rows means EditCount edits
    Body     string    // what the message read like at this point in its history
    EditedAt time.Time // when this version was replaced by the next edit
}

// Message is the canonical message shape in ewap. Store it, send it, render it.
type Message struct {
    ID        MessageID
    Chat      JID
    Sender    JID
    Outgoing  bool            // true when Send()'d by this client
    Timestamp time.Time
    Type      MessageType
    Body      string          // text, or media caption, or a human description of system events
    Media     *Media          // nil for text/system
    Location  *Location       // non-nil only for MessageLocation
    ReplyTo   *MessageID      // quoted message target, when present
    Mentions  []JID
    Reactions []Reaction
    Status    MessageStatus   // meaningful for Outgoing messages
    Edited    bool
    EditCount int             // total edits observed; 0 unless Edited
    EditedAt  time.Time       // timestamp of the newest edit; zero unless Edited
    ViewOnce  bool
    System    bool            // true for MessageSystem
    RawJSON   json.RawMessage // escape hatch: the full normalized record, always set
}

type Location struct {
    Lat, Lon float64
    Name     string
    URL      string
}

// Media is lazy: bytes are only fetched when Download* is called, which lets
// chat lists and previews stay cheap. The CDN fields are what make that
// possible — they are persisted with the message (and are present on
// outgoing records too), so a download works hours after the event that
// carried them.
type Media struct {
    Kind        string // "image" | "video" | "audio" | "document" | "sticker"
    MimeType    string
    Size        int64
    Filename    string
    Caption     string
    Duration    time.Duration
    Width, Height int
    Thumbnail   []byte // small JPEG/webp preview; may be empty; stored in media_json

    // CDN credentials, filled at ingest (and at upload for outgoing media).
    DirectPath   string // relative path on WhatsApp's CDN
    MediaKey     []byte // AES key for the encrypted blob
    FileSHA256   []byte // hash of the plaintext
    FileEncSHA256 []byte // hash of the encrypted blob
}
```

Media download lives on `Message` because only the message knows its keys:

```go
// Download returns a reader for the decrypted media. The caller must close
// it. The client's disk cache is checked first: a message whose bytes are
// already cached never touches the network, so scrolling back through a
// history is cheap and a stopped client still serves what it has (a cold
// download on a stopped client fails with ErrNotConnected). Each network
// fetch emits MediaProgress{Direction:"download"} events.
// A message with no CDN credentials fails with ErrMediaDownload.
func (m *Message) Download(ctx context.Context) (io.ReadCloser, error)

// DownloadToFile writes the media to path (creating parents) and returns it.
// Convenience for desktop/CLI apps.
func (m *Message) DownloadToFile(ctx context.Context, path string) (string, error)

// DownloadToCache materializes the file under Config.MediaCacheDir, keyed by
// the message ID, and returns its path — the call image viewers and file
// browsers want: one stable path, no re-download on the second call.
func (m *Message) DownloadToCache(ctx context.Context) (string, error)

// EditHistory returns every previous version of this message (oldest first).
// It never blocks on the network — the trail lives in the store. When the
// message has never been edited it returns an empty slice.
//
// The history is best-effort: it only begins at the first edit observed after
// the message entered the store. If the library restarts between edits it may
// miss intermediate versions.
func (m *Message) EditHistory(ctx context.Context) ([]MessageEdit, error)
```

### 4.5 Outgoing messages

```go
// SendOption tweaks a send. Options are variadic and optional.
type SendOption func(*sendSpec)

func ReplyingTo(id MessageID) SendOption
func WithMentions(ids ...JID) SendOption
func MentionEveryone() SendOption
func WithDisappearingTimer(d time.Duration) SendOption   // 0 = chat default
func WithEphemeral(bool) SendOption

// SendParams is the resolved form of a SendOption slice (reply, mentions,
// timer, ...). Apps never build it: the root client calls ApplySendOptions
// when it has to move options across the package boundary.
type SendParams struct {
    ReplyTo            *MessageID
    Mentions           []JID
    MentionEveryone    bool
    DisappearingTimer  time.Duration
    Ephemeral          bool
}
func ApplySendOptions(opts []SendOption) SendParams

// Mentions are honoured per message. MentionEveryone expands against the
// group roster with one GetGroupInfo round trip inside Send; outside a group
// there is no roster to expand, so Send fails with ErrInvalidJID rather than
// sending a message that mentions nobody.
// WithEphemeral is a media property, so it is ignored for plain text
// (incoming ephemeral messages are already reported as Media.Duration).

// MediaSource describes something to attach. Data wins if both are set.
type MediaSource struct {
    Filename string
    MimeType string        // optional; guessed from filename if empty
    Data     []byte        // full buffer (simplest)
    Reader   io.Reader     // streaming; library reads it exactly once
    Thumbnail []byte       // optional preview
}

// OutgoingMessage is what you pass to Client.Send. Only Text, or only
// Attachments, or both, is valid; Location may be set instead.
type OutgoingMessage struct {
    Text        string
    Attachments []*MediaSource // first entry is the primary attachment
    Location    *Location
}
```

---

## 5. Client construction and lifecycle

```go
// Config is required configuration. Zero fields pick safe defaults.
type Config struct {
    Store  *store.SQLStore  // required. Its sql.DB may be nil? No: see store pkg.
    Logger *slog.Logger     // optional; defaults to a text slog logger on stdout.

    ClientName    string    // default "ewap"
    ClientVersion string    // default "0.1.0"

    Reconnect ReconnectPolicy
    MediaCacheDir string    // default "media/" under the store's directory
    MaxUploadSize int64     // default 100 << 20 (100 MiB)
    // MediaCacheMaxBytes caps the download cache; the oldest files are
    // deleted once it is exceeded. Default 512 << 20 (512 MiB); a negative
    // value disables eviction.
    MediaCacheMaxBytes int64
}

// ReconnectPolicy tunes the automatic reconnection loop.
type ReconnectPolicy struct {
    Enabled     bool          // default true
    MinBackoff  time.Duration // default 1 second
    MaxBackoff  time.Duration // default 2 minutes
    MaxAttempts int           // 0 = unlimited
}

// Option is used by the convenience constructor (kept for use by apps that
// prefer functional options).
type ClientOption func(*Config)

func WithLogger(l *slog.Logger) ClientOption
func WithReconnect(p ReconnectPolicy) ClientOption
func WithMediaCache(dir string) ClientOption
func WithMaxUpload(n int64) ClientOption
func WithMediaCacheMax(n int64) ClientOption

// NewSQLiteClient is the one-liner: open/create the store and build a Client.
// dbPath may be ":memory:" for tests.
func NewSQLiteClient(ctx context.Context, dbPath string, opts ...ClientOption) (*Client, error)

// New is the explicit constructor for apps that already opened a store.
func New(cfg Config) (*Client, error)

// --- lifecycle ---

// Start connects and, if no session exists, emits StateWaitingForPair instead
// of failing. This call blocks until the client is connected, or returns the
// first fatal error. Cancel ctx to abort mid-connect.
func (c *Client) Start(ctx context.Context) error

// Stop gracefully disconnects and cancels the background event pump.
// It is safe to call multiple times and from any goroutine.
func (c *Client) Stop()

// Logout unlinked this device from the phone and deletes the session.
// After Logout, Start() again will require pairing.
func (c *Client) Logout(ctx context.Context) error

// Restart is useful after reprovisioning; equivalent to Stop+Start.
func (c *Client) Restart(ctx context.Context) error

// State reports the current client state (always safe to call).
func (c *Client) State() types.ClientState

// Config exposes the effective (post-default) configuration, so a caller can
// read back what the defaults resolved to (MaxUploadSize, Reconnect, ...).
func (c *Client) Config() Config

// WaitForState blocks until the client enters one of the given states or ctx
// is done. Returns the entered state or ctx.Err().
func (c *Client) WaitForState(ctx context.Context, states ...types.ClientState) (types.ClientState, error)
```

**Guarantees**

- `Start` cannot return while a *different* `Start` is in flight; concurrent
  calls are serialized with an internal mutex.
- After `Stop`, no callback runs, no subscription emits, and the reconnect
  loop is gone. `Restart` re-arms them.
- `Stop` also closes every subscription channel, so a `for ev := range sub.C`
  loop ends on its own. Handlers registered with `On*` survive a stop and are
  re-armed by the next `Start`; subscriptions do not — call `Subscribe` again
  after `Restart`.
- All work derives from a background context created by the client; `Stop`
  cancels it.

---

## 6. Pairing

Pairing is *not* a sequence you assemble — it is a state of the client.
When unpaired, the client is in `StateWaitingForPair` and produces QR events.

```go
// PairQR is one QR frame. whatsmeow cycles codes; the library just forwards
// them in order along with which index we're at.
type PairQR struct {
    Code     string   // the raw string to encode as a QR matrix
    Index    int      // 0-based
    Count    int      // total codes in this session
    ExpiresIn time.Duration // how long to display this frame
}

// SubscribePairQR starts forwarding PairQR frames to ch (buffered, channel is
// closed when pairing ends or the client stops). If the client is already
// paired, it returns ErrAlreadyPaired immediately.
func (c *Client) SubscribePairQR(ctx context.Context) (<-chan PairQR, error)

// PairWithCode initiates the "link a phone" pairing-code flow and returns the
// alphanumeric code the user enters on the phone, plus a deadline.
func (c *Client) PairWithCode(ctx context.Context, phone string) (code string, expireAt time.Time, err error)
```

Implementation notes for pairing:

- Drive whatsmeow's `events.QR` and translate each code into `PairQR`, emitting
  `QRReceived` on the event bus at the same time.
- `PairWithCode` maps to whatsmeow `Client.PairPhone(..., PairClientType(""))`,
  which returns the code string.
- On `events.PairSuccess` the state moves to `StateConnecting`; on
  `events.PairError` emit `PairFailed` and stay in `StateWaitingForPair`.

---

## 7. Events (`package ewap`, type `Event`)

The event bus is the app's window into the library. Everything whatsmeow emits
is folded into this closed set; a small `EventName()` string is included so
serializers (e.g. the web UI) can dispatch over the wire.

The event types below are *defined* in `internal/ewap` and aliased into
`ewap` (see `events.go`). This is not an implementation detail: translation
from whatsmeow events lives in `internal/ewap` per AGENTS.md, so the events
it produces have to be declared there too or the packages would import each
other. Apps see plain `ewap.IncomingMessage` — and because the union marker
is unexported to `internal/ewap`, no package outside it can ever implement
`Event`.

```go
// Event is a closed union. Use a type switch like:
//
//   go func() {
//       for ev := range sub.C {
//           switch e := ev.(type) {
//           case ewap.IncomingMessage: ...
//           case ewap.Receipt: ...
//           }
//       }
//   }()
type Event interface{ isEvent() }

// --- lifecycle ---
type StateChanged struct { From, To types.ClientState; Reason error }
type ConnectedEvent struct{}
type DisconnectedEvent struct { Reason error; WillReconnect bool }
type LoggedOutEvent struct { Reason string; Permanent bool }

// --- pairing ---
type QRReceived struct { QR PairQR }
type PairSuccess struct { Phone string }
type PairFailed struct { Err error; Retryable bool }

// --- messaging ---
type IncomingMessage struct { Message types.Message }         // new or re-synced old msg; Message.System=false
// MessageUpdated fires on edits, status flips, and reaction changes.
// For edits, PrevBody holds the body being replaced ("" if the library had no
// prior version stored) and Message carries the newest content with EditCount
// already incremented — apps can render "edited from X" without a round trip.
type MessageUpdated struct {
    Message  types.Message
    PrevBody string // only meaningful when Message.Edited; "" if unknown
}
type MessageRevoked struct { Chat types.JID; MessageID types.MessageID; Sender types.JID; ViewOnceOnly bool }
type Receipt struct {
    Chat       types.JID
    Sender     types.JID
    MessageIDs []types.MessageID
    Status     types.MessageStatus   // Delivered, Read, or Played
    Timestamp  time.Time
}

// --- interaction ---
type Typing struct { Chat, Sender types.JID; Typing bool }
type PresenceChanged struct { User types.JID; Online bool; LastSeen time.Time }
type GroupChanged struct {
    Group types.JID
    Kind  GroupChangeKind
    Subject string            // for KindSubject
    Topic   string            // for KindTopic
    Participants []types.JID  // for KindJoin/Leave/Promote/Demote
    Sender types.JID
    Timestamp time.Time
}
// GroupTopic is appended after the original seven so their values stay stable.
type GroupChangeKind int
const (GroupJoin GroupChangeKind = iota; GroupLeave; GroupPromote; GroupDemote; GroupSubject; GroupPhoto; GroupSettings; GroupTopic)

// ContactChanged: the contact row changed (or just became known). Only the
// fields that actually changed are set; User alone is enough to refetch.
type ContactChanged struct {
    User          types.JID
    PushName      string // new push name
    About         string // new about text ("" means unchanged, not cleared)
    AvatarID      string // picture changed to this id (avatar URLs stay the app's to fetch)
    PictureRemoved bool   // picture cleared
    Blocked       *bool  // nil when the block state did not change
}

// --- media & sync ---
type MediaProgress struct {
    Direction string        // "upload" | "download"
    Kind      string        // ewap MessageType name, e.g. "image"
    Transfer  int64         // bytes so far
    Total     int64         // 0 if unknown
}
type HistorySyncProgress struct { Total, Synced int } // conversations in this batch, done so far
type HistorySyncDone struct{ Count int }              // messages the batch contributed
```

### Subscription API

```go
// Subscription is a buffered live stream of events (default buffer 256).
// Events arrive in arrival order. If the buffer fills, the default policy
// drops the oldest event; change it with BlockOnFull (see §7.1).
type Subscription struct { C <-chan Event; B int }

// Subscribe registers a new subscription.
func (c *Client) Subscribe(opts ...SubOption) *Subscription
func DropOldest(max int) SubOption   // default: drop oldest events (keeping a queue cap)
func BlockOnFull() SubOption         // apply backpressure instead of dropping
func (s *Subscription) Close()       // unregister; the channel is closed

// On registers a handler. Returns an unsubscribe func. Handlers run on the
// internal event goroutine(s); keep them fast or fan out yourself.
func (c *Client) On(handler func(Event)) func()
func (c *Client) OnMessage(h func(IncomingMessage)) func()
func (c *Client) OnUpdated(h func(MessageUpdated)) func()
func (c *Client) OnReceipt(h func(Receipt)) func()
func (c *Client) OnTyping(h func(Typing)) func()
func (c *Client) OnPresence(h func(PresenceChanged)) func()
func (c *Client) OnGroupUpdate(h func(GroupChanged)) func()
func (c *Client) OnState(h func(StateChanged)) func()
func (c *Client) OnPairQR(h func(QRReceived)) func()
func (c *Client) OnMediaProgress(h func(MediaProgress)) func()
```

### 7.1 Dispatch policy (normative)

- A single dispatch goroutine reads whatsmeow's handler channel, translates,
  persists, and fans out to subscribers. Per-sender event order is preserved.
- Subscribers that can't keep up **drop oldest** by default (option
  `BlockOnFull` to change). A dropped event increments a counter surfaced in
  logs as `bus.dropped`.
- `stop()` semantics: `Close` unsubscribes; after the dispatch goroutine exits
  (on `Stop`), all subscription channels are closed so range loops terminate.

---

## 8. Sending

```go
// Send builds and delivers an outgoing message. It returns once the server has
// acked it (or ctx is done). Media uploads happen inside, with MediaProgress
// events emitted as bytes move.
func (c *Client) Send(ctx context.Context, chat types.JID, m types.OutgoingMessage, opts ...types.SendOption) (types.MessageID, error)

// SendText is the common case.
func (c *Client) SendText(ctx context.Context, chat types.JID, text string, opts ...types.SendOption) (types.MessageID, error)

// SendMedia uploads the single attachment and sends it. OutgoingMessage.Text
// (here: the caption) may be empty; the kind and mime type come from the
// source's filename, then its bytes. WhatsApp carries one attachment per
// message, so a second entry is ErrUnsupported rather than a second send.
func (c *Client) SendMedia(ctx context.Context, chat types.JID, m *types.MediaSource, opts ...types.SendOption) (types.MessageID, error)

// --- message operations ---
func (c *Client) SendReaction(ctx context.Context, chat types.JID, msgID types.MessageID, emoji string) error              // "" removes
func (c *Client) RevokeMessage(ctx context.Context, chat types.JID, msgID types.MessageID) error                            // delete for everyone
func (c *Client) EditText(ctx context.Context, chat types.JID, msgID types.MessageID, newText string) error

// --- read & typing ---
// MarkRead marks the given message IDs as read in chat. Passing no IDs marks
// the whole chat read (last message semantics).
func (c *Client) MarkRead(ctx context.Context, chat types.JID, ids ...types.MessageID) error
func (c *Client) SetTyping(ctx context.Context, chat types.JID, typing bool) error

// --- presence ---
func (c *Client) SetOnline(ctx context.Context, online bool) error
func (c *Client) SubscribePresence(ctx context.Context, user types.JID) error
```

**Errors you may receive from senders:** `ErrNotConnected`,
`ErrMediaTooLarge`, `ErrMediaUpload`, `ErrUnsupported` (several attachments),
`ErrChatNotFound`, or wrapped transport errors. Uploads emit
`MediaProgress{Direction:"upload"}` from 0 to Total; the final event always
has `Transfer == Total`, so a UI can just render the last one. A `MessageStatus`-style audit is out of scope; `Send` ack *is* the
success signal, and later `Receipt` events deliver read/played state.

---

## 9. History, contacts, and discovery

`Chats`/`Messages` read from the ewap store first and fill from the network as
events arrive. Applications never wait on WhatsApp for a chat list.

```go
type PageOptions struct {
    Limit  int           // default 50
    Before *types.MessageID // paginate backward (older than this message)
    After  *types.MessageID // paginate forward
}

type ListOptions struct {
    Limit  int
    Offset int
    Query  string // substring filter on chat/contact names
    UnreadOnly bool
}

func (c *Client) Chats(ctx context.Context, opts ListOptions) ([]types.Chat, error)
func (c *Client) ChatByJID(ctx context.Context, jid types.JID) (*types.Chat, error)
func (c *Client) Messages(ctx context.Context, chat types.JID, opts PageOptions) ([]types.Message, error)
func (c *Client) Contacts(ctx context.Context, opts ListOptions) ([]types.Contact, error)
func (c *Client) ContactByJID(ctx context.Context, jid types.JID) (*types.Contact, error)

// ResolveName returns the best display name we know for a JID, falling back to
// the raw phone number. It never blocks on the network.
func (c *Client) ResolveName(ctx context.Context, jid types.JID) string
```

**Offline behavior:** the store is the source of truth for lists; live events
patch it upstream. After a fresh pairing the phone sends its history itself —
whatsmeow downloads each `HistorySync` batch, the library folds it into the
store (messages ride the normal ingest pipeline, so RawJSON, chat touches and
the unread rules all behave as they do live) and reports
`HistorySyncProgress` per conversation plus a final `HistorySyncDone`. The
raw batch never reaches subscribers: it is a whatsmeow protobuf and work to
do, not a notification. There is no "give me everything" request to call —
the local whatsmeow build only offers the anchor-based on-demand backfill
(`BuildHistorySyncRequest`), so lists grow from whatever the phone
volunteers, without a full app rewrite.

---

## 10. Groups

A compact, safe subset — enough for chat apps, intentionally not the full
commmunity surface.

```go
func (c *Client) CreateGroup(ctx context.Context, subject string, participants []types.JID, opts ...types.SendOption) (types.JID, error)
func (c *Client) GetGroupInfo(ctx context.Context, group types.JID) (*types.GroupInfo, error)
func (c *Client) AddParticipants(ctx context.Context, group types.JID, ids []types.JID) error
func (c *Client) RemoveParticipants(ctx context.Context, group types.JID, ids []types.JID) error
func (c *Client) PromoteParticipants(ctx context.Context, group types.JID, ids []types.JID) error
func (c *Client) DemoteParticipants(ctx context.Context, group types.JID, ids []types.JID) error
func (c *Client) SetGroupSubject(ctx context.Context, group types.JID, subject string) error
func (c *Client) SetGroupTopic(ctx context.Context, group types.JID, topic string) error
func (c *Client) SetGroupPhoto(ctx context.Context, group types.JID, png []byte) error
func (c *Client) JoinGroupWithLink(ctx context.Context, code string) (types.JID, error)
func (c *Client) GetGroupInviteLink(ctx context.Context, group types.JID) (string, error)
func (c *Client) LeaveGroup(ctx context.Context, group types.JID) error
```

`types.GroupInfo` mirrors whatsmeow's `types.GroupInfo` (subject, topic,
participants, `ParticipantVersionID` for roster invalidation, etc.) but
flattened and JSON-safe for UIs.

Every group call checks the JID is a group before dialling out
(`ErrInvalidJID`, or `ErrNotConnected` when stopped) and wraps transport
errors with `%w`, so `errors.Is(err, whatsmeow.ErrIQForbidden)` keeps working
for callers that care about the server's answer.

---

## 11. Store (`package store`)

```go
// SQLStore is the single persistence object. sql.DB is owned by the store.
type SQLStore struct{ /* private */ }

// OpenSQLite opens (creating if needed) and migrates the database at dbPath.
// mediaDir is where DownloadToCache() materializes files ("" = same dir as db).
func OpenSQLite(ctx context.Context, dbPath string, logger *slog.Logger) (*SQLStore, error)

func (s *SQLStore) Close() error

// Device returns whatsmeow's session store. Consumed by the library internally;
// exported so advanced apps can seed a device (e.g. restore from another box).
func (s *SQLStore) Device() *whatsmeowStore.Device   // nil until first pairing

// Device lifecycle (pairing uses NewDevice + SaveDevice; apps restoring a
// session from another box call SaveDevice directly).
func (s *SQLStore) NewDevice() *whatsmeowStore.Device
func (s *SQLStore) SaveDevice(ctx context.Context, d *whatsmeowStore.Device) error

// Session metadata
func (s *SQLStore) Path() string          // dbPath, used to default MediaCacheDir
func (s *SQLStore) HasMessages(ctx) (bool, error) // false => first run, request history sync

// Messages
func (s *SQLStore) UpsertMessage(ctx, m *types.Message) error
func (s *SQLStore) GetMessage(ctx, chat types.JID, id types.MessageID) (*types.Message, error) // (nil, nil) when unknown
func (s *SQLStore) ListMessages(ctx, chat types.JID, opts PageOptions) ([]types.Message, error)
func (s *SQLStore) AppendEdit(ctx, chat, id, prevBody, newBody string, editedAt time.Time) error
func (s *SQLStore) EditHistory(ctx, chat, id) ([]types.MessageEdit, error)
func (s *SQLStore) SetMessageStatus(ctx, chat, id, st types.MessageStatus) error
func (s *SQLStore) SetMessageStatusBatch(ctx, chat, ids []types.MessageID, st types.MessageStatus) error

// Chats
func (s *SQLStore) UpsertChat(ctx, c *types.Chat) error
func (s *SQLStore) GetChat(ctx, jid types.JID) (*types.Chat, error)
func (s *SQLStore) ListChats(ctx, opts ListOptions) ([]types.Chat, error)
func (s *SQLStore) TouchChat(ctx, jid, lastMsg *types.Message, unreadDelta int) error
func (s *SQLStore) SetUnread(ctx, jid types.JID, n int) error

// Contacts
func (s *SQLStore) UpsertContact(ctx, c *types.Contact) error
func (s *SQLStore) GetContact(ctx, jid types.JID) (*types.Contact, error)
func (s *SQLStore) ListContacts(ctx, opts ListOptions) ([]types.Contact, error)
func (s *SQLStore) SetContactBlocked(ctx, jid types.JID, blocked bool) error

// Opaque key/value (history cursors, feature flags)
func (s *SQLStore) GetKV(ctx, key string) ([]byte, error)   // (nil, nil) when absent
func (s *SQLStore) SetKV(ctx, key string, value []byte) error
```

The store's own `PageOptions`/`ListOptions` mirror the client's (§9), except
paging keys are message-ID strings rather than `*types.MessageID` — the store
never imports the root package. `ListMessages` always returns newest first;
`BeforeID` walks older, `AfterID` means "strictly newer than this anchor".

**Schema (normative DDL lives in `store/schema.go`):**

```
devices(...)            whatsmeow session tables (owned by whatsmeow)
messages(id, chat_jid, sender_jid, ts, type, body, media_json, raw_json, ...)
message_edits(message_id, seq, body, edited_at)   PK(message_id, seq)
chats(jid, name, type, pinned, muted, archived, last_ts, ...)
contacts(jid, name, about, avatar_url, ...)
kv(key, value)            opaque app cursors/config (history sync offsets)
```

**Edit history storage:** every edit event appends one
`message_edits` row (the *replaced* body) and updates `messages.body` to the
new content — in a single transaction. The store prunes trails older than a
policy (default keep the latest 50 versions per message) to bound growth.

**Concurrency guarantees:** `chats`, `messages`, `contacts` tables are written
by the event goroutine and read by app goroutines. All access goes through
`SQLStore` methods with `database/sql` pooling and explicit transactions where
multi-row writes happen. The library never lets a raw `*sql.DB` escape.

---

## 12. Errors, logging, and observability

```go
// Sentinel errors. Compose with fmt.Errorf("...: %w", err).
var (
    ErrNotConnected    = errors.New("ewap: client is not connected")
    ErrConnecting      = errors.New("ewap: client is still connecting")
    ErrNotLoggedIn     = errors.New("ewap: no session, pairing required")
    ErrAlreadyPaired   = errors.New("ewap: already paired")
    ErrChatNotFound    = errors.New("ewap: chat not found")
    ErrMediaTooLarge   = errors.New("ewap: media exceeds MaxUploadSize")
    ErrMediaUpload     = errors.New("ewap: media upload failed")
    ErrMediaDownload   = errors.New("ewap: media download failed")
    ErrInvalidJID      = errors.New("ewap: invalid JID")
    ErrStoreClosed     = errors.New("ewap: store is closed")
    ErrClientStopped   = errors.New("ewap: client is stopped")
    ErrUnsupported     = errors.New("ewap: not supported by this client")
    ErrNoStore         = errors.New("ewap: a store is required")
)
```

- Every exported func returns `(T, error)`; no panics on invalid input.
- **Logging:** the library logs with `*slog.Logger`. whatsmeow wants
  `waLog.Logger`; an internal adapter (`internal/whatslog`) bridges slog →
  waLog so both sides go to the same destination and level. Set levels via
  `slog.LevelVar`.
- **Observability hooks** (nice-to-have, not blocking): an optional
  `WithTraces` instrument that can be wired to `runtime/trace` or OpenTelemetry.

---

## 13. Concurrency and safety contract

| Guarantee | Where |
|---|---|
| All exported methods are safe for concurrent use | everywhere |
| `Stop`/`Restart` may be called from any goroutine, including inside a handler | lifecycle |
| Subscriptions never block the dispatch goroutine unless `BlockOnFull` | §7.1 |
| Channels are closed exactly once; no send-on-closed-channel | bus |
| No goroutine outlives `Stop` (leak-free) | lifecycle |
| Context cancellation aborts connects, sends, and downloads | all I/O |

---

## 14. WhatsApp event → ewap event mapping (implementation reference)

| whatsmeow event | ewap behavior |
|---|---|
| `events.QR` | emit `QRReceived`, forward frames via `SubscribePairQR` |
| `events.PairSuccess` | state → Connecting, emit `PairSuccess`, store phone |
| `events.PairError` | emit `PairFailed`, stay in `StateWaitingForPair` |
| `events.Connected` | state → Connected, emit `ConnectedEvent` |
| `events.Disconnected` | state → Backoff (if reconnect enabled), emit `DisconnectedEvent` with `WillReconnect` |
| `events.LoggedOut` | state → LoggedOut, emit `LoggedOutEvent`, stop reconnect |
| `events.StreamReplaced` | state → LoggedOut w/ reason "stream replaced", stop |
| `events.TemporaryBan` | state → Banned, emit `LoggedOutEvent{Permanent:false}` with message |
| `events.Message` | normalize → `types.Message`, persist; if `IsEdit`, append an `EditHistory` row (replaced body + edit timestamp) in the same transaction and emit `MessageUpdated{PrevBody}`; else if new, emit `IncomingMessage` |
| `events.Receipt` | update stored messages' status, emit `Receipt` |
| `events.ChatPresence` | emit `Typing` |
| `events.Presence` | emit `PresenceChanged`, update `contacts.online/last_seen` |
| `events.GroupInfo` | fan out one `GroupChanged` per change in the node: subject, topic, join, leave, promote, demote, then one `GroupSettings` for any locked/announce/ephemeral/approval flip; a deleted group reports `GroupLeave` (the roster went with it); the subject also backfills the chat's display name |
| `events.JoinedGroup` | emit `GroupChanged{Kind:GroupJoin}`; this event carries no wire timestamp, so the payload's stays zero |
| `events.PushName` | update `contacts.push_name`/`name`, backfill the chat name, emit `ContactChanged` |
| `events.Picture`, `events.UserAbout` | `Picture` on a group JID emits `GroupChanged{Kind:GroupPhoto}`; otherwise both update the contact row, emit `ContactChanged` |
| `events.HistorySync` | fold batch into store (unread counters set from the conversation, not per line), emit `HistorySyncProgress`, then `HistorySyncDone`; the batch itself is never published |
| `events.OfflineSyncPreview/Completed` | bookkeeping for `HistorySyncProgress` |
| `events.UndecryptableMessage` | emit `IncomingMessage{Type:MessageUnknown}` with `Body:"decryption failed"` |
| `events.Blocklist` | update `contacts.blocked`, emit `ContactChanged` |
| `events.MediaRetry` | handled internally inside `Download` (retry policy) |

The translation lives entirely in `internal/ewap/translate.go` and is the only
place allowed to name whatsmeow event types.

---

## 15. API stability policy

- **v0.x:** the surface in this doc is aspirational-normal; breaking changes
  are allowed but must be agreed in review and noted in CHANGELOG.
- **v1.0** freezes: constructing config, lifecycle, event set, send surface.
- New capabilities (newsletters, communities, business catalogs) are added as
  *new* methods/events, never by mutating existing ones.
- Deprecated symbols are marked and removed after two minor releases.

---

## 16. Migration from the current prototype

Current repo root holds `package main` (`main.go`, `client.go`, `logger.go`,
`utils.go`) — that is a prototype, not the library. Migration steps (detailed
in `implementation-plan.md`):

1. Move the prototype to `examples/cli/` and delete `root/*.go`.
2. Root becomes `package ewap` and grows the API above.
3. The prototype's `FilesLogger` is replaced by the slog adapter; keep
   `utils.go`'s `Ternary` out of the library (unused).
4. The web UI does not reuse the prototype's `gioui` dependency — it is
   removed from `go.mod`.

---

## 17. Quick start (target UX)

```go
package main

import (
    "context"
    "fmt"
    "log/slog"

    "github.com/ahmedsat/ewap"
    "github.com/ahmedsat/ewap/types"
)

func main() {
    ctx := context.Background()
    c, err := ewap.NewSQLiteClient(ctx, "wa.db")
    if err != nil { panic(err) }
    defer c.Stop()

    go func() {
        for ev := range c.Subscribe().C {
            switch e := ev.(type) {
            case ewap.IncomingMessage:
                fmt.Printf("%s: %s\n", e.Message.Sender, e.Message.Body)
            }
        }
    }()

    if err := c.Start(ctx); err != nil { panic(err) }
    jid, _ := types.ParseUserJID("+14155552671")
    id, err := c.SendText(ctx, jid, "Hello from ewap!")
    fmt.Println(id, err)
    _ = slog.Default() // library logs via slog
}