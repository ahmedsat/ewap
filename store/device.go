package store

import (
	"context"
	"fmt"

	waAdv "go.mau.fi/whatsmeow/proto/waAdv"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// Device is a thin wrapper around whatsmeow's device record. It keeps
// whatsmeow out of the public API while still giving advanced callers an
// escape hatch through Unwrap.
type Device struct {
	inner *waStore.Device
}

// NewDevice creates an unsaved device record. Pairing saves it automatically.
func (s *SQLStore) NewDevice() (*Device, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	inner := s.container.NewDevice()
	// whatsmeow leaves Account nil until pairing; PutDevice dereferences it,
	// so give it a placeholder with the lengths its schema checks. Pairing
	// overwrites every field with the real identity.
	if inner.Account == nil {
		inner.Account = &waAdv.ADVSignedDeviceIdentity{
			Details:             []byte{},
			AccountSignatureKey: make([]byte, 32),
			AccountSignature:    make([]byte, 64),
			DeviceSignature:     make([]byte, 64),
		}
	}
	return &Device{inner: inner}, nil
}

// DeviceByUser finds a saved device by its user JID. It returns (nil, nil)
// when no such device exists.
func (s *SQLStore) DeviceByUser(ctx context.Context, user types.JID) (*Device, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	devices, err := s.container.GetAllDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("ewap: list devices: %w", err)
	}
	want := user.ToNonAD().String()
	for _, dev := range devices {
		if dev.ID == nil {
			continue
		}
		if dev.ID.ToNonAD().String() == want {
			return &Device{inner: dev}, nil
		}
	}
	return nil, nil
}

// DeviceByJID finds a saved device by its AD-JID. It returns (nil, nil) when
// no such device exists.
func (s *SQLStore) DeviceByJID(ctx context.Context, jid types.JID) (*Device, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	dev, err := s.container.GetDevice(ctx, jid)
	if err != nil {
		return nil, fmt.Errorf("ewap: get device: %w", err)
	}
	if dev == nil {
		return nil, nil
	}
	return &Device{inner: dev}, nil
}

// Save persists the device record.
func (s *SQLStore) SaveDevice(ctx context.Context, d *Device) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if d == nil || d.inner == nil {
		return fmt.Errorf("ewap: nil device")
	}
	if err := d.inner.Save(ctx); err != nil {
		return fmt.Errorf("ewap: save device: %w", err)
	}
	return nil
}

// Delete removes the device and its session.
func (s *SQLStore) DeleteDevice(ctx context.Context, d *Device) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if d == nil || d.inner == nil {
		return fmt.Errorf("ewap: nil device")
	}
	if err := d.inner.Delete(ctx); err != nil {
		return fmt.Errorf("ewap: delete device: %w", err)
	}
	return nil
}

// UserJID returns the account's user JID, or the zero JID while unpaired.
func (d *Device) UserJID() types.JID {
	if d == nil || d.inner == nil || d.inner.ID == nil {
		return types.EmptyJID
	}
	return d.inner.ID.ToNonAD()
}

// DeviceJID returns the account's AD-JID, or the zero JID while unpaired.
func (d *Device) DeviceJID() types.JID {
	if d == nil || d.inner == nil || d.inner.ID == nil {
		return types.EmptyJID
	}
	return *d.inner.ID
}

// SetJID sets the device JID. Pairing does this itself; it is exported for
// restoring a session from elsewhere.
func (d *Device) SetJID(jid types.JID) {
	if d == nil || d.inner == nil {
		return
	}
	d.inner.ID = &jid
}

// PushName returns the account's push name.
func (d *Device) PushName() string {
	if d == nil || d.inner == nil {
		return ""
	}
	return d.inner.PushName
}

// Platform returns the platform string reported by WhatsApp.
func (d *Device) Platform() string {
	if d == nil || d.inner == nil {
		return ""
	}
	return d.inner.Platform
}

// Unwrap returns the underlying whatsmeow device. Advanced use only.
func (d *Device) Unwrap() *waStore.Device {
	if d == nil {
		return nil
	}
	return d.inner
}
