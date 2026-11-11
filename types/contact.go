package types

import "time"

// Contact is what an account knows about a user.
type Contact struct {
	JID       JID
	Name      string // display name: push name > address-book name > phone
	PushName  string
	About     string
	AvatarURL string
	Online    bool
	LastSeen  time.Time
	Blocked   bool
}
