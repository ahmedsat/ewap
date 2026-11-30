package ewap

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// MessageType is the ewap-owned classification of a stored message.
type MessageType string

const (
	MessageTypeText        MessageType = "text"
	MessageTypeImage       MessageType = "image"
	MessageTypeVideo       MessageType = "video"
	MessageTypeAudio       MessageType = "audio"
	MessageTypeDocument    MessageType = "document"
	MessageTypeSticker     MessageType = "sticker"
	MessageTypeLocation    MessageType = "location"
	MessageTypeContact     MessageType = "contact"
	MessageTypePoll        MessageType = "poll"
	MessageTypeReaction    MessageType = "reaction"
	MessageTypeDeleted     MessageType = "deleted"
	MessageTypeFBMessage   MessageType = "fb_message"
	MessageTypeUnsupported MessageType = "unsupported"
	MessageTypeFailed      MessageType = "failed"
	MessageTypeUnknown     MessageType = "unknown"
)

// MessageStatus is the latest delivery/visibility state of a message version.
type MessageStatus string

const (
	MessageStatusReceived    MessageStatus = "received"
	MessageStatusSent        MessageStatus = "sent"
	MessageStatusDelivered   MessageStatus = "delivered"
	MessageStatusRead        MessageStatus = "read"
	MessageStatusPlayed      MessageStatus = "played"
	MessageStatusDeleted     MessageStatus = "deleted"
	MessageStatusFailed      MessageStatus = "failed"
	MessageStatusUnsupported MessageStatus = "unsupported"
)

// Direction is inferred from message context; IsFromMe is never stored.
type Direction string

const (
	DirectionIncoming Direction = "incoming"
	DirectionOutgoing Direction = "outgoing"
)

// MediaStatus describes whether media bytes were persisted.
type MediaStatus string

const (
	MediaStatusNone    MediaStatus = ""
	MediaStatusPending MediaStatus = "pending"
	MediaStatusStored  MediaStatus = "stored"
	MediaStatusFailed  MediaStatus = "failed"
)

// MediaInfo contains only public media metadata. Download keys and paths used
// by WhatsApp are kept internal and never exposed here.
type MediaInfo struct {
	Path     string      `json:"path,omitempty"`
	MimeType string      `json:"mime_type,omitempty"`
	Filename string      `json:"filename,omitempty"`
	Size     int64       `json:"size,omitempty"`
	SHA256   string      `json:"sha256,omitempty"`
	Status   MediaStatus `json:"status"`
	Error    string      `json:"error,omitempty"`
}

