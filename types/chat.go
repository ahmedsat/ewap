package types

import "time"

// ChatType classifies a chat from its JID and metadata.
type ChatType uint8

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

// ChatTypeFor classifies a JID without consulting the network.
func ChatTypeFor(jid JID) ChatType {
	switch {
	case IsGroup(jid):
		return ChatGroup
	case IsBroadcast(jid):
		return ChatBroadcast
	case IsNewsletter(jid):
		return ChatNewsletter
	default:
		return ChatIndividual
	}
}

// Chat is a conversation in an account.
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
