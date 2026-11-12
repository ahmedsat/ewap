package types

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

// MessageType is the high-level kind of a message.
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

// MessageStatus tracks the delivery state of an outgoing message.
type MessageStatus uint8

const (
	StatusPending MessageStatus = iota
	StatusSent
	StatusDelivered
	StatusRead
	StatusPlayed
	StatusFailed
)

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

// Reaction is one emoji reaction to a message.
type Reaction struct {
	Emoji     string
	Sender    JID
	Timestamp time.Time
}

// Location is a shared geographic point.
type Location struct {
	Lat, Lon float64
	Name     string
	URL      string
}

// Media describes an attachment. The CDN fields make lazy downloads possible:
// the bytes are fetched only when Download is called, possibly long after the
// event that carried the message.
type Media struct {
	Kind          string // "image", "video", "audio", "document", "sticker"
	MimeType      string
	Size          int64
	Filename      string
	Caption       string
	Duration      time.Duration
	Width         int
	Height        int
	Thumbnail     []byte // small preview; may be empty
	DirectPath    string
	MediaKey      []byte
	FileSHA256    []byte
	FileEncSHA256 []byte
}

// Message is the canonical message shape in ewap.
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

// MessageEdit is one previous version of an edited message. Seq is 1-based and
// ordered oldest to newest.
type MessageEdit struct {
	Seq      int64
	Body     string
	EditedAt time.Time
}

// OutgoingMessage is the content of a message to be sent.
type OutgoingMessage struct {
	Type  MessageType
	Body  string
	Media *Media
	// Location is set when Type is MessageLocation.
	Location *Location
}

// SendSpec collects optional send behaviour. Zero values mean defaults.
type SendSpec struct {
	ReplyTo         *MessageID
	Mentions        []JID
	MentionEveryone bool
}

// SendOption configures a send operation.
type SendOption func(*SendSpec)

// ReplyingTo makes the message a reply to id. The original message is quoted via
// ContextInfo.
func ReplyingTo(id MessageID) SendOption {
	return func(s *SendSpec) { s.ReplyTo = &id }
}

// WithMentions mentions the given users in the message.
func WithMentions(ids ...JID) SendOption {
	return func(s *SendSpec) {
		s.Mentions = append(s.Mentions, ids...)
	}
}

// MentionEveryone mentions every participant in a group.
func MentionEveryone() SendOption {
	return func(s *SendSpec) { s.MentionEveryone = true }
}

// ApplySendOptions applies the given options and returns the resulting spec.
func ApplySendOptions(opts ...SendOption) SendSpec {
	var s SendSpec
	for _, opt := range opts {
		opt(&s)
	}
	return s
}

// Page describes a paging window for Messages.
type Page struct {
	Limit  int        // default 50
	Before *MessageID // older than this (exclusive)
	After  *MessageID // newer than this (exclusive)
}

// ListOptions describes filtering and paging for list operations.
type ListOptions struct {
	Limit      int
	Offset     int
	Query      string
	UnreadOnly bool
}

// MediaSource is the source of media to be sent. Exactly one of Data or Reader
// should be provided; Data takes precedence.
type MediaSource struct {
	Filename string
	MimeType string
	Data     []byte
	Reader   io.Reader
	// Caption is optional text attached to image and video messages.
	Caption string
	// Thumbnail is an optional small preview (e.g. JPEG for video).
	Thumbnail []byte
}

// File reads path into a MediaSource. The entire file is loaded into memory.
func File(path string) (MediaSource, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return MediaSource{}, err
	}
	return Bytes(filepath.Base(path), data), nil
}

// Bytes builds a MediaSource from an in-memory buffer.
func Bytes(name string, b []byte) MediaSource {
	return MediaSource{Filename: name, Data: b}
}