// StoredMessage is the ewap-owned, public representation of a message.
type StoredMessage struct {
	ID         string        `json:"id"`
	Version    int           `json:"version"`
	Chat       string        `json:"chat"`
	From       string        `json:"from,omitempty"`
	Direction  Direction     `json:"direction"`
	Type       MessageType   `json:"type"`
	Text       string        `json:"text,omitempty"`
	Status     MessageStatus `json:"status"`
	Timestamp  time.Time     `json:"timestamp"`
	Media      *MediaInfo    `json:"media,omitempty"`
	RetryCount int           `json:"retry_count,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// MessageQuery filters ListMessages. Empty fields are ignored.
type MessageQuery struct {
	Chat      string
	From      string
	Type      MessageType
	Status    MessageStatus
	Direction Direction
	Since     time.Time
	Until     time.Time
	Limit     int
	Offset    int
	Ascending bool
}

type internalMedia struct {
	MediaKey   []byte
	EncSHA256  []byte
	SHA256     []byte
	MediaType  string
	DirectPath string
}

type ewapStore struct {
	db       *sql.DB
	mediaDir string
}

func openStore(ctx context.Context, dbPath, mediaDir string) (*ewapStore, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("db path is required")
	}
	if strings.TrimSpace(mediaDir) == "" {
		mediaDir = defaultMediaDir(dbPath)
	}
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		return nil, fmt.Errorf("create media dir: %w", err)
	}
	dsn := "file:" + dbPath + "?_foreign_keys=on&_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	s := &ewapStore{db: db, mediaDir: mediaDir}
	if err := s.init(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func defaultMediaDir(dbPath string) string {
	ext := filepath.Ext(dbPath)
	return strings.TrimSuffix(dbPath, ext) + "_media"
}

func (s *ewapStore) init(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS ewap_messages (
			id TEXT NOT NULL,
			version INTEGER NOT NULL,
			chat TEXT NOT NULL,
			sender TEXT NOT NULL DEFAULT '',
			direction TEXT NOT NULL,
			type TEXT NOT NULL,
			text TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			timestamp_ns INTEGER NOT NULL,
			retry_count INTEGER NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT '',
			media_status TEXT NOT NULL DEFAULT '',
			media_path TEXT NOT NULL DEFAULT '',
			media_mime TEXT NOT NULL DEFAULT '',
			media_filename TEXT NOT NULL DEFAULT '',
			media_size INTEGER NOT NULL DEFAULT 0,
			media_sha256 TEXT NOT NULL DEFAULT '',
			media_error TEXT NOT NULL DEFAULT '',
			media_key BLOB,
			media_enc_sha BLOB,
			media_sha BLOB,
			media_type TEXT NOT NULL DEFAULT '',
			direct_path TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (id, version)
		)`,
		`CREATE INDEX IF NOT EXISTS ewap_messages_chat_time ON ewap_messages(chat, timestamp_ns)`,
		`CREATE INDEX IF NOT EXISTS ewap_messages_id_version ON ewap_messages(id, version)`,
		`CREATE TABLE IF NOT EXISTS ewap_groups (
			jid TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			topic TEXT NOT NULL DEFAULT '',
			deleted INTEGER NOT NULL DEFAULT 0,
			suspended INTEGER NOT NULL DEFAULT 0,
			updated_at_ns INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ewap_group_members (
			group_jid TEXT NOT NULL,
			member TEXT NOT NULL,
			role TEXT NOT NULL,
			PRIMARY KEY (group_jid, member)
		)`,
		`CREATE TABLE IF NOT EXISTS ewap_pictures (
			jid TEXT PRIMARY KEY,
			author TEXT NOT NULL DEFAULT '',
			picture_id TEXT NOT NULL DEFAULT '',
			removed INTEGER NOT NULL DEFAULT 0,
			updated_at_ns INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ewap_user_about (
			jid TEXT PRIMARY KEY,
			status TEXT NOT NULL DEFAULT '',
			updated_at_ns INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ewap_blocklist (
			jid TEXT PRIMARY KEY,
			blocked INTEGER NOT NULL DEFAULT 0,
			updated_at_ns INTEGER NOT NULL
		)`,
	}
	for _, stmt := range statements {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("init ewap schema: %w", err)
		}
	}
	return nil
}

func (s *ewapStore) close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

const messageColumns = `id, version, chat, sender, direction, type, text, status,
	timestamp_ns, retry_count, error, media_status, media_path, media_mime,
	media_filename, media_size, media_sha256, media_error, media_key,
	media_enc_sha, media_sha, media_type, direct_path`

func (s *ewapStore) saveMessage(ctx context.Context, msg StoredMessage, internal internalMedia) (int, error) {
	if msg.ID == "" {
		return 0, fmt.Errorf("message id is required")
	}
	var version int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM ewap_messages WHERE id=$1`, msg.ID).Scan(&version); err != nil {
		return 0, fmt.Errorf("find message version: %w", err)
	}
	version++
	msg.Version = version
	if msg.Direction == "" {
		msg.Direction = DirectionIncoming
	}
	if msg.Status == "" {
		msg.Status = MessageStatusReceived
	}
	if msg.Type == "" {
		msg.Type = MessageTypeUnknown
	}
	mediaStatus := MediaStatusNone
	var mediaPath, mediaMIME, mediaFilename, mediaSHA, mediaErr, mediaType, directPath string
	var mediaSize int64
	if msg.Media != nil {
		mediaStatus = msg.Media.Status
		mediaPath = msg.Media.Path
		mediaMIME = msg.Media.MimeType
		mediaFilename = msg.Media.Filename
		mediaSize = msg.Media.Size
		mediaSHA = msg.Media.SHA256
		mediaErr = msg.Media.Error
	}
	mediaType = internal.MediaType
	directPath = internal.DirectPath
	_, err := s.db.ExecContext(ctx, `INSERT INTO ewap_messages (
		`+messageColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23)`,
		msg.ID, version, msg.Chat, msg.From, string(msg.Direction), string(msg.Type), msg.Text,
		string(msg.Status), msg.Timestamp.UTC().UnixNano(), msg.RetryCount, msg.Error,
		string(mediaStatus), mediaPath, mediaMIME, mediaFilename, mediaSize, mediaSHA, mediaErr,
		nilIfEmptyBytes(internal.MediaKey), nilIfEmptyBytes(internal.EncSHA256),
		nilIfEmptyBytes(internal.SHA256), mediaType, directPath)
	if err != nil {
		return 0, fmt.Errorf("save message: %w", err)
	}
	return version, nil
}

func nilIfEmptyBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func (s *ewapStore) updateMedia(ctx context.Context, id string, version int, media MediaInfo, internal *internalMedia) error {
	var key, encSHA, sha any
	var mediaType, directPath string
	if internal != nil {
		key = nilIfEmptyBytes(internal.MediaKey)
		encSHA = nilIfEmptyBytes(internal.EncSHA256)
		sha = nilIfEmptyBytes(internal.SHA256)
		mediaType = internal.MediaType
		directPath = internal.DirectPath
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ewap_messages SET
		media_status=$1, media_path=$2, media_mime=$3, media_filename=$4,
		media_size=$5, media_sha256=$6, media_error=$7,
		media_key=COALESCE($8, media_key), media_enc_sha=COALESCE($9, media_enc_sha),
		media_sha=COALESCE($10, media_sha), media_type=CASE WHEN $11='' THEN media_type ELSE $11 END,
		direct_path=CASE WHEN $12='' THEN direct_path ELSE $12 END
		WHERE id=$13 AND version=$14`,
		string(media.Status), media.Path, media.MimeType, media.Filename, media.Size,
		media.SHA256, media.Error, key, encSHA, sha, mediaType, directPath, id, version)
	if err != nil {
		return fmt.Errorf("update media: %w", err)
	}
	return nil
}

type messageRow struct {
	message  StoredMessage
	internal internalMedia
}

func (s *ewapStore) latestMessageRow(ctx context.Context, id string) (messageRow, error) {
	return s.scanOne(ctx, `SELECT `+messageColumns+` FROM ewap_messages
		WHERE id=$1 ORDER BY version DESC LIMIT 1`, id)
}

func (s *ewapStore) scanOne(ctx context.Context, query string, args ...any) (messageRow, error) {
	row := s.db.QueryRowContext(ctx, query, args...)
	return scanMessageRow(row)
}

type scannable interface {
	Scan(dest ...any) error
}

func scanMessageRow(row scannable) (messageRow, error) {
	var (
		id, chat, sender, direction, typ, text, status, errText string
		version, retryCount                                     int
		timestampNS, mediaSize                                  int64
		mediaStatus, mediaPath, mediaMIME, mediaFilename        string
		mediaSHA, mediaErr, mediaType, directPath               string
		mediaKey, encSHA, fileSHA                               []byte
	)
	err := row.Scan(&id, &version, &chat, &sender, &direction, &typ, &text, &status,
		&timestampNS, &retryCount, &errText, &mediaStatus, &mediaPath, &mediaMIME,
		&mediaFilename, &mediaSize, &mediaSHA, &mediaErr, &mediaKey, &encSHA,
		&fileSHA, &mediaType, &directPath)
	if errors.Is(err, sql.ErrNoRows) {
		return messageRow{}, ErrNotFound
	}
	if err != nil {
		return messageRow{}, fmt.Errorf("scan message: %w", err)
	}
	msg := StoredMessage{
		ID:         id,
		Version:    version,
		Chat:       chat,
		From:       sender,
		Direction:  Direction(direction),
		Type:       MessageType(typ),
		Text:       text,
		Status:     MessageStatus(status),
		Timestamp:  time.Unix(0, timestampNS).UTC(),
		RetryCount: retryCount,
		Error:      errText,
	}
	if mediaStatus != "" || mediaPath != "" {
		msg.Media = &MediaInfo{
			Path:     mediaPath,
			MimeType: mediaMIME,
			Filename: mediaFilename,
			Size:     mediaSize,
			SHA256:   mediaSHA,
			Status:   MediaStatus(mediaStatus),
			Error:    mediaErr,
		}
	}
	return messageRow{
		message: msg,
		internal: internalMedia{
			MediaKey:   mediaKey,
			EncSHA256:  encSHA,
			SHA256:     fileSHA,
			MediaType:  mediaType,
			DirectPath: directPath,
		},
	}, nil
}

func (s *ewapStore) getMessage(ctx context.Context, id string) (StoredMessage, error) {
	row, err := s.latestMessageRow(ctx, id)
	if err != nil {
		return StoredMessage{}, err
	}
	return row.message, nil
}

func (s *ewapStore) listMessages(ctx context.Context, q MessageQuery) ([]StoredMessage, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	query := `SELECT m.` + strings.ReplaceAll(messageColumns, ", ", ", m.") + `
		FROM ewap_messages m
		JOIN (SELECT id, MAX(version) AS version FROM ewap_messages GROUP BY id) latest
			ON latest.id=m.id AND latest.version=m.version
		WHERE 1=1`
	args := make([]any, 0, 8)
	if q.Chat != "" {
		query += ` AND m.chat=$` + strconv.Itoa(nextArg(&args, q.Chat))
	}
	if q.From != "" {
		query += ` AND m.sender=$` + strconv.Itoa(nextArg(&args, q.From))
	}
	if q.Type != "" {
		query += ` AND m.type=$` + strconv.Itoa(nextArg(&args, string(q.Type)))
	}
	if q.Status != "" {
		query += ` AND m.status=$` + strconv.Itoa(nextArg(&args, string(q.Status)))
	}
	if q.Direction != "" {
		query += ` AND m.direction=$` + strconv.Itoa(nextArg(&args, string(q.Direction)))
	}
	if !q.Since.IsZero() {
		query += ` AND m.timestamp_ns>=$` + strconv.Itoa(nextArg(&args, q.Since.UTC().UnixNano()))
	}
	if !q.Until.IsZero() {
		query += ` AND m.timestamp_ns<=$` + strconv.Itoa(nextArg(&args, q.Until.UTC().UnixNano()))
	}
	order := "DESC"
	if q.Ascending {
		order = "ASC"
	}
	query += ` ORDER BY m.timestamp_ns ` + order + `, m.version ` + order
	query += ` LIMIT $` + strconv.Itoa(nextArg(&args, limit)) + ` OFFSET $` + strconv.Itoa(nextArg(&args, offset))

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()
	out := make([]StoredMessage, 0)
	for rows.Next() {
		row, err := scanMessageRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row.message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	return out, nil
}

func nextArg(args *[]any, value any) int {
	*args = append(*args, value)
	return len(*args)
}

func (s *ewapStore) messageVersions(ctx context.Context, id string) ([]StoredMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+messageColumns+` FROM ewap_messages WHERE id=$1 ORDER BY version ASC`, id)
	if err != nil {
		return nil, fmt.Errorf("list message versions: %w", err)
	}
	defer rows.Close()
	out := make([]StoredMessage, 0)
	for rows.Next() {
		row, err := scanMessageRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row.message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list message versions: %w", err)
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}

func (s *ewapStore) applyReceipt(ctx context.Context, ids []string, status MessageStatus) error {
	rank := messageStatusRank(status)
	if rank < 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin receipt update: %w", err)
	}
	defer tx.Rollback()
	for _, id := range ids {
		if id == "" {
			continue
		}
		var current string
		err := tx.QueryRowContext(ctx, `SELECT status FROM ewap_messages WHERE id=$1 ORDER BY version DESC LIMIT 1`, id).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return fmt.Errorf("find message for receipt: %w", err)
		}
		currentRank := messageStatusRank(MessageStatus(current))
		if currentRank < 0 || currentRank >= rank {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ewap_messages SET status=$1 WHERE id=$2 AND version=(
			SELECT MAX(version) FROM ewap_messages WHERE id=$2)`, string(status), id); err != nil {
			return fmt.Errorf("update receipt status: %w", err)
		}
	}
	return tx.Commit()
}

