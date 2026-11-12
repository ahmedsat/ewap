package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ahmedsat/ewap/types"
)

// DefaultEditHistory is how many previous versions are kept per message.
const DefaultEditHistory = 50

// PutMessage inserts or updates one message. Edit metadata is preserved on
// conflict: a later delivery of the original message must not erase edits.
func (s *SQLStore) PutMessage(ctx context.Context, accountJID string, msg types.Message) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if accountJID == "" {
		return fmt.Errorf("ewap: account JID is required")
	}
	if msg.Chat.IsEmpty() || msg.ID == "" {
		return fmt.Errorf("ewap: message chat and ID are required")
	}

	media, err := marshalJSON(msg.Media)
	if err != nil {
		return fmt.Errorf("ewap: encode media: %w", err)
	}
	location, err := marshalJSON(msg.Location)
	if err != nil {
		return fmt.Errorf("ewap: encode location: %w", err)
	}
	mentions, err := marshalJSON(jidStrings(msg.Mentions))
	if err != nil {
		return fmt.Errorf("ewap: encode mentions: %w", err)
	}
	raw := msg.RawJSON
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}

	_, err = s.db.ExecContext(ctx,
		`INSERT INTO ewap_messages
		   (account_jid, chat_jid, id, sender_jid, ts, outgoing, type, body,
		    media_json, location_json, reply_to, mentions_json, status,
		    edited, edit_count, edited_at, view_once, system, raw_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (account_jid, chat_jid, id) DO UPDATE SET
		   sender_jid = excluded.sender_jid,
		   ts = excluded.ts,
		   outgoing = excluded.outgoing,
		   type = excluded.type,
		   body = CASE WHEN ewap_messages.edited = 1
		               THEN ewap_messages.body ELSE excluded.body END,
		   media_json = excluded.media_json,
		   location_json = excluded.location_json,
		   reply_to = excluded.reply_to,
		   mentions_json = excluded.mentions_json,
		   status = excluded.status,
		   view_once = excluded.view_once,
		   system = excluded.system,
		   raw_json = excluded.raw_json`,
		accountJID, msg.Chat.String(), string(msg.ID), msg.Sender.String(),
		timeToMillis(msg.Timestamp), boolInt(msg.Outgoing), int(msg.Type), msg.Body,
		media, location, messageIDString(msg.ReplyTo), mentions, int(msg.Status),
		boolInt(msg.Edited), msg.EditCount, timeToMillis(msg.EditedAt),
		boolInt(msg.ViewOnce), boolInt(msg.System), []byte(raw),
	)
	if err != nil {
		return fmt.Errorf("ewap: save message: %w", err)
	}
	return nil
}

