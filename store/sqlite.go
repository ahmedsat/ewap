package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	_ "github.com/mattn/go-sqlite3"

	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"

	"github.com/ahmedsat/ewap/internal/whatslog"
	"github.com/ahmedsat/ewap/types"
)

// dialect is what whatsmeow's container expects for SQLite.
const dialect = "sqlite3"

// OpenSQLite opens (creating if needed) and migrates the database at dbPath.
// dbPath may be ":memory:" for tests. logger may be nil (slog.Default()).
func OpenSQLite(ctx context.Context, dbPath string, logger *slog.Logger) (*SQLStore, error) {
	if logger == nil {
		logger = slog.Default()
	}
	db, err := sql.Open(dialect, sqliteDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", dbPath, err)
	}
	// A single writer avoids SQLITE_BUSY under the event goroutine's writes;
	// WAL still lets app goroutines read concurrently.
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping %s: %w", dbPath, err)
	}

	container := sqlstore.NewWithDB(db, dialect, whatslog.New(logger))
	if err := container.Upgrade(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: upgrade whatsmeow tables: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: apply schema: %w", err)
	}

	dev, err := firstPersistedDevice(ctx, container)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: load device: %w", err)
	}

	return &SQLStore{
		db:        db,
		container: container,
		device:    dev,
		log:       logger,
		path:      dbPath,
	}, nil
}

// firstPersistedDevice returns the first device row actually saved in the
// database, or nil when this is a fresh install. We deliberately avoid
// container.GetFirstDevice here: it synthesizes a brand-new in-memory device
// when none exists, which would make Device() lie about having a session and
// break the ErrNotLoggedIn / ErrAlreadyPaired logic in package ewap.
func firstPersistedDevice(ctx context.Context, c *sqlstore.Container) (*waStore.Device, error) {
	devices, err := c.GetAllDevices(ctx)
	if err != nil {
		return nil, err
	}
	if len(devices) == 0 {
		return nil, nil
	}
	return devices[0], nil
}

// sqliteDSN adds the pragmas every connection needs. foreign_keys is on so a
// message row cannot outlive its chat; WAL keeps readers from blocking the
// writer; busy_timeout makes concurrent writers wait instead of failing.
func sqliteDSN(path string) string {
	sep := "?"
	if path == ":memory:" {
		sep = "?"
	}
	return path + sep +
		"_foreign_keys=on&" +
		"_journal_mode=WAL&" +
		"_busy_timeout=5000&" +
		"_synchronous=NORMAL"
}

