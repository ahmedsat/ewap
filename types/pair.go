package types

import "time"

// PairQR is one QR frame for the "link a device" flow.
type PairQR struct {
	Code      string // raw string to encode as a QR matrix
	Index     int    // 0-based frame index
	Count     int    // total frames, or 0 when the session does not report one
	ExpiresIn time.Duration
}
