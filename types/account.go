package types

import "time"

// AccountState is the observable lifecycle state of one account.
type AccountState uint8

const (
	// AccountStopped means the account is known but not connected.
	AccountStopped AccountState = iota
	// AccountConnecting means a websocket handshake is in progress.
	AccountConnecting
	// AccountWaitingForPair means there is no session yet and the user must
	// scan a QR code or enter a pairing code.
	AccountWaitingForPair
	// AccountConnected means the account is authenticated and live.
	AccountConnected
	// AccountBackoff means the connection was lost and a reconnect is pending.
	AccountBackoff
	// AccountLoggedOut means the session was invalidated.
	AccountLoggedOut
	// AccountBanned means WhatsApp temporarily or permanently banned the account.
	AccountBanned
)

func (s AccountState) String() string {
	switch s {
	case AccountStopped:
		return "stopped"
	case AccountConnecting:
		return "connecting"
	case AccountWaitingForPair:
		return "waiting-for-pair"
	case AccountConnected:
		return "connected"
	case AccountBackoff:
		return "backoff"
	case AccountLoggedOut:
		return "logged-out"
	case AccountBanned:
		return "banned"
	default:
		return "unknown"
	}
}

// Account is one WhatsApp session stored in an ewap database.
type Account struct {
	JID       JID    // user JID (phone); zero while unpaired
	Device    JID    // AD-JID (user:device); zero while unpaired
	Phone     string // dialable phone number, e.g. "+201234567890"
	PushName  string
	Platform  string
	Label     string // user-chosen alias, e.g. "work"
	Paired    bool
	State     AccountState
	CreatedAt time.Time
	LastSeen  time.Time
}
