package ewap

import (
	"errors"

	"github.com/ahmedsat/ewap/store"
)

// Sentinel errors. Callers should test them with errors.Is; the library wraps
// them with context where useful.
var (
	ErrNotConnected     = errors.New("ewap: client is not connected")
	ErrNotPaired        = errors.New("ewap: account is not paired")
	ErrAlreadyPaired    = errors.New("ewap: account is already paired")
	ErrLoggedOut        = errors.New("ewap: account is logged out")
	ErrBanned           = errors.New("ewap: account is banned")
	ErrPairingFailed    = errors.New("ewap: pairing failed or expired")
	ErrAccountNotFound  = errors.New("ewap: account not found")
	ErrAmbiguousAccount = errors.New("ewap: account reference is ambiguous")
	ErrAccountInUse     = errors.New("ewap: account is already connected")
	ErrChatNotFound     = errors.New("ewap: chat not found")
	ErrInvalidJID       = errors.New("ewap: invalid JID")
	ErrMediaTooLarge    = errors.New("ewap: media exceeds MaxUploadSize")
	ErrMediaUpload      = errors.New("ewap: media upload failed")
	ErrMediaDownload    = errors.New("ewap: media download failed")
	ErrUnsupported      = errors.New("ewap: not supported by this client")
	ErrAppClosed        = errors.New("ewap: app is closed")

	// ErrStoreClosed is returned by store methods after Close.
	ErrStoreClosed = store.ErrClosed
)
