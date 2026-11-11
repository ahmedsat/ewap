package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GetKV returns an opaque value for an account. It returns (nil, nil) when the
// key is absent.
func (s *SQLStore) GetKV(ctx context.Context, accountJID, key string) ([]byte, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	var value []byte
	err := s.db.QueryRowContext(ctx,
		`SELECT value FROM ewap_kv WHERE account_jid = ? AND key = ?`,
		accountJID, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ewap: get kv: %w", err)
	}
	return value, nil
}

// SetKV stores an opaque value for an account.
func (s *SQLStore) SetKV(ctx context.Context, accountJID, key string, value []byte) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ewap_kv (account_jid, key, value) VALUES (?, ?, ?)
		 ON CONFLICT (account_jid, key) DO UPDATE SET value = excluded.value`,
		accountJID, key, value)
	if err != nil {
		return fmt.Errorf("ewap: set kv: %w", err)
	}
	return nil
}

// DeleteKV removes an opaque value.
func (s *SQLStore) DeleteKV(ctx context.Context, accountJID, key string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM ewap_kv WHERE account_jid = ? AND key = ?`,
		accountJID, key); err != nil {
		return fmt.Errorf("ewap: delete kv: %w", err)
	}
	return nil
}
