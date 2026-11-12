package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// ContactRecord is a stored contact for an account.
type ContactRecord struct {
	JID       types.JID
	Name      string
	PushName  string
	About     string
	AvatarURL string
	Online    bool
	LastSeen  time.Time
	Blocked   bool
}

// UpsertContact inserts or updates a contact for an account.
func (s *SQLStore) UpsertContact(ctx context.Context, accountJID string, c types.Contact) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if accountJID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	if c.JID.IsEmpty() {
		return fmt.Errorf("ewap: contact JID is required")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ewap_contacts
		   (account_jid, jid, name, push_name, about, avatar_url, online, last_seen, blocked)
		   VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		   ON CONFLICT (account_jid, jid) DO UPDATE SET
		   name = excluded.name,
		   push_name = excluded.push_name,
		   about = excluded.about,
		   avatar_url = excluded.avatar_url,
		   online = excluded.online,
		   last_seen = excluded.last_seen,
		   blocked = excluded.blocked`,
		accountJID, c.JID.String(), c.Name, c.PushName, c.About, c.AvatarURL,
		boolInt(c.Online), timeToMillis(c.LastSeen), boolInt(c.Blocked),
	)
	if err != nil {
		return fmt.Errorf("ewap: upsert contact: %w", err)
	}
	return nil
}

// ListContacts returns all contacts for an account, ordered by name.
func (s *SQLStore) ListContacts(ctx context.Context, accountJID string) ([]ContactRecord, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT jid, name, push_name, about, avatar_url, online, last_seen, blocked
		   FROM ewap_contacts
		  WHERE account_jid = ?
		  ORDER BY name`,
		accountJID)
	if err != nil {
		return nil, fmt.Errorf("ewap: list contacts: %w", err)
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()

	var out []ContactRecord
	for rows.Next() {
		var rec ContactRecord
		var jid string
		var lastSeen int64
		var online, blocked int
		if err := rows.Scan(&jid, &rec.Name, &rec.PushName, &rec.About,
			&rec.AvatarURL, &online, &lastSeen, &blocked); err != nil {
			return nil, fmt.Errorf("ewap: scan contact: %w", err)
		}
		rec.JID = types.MustParseJID(jid)
		rec.Online = online != 0
		rec.LastSeen = millisToTime(lastSeen)
		rec.Blocked = blocked != 0
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ewap: iterate contacts: %w", err)
	}
	return out, nil
}

// GetContact returns a stored contact for an account, or (nil, nil) when absent.
func (s *SQLStore) GetContact(ctx context.Context, accountJID string, jid types.JID) (*ContactRecord, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT jid, name, push_name, about, avatar_url, online, last_seen, blocked
		   FROM ewap_contacts
		  WHERE account_jid = ? AND jid = ?`,
		accountJID, jid.String())
	var rec ContactRecord
	var jidStr string
	var lastSeen int64
	var online, blocked int
	if err := row.Scan(&jidStr, &rec.Name, &rec.PushName, &rec.About,
		&rec.AvatarURL, &online, &lastSeen, &blocked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("ewap: get contact: %w", err)
	}
	rec.JID = types.MustParseJID(jidStr)
	rec.Online = online != 0
	rec.LastSeen = millisToTime(lastSeen)
	rec.Blocked = blocked != 0
	return &rec, nil
}

// UpsertPresence updates a contact's online flag and last-seen timestamp without
// touching the display-name fields.
func (s *SQLStore) UpsertPresence(ctx context.Context, accountJID string, jid types.JID, online bool, lastSeen time.Time) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if accountJID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	if jid.IsEmpty() {
		return fmt.Errorf("ewap: contact JID is required")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ewap_contacts (account_jid, jid, online, last_seen)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT (account_jid, jid) DO UPDATE SET
		 online = excluded.online, last_seen = excluded.last_seen`,
		accountJID, jid.String(), boolInt(online), timeToMillis(lastSeen),
	)
	if err != nil {
		return fmt.Errorf("ewap: upsert presence: %w", err)
	}
	return nil
}
