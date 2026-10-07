package ewap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow"

	"github.com/ahmedsat/ewap/types"
)

// pairCodeTTL is how long a pairing code stays valid on the phone side. The
// window is whatsmeow's, not ours — this only tells the app when to stop
// showing the code.
const pairCodeTTL = time.Minute

// SubscribePairQR starts forwarding PairQR frames to the returned channel.
// The channel closes when pairing finishes (the client reaches
// StateConnected), when the client stops, or when ctx is done — so a
// `for qr := range ch` loop always terminates.
//
// It returns ErrAlreadyPaired when the client was started with a session.
func (c *Client) SubscribePairQR(ctx context.Context) (<-chan PairQR, error) {
	if c.hasSession() {
		return nil, ErrAlreadyPaired
	}
	// BlockOnFull: a QR frame the app never sees is a pairing attempt the
	// user cannot complete, so frames are worth waiting for.
	sub := c.Subscribe(BlockOnFull())
	out := make(chan PairQR, 4)

	go func() {
		defer close(out)
		defer sub.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-sub.C:
				if !ok {
					return // bus shut down (Stop)
				}
				switch e := ev.(type) {
				case QRReceived:
					select {
					case out <- e.QR:
					case <-ctx.Done():
						return
					}
				case StateChanged:
					// Pairing is over in either direction: connected means
					// "done, stop asking", logged out / banned means "give
					// up, nobody is scanning this".
					switch e.To {
					case types.StateConnected, types.StateLoggedOut, types.StateBanned:
						return
					}
				}
			}
		}
	}()

	return out, nil
}

// PairWithCode starts the "link a phone" code flow and returns the code the
// user enters on the phone plus the time it expires. QR frames keep flowing
// on the bus meanwhile; the caller picks whichever UX it wants.
func (c *Client) PairWithCode(ctx context.Context, phone string) (code string, expireAt time.Time, err error) {
	if c.hasSession() {
		return "", time.Time{}, ErrAlreadyPaired
	}
	tr := c.transport()
	if tr == nil {
		return "", time.Time{}, ErrNotConnected
	}
	code, err = tr.PairWithCode(ctx, phone)
	if err != nil {
		return "", time.Time{}, wrapPairError(err)
	}
	return code, time.Now().Add(pairCodeTTL), nil
}

// wrapPairError maps the input errors whatsmeow can return to the ewap
// sentinels (docs/api-design.md §12) so apps can branch on ErrInvalidJID
// without knowing upstream's error values.
func wrapPairError(err error) error {
	switch {
	case errors.Is(err, whatsmeow.ErrPhoneNumberTooShort),
		errors.Is(err, whatsmeow.ErrPhoneNumberIsNotInternational):
		return fmt.Errorf("%w: %v", ErrInvalidJID, err)
	default:
		return fmt.Errorf("ewap: pair with code: %w", err)
	}
}