func messageStatusRank(status MessageStatus) int {
	switch status {
	case MessageStatusReceived, MessageStatusSent:
		return 0
	case MessageStatusDelivered:
		return 1
	case MessageStatusRead:
		return 2
	case MessageStatusPlayed:
		return 3
	default:
		return -1
	}
}

func (s *ewapStore) saveGroupMetadata(ctx context.Context, jid, name, topic string, deleted, suspended bool) error {
	now := time.Now().UTC().UnixNano()
	_, err := s.db.ExecContext(ctx, `INSERT INTO ewap_groups (jid, name, topic, deleted, suspended, updated_at_ns)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT(jid) DO UPDATE SET
			name=CASE WHEN excluded.name='' THEN ewap_groups.name ELSE excluded.name END,
			topic=CASE WHEN excluded.topic='' THEN ewap_groups.topic ELSE excluded.topic END,
			deleted=excluded.deleted, suspended=excluded.suspended, updated_at_ns=excluded.updated_at_ns`,
		jid, name, topic, boolInt(deleted), boolInt(suspended), now)
	if err != nil {
		return fmt.Errorf("upsert group: %w", err)
	}
	return nil
}

func (s *ewapStore) upsertGroup(ctx context.Context, evt GroupInfoEvent) error {
	if err := s.saveGroupMetadata(ctx, evt.Group, evt.Name, evt.Topic, evt.Deleted, evt.Suspended); err != nil {
		return err
	}
	for _, member := range evt.Join {
		if err := s.upsertGroupMember(ctx, evt.Group, member, "member"); err != nil {
			return err
		}
	}
	for _, member := range evt.Leave {
		if err := s.deleteGroupMember(ctx, evt.Group, member); err != nil {
			return err
		}
	}
	for _, member := range evt.Promote {
		if err := s.upsertGroupMember(ctx, evt.Group, member, "admin"); err != nil {
			return err
		}
	}
	for _, member := range evt.Demote {
		if err := s.upsertGroupMember(ctx, evt.Group, member, "member"); err != nil {
			return err
		}
	}
	return nil
}

