package store

import (
	"context"
	"fmt"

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