// Close releases the database. Idempotent: a second call is a no-op that
// still returns nil so defers can be naive.
func (s *SQLStore) Close() error {
	if s == nil {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

// Device returns whatsmeow's session store. Consumed by the library
// internally; exported so advanced apps can seed a device (e.g. restore from
// another box). It may be nil before first pairing.
func (s *SQLStore) Device() *waStore.Device {
	if s == nil {
		return nil
	}
	return s.device
}

// ClearDevice forgets the cached session (after Logout). whatsmeow already
// deleted its rows; this only stops the store from handing the same stale
// pointer back to the next Start.
func (s *SQLStore) ClearDevice() {
	if s == nil {
		return
	}
	s.device = nil
}

// NewDevice builds an unsaved device for the pairing handshake (M2). Nothing
// hits the database until SaveDevice is called after a successful pair.
func (s *SQLStore) NewDevice() *waStore.Device { return s.container.NewDevice() }

// SaveDevice persists a device and makes it the current one. Pairing calls
// this once the server confirms the link; before that the store keeps
// reporting Device() == nil (no session).
func (s *SQLStore) SaveDevice(ctx context.Context, d *waStore.Device) error {
	if err := s.guard(); err != nil {
		return err
	}
	if d == nil {
		return errors.New("store: nil device")
	}
	if err := s.container.PutDevice(ctx, d); err != nil {
		return fmt.Errorf("store: save device: %w", err)
	}
	s.device = d
	return nil
}

// Path reports the database path the store was opened with. Config uses it
// to derive the default media cache directory.
func (s *SQLStore) Path() string { return s.path }

// errStoreClosed is the sentinel every store method reports after Close.
var errStoreClosed = errors.New("store is closed")

// guard returns errStoreClosed when the store was closed underneath the
// caller; every public method calls it first so a racing Close cannot turn
// into a driver panic.
func (s *SQLStore) guard() error {
	if s == nil || s.closed {
		return errStoreClosed
	}
	return nil
}

// now is the timestamp the store stamps on rows written without an explicit
// time (server time normally, local time when the network clock is unknown).
func now() time.Time { return time.Now().UTC() }

// UpsertMessage stores or replaces one message row. The JSON sub-columns are
// marshalled here so callers stay in types-land.
func (s *SQLStore) UpsertMessage(ctx context.Context, m *types.Message) error {
	if err := s.guard(); err != nil {
		return err
	}
	if m == nil {
		return errors.New("store: nil message")
	}
	row := messageRowFrom(m)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO messages (id, chat_jid, sender_jid, outgoing, ts, type, body, status,
                      edited, edit_count, edited_at, view_once, system,
                      reply_to, mentions, reactions, media_json, location_json, raw_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(chat_jid, id) DO UPDATE SET
    sender_jid = excluded.sender_jid,
    outgoing   = excluded.outgoing,
    ts         = excluded.ts,
    type       = excluded.type,
    body       = excluded.body,
    status     = excluded.status,
    edited     = excluded.edited,
    edit_count = excluded.edit_count,
    edited_at  = excluded.edited_at,
    view_once  = excluded.view_once,
    system     = excluded.system,
    reply_to   = excluded.reply_to,
    mentions   = excluded.mentions,
    reactions  = excluded.reactions,
    media_json = excluded.media_json,
    location_json = excluded.location_json,
    raw_json   = excluded.raw_json`,
		row.id, row.chat, row.sender, row.outgoing, row.ts, row.typ, row.body, row.status,
		row.edited, row.editCount, row.editedAt, row.viewOnce, row.system,
		row.replyTo, row.mentions, row.reactions, row.media, row.location, row.raw,
	)
	if err != nil {
		return fmt.Errorf("store: upsert message %s/%s: %w", m.Chat, m.ID, err)
	}
	return nil
}

// GetMessage reads one message back. Returns (nil, nil) when unknown so
// callers can distinguish "not here" from a real error.
func (s *SQLStore) GetMessage(ctx context.Context, chat types.JID, id types.MessageID) (*types.Message, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	row, err := s.scanMessage(ctx, `
SELECT id, chat_jid, sender_jid, outgoing, ts, type, body, status,
       edited, edit_count, edited_at, view_once, system,
       reply_to, mentions, reactions, media_json, location_json, raw_json
FROM messages WHERE chat_jid = ? AND id = ?`, chat.String(), string(id))
	if err != nil {
		return nil, err
	}
	return row, nil
}

// ListMessages returns one page of a chat, newest first. opts.Limit <= 0
// means 50 (api-design §9 default). Before/After paginate by timestamp so a
// message ID that vanished from the page window cannot duplicate a row.
func (s *SQLStore) ListMessages(ctx context.Context, chat types.JID, opts PageOptions) ([]types.Message, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT id, chat_jid, sender_jid, outgoing, ts, type, body, status,
	                 edited, edit_count, edited_at, view_once, system,
	                 reply_to, mentions, reactions, media_json, location_json, raw_json
	          FROM messages WHERE chat_jid = ?`
	args := []any{chat.String()}
	if opts.BeforeID != "" {
		query += ` AND ts < (SELECT ts FROM messages WHERE chat_jid = ? AND id = ?)`
		args = append(args, chat.String(), opts.BeforeID)
	}
	if opts.AfterID != "" {
		query += ` AND ts > (SELECT ts FROM messages WHERE chat_jid = ? AND id = ?)`
		args = append(args, chat.String(), opts.AfterID)
	}
	query += ` ORDER BY ts DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer rows.Close()
	return scanMessages(rows)
}

// AppendEdit records one revision. It is transactional: the replaced body is
// inserted into message_edits, messages.body is updated, and the trail is
// pruned to editRetention rows — or none of it happens (M4 acceptance:
// "no partial state on forced failure").
func (s *SQLStore) AppendEdit(ctx context.Context, chat types.JID, id types.MessageID, prevBody string, newBody string, editedAt time.Time) error {
	if err := s.guard(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin edit: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op once committed

	var nextSeq int64
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) + 1 FROM message_edits WHERE chat_jid = ? AND message_id = ?`,
		chat.String(), string(id)).Scan(&nextSeq)
	if err != nil {
		return fmt.Errorf("store: next edit seq: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO message_edits (chat_jid, message_id, seq, body, edited_at) VALUES (?, ?, ?, ?, ?)`,
		chat.String(), string(id), nextSeq, prevBody, editedAt.UnixNano())
	if err != nil {
		return fmt.Errorf("store: insert edit: %w", err)
	}
	res, err := tx.ExecContext(ctx, `
UPDATE messages SET body = ?, edited = 1, edit_count = edit_count + 1, edited_at = ?
WHERE chat_jid = ? AND id = ?`,
		newBody, editedAt.UnixNano(), chat.String(), string(id))
	if err != nil {
		return fmt.Errorf("store: update body: %w", err)
	}
	// No row updated means the message was never stored: abort so the edit
	// row above is rolled back too (the trail must never disagree with the
	// message table).
	if n, _ := res.RowsAffected(); n == 0 {
		return errorsFromMissing()
	}
	// Prune to the newest editRetention revisions so a chatty editor cannot
	// grow the table without bound.
	_, err = tx.ExecContext(ctx, `
DELETE FROM message_edits WHERE chat_jid = ? AND message_id = ?
  AND seq <= COALESCE((SELECT MAX(seq) FROM message_edits WHERE chat_jid = ? AND message_id = ?), 0) - ?`,
		chat.String(), string(id), chat.String(), string(id), editRetention)
	if err != nil {
		return fmt.Errorf("store: prune edits: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit edit: %w", err)
	}
	return nil
}

// EditHistory returns every previous version of a message, oldest first.
// It never touches the network; the trail lives in message_edits.
func (s *SQLStore) EditHistory(ctx context.Context, chat types.JID, id types.MessageID) ([]types.MessageEdit, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT seq, body, edited_at FROM message_edits
WHERE chat_jid = ? AND message_id = ? ORDER BY seq ASC`, chat.String(), string(id))
	if err != nil {
		return nil, fmt.Errorf("store: edit history: %w", err)
	}
	defer rows.Close()

	var out []types.MessageEdit
	for rows.Next() {
		var e types.MessageEdit
		var ts int64
		if err := rows.Scan(&e.Seq, &e.Body, &ts); err != nil {
			return nil, fmt.Errorf("store: scan edit: %w", err)
		}
		if ts != 0 {
			e.EditedAt = time.Unix(0, ts).UTC()
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// UpsertChat writes the denormalized chat snapshot (chats table). The store
// keeps this as the "latest known" row; apps read it back via ListChats.
func (s *SQLStore) UpsertChat(ctx context.Context, c *types.Chat) error {
	if err := s.guard(); err != nil {
		return err
	}
	if c == nil {
		return errors.New("store: nil chat")
	}
	var lastJSON []byte
	var lastTS int64
	if c.LastMessage != nil {
		b, err := marshalMessage(c.LastMessage)
		if err != nil {
			return err
		}
		lastJSON = b
		lastTS = c.LastInteraction.UnixNano()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO chats (jid, name, type, participant_cnt, unread, pinned, muted, archived,
                   last_message_json, last_ts, avatar_url)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(jid) DO UPDATE SET
    name = excluded.name, type = excluded.type,
    participant_cnt = excluded.participant_cnt, unread = excluded.unread,
    pinned = excluded.pinned, muted = excluded.muted, archived = excluded.archived,
    last_message_json = COALESCE(excluded.last_message_json, chats.last_message_json),
    last_ts = MAX(excluded.last_ts, chats.last_ts),
    avatar_url = excluded.avatar_url`,
		c.JID.String(), c.Name, int(c.Type), c.ParticipantCnt, c.Unread,
		boolInt(c.Pinned), boolInt(c.Muted), boolInt(c.Archived),
		lastJSON, lastTS, c.AvatarURL)
	if err != nil {
		return fmt.Errorf("store: upsert chat %s: %w", c.JID, err)
	}
	return nil
}

// ListChats returns chats ordered by most recent interaction, applying the
// optional query filter and unread-only switch from ListOptions.
func (s *SQLStore) ListChats(ctx context.Context, opts ListOptions) ([]types.Chat, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}
	// COALESCE on last_message_json: a chat that never got a message stores
	// NULL, and scanning NULL into a string would fail the whole list.
	query := `SELECT jid, name, type, participant_cnt, unread, pinned, muted, archived,
	                 COALESCE(last_message_json, ''), last_ts, avatar_url FROM chats`
	var args []any
	var conds []string
	if opts.Query != "" {
		conds = append(conds, "(name LIKE ? OR jid LIKE ?)")
		like := "%" + opts.Query + "%"
		args = append(args, like, like)
	}
	if opts.UnreadOnly {
		conds = append(conds, "unread > 0")
	}
	if len(conds) > 0 {
		query += " WHERE " + joinAND(conds)
	}
	query += " ORDER BY last_ts DESC LIMIT ? OFFSET ?"
	args = append(args, limit, opts.Offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list chats: %w", err)
	}
	defer rows.Close()

	var out []types.Chat
	for rows.Next() {
		var c types.Chat
		var jid, lastJSON, avatar string
		var typ, pinned, muted, archived int
		var lastTS int64
		if err := rows.Scan(&jid, &c.Name, &typ, &c.ParticipantCnt, &c.Unread,
			&pinned, &muted, &archived, &lastJSON, &lastTS, &avatar); err != nil {
			return nil, fmt.Errorf("store: scan chat: %w", err)
		}
		c.JID, err = types.ParseJID(jid)
		if err != nil {
			// A row we cannot parse is a bug in our own writer, not caller
			// input; skip it rather than failing the whole list.
			s.log.Warn("skipping unparseable chat row", "jid", jid, "err", err)
			continue
		}
		c.Type = types.ChatType(typ)
		c.Pinned, c.Muted, c.Archived = pinned != 0, muted != 0, archived != 0
		c.AvatarURL = avatar
		if lastTS != 0 {
			c.LastInteraction = time.Unix(0, lastTS).UTC()
		}
		if lastJSON != "" {
			if m, err := unmarshalMessage([]byte(lastJSON)); err == nil {
				c.LastMessage = m
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetChat reads one chat snapshot; (nil, nil) when unknown.
func (s *SQLStore) GetChat(ctx context.Context, jid types.JID) (*types.Chat, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	list, err := s.ListChats(ctx, ListOptions{Query: jid.String()})
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].JID == jid {
			return &list[i], nil
		}
	}
	return nil, nil
}

// TouchChat bumps the unread counter and last-activity stamp after ingest.
// unreadDelta may be negative (marking read brings it back toward zero, but
// never below zero).
func (s *SQLStore) TouchChat(ctx context.Context, jid types.JID, lastMsg *types.Message, unreadDelta int) error {
	if err := s.guard(); err != nil {
		return err
	}
	var lastJSON []byte
	var lastTS int64
	if lastMsg != nil {
		b, err := marshalMessage(lastMsg)
		if err != nil {
			return err
		}
		lastJSON = b
		lastTS = lastMsg.Timestamp.UnixNano()
	}
	// The name comes from the contacts table when we already know one: a
	// chat row's display name is the contact's, and the first message may
	// arrive after the push name that tells us what it is. The type is
	// derived from the JID, so a group row born from its first message is
	// not mistaken for a DM.
	_, err := s.db.ExecContext(ctx, `
INSERT INTO chats (jid, name, type, unread, last_message_json, last_ts)
VALUES (?, COALESCE((SELECT name FROM contacts WHERE jid = ?), ''), ?, ?, ?, ?)
ON CONFLICT(jid) DO UPDATE SET
    unread = MAX(0, chats.unread + excluded.unread),
    last_message_json = COALESCE(excluded.last_message_json, chats.last_message_json),
    last_ts = MAX(excluded.last_ts, chats.last_ts)`,
		jid.String(), jid.String(), int(types.ChatTypeFor(jid)), unreadDelta, lastJSON, lastTS)
	if err != nil {
		return fmt.Errorf("store: touch chat: %w", err)
	}
	return nil
}

// FillChatName sets a chat's display name only while it is still empty: a
// chat row is usually born from its first message, and this is how it learns
// the contact's name when that arrives later. A chat that already has a name
// (a group subject, a name the user chose) is left alone.
func (s *SQLStore) FillChatName(ctx context.Context, jid types.JID, name string) error {
	if err := s.guard(); err != nil {
		return err
	}
	if name == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE chats SET name = ? WHERE jid = ? AND name = ''`,
		name, jid.String())
	if err != nil {
		return fmt.Errorf("store: fill chat name: %w", err)
	}
	return nil
}

// SetUnread forces the unread counter (used by MarkRead and receipts).
func (s *SQLStore) SetUnread(ctx context.Context, jid types.JID, n int) error {
	if err := s.guard(); err != nil {
		return err
	}
	if n < 0 {
		n = 0
	}
	_, err := s.db.ExecContext(ctx, `UPDATE chats SET unread = ? WHERE jid = ?`, n, jid.String())
	if err != nil {
		return fmt.Errorf("store: set unread: %w", err)
	}
	return nil
}

// SetMessageStatus updates the delivery status of one message.
func (s *SQLStore) SetMessageStatus(ctx context.Context, chat types.JID, id types.MessageID, st types.MessageStatus) error {
	if err := s.guard(); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE messages SET status = ? WHERE chat_jid = ? AND id = ?`,
		int(st), chat.String(), string(id))
	if err != nil {
		return fmt.Errorf("store: set status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errorsFromMissing()
	}
	return nil
}

// SetMessageStatusBatch updates several messages' statuses in one round trip
// (a Receipt carries many IDs at once).
func (s *SQLStore) SetMessageStatusBatch(ctx context.Context, chat types.JID, ids []types.MessageID, st types.MessageStatus) error {
	if err := s.guard(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx,
		`UPDATE messages SET status = ? WHERE chat_jid = ? AND id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, int(st), chat.String(), string(id)); err != nil {
			return fmt.Errorf("store: set status for %s: %w", id, err)
		}
	}
	return tx.Commit()
}

// UpsertContact writes the contact row (contacts table).
func (s *SQLStore) UpsertContact(ctx context.Context, c *types.Contact) error {
	if err := s.guard(); err != nil {
		return err
	}
	if c == nil {
		return errors.New("store: nil contact")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO contacts (jid, name, push_name, about, avatar_url, online, last_seen, blocked)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(jid) DO UPDATE SET
    name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE contacts.name END,
    push_name = CASE WHEN excluded.push_name <> '' THEN excluded.push_name ELSE contacts.push_name END,
    about = CASE WHEN excluded.about <> '' THEN excluded.about ELSE contacts.about END,
    avatar_url = CASE WHEN excluded.avatar_url <> '' THEN excluded.avatar_url ELSE contacts.avatar_url END,
    online = excluded.online,
    last_seen = MAX(excluded.last_seen, contacts.last_seen),
    blocked = excluded.blocked`,
		c.JID.String(), c.Name, c.PushName, c.About, c.AvatarURL,
		boolInt(c.Online), c.LastSeen.UnixNano(), boolInt(c.Blocked))
	if err != nil {
		return fmt.Errorf("store: upsert contact %s: %w", c.JID, err)
	}
	return nil
}

// ListContacts returns contacts matching the query filter.
func (s *SQLStore) ListContacts(ctx context.Context, opts ListOptions) ([]types.Contact, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	query := `SELECT jid, name, push_name, about, avatar_url, online, last_seen, blocked FROM contacts`
	var args []any
	if opts.Query != "" {
		query += ` WHERE name LIKE ? OR push_name LIKE ? OR jid LIKE ?`
		like := "%" + opts.Query + "%"
		args = append(args, like, like, like)
	}
	query += ` ORDER BY name COLLATE NOCASE LIMIT ? OFFSET ?`
	args = append(args, limit, opts.Offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list contacts: %w", err)
	}
	defer rows.Close()

	var out []types.Contact
	for rows.Next() {
		var c types.Contact
		var jid string
		var online, blocked int
		var lastSeen int64
		if err := rows.Scan(&jid, &c.Name, &c.PushName, &c.About, &c.AvatarURL,
			&online, &lastSeen, &blocked); err != nil {
			return nil, fmt.Errorf("store: scan contact: %w", err)
		}
		c.JID, err = types.ParseJID(jid)
		if err != nil {
			continue
		}
		c.Online, c.Blocked = online != 0, blocked != 0
		if lastSeen != 0 {
			c.LastSeen = time.Unix(0, lastSeen).UTC()
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetContact reads one contact; (nil, nil) when unknown.
func (s *SQLStore) GetContact(ctx context.Context, jid types.JID) (*types.Contact, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	list, err := s.ListContacts(ctx, ListOptions{Query: jid.String()})
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].JID == jid {
			return &list[i], nil
		}
	}
	return nil, nil
}

// SetContactBlocked flags/unflags a contact as blocked.
func (s *SQLStore) SetContactBlocked(ctx context.Context, jid types.JID, blocked bool) error {
	if err := s.guard(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO contacts (jid, blocked) VALUES (?, ?)
		 ON CONFLICT(jid) DO UPDATE SET blocked = excluded.blocked`,
		jid.String(), boolInt(blocked))
	if err != nil {
		return fmt.Errorf("store: set blocked: %w", err)
	}
	return nil
}

// GetKV reads one opaque key. (nil, nil) when the key is unknown so callers
// can tell "absent" from "empty value".
func (s *SQLStore) GetKV(ctx context.Context, key string) ([]byte, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	var v []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: get kv %q: %w", key, err)
	}
	return v, nil
}

// SetKV upserts one opaque key (replacing any previous value).
func (s *SQLStore) SetKV(ctx context.Context, key string, value []byte) error {
	if err := s.guard(); err != nil {
		return err
	}
	if value == nil {
		// NOT NULL column: normalize nil to an empty blob rather than
		// letting the driver fail on an unexpected NULL.
		value = []byte{}
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO kv (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("store: set kv %q: %w", key, err)
	}
	return nil
}

// HasMessages reports whether the store knows any message yet. M6 uses it to
// decide whether to request a history sync on first connect.
func (s *SQLStore) HasMessages(ctx context.Context) (bool, error) {
	if err := s.guard(); err != nil {
		return false, err
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM messages LIMIT 1`).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: has messages: %w", err)
	}
	return true, nil
}

// scanMessage runs one query expected to return at most one row and converts
// it to a types.Message. (nil, nil) when no row matched.
func (s *SQLStore) scanMessage(ctx context.Context, query string, args ...any) (*types.Message, error) {
	row := s.db.QueryRowContext(ctx, query, args...)
	return scanOneMessage(row)
}

func errorsFromMissing() error { return errors.New("store: message not found") }
