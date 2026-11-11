package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// AccountRecord is the store's view of one account: whatsmeow's device record
// joined with ewap's metadata overlay.
type AccountRecord struct {
	JID             string // user JID
	DeviceJID       string // AD-JID
	Phone           string
	PushName        string
	Platform        string
	Label           string
	Paired          bool
	CreatedAt       time.Time
	LastConnectedAt time.Time
}

// ListAccounts returns every paired account in the database.
func (s *SQLStore) ListAccounts(ctx context.Context) ([]AccountRecord, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	devices, err := s.container.GetAllDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("ewap: list devices: %w", err)
	}
	meta, err := s.accountMeta(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]AccountRecord, 0, len(devices))
	for _, dev := range devices {
		if dev.ID == nil {
			continue
		}
		user := dev.ID.ToNonAD()
		rec := AccountRecord{
			JID:       user.String(),
			DeviceJID: dev.ID.String(),
			Phone:     types.Phone(user),
			PushName:  dev.PushName,
			Platform:  dev.Platform,
			Paired:    true,
		}
		if m, ok := meta[rec.JID]; ok {
			rec.Label = m.Label
			rec.CreatedAt = m.CreatedAt
			rec.LastConnectedAt = m.LastConnectedAt
			if m.Phone != "" {
				rec.Phone = m.Phone
			}
		}
		if rec.Label == "" {
			rec.Label = rec.Phone
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Phone < out[j].Phone })
	return out, nil
}

// AccountMeta returns the metadata overlay row for jid, or (nil, nil) when it
// does not exist.
func (s *SQLStore) AccountMeta(ctx context.Context, jid string) (*AccountRecord, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rec, err := s.scanAccountMeta(s.db.QueryRowContext(ctx,
		`SELECT jid, phone, label, push_name, platform, created_at, last_connected_at
		   FROM ewap_accounts WHERE jid = ?`, jid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ewap: get account metadata: %w", err)
	}
	return rec, nil
}

// PutAccountMeta upserts the metadata overlay for rec.JID.
func (s *SQLStore) PutAccountMeta(ctx context.Context, rec AccountRecord) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if rec.JID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ewap_accounts
		   (jid, phone, label, push_name, platform, created_at, last_connected_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (jid) DO UPDATE SET
		   phone = excluded.phone,
		   label = excluded.label,
		   push_name = excluded.push_name,
		   platform = excluded.platform,
		   created_at = CASE WHEN ewap_accounts.created_at = 0
		                     THEN excluded.created_at ELSE ewap_accounts.created_at END,
		   last_connected_at = excluded.last_connected_at`,
		rec.JID, rec.Phone, rec.Label, rec.PushName, rec.Platform,
		timeToMillis(rec.CreatedAt), timeToMillis(rec.LastConnectedAt),
	)
	if err != nil {
		return fmt.Errorf("ewap: save account metadata: %w", err)
	}
	return nil
}

// DeleteAccountMeta removes the metadata overlay for jid.
func (s *SQLStore) DeleteAccountMeta(ctx context.Context, jid string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ewap_accounts WHERE jid = ?`, jid); err != nil {
		return fmt.Errorf("ewap: delete account metadata: %w", err)
	}
	return nil
}

// TouchAccount records that the account connected at at.
func (s *SQLStore) TouchAccount(ctx context.Context, jid string, at time.Time) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE ewap_accounts SET last_connected_at = ? WHERE jid = ?`,
		timeToMillis(at), jid)
	if err != nil {
		return fmt.Errorf("ewap: touch account: %w", err)
	}
	return nil
}

func (s *SQLStore) accountMeta(ctx context.Context) (map[string]AccountRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT jid, phone, label, push_name, platform, created_at, last_connected_at
		   FROM ewap_accounts`)
	if err != nil {
		return nil, fmt.Errorf("ewap: list account metadata: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]AccountRecord)
	for rows.Next() {
		rec, err := s.scanAccountMeta(rows)
		if err != nil {
			return nil, fmt.Errorf("ewap: scan account metadata: %w", err)
		}
		out[rec.JID] = *rec
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ewap: list account metadata: %w", err)
	}
	return out, nil
}

type scannable interface {
	Scan(dest ...any) error
}

func (s *SQLStore) scanAccountMeta(row scannable) (*AccountRecord, error) {
	var rec AccountRecord
	var created, connected int64
	if err := row.Scan(&rec.JID, &rec.Phone, &rec.Label, &rec.PushName,
		&rec.Platform, &created, &connected); err != nil {
		return nil, err
	}
	rec.CreatedAt = millisToTime(created)
	rec.LastConnectedAt = millisToTime(connected)
	return &rec, nil
}

func timeToMillis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func millisToTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
