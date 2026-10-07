package types

import "time"

// GroupInfo is a flattened, JSON-safe snapshot of a WhatsApp group: the
// header fields a UI renders plus the roster, in one object with no
// protobuf or upstream struct behind it.
type GroupInfo struct {
	JID      JID    `json:"jid"`
	Owner    JID    `json:"owner,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Topic    string `json:"topic,omitempty"`    // description; "" when unset
	Locked   bool   `json:"locked,omitempty"`   // only admins may edit group info
	Announce bool   `json:"announce,omitempty"` // only admins may send messages

	Created time.Time `json:"created,omitempty"`

	// ParticipantVersionID is the server's opaque version for the roster.
	// Two snapshots with the same id hold the same members, so a client can
	// skip re-rendering (or re-fetching) when nothing changed.
	ParticipantVersionID string             `json:"participant_version_id,omitempty"`
	Participants         []GroupParticipant `json:"participants,omitempty"`
	ParticipantCount     int                `json:"participant_count"`
}

// GroupParticipant is one member of a group.
type GroupParticipant struct {
	JID         JID    `json:"jid"`
	PhoneNumber JID    `json:"phone_number,omitempty"` // set when the member is known by LID only
	Admin       bool   `json:"admin,omitempty"`
	SuperAdmin  bool   `json:"super_admin,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}
