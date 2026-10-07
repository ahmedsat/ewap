// Package types contains the data models shared by the ewap library and every
// app built on it. It depends only on the standard library and whatsmeow's
// type aliases, and never talks to WhatsApp or the network.
package types

import (
	"fmt"
	"time"
)

// ClientState is the lifecycle state of a Client. Apps render this directly
// (see String) rather than mapping their own labels.
type ClientState int

const (
	StateNew            ClientState = iota // constructed, never started
	StateDisconnected                      // stopped or not connected
	StateConnecting                        // websocket handshake in progress
	StateWaitingForPair                    // no session: QR / pairing code required
	StateConnected                         // authenticated and live
	StateBackoff                           // reconnect waiting on backoff timer
	StateBanned                            // temporary/permanent ban
	StateLoggedOut                         // session invalidated (from phone or server)
)

// String returns a stable lowercase name. The same values are used verbatim
// as the "to" field of state events on the wire, so they are part of the
// public contract and must not change.
func (s ClientState) String() string {
	switch s {
	case StateNew:
		return "new"
	case StateDisconnected:
		return "disconnected"
	case StateConnecting:
		return "connecting"
	case StateWaitingForPair:
		return "waiting_for_pair"
	case StateConnected:
		return "connected"
	case StateBackoff:
		return "backoff"
	case StateBanned:
		return "banned"
	case StateLoggedOut:
		return "logged_out"
	default:
		return fmt.Sprintf("ClientState(%d)", int(s))
	}
}

// ChatType distinguishes the chat shapes ewap knows about.
type ChatType int

const (
	ChatIndividual ChatType = iota
	ChatGroup
	ChatBroadcast
	ChatNewsletter
)

func (t ChatType) String() string {
	switch t {
	case ChatIndividual:
		return "individual"
	case ChatGroup:
		return "group"
	case ChatBroadcast:
		return "broadcast"
	case ChatNewsletter:
		return "newsletter"
	default:
		return "unknown"
	}
}

// Contact is a cached profile entry for a person or bot.
type Contact struct {
	JID       JID       `json:"jid"`
	Name      string    `json:"name"` // display name: push name > verified > phone number
	PushName  string    `json:"push_name,omitempty"`
	About     string    `json:"about,omitempty"`
	AvatarURL string    `json:"avatar_url,omitempty"`
	Online    bool      `json:"online,omitempty"`
	LastSeen  time.Time `json:"last_seen,omitempty"`
	Blocked   bool      `json:"blocked,omitempty"`
}

// Chat is a single conversation: the denormalized snapshot the store keeps so
// chat lists render without touching the network.
type Chat struct {
	JID             JID       `json:"jid"`
	Name            string    `json:"name"`
	Type            ChatType  `json:"type"`
	ParticipantCnt  int       `json:"participant_count,omitempty"`
	Unread          int       `json:"unread"`
	Pinned          bool      `json:"pinned,omitempty"`
	Muted           bool      `json:"muted,omitempty"`
	Archived        bool      `json:"archived,omitempty"`
	LastMessage     *Message  `json:"last_message,omitempty"`
	LastInteraction time.Time `json:"last_interaction,omitempty"`
	AvatarURL       string    `json:"avatar_url,omitempty"`
}
