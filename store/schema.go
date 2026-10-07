package store

// schemaVersion is bumped whenever a migration below changes. The kv table
// records it so an older binary refuses to open a newer database instead of
// silently corrupting rows it does not understand.
const schemaVersion = "1"

// schema is the app-level DDL, applied on top of whatsmeow's own tables
// (which come from container.Upgrade). Keep it idempotent: every statement is
// CREATE IF NOT EXISTS / ALTER-style guarded so opening twice is safe.
//
// Column choices follow docs/api-design.md §11:
//   - messages carries the full normalized record; JSON columns hold the
//     sub-structs (media, location, mentions, reactions) so the row stays
//     flat and one SELECT can rebuild a types.Message.
//   - message_edits is append-only, one row per replaced body, pruned to the
//     latest editRetention rows per message.
//   - kv is the app's cursor/config store (history sync offsets, feature
//     flags): opaque blob in, blob out, no schema churn.
const schema = `
CREATE TABLE IF NOT EXISTS messages (
    id           TEXT    NOT NULL,
    chat_jid     TEXT    NOT NULL,
    sender_jid   TEXT    NOT NULL,
    outgoing     INTEGER NOT NULL DEFAULT 0,
    ts           INTEGER NOT NULL,
    type         INTEGER NOT NULL DEFAULT 0,
    body         TEXT    NOT NULL DEFAULT '',
    status       INTEGER NOT NULL DEFAULT 0,
    edited       INTEGER NOT NULL DEFAULT 0,
    edit_count   INTEGER NOT NULL DEFAULT 0,
    edited_at    INTEGER NOT NULL DEFAULT 0,
    view_once    INTEGER NOT NULL DEFAULT 0,
    system       INTEGER NOT NULL DEFAULT 0,
    reply_to     TEXT,
    mentions     TEXT,
    reactions    TEXT,
    media_json   TEXT,
    location_json TEXT,
    raw_json     BLOB,
    PRIMARY KEY (chat_jid, id)
);
CREATE INDEX IF NOT EXISTS idx_messages_chat_ts ON messages (chat_jid, ts DESC);

CREATE TABLE IF NOT EXISTS message_edits (
    chat_jid   TEXT    NOT NULL,
    message_id TEXT    NOT NULL,
    seq        INTEGER NOT NULL,
    body       TEXT    NOT NULL,
    edited_at  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (chat_jid, message_id, seq)
);

CREATE TABLE IF NOT EXISTS chats (
    jid            TEXT    PRIMARY KEY,
    name           TEXT    NOT NULL DEFAULT '',
    type           INTEGER NOT NULL DEFAULT 0,
    participant_cnt INTEGER NOT NULL DEFAULT 0,
    unread         INTEGER NOT NULL DEFAULT 0,
    pinned         INTEGER NOT NULL DEFAULT 0,
    muted          INTEGER NOT NULL DEFAULT 0,
    archived       INTEGER NOT NULL DEFAULT 0,
    last_message_json TEXT,
    last_ts        INTEGER NOT NULL DEFAULT 0,
    avatar_url     TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS kv (
    key   TEXT PRIMARY KEY,
    value BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS contacts (
    jid        TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL DEFAULT '',
    push_name  TEXT    NOT NULL DEFAULT '',
    about      TEXT    NOT NULL DEFAULT '',
    avatar_url TEXT    NOT NULL DEFAULT '',
    online     INTEGER NOT NULL DEFAULT 0,
    last_seen  INTEGER NOT NULL DEFAULT 0,
    blocked    INTEGER NOT NULL DEFAULT 0
);
`

// editRetention bounds message_edits growth: we keep the newest N versions of
// any message and drop older ones on append.
const editRetention = 50
