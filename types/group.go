package types

// GroupInfo is a flattened, JSON-safe view of a group.
type GroupInfo struct {
	JID          JID
	Subject      string
	Topic        string
	Participants []GroupParticipant
	VersionID    string // roster version, for invalidation
	Announce     bool   // only admins may post
	Locked       bool   // only admins may edit group info
}

// GroupParticipant is one member of a group.
type GroupParticipant struct {
	JID   JID
	Admin bool
	Owner bool
}
