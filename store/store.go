// Package store implements the persistence layer of ewap. It owns the
// whatsmeow session store plus ewap's own chat/message/contact cache, all in
// the same SQLite database, so apps never touch whatsmeow's store directly.
//
// The SQL column layout is normative and lives in store/schema.go, with the
// narrative in docs/implementation-plan.md (M1) and docs/api-design.md §11.
package store

import (
	"log/slog"

	"database/sql"

	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

// SQLStore is the single persistence object for an ewap installation. Every
// field is unexported on purpose: apps get the *sql.DB only through method
// calls (docs/api-design.md §11 — one writer, many readers, no leaking of
// database handles to application code).
type SQLStore struct {
	db        *sql.DB
	container *sqlstore.Container
	device    *waStore.Device
	log       *slog.Logger
	path      string
	closed    bool
}

// Devices returns the stored whatsmeow device(s) in pairing order. An empty
// slice means first run (the client will have to pair).
func (s *SQLStore) Devices() []*waStore.Device {
	if s == nil || s.device == nil {
		return nil
	}
	return []*waStore.Device{s.device}
}