// GetMessage returns a stored message, or (nil, nil) when it does not exist.
func (s *SQLStore) GetMessage(ctx context.Context, accountJID string, chat types.JID, id types.MessageID) (*types.Message, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT sender_jid, ts, outgoing, type, body, media_json, location_json,
		        reply_to, mentions_json, status, edited, edit_count, edited_at,
		        view_once, system, raw_json
		   FROM ewap_messages
		  WHERE account_jid = ? AND chat_jid = ? AND id = ?`,
		accountJID, chat.String(), string(id))
	msg, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ewap: get message: %w", err)
	}
	msg.Chat = chat
	msg.ID = id
	return msg, nil
}

// AppendMessageEdit records a new version of msg.ID and updates the message's
// current body. It returns the body before the edit. maxVersions <= 0 uses
// DefaultEditHistory.
func (s *SQLStore) AppendMessageEdit(ctx context.Context, accountJID string, msg types.Message, maxVersions int) (string, error) {
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	if accountJID == "" {
		return "", fmt.Errorf("ewap: account JID is required")
	}
	if msg.Chat.IsEmpty() || msg.ID == "" {
		return "", fmt.Errorf("ewap: message chat and ID are required")
	}
	if maxVersions <= 0 {
		maxVersions = DefaultEditHistory
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("ewap: begin edit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var prev string
	err = tx.QueryRowContext(ctx,
		`SELECT body FROM ewap_messages
		  WHERE account_jid = ? AND chat_jid = ? AND id = ?`,
		accountJID, msg.Chat.String(), string(msg.ID)).Scan(&prev)
	missing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !missing {
		return "", fmt.Errorf("ewap: read message before edit: %w", err)
	}
	if missing {
		// The edit arrived before the original (or the original was pruned).
		// Keep the edit trail usable by creating a stub.
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO ewap_messages
			   (account_jid, chat_jid, id, sender_jid, ts, outgoing, type, body, raw_json)
			 VALUES (?, ?, ?, ?, ?, 0, ?, '', ?)`,
			accountJID, msg.Chat.String(), string(msg.ID), msg.Sender.String(),
			timeToMillis(msg.Timestamp), int(types.MessageText), []byte("{}"),
		); err != nil {
			return "", fmt.Errorf("ewap: create edit stub: %w", err)
		}
	}
	if !missing && prev == msg.Body {
		return prev, nil
	}

	var seq int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) + 1 FROM ewap_message_edits
		  WHERE account_jid = ? AND chat_jid = ? AND message_id = ?`,
		accountJID, msg.Chat.String(), string(msg.ID)).Scan(&seq); err != nil {
		return "", fmt.Errorf("ewap: next edit sequence: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO ewap_message_edits
		   (account_jid, chat_jid, message_id, seq, body, edited_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		accountJID, msg.Chat.String(), string(msg.ID), seq, msg.Body,
		timeToMillis(msg.Timestamp),
	); err != nil {
		return "", fmt.Errorf("ewap: save message edit: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE ewap_messages
		    SET body = ?, edited = 1, edit_count = ?, edited_at = ?
		  WHERE account_jid = ? AND chat_jid = ? AND id = ?`,
		msg.Body, seq, timeToMillis(msg.Timestamp),
		accountJID, msg.Chat.String(), string(msg.ID),
	); err != nil {
		return "", fmt.Errorf("ewap: apply message edit: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM ewap_message_edits
		  WHERE account_jid = ? AND chat_jid = ? AND message_id = ? AND seq <= ?`,
		accountJID, msg.Chat.String(), string(msg.ID), seq-int64(maxVersions),
	); err != nil {
		return "", fmt.Errorf("ewap: trim edit history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("ewap: commit message edit: %w", err)
	}
	return prev, nil
}

// MessageEdits returns the retained edit trail for a message, oldest first.
func (s *SQLStore) MessageEdits(ctx context.Context, accountJID string, chat types.JID, id types.MessageID) ([]types.MessageEdit, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, body, edited_at FROM ewap_message_edits
		  WHERE account_jid = ? AND chat_jid = ? AND message_id = ?
		  ORDER BY seq ASC`,
		accountJID, chat.String(), string(id))
	if err != nil {
		return nil, fmt.Errorf("ewap: list message edits: %w", err)
	}

	var out []types.MessageEdit
	var scanErr error
	for rows.Next() {
		var (
			edit types.MessageEdit
			at   int64
		)
		if err := rows.Scan(&edit.Seq, &edit.Body, &at); err != nil {
			scanErr = err
			break
		}
		edit.EditedAt = millisToTime(at)
		out = append(out, edit)
	}
	if scanErr == nil {
		scanErr = rows.Err()
	}
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, fmt.Errorf("ewap: iterate message edits: %w", scanErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("ewap: close message edits rows: %w", closeErr)
	}
	return out, nil
}

func scanMessage(row *sql.Row) (*types.Message, error) {
	var (
		msg                        types.Message
		sender, replyTo            string
		ts, editedAt               int64
		outgoing, edited, viewOnce int
		system                     int
		typ, status                int
		media, location, mentions  []byte
		raw                        []byte
	)
	if err := row.Scan(
		&sender, &ts, &outgoing, &typ, &msg.Body, &media, &location,
		&replyTo, &mentions, &status, &edited, &msg.EditCount, &editedAt,
		&viewOnce, &system, &raw,
	); err != nil {
		return nil, err
	}
	msg.Sender = parseJIDOrEmpty(sender)
	msg.Timestamp = millisToTime(ts)
	msg.Outgoing = outgoing != 0
	msg.Type = types.MessageType(typ)
	msg.Status = types.MessageStatus(status)
	msg.Edited = edited != 0
	msg.EditedAt = millisToTime(editedAt)
	msg.ViewOnce = viewOnce != 0
	msg.System = system != 0
	msg.RawJSON = append(json.RawMessage(nil), raw...)
	if msg.ReplyTo == nil && replyTo != "" {
		id := types.MessageID(replyTo)
		msg.ReplyTo = &id
	}
	if err := unmarshalJSON(media, &msg.Media); err != nil {
		return nil, fmt.Errorf("ewap: decode media: %w", err)
	}
	if err := unmarshalJSON(location, &msg.Location); err != nil {
		return nil, fmt.Errorf("ewap: decode location: %w", err)
	}
	var jids []string
	if err := unmarshalJSON(mentions, &jids); err != nil {
		return nil, fmt.Errorf("ewap: decode mentions: %w", err)
	}
	for _, s := range jids {
		if jid, err := types.ParseJID(s); err == nil {
			msg.Mentions = append(msg.Mentions, jid)
		}
	}
	return &msg, nil
}

func marshalJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func unmarshalJSON(data []byte, v any) error {
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, v)
}

