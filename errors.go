package ewap

import "errors"

var (
	// ErrNotLoggedIn is returned when an action requires a logged-in WhatsApp session.
	ErrNotLoggedIn = errors.New("not logged in")
	// ErrNotConnected is returned when an action requires an active client connection.
	ErrNotConnected = errors.New("not connected")
	// ErrInvalidRecipient is returned when the recipient is missing or invalid.
	ErrInvalidRecipient = errors.New("invalid recipient")
	// ErrInvalidMessage is returned when the message text is missing or invalid.
	ErrInvalidMessage = errors.New("invalid message")
	// ErrAlreadyClosed is returned when operating on a closed app.
	ErrAlreadyClosed = errors.New("app closed")
	// ErrAlreadyConnected is returned when Connect is called while already connected/connecting.
	ErrAlreadyConnected = errors.New("already connected")
	// ErrNotFound is returned when a requested message does not exist.
	ErrNotFound = errors.New("not found")
	// ErrInvalidQuery is returned when a message query is invalid.
	ErrInvalidQuery = errors.New("invalid query")
)
