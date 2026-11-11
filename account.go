package ewap

import (
	"sync"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// Account is one WhatsApp session in an App. Handles are owned by the App and
// are safe for concurrent use.
type Account struct {
	app *App

	mu    sync.RWMutex
	meta  store.AccountRecord
	state types.AccountState
	dev   *store.Device
}

// Me returns a snapshot of the account's identity and state.
func (a *Account) Me() types.Account {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return types.Account{
		JID:       parseOrEmpty(a.meta.JID),
		Device:    parseOrEmpty(a.meta.DeviceJID),
		Phone:     a.meta.Phone,
		PushName:  a.meta.PushName,
		Platform:  a.meta.Platform,
		Label:     a.meta.Label,
		Paired:    a.meta.Paired,
		State:     a.state,
		CreatedAt: a.meta.CreatedAt,
		LastSeen:  a.meta.LastConnectedAt,
	}
}

// State reports the current lifecycle state.
func (a *Account) State() types.AccountState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state
}

// JID returns the account's user JID, or the zero JID while unpaired.
func (a *Account) JID() types.JID {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return parseOrEmpty(a.meta.JID)
}

// Label returns the human alias for this account.
func (a *Account) Label() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.meta.Label
}

func (a *Account) update(rec store.AccountRecord) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.meta = rec
}
