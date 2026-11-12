package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// UpsertChatFromMessage updates the chat summary after a message is stored.
// The newest timestamp wins, so late-arriving history cannot move a chat
// backwards.
func (s *SQLStore) UpsertChatFromMessage(ctx context.Context, accountJID string, msg types.Message) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if accountJID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	if msg.Chat.IsEmpty() || msg.ID == "" {
		return fmt.Errorf("ewap: message chat and ID are required")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ewap_chats
		   (account_jid, jid, type, last_message_id, last_ts)
		   VALUES (?, ?, ?, ?, ?)
		   ON CONFLICT (account_jid, jid) DO UPDATE SET
		   last_message_id = CASE
		     WHEN excluded.last_ts >= ewap_chats.last_ts THEN excluded.last_message_id
		     ELSE ewap_chats.last_message_id END,
		   last_ts = MAX(ewap_chats.last_ts, excluded.last_ts)`,
		accountJID, msg.Chat.String(), int(types.ChatTypeFor(msg.Chat)),
		string(msg.ID), timeToMillis(msg.Timestamp),
	)
	if err != nil {
		return fmt.Errorf("ewap: update chat: %w", err)
	}
	return nil
}

// IncrementChatUnread adjusts a chat's unread counter by delta, clamped at
// zero. A positive delta means new unread messages; a negative delta means
// some were read.
func (s *SQLStore) IncrementChatUnread(ctx context.Context, accountJID string, jid types.JID, delta int64) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if accountJID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	if jid.IsEmpty() {
		return fmt.Errorf("ewap: chat JID is required")
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE ewap_chats SET unread = MAX(0, unread + ?) WHERE account_jid = ? AND jid = ?`,
		delta, accountJID, jid.String(),
	)
	if err != nil {
		return fmt.Errorf("ewap: adjust chat unread: %w", err)
	}
	return nil
}

// ClearChatUnread resets a chat's unread counter to zero.
func (s *SQLStore) ClearChatUnread(ctx context.Context, accountJID string, jid types.JID) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if accountJID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	if jid.IsEmpty() {
		return fmt.Errorf("ewap: chat JID is required")
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE ewap_chats SET unread = 0 WHERE account_jid = ? AND jid = ?`,
		accountJID, jid.String(),
	)
	if err != nil {
		return fmt.Errorf("ewap: clear chat unread: %w", err)
	}
	return nil
}

// ChatRecord is a stored chat summary.
type ChatRecord struct {
	JID             types.JID
	Name            string
	Type            types.ChatType
	ParticipantCnt  int
	Unread          int
	Pinned          bool
	Muted           bool
	Archived        bool
	LastMessageID   types.MessageID
	LastInteraction time.Time
	AvatarURL       string
}

// ListChats returns all chats for an account, ordered by last interaction
// (newest first). Pinned chats are always listed first.
func (s *SQLStore) ListChats(ctx context.Context, accountJID string) ([]ChatRecord, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT jid, name, type, participant_cnt, unread, pinned, muted, archived,
		        last_message_id, last_ts, avatar_url
		   FROM ewap_chats
		  WHERE account_jid = ?
		  ORDER BY pinned DESC, last_ts DESC`,
		accountJID)
	if err != nil {
		return nil, fmt.Errorf("ewap: list chats: %w", err)
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()

	var out []ChatRecord
	for rows.Next() {
		var rec ChatRecord
		var jid, lastMsgID string
		var lastTs int64
		if err := rows.Scan(&jid, &rec.Name, &rec.Type, &rec.ParticipantCnt,
			&rec.Unread, &rec.Pinned, &rec.Muted, &rec.Archived,
			&lastMsgID, &lastTs, &rec.AvatarURL); err != nil {
			return nil, fmt.Errorf("ewap: scan chat: %w", err)
		}
		rec.JID = types.MustParseJID(jid)
		rec.LastMessageID = types.MessageID(lastMsgID)
		rec.LastInteraction = millisToTime(lastTs)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ewap: iterate chats: %w", err)
	}
	return out, nil
}

// GetChat returns a stored chat for an account, or (nil, nil) when absent.
func (s *SQLStore) GetChat(ctx context.Context, accountJID string, jid types.JID) (*ChatRecord, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT jid, name, type, participant_cnt, unread, pinned, muted, archived,
		        last_message_id, last_ts, avatar_url
		   FROM ewap_chats
		  WHERE account_jid = ? AND jid = ?`,
		accountJID, jid.String())
	var rec ChatRecord
	var jidStr, lastMsgID string
	var lastTs int64
	if err := row.Scan(&jidStr, &rec.Name, &rec.Type, &rec.ParticipantCnt,
		&rec.Unread, &rec.Pinned, &rec.Muted, &rec.Archived,
		&lastMsgID, &lastTs, &rec.AvatarURL); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("ewap: get chat: %w", err)
	}
	rec.JID = types.MustParseJID(jidStr)
	rec.LastMessageID = types.MessageID(lastMsgID)
	rec.LastInteraction = millisToTime(lastTs)
	return &rec, nil
}
