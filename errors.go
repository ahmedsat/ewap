package ewap

import "errors"

// Sentinel errors. Compose with fmt.Errorf("...: %w", err) and match with
// errors.Is. Anything more specific than these is an event on the bus
// (PairFailed, StateChanged, ...) rather than an error return.
var (
	// ErrNotConnected is returned when an operation needs a live socket and
	// the client is stopped, backoff, or waiting for pairing.
	ErrNotConnected = errors.New("ewap: client is not connected")
	// ErrConnecting is returned when an operation needs a live socket but the
	// handshake is still in flight.
	ErrConnecting = errors.New("ewap: client is still connecting")
	// ErrNotLoggedIn means there is no session yet, so pairing is required.
	ErrNotLoggedIn = errors.New("ewap: no session, pairing required")
	// ErrAlreadyPaired means a session already exists, so the QR flow is
	// pointless (SubscribePairQR returns it immediately).
	ErrAlreadyPaired = errors.New("ewap: already paired")
	// ErrChatNotFound comes from the store/contact cache: no known chat for
	// the JID.
	ErrChatNotFound = errors.New("ewap: chat not found")
	// ErrMediaTooLarge means the media exceeds Config.MaxUploadSize.
	ErrMediaTooLarge = errors.New("ewap: media exceeds MaxUploadSize")
	// ErrMediaUpload means the upload of an attachment failed.
	ErrMediaUpload = errors.New("ewap: media upload failed")
	// ErrMediaDownload means the download of an attachment failed.
	ErrMediaDownload = errors.New("ewap: media download failed")
	// ErrInvalidJID means the JID string could not be parsed, or the JID has
	// no server part.
	ErrInvalidJID = errors.New("ewap: invalid JID")
	// ErrStoreClosed means the store was closed while the operation was in
	// flight (app called Close).
	ErrStoreClosed = errors.New("ewap: store is closed")
	// ErrClientStopped means Stop was called; no callbacks or subscriptions
	// will run.
	ErrClientStopped = errors.New("ewap: client is stopped")
	// ErrUnsupported means the request is valid but this client cannot
	// honour it yet (typically because it needs data it does not hold, such
	// as a group roster). Apps should surface it instead of retrying.
	ErrUnsupported = errors.New("ewap: not supported by this client")
	// ErrNoStore is returned by entry points that need Config.Store when it is
	// nil (a nil store would otherwise panic on the first write).
	ErrNoStore = errors.New("ewap: a store is required")
)
