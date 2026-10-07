package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ahmedsat/ewap/types"
)

// messageRow is the flat projection of a types.Message row. JSON columns hold
// the sub-structs; everything scalar stays a column so one SELECT can rebuild
// a message without N+1 lookups.
type messageRow struct {
	id, chat, sender string
	outgoing         int
	ts               int64
	typ              int
	body             string
	status           int
	edited           int
	editCount        int
	editedAt         int64
	viewOnce         int
	system           int
	replyTo          sql.NullString
	mentions         []byte
	reactions        []byte
	media            []byte
	location         []byte
	raw              []byte
}

// messageCols is the shared SELECT list; keeping it in one place means every
// query above cannot drift out of sync with the schema.
const messageCols = `id, chat_jid, sender_jid, outgoing, ts, type, body, status,
       edited, edit_count, edited_at, view_once, system,
       reply_to, mentions, reactions, media_json, location_json, raw_json`

// messageRowFrom projects a types.Message into the flat row. JSON sub-columns
// are marshalled here so callers stay in types-land (see docs/api-design.md
// §11: the store never lets raw *sql.DB escape).
func messageRowFrom(m *types.Message) *messageRow {
	r := &messageRow{
		id:        string(m.ID),
		chat:      m.Chat.String(),
		sender:    m.Sender.String(),
		outgoing:  boolInt(m.Outgoing),
		ts:        m.Timestamp.UnixNano(),
		typ:       int(m.Type),
		body:      m.Body,
		status:    int(m.Status),
		edited:    boolInt(m.Edited),
		editCount: m.EditCount,
		editedAt:  m.EditedAt.UnixNano(),
		viewOnce:  boolInt(m.ViewOnce),
		system:    boolInt(m.System),
	}
	if m.ReplyTo != nil {
		r.replyTo = sql.NullString{String: string(*m.ReplyTo), Valid: true}
	}
	r.mentions = mustJSON(m.Mentions)
	r.reactions = mustJSON(m.Reactions)
	r.media = mustJSON(m.Media)
	r.location = mustJSON(m.Location)
	// RawJSON is the escape hatch the library always fills; if the caller left
	// it empty we synthesize it from the row so the contract holds.
	if len(m.RawJSON) > 0 {
		r.raw = m.RawJSON
	} else {
		r.raw = marshalMessageSync(m)
	}
	return r
}

// marshalMessage is the JSON helper the chat/contact writers use.
func marshalMessage(m *types.Message) ([]byte, error) { return marshalMessageE(m) }

// marshalMessageSync never fails: it is only used for the RawJSON column,
// where a marshalling failure would be a bug in our own type (Message is all
// scalars + slices of scalars), so we fall back to an empty object.
func marshalMessageSync(m *types.Message) []byte {
	b, err := marshalMessageE(m)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// marshalMessageE wraps json.Marshal with context for the error.
func marshalMessageE(m *types.Message) ([]byte, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("store: marshal message: %w", err)
	}
	return b, nil
}

// unmarshalMessage rebuilds a types.Message from its JSON record.
func unmarshalMessage(b []byte) (*types.Message, error) {
	var m types.Message
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("store: unmarshal message: %w", err)
	}
	return &m, nil
}

// mustJSON marshals a sub-struct for a JSON column. nil/empty values become
// NULL so "no media" and "empty media" are distinguishable in the row.
func mustJSON(v any) []byte {
	switch t := v.(type) {
	case *types.Media:
		if t == nil {
			return nil
		}
	case *types.Location:
		if t == nil {
			return nil
		}
	case []types.Reaction:
		if len(t) == 0 {
			return nil
		}
	case []types.JID:
		if len(t) == 0 {
			return nil
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// scanMessages converts a rows iterator into []types.Message.
func scanMessages(rows *sql.Rows) ([]types.Message, error) {
	var out []types.Message
	for rows.Next() {
		m, err := scanOneMessageRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// scanOneMessage reads the single row a QueryRow produced.
func scanOneMessage(row *sql.Row) (*types.Message, error) {
	m, err := scanOneMessageRows(row)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, nil
	}
	return m, nil
}

// scanner is the tiny surface shared by *sql.Row and *sql.Rows so both paths
// reuse one conversion.
type scanner interface{ Scan(dest ...any) error }

// scanOneMessageRows does the actual column → types.Message mapping.
func scanOneMessageRows(s scanner) (*types.Message, error) {
	var (
		r         messageRow
		replyTo   sql.NullString
		mentions  []byte
		reactions []byte
		media     []byte
		location  []byte
	)
	err := s.Scan(&r.id, &r.chat, &r.sender, &r.outgoing, &r.ts, &r.typ, &r.body,
		&r.status, &r.edited, &r.editCount, &r.editedAt, &r.viewOnce, &r.system,
		&replyTo, &mentions, &reactions, &media, &location, &r.raw)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("store: scan message: %w", err)
	}
	m := &types.Message{
		ID:        types.MessageID(r.id),
		Outgoing:  r.outgoing != 0,
		Timestamp: time.Unix(0, r.ts).UTC(),
		Type:      types.MessageType(r.typ),
		Body:      r.body,
		Status:    types.MessageStatus(r.status),
		Edited:    r.edited != 0,
		EditCount: r.editCount,
		EditedAt:  time.Unix(0, r.editedAt).UTC(),
		ViewOnce:  r.viewOnce != 0,
		System:    r.system != 0,
		RawJSON:   r.raw,
	}
	m.Chat, _ = types.ParseJID(r.chat)
	m.Sender, _ = types.ParseJID(r.sender)
	if replyTo.Valid {
		id := types.MessageID(replyTo.String)
		m.ReplyTo = &id
	}
	if len(mentions) > 0 {
		_ = json.Unmarshal(mentions, &m.Mentions)
	}
	if len(reactions) > 0 {
		_ = json.Unmarshal(reactions, &m.Reactions)
	}
	if len(media) > 0 {
		m.Media = &types.Media{}
		_ = json.Unmarshal(media, m.Media)
	}
	if len(location) > 0 {
		m.Location = &types.Location{}
		_ = json.Unmarshal(location, m.Location)
	}
	return m, nil
}
