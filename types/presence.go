package types

// Presence is a contact's online state.
type Presence string

const (
	PresenceAvailable   Presence = "available"
	PresenceUnavailable Presence = "unavailable"
)

// ChatPresence is a typing state for a chat.
type ChatPresence string

const (
	ChatPresenceComposing ChatPresence = "composing"
	ChatPresencePaused    ChatPresence = "paused"
)

// ChatPresenceMedia is the media type accompanying a composing state.
type ChatPresenceMedia string
