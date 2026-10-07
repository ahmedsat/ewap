package types

import (
	"io"
	"time"
)

// SendOption tweaks a send. Options are variadic and optional.
type SendOption func(*sendSpec)

type sendSpec struct {
	replyTo           *MessageID
	mentions          []JID
	mentionEveryone   bool
	disappearingTimer time.Duration
	ephemeral         bool
}

// ReplyingTo marks the message as a reply to id.
func ReplyingTo(id MessageID) SendOption {
	return func(s *sendSpec) { s.replyTo = &id }
}

// WithMentions adds explicit mention targets. The recipient themselves never
// need a mention entry.
func WithMentions(ids ...JID) SendOption {
	return func(s *sendSpec) { s.mentions = append(s.mentions, ids...) }
}

// MentionEveryone pings the whole group (group chats only). Offered as an
// explicit opt-in so a typo cannot ping a whole group.
func MentionEveryone() SendOption {
	return func(s *sendSpec) { s.mentionEveryone = true }
}

// WithDisappearingTimer marks the message to auto-delete after d. 0 uses the
// chat's default timer (if any).
func WithDisappearingTimer(d time.Duration) SendOption {
	return func(s *sendSpec) { s.disappearingTimer = d }
}

// WithEphemeral forces an ephemeral (view-once-style) message regardless of
// the chat's timer setting.
func WithEphemeral(on bool) SendOption {
	return func(s *sendSpec) { s.ephemeral = on }
}

// SendParams is the resolved form of a SendOption list. The transport layer
// needs these fields but must not know about the option closures, so this is
// the only shape that crosses the package boundary.
type SendParams struct {
	ReplyTo           *MessageID
	Mentions          []JID
	MentionEveryone   bool
	DisappearingTimer time.Duration
	Ephemeral         bool
}

// ApplySendOptions resolves opts into their effect. sendSpec stays
// unexported, so this is how any other package reads an option list.
func ApplySendOptions(opts []SendOption) SendParams {
	var s sendSpec
	for _, o := range opts {
		if o != nil {
			o(&s)
		}
	}
	return SendParams{
		ReplyTo:           s.replyTo,
		Mentions:          s.mentions,
		MentionEveryone:   s.mentionEveryone,
		DisappearingTimer: s.disappearingTimer,
		Ephemeral:         s.ephemeral,
	}
}

// MediaSource describes something to attach. Data wins if both Data and Reader
// are set; the library reads the one that is non-nil.
type MediaSource struct {
	Filename  string    // used as the WhatsApp attachment name
	MimeType  string    // optional; sniffer-augmented when empty
	Data      []byte    // full buffer (simplest)
	Reader    io.Reader // streaming; read exactly once
	Thumbnail []byte    // optional preview (JPEG/WebP)
}

// OutgoingMessage is what you pass to Client.Send. Only Text, or only
// Attachments, or both, is valid; Location may be set instead.
type OutgoingMessage struct {
	Text        string
	Attachments []*MediaSource // first entry is the primary attachment
	Location    *Location
}
