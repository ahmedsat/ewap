package store

// schemaVersion is bumped whenever schemaSQL changes in a way that needs a
// migration. Version 1 is the initial schema.
const schemaVersion = 1

// schemaSQL is the ewap-owned half of the database. whatsmeow owns the
// whatsmeow_* tables in the same file.
const schemaSQL = `
CREATE TABLE IF NOT EXISTS ewap_accounts (
	jid               TEXT PRIMARY KEY,
	phone             TEXT NOT NULL DEFAULT '',
	label             TEXT NOT NULL DEFAULT '',
	push_name         TEXT NOT NULL DEFAULT '',
	platform          TEXT NOT NULL DEFAULT '',
	created_at        INTEGER NOT NULL DEFAULT 0,
	last_connected_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS ewap_chats (
	account_jid     TEXT NOT NULL,
	jid             TEXT NOT NULL,
	name            TEXT NOT NULL DEFAULT '',
	type            INTEGER NOT NULL DEFAULT 0,
	participant_cnt INTEGER NOT NULL DEFAULT 0,
	unread          INTEGER NOT NULL DEFAULT 0,
	pinned          INTEGER NOT NULL DEFAULT 0,
	muted           INTEGER NOT NULL DEFAULT 0,
	archived        INTEGER NOT NULL DEFAULT 0,
	last_message_id TEXT NOT NULL DEFAULT '',
	last_ts         INTEGER NOT NULL DEFAULT 0,
	avatar_url      TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (account_jid, jid)
);

CREATE TABLE IF NOT EXISTS ewap_messages (
	account_jid   TEXT NOT NULL,
	chat_jid      TEXT NOT NULL,
	id            TEXT NOT NULL,
	sender_jid    TEXT NOT NULL DEFAULT '',
	ts            INTEGER NOT NULL DEFAULT 0,
	outgoing      INTEGER NOT NULL DEFAULT 0,
	type          INTEGER NOT NULL DEFAULT 0,
	body          TEXT NOT NULL DEFAULT '',
	media_json    BLOB,
	location_json BLOB,
	reply_to      TEXT NOT NULL DEFAULT '',
	mentions_json BLOB,
	status        INTEGER NOT NULL DEFAULT 0,
	edited        INTEGER NOT NULL DEFAULT 0,
	edit_count    INTEGER NOT NULL DEFAULT 0,
	edited_at     INTEGER NOT NULL DEFAULT 0,
	view_once     INTEGER NOT NULL DEFAULT 0,
	system        INTEGER NOT NULL DEFAULT 0,
	raw_json      BLOB,
	PRIMARY KEY (account_jid, chat_jid, id)
);

CREATE TABLE IF NOT EXISTS ewap_message_edits (
	account_jid TEXT NOT NULL,
	chat_jid    TEXT NOT NULL,
	message_id  TEXT NOT NULL,
	seq         INTEGER NOT NULL,
	body        TEXT NOT NULL DEFAULT '',
	edited_at   INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_jid, chat_jid, message_id, seq)
);

CREATE TABLE IF NOT EXISTS ewap_reactions (
	account_jid TEXT NOT NULL,
	chat_jid    TEXT NOT NULL,
	message_id  TEXT NOT NULL,
	sender_jid  TEXT NOT NULL,
	emoji       TEXT NOT NULL DEFAULT '',
	ts          INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_jid, chat_jid, message_id, sender_jid)
);

CREATE TABLE IF NOT EXISTS ewap_contacts (
	account_jid TEXT NOT NULL,
	jid         TEXT NOT NULL,
	name        TEXT NOT NULL DEFAULT '',
	push_name   TEXT NOT NULL DEFAULT '',
	about       TEXT NOT NULL DEFAULT '',
	avatar_url  TEXT NOT NULL DEFAULT '',
	online      INTEGER NOT NULL DEFAULT 0,
	last_seen   INTEGER NOT NULL DEFAULT 0,
	blocked     INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_jid, jid)
);

CREATE TABLE IF NOT EXISTS ewap_kv (
	account_jid TEXT NOT NULL,
	key         TEXT NOT NULL,
	value       BLOB,
	PRIMARY KEY (account_jid, key)
);

CREATE INDEX IF NOT EXISTS ewap_chats_recent
	ON ewap_chats (account_jid, last_ts DESC);

CREATE INDEX IF NOT EXISTS ewap_messages_recent
	ON ewap_messages (account_jid, chat_jid, ts DESC);

CREATE INDEX IF NOT EXISTS ewap_contacts_name
	ON ewap_contacts (account_jid, name);
`