// ListMessageIDs returns the IDs of all messages in a chat, newest first.
func (s *SQLStore) ListMessageIDs(ctx context.Context, accountJID string, chat types.JID) ([]types.MessageID, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM ewap_messages
		  WHERE account_jid = ? AND chat_jid = ?
		  ORDER BY ts DESC`,
		accountJID, chat.String())
	if err != nil {
		return nil, fmt.Errorf("ewap: list message IDs: %w", err)
	}

	var out []types.MessageID
	var scanErr error
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			scanErr = err
			break
		}
		out = append(out, types.MessageID(id))
	}
	if scanErr == nil {
		scanErr = rows.Err()
	}
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, fmt.Errorf("ewap: iterate message IDs: %w", scanErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("ewap: close message ID rows: %w", closeErr)
	}
	return out, nil
}

// UpdateMessageStatus sets the delivery status of one stored message.
func (s *SQLStore) UpdateMessageStatus(ctx context.Context, accountJID string, chat types.JID, id types.MessageID, status types.MessageStatus) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE ewap_messages SET status = ?
		  WHERE account_jid = ? AND chat_jid = ? AND id = ?`,
		int(status), accountJID, chat.String(), string(id),
	)
	if err != nil {
		return fmt.Errorf("ewap: update message status: %w", err)
	}
	return nil
}

func jidStrings(jids []types.JID) []string {
	if len(jids) == 0 {
		return nil
	}
	out := make([]string, 0, len(jids))
	for _, jid := range jids {
		if !jid.IsEmpty() {
			out = append(out, jid.String())
		}
	}
	return out
}

func messageIDString(id *types.MessageID) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func parseJIDOrEmpty(s string) types.JID {
	if s == "" {
		return types.EmptyJID
	}
	jid, err := types.ParseJID(s)
	if err != nil {
		return types.EmptyJID
	}
	return jid
}

// ListMessages returns messages for a chat, newest first. Paging walks
// backward (older) with Before or forward (newer) with After, without
// duplicates at the boundary.
func (s *SQLStore) ListMessages(ctx context.Context, accountJID string, chat types.JID, page types.Page) ([]types.Message, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	if accountJID == "" {
		return nil, fmt.Errorf("ewap: account JID is required")
	}
	if chat.IsEmpty() {
		return nil, fmt.Errorf("ewap: chat JID is required")
	}

	limit := page.Limit
	if limit <= 0 {
		limit = 50
	}
	pageSize := limit
	// Fetch one extra to detect whether there are more results.
	limit++

	query := `SELECT id, sender_jid, ts, outgoing, type, body, media_json, location_json,
	           reply_to, mentions_json, status, edited, edit_count, edited_at,
	           view_once, system, raw_json
	         FROM ewap_messages
	         WHERE account_jid = ? AND chat_jid = ?`
	args := []any{accountJID, chat.String()}

	if page.Before != nil && *page.Before != "" {
		query += ` AND ts < (SELECT ts FROM ewap_messages
		                  WHERE account_jid = ? AND chat_jid = ? AND id = ?)`
		args = append(args, accountJID, chat.String(), string(*page.Before))
	}
	if page.After != nil && *page.After != "" {
		query += ` AND ts > (SELECT ts FROM ewap_messages
		                  WHERE account_jid = ? AND chat_jid = ? AND id = ?)`
		args = append(args, accountJID, chat.String(), string(*page.After))
	}

	query += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ewap: list messages: %w", err)
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()

	var out []types.Message
	for rows.Next() {
		var msg types.Message
		var idStr, sender, replyTo string
		var ts, editedAt int64
		var outgoing, edited, viewOnce int
		var system int
		var typ, status int
		var media, location, mentions, raw []byte
		if err := rows.Scan(
			&idStr, &sender, &ts, &outgoing, &typ, &msg.Body, &media, &location,
			&replyTo, &mentions, &status, &edited, &msg.EditCount, &editedAt,
			&viewOnce, &system, &raw,
		); err != nil {
			return nil, fmt.Errorf("ewap: scan message: %w", err)
		}
		msg.ID = types.MessageID(idStr)
		msg.Chat = chat
		msg.Sender = parseJIDOrEmpty(sender)
		msg.Timestamp = millisToTime(ts)
		msg.Outgoing = outgoing != 0
		msg.Type = types.MessageType(typ)
		msg.Status = types.MessageStatus(status)
		msg.Edited = edited != 0
		msg.EditedAt = millisToTime(editedAt)
		msg.ViewOnce = viewOnce != 0
		msg.System = system != 0
		msg.RawJSON = append(json.RawMessage(nil), raw...)
		if msg.ReplyTo == nil && replyTo != "" {
			id := types.MessageID(replyTo)
			msg.ReplyTo = &id
		}
		if err := unmarshalJSON(media, &msg.Media); err != nil {
			return nil, fmt.Errorf("ewap: decode media: %w", err)
		}
		if err := unmarshalJSON(location, &msg.Location); err != nil {
			return nil, fmt.Errorf("ewap: decode location: %w", err)
		}
		var jids []string
		if err := unmarshalJSON(mentions, &jids); err != nil {
			return nil, fmt.Errorf("ewap: decode mentions: %w", err)
		}
		for _, js := range jids {
			if jid, err := types.ParseJID(js); err == nil {
				msg.Mentions = append(msg.Mentions, jid)
			}
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ewap: iterate messages: %w", err)
	}

	// The query fetched pageSize+1 rows; trim back down to the requested page.
	if len(out) > pageSize {
		out = out[:pageSize]
	}

	return out, nil
}