func (s *ewapStore) upsertGroupMember(ctx context.Context, group, member, role string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ewap_group_members (group_jid, member, role) VALUES ($1,$2,$3)
		ON CONFLICT(group_jid, member) DO UPDATE SET role=excluded.role`, group, member, role)
	if err != nil {
		return fmt.Errorf("upsert group member: %w", err)
	}
	return nil
}

func (s *ewapStore) deleteGroupMember(ctx context.Context, group, member string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ewap_group_members WHERE group_jid=$1 AND member=$2`, group, member)
	if err != nil {
		return fmt.Errorf("delete group member: %w", err)
	}
	return nil
}

func (s *ewapStore) upsertPicture(ctx context.Context, evt PictureEvent) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ewap_pictures (jid, author, picture_id, removed, updated_at_ns)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT(jid) DO UPDATE SET author=excluded.author, picture_id=excluded.picture_id,
			removed=excluded.removed, updated_at_ns=excluded.updated_at_ns`,
		evt.JID, evt.Author, evt.PictureID, boolInt(evt.Removed), evt.Timestamp.UTC().UnixNano())
	if err != nil {
		return fmt.Errorf("upsert picture: %w", err)
	}
	return nil
}

func (s *ewapStore) upsertUserAbout(ctx context.Context, evt UserAboutEvent) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ewap_user_about (jid, status, updated_at_ns) VALUES ($1,$2,$3)
		ON CONFLICT(jid) DO UPDATE SET status=excluded.status, updated_at_ns=excluded.updated_at_ns`,
		evt.JID, evt.Status, evt.Timestamp.UTC().UnixNano())
	if err != nil {
		return fmt.Errorf("upsert user about: %w", err)
	}
	return nil
}

func (s *ewapStore) applyBlocklistChanges(ctx context.Context, changes []BlocklistChangeEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin blocklist update: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC().UnixNano()
	for _, change := range changes {
		blocked := change.Action == "block"
		_, err := tx.ExecContext(ctx, `INSERT INTO ewap_blocklist (jid, blocked, updated_at_ns) VALUES ($1,$2,$3)
			ON CONFLICT(jid) DO UPDATE SET blocked=excluded.blocked, updated_at_ns=excluded.updated_at_ns`,
			change.JID, boolInt(blocked), now)
		if err != nil {
			return fmt.Errorf("update blocklist: %w", err)
		}
	}
	return tx.Commit()
}

func (s *ewapStore) replaceBlocklist(ctx context.Context, jids []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin blocklist replace: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ewap_blocklist`); err != nil {
		return fmt.Errorf("clear blocklist: %w", err)
	}
	now := time.Now().UTC().UnixNano()
	for _, jid := range jids {
		if jid == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ewap_blocklist (jid, blocked, updated_at_ns) VALUES ($1,1,$2)`, jid, now); err != nil {
			return fmt.Errorf("replace blocklist: %w", err)
		}
	}
	return tx.Commit()
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
