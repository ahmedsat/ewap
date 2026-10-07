package types

import (
	"context"
	"errors"
	"io"
	"time"
)

// MessageType is the coarse WhatsApp message shape.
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
	MessageSystem
)

// String returns a stable lowercase name, used verbatim as the "kind" payload
// of MediaProgress events. Part of the wire contract; do not change.
func (t MessageType) String() string {
	switch t {
	case MessageText:
		return "text"
	case MessageImage:
		return "image"
	case MessageVideo:
		return "video"
	case MessageAudio:
		return "audio"
	case MessageDocument:
		return "document"
	case MessageSticker:
		return "sticker"
	case MessageLocation:
		return "location"
	case MessageContact:
		return "contact"
	case MessagePoll:
		return "poll"
	case MessageSystem:
		return "system"
	default:
		return "unknown"
	}
}

// MessageStatus tracks the delivered/read lifecycle of a message. Only
// outgoing messages carry a Status the app should render.
type MessageStatus uint8

const (
	StatusPending MessageStatus = iota // queued locally, send not acked
	StatusSent                         // delivered to WhatsApp server
	StatusDelivered
	StatusRead
	StatusPlayed
	StatusFailed
)

// String returns a stable lowercase name.
func (s MessageStatus) String() string {
	switch s {
	case StatusPending:
		return "pending"
	case StatusSent:
		return "sent"
	case StatusDelivered:
		return "delivered"
	case StatusRead:
		return "read"
	case StatusPlayed:
		return "played"
	case StatusFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// Reaction is a single emoji reaction on a message.
type Reaction struct {
	Emoji     string    `json:"emoji"`
	Sender    JID       `json:"sender"`
	Timestamp time.Time `json:"timestamp,omitempty"`
}

// MessageEdit is one previous version of an edited message. Rows are 1-based
// and ordered oldest → newest: seq 1 is the original body as stored, then
// each subsequent row is the body as it read after the previous edit.
type MessageEdit struct {
	Seq      int64     `json:"seq"`
	Body     string    `json:"body"`
	EditedAt time.Time `json:"edited_at,omitempty"`
}

// Media is lazy: bytes are only fetched when Download* is called, which lets
// chat lists and previews stay cheap.
type Media struct {
	Kind     string        `json:"kind"` // "image" | "video" | "audio" | "document" | "sticker"
	MimeType string        `json:"mime_type,omitempty"`
	Size     int64         `json:"size,omitempty"`
	Filename string        `json:"filename,omitempty"`
	Caption  string        `json:"caption,omitempty"`
	Duration time.Duration `json:"duration_ns,omitempty"`
	Width    int           `json:"width,omitempty"`
	Height   int           `json:"height,omitempty"`
	// DirectPath and the hashes are the CDN credentials for the file. They
	// are what lets Download work long after the event that carried the
	// message is gone, so they are persisted with the rest of the record —
	// apps should treat them as opaque.
	DirectPath    string `json:"direct_path,omitempty"`
	MediaKey      []byte `json:"media_key,omitempty"`
	FileSHA256    []byte `json:"file_sha256,omitempty"`
	FileEncSHA256 []byte `json:"file_enc_sha256,omitempty"`
	// Thumbnail is a small JPEG/WebP preview; may be empty, and for messages
	// that carry one is populated at ingest time (and survives a restart:
	// it is part of the stored record).
	Thumbnail []byte `json:"thumbnail,omitempty"`
}

// Location is a pinned map location.
type Location struct {
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	Name string  `json:"name,omitempty"`
	URL  string  `json:"url,omitempty"`
}

// Message is the canonical message shape in ewap. Store it, send it, render it.
//
// The Download* and EditHistory methods delegate to resolvers the ewap client
// registers when it hands a message out; messages you fabricate yourself have
// no resolver and Download returns errNoResolver. This keeps the types package
// free of network and store code.
type Message struct {
	ID        MessageID     `json:"id"`
	Chat      JID           `json:"chat"`
	Sender    JID           `json:"sender"`
	Outgoing  bool          `json:"outgoing"`
	Timestamp time.Time     `json:"timestamp,omitempty"`
	Type      MessageType   `json:"type"`
	Body      string        `json:"body"`
	Media     *Media        `json:"media,omitempty"`
	Location  *Location     `json:"location,omitempty"`
	ReplyTo   *MessageID    `json:"reply_to,omitempty"`
	Mentions  []JID         `json:"mentions,omitempty"`
	Reactions []Reaction    `json:"reactions,omitempty"`
	Status    MessageStatus `json:"status"`
	Edited    bool          `json:"edited,omitempty"`
	EditCount int           `json:"edit_count,omitempty"`
	EditedAt  time.Time     `json:"edited_at,omitempty"`
	ViewOnce  bool          `json:"view_once,omitempty"`
	System    bool          `json:"system,omitempty"`
	RawJSON   []byte        `json:"-"` // escape hatch: full normalized record, always set by the library
}

var errNoResolver = errors.New("ewap/types: message has no wire resolver (created outside the library)")

// Download returns a reader for the decrypted media. The caller must close it.
func (m *Message) Download(ctx context.Context) (io.ReadCloser, error) {
	if m == nil || Resolvers.Download == nil {
		return nil, errNoResolver
	}
	return Resolvers.Download(ctx, m)
}

// DownloadToFile writes the media to path (creating parents) and returns it.
func (m *Message) DownloadToFile(ctx context.Context, path string) (string, error) {
	if m == nil || Resolvers.DownloadToFile == nil {
		return "", errNoResolver
	}
	return Resolvers.DownloadToFile(ctx, m, path)
}

// DownloadToCache writes the media under Config.MediaCacheDir (keyed by the
// message id) and returns the path. A message that is already cached returns
// immediately without touching the network, which is what makes it cheap to
// render an image viewer twice.
func (m *Message) DownloadToCache(ctx context.Context) (string, error) {
	if m == nil || Resolvers.DownloadToCache == nil {
		return "", errNoResolver
	}
	return Resolvers.DownloadToCache(ctx, m)
}

// EditHistory returns every previous version of this message (oldest first).
// It never blocks on the network — the trail lives in the store. When the
// message has never been edited it returns an empty slice.
//
// The history is best-effort: it only begins at the first edit observed after
// the message entered the store. If the library restarts between edits it may
// miss intermediate versions.
func (m *Message) EditHistory(ctx context.Context) ([]MessageEdit, error) {
	if m == nil || Resolvers.EditHistory == nil {
		return nil, errNoResolver
	}
	return Resolvers.EditHistory(ctx, m)
}

// FetchMediaHook and FetchHistoryHook are function shapes for Resolvers.
type (
	FetchMediaHook   func(ctx context.Context, m *Message) (io.ReadCloser, error)
	FetchFileHook    func(ctx context.Context, m *Message, path string) (string, error)
	FetchPathHook    func(ctx context.Context, m *Message) (string, error)
	FetchHistoryHook func(ctx context.Context, m *Message) ([]MessageEdit, error)
)

// Resolvers is the single seam the ewap client wires so *types.Message can
// fulfill Download* / EditHistory without the types package depending on the
// library. Apps should treat it as read-only; the client replaces it at
// construction time.
var Resolvers = struct {
	Download        FetchMediaHook
	DownloadToFile  FetchFileHook
	DownloadToCache FetchPathHook
	EditHistory     FetchHistoryHook
}{}
