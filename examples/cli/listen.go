package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/ahmedsat/ewap"
	"github.com/ahmedsat/ewap/types"
)

func cmdListen(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("listen", "ewap [--db PATH] [--account REF] listen [--buf N]")
	buf := fs.Int("buf", 256, "subscription channel buffer")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "listen takes no positional arguments")
	}

	app, err := openApp(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()
	acc, stop, err := startLive(ctx, app, ref)
	if err != nil {
		return err
	}
	defer stop()

	sub := acc.Subscribe(ewap.DropOldest(*buf))
	defer sub.Close()
	enc := json.NewEncoder(os.Stdout)
	fmt.Fprintln(os.Stderr, "listening; press Ctrl+C to stop")
	for {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				return nil
			}
			if err := enc.Encode(eventToJSON(ev)); err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
}

// eventToJSON converts an event to a flat JSON-friendly shape with stable key
// names. JID-like values render as strings.
func eventToJSON(ev ewap.Event) map[string]any {
	switch e := ev.(type) {
	case ewap.StateChanged:
		return map[string]any{"type": "state_changed", "from": e.From.String(), "to": e.To.String(), "reason": errString(e.Reason)}
	case ewap.Connected:
		return map[string]any{"type": "connected"}
	case ewap.Disconnected:
		return map[string]any{"type": "disconnected", "reason": errString(e.Reason), "will_reconnect": e.WillReconnect}
	case ewap.LoggedOut:
		return map[string]any{"type": "logged_out", "reason": e.Reason, "permanent": e.Permanent}
	case ewap.QRReceived:
		return map[string]any{"type": "qr_received", "index": e.QR.Index, "expires_in": e.QR.ExpiresIn.String()}
	case ewap.PairSuccess:
		return map[string]any{"type": "pair_success", "phone": e.Phone}
	case ewap.PairFailed:
		return map[string]any{"type": "pair_failed", "error": errString(e.Err), "retryable": e.Retryable}
	case ewap.IncomingMessage:
		return map[string]any{"type": "message", "message": messageToJSON(e.Message)}
	case ewap.MessageUpdated:
		return map[string]any{"type": "message_updated", "id": string(e.Message.ID), "chat": e.Message.Chat.String(), "body": e.Message.Body, "prev_body": e.PrevBody}
	case ewap.MessageRevoked:
		return map[string]any{"type": "message_revoked", "id": string(e.ID), "chat": e.Chat.String(), "sender": e.Sender.String()}
	case ewap.Receipt:
		return map[string]any{"type": "receipt", "chat": e.Chat.String(), "sender": e.Sender.String(), "ids": idsToStrings(e.MessageIDs), "status": e.Status.String(), "at": e.At.Format(timeFormat)}
	case ewap.Typing:
		return map[string]any{"type": "typing", "chat": e.Chat.String(), "sender": e.Sender.String(), "typing": e.Typing}
	case ewap.PresenceChanged:
		return map[string]any{"type": "presence", "user": e.User.String(), "online": e.Online, "last_seen": e.LastSeen.Format(timeFormat)}
	case ewap.GroupChanged:
		return map[string]any{
			"type": "group_changed", "group": e.Group.String(), "kind": groupKindString(e.Kind),
			"subject": e.Subject, "topic": e.Topic, "participants": jidsToStrings(e.Participants),
			"sender": e.Sender.String(), "at": e.At.Format(timeFormat),
			"announce": e.Announce, "locked": e.Locked,
		}
	case ewap.ContactChanged:
		return map[string]any{"type": "contact_changed", "user": e.User.String(), "push_name": e.PushName, "about": e.About, "avatar_id": e.AvatarID, "picture_removed": e.PictureRemoved, "blocked": e.Blocked}
	case ewap.MediaProgress:
		return map[string]any{"type": "media_progress", "direction": e.Direction, "kind": e.Kind, "transfer": e.Transfer, "total": e.Total}
	case ewap.HistorySyncProgress:
		return map[string]any{"type": "history_sync_progress", "total": e.Total, "synced": e.Synced}
	case ewap.HistorySyncDone:
		return map[string]any{"type": "history_sync_done", "count": e.Count}
	default:
		return map[string]any{"type": fmt.Sprintf("unhandled %T", ev)}
	}
}

const timeFormat = "2006-01-02T15:04:05Z07:00"

// messageToJSON flattens a message into a JSON-friendly map.
func messageToJSON(m types.Message) map[string]any {
	j := map[string]any{
		"id":        string(m.ID),
		"chat":      m.Chat.String(),
		"sender":    m.Sender.String(),
		"outgoing":  m.Outgoing,
		"timestamp": m.Timestamp.Format(timeFormat),
		"type":      m.Type.String(),
		"body":      m.Body,
		"status":    m.Status.String(),
		"edited":    m.Edited,
	}
	if m.ReplyTo != nil {
		j["reply_to"] = string(*m.ReplyTo)
	}
	if len(m.Mentions) > 0 {
		j["mentions"] = jidsToStrings(m.Mentions)
	}
	if m.Media != nil {
		j["media"] = map[string]any{
			"kind": m.Media.Kind, "mime": m.Media.MimeType,
			"filename": m.Media.Filename, "size": m.Media.Size, "caption": m.Media.Caption,
		}
	}
	if m.Location != nil {
		j["location"] = map[string]any{"lat": m.Location.Lat, "lon": m.Location.Lon, "name": m.Location.Name}
	}
	return j
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func idsToStrings(ids []types.MessageID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return out
}

func jidsToStrings(jids []types.JID) []string {
	out := make([]string, 0, len(jids))
	for _, j := range jids {
		out = append(out, j.String())
	}
	return out
}

func groupKindString(k ewap.GroupChangeKind) string {
	switch k {
	case ewap.GroupJoin:
		return "join"
	case ewap.GroupLeave:
		return "leave"
	case ewap.GroupPromote:
		return "promote"
	case ewap.GroupDemote:
		return "demote"
	case ewap.GroupSubject:
		return "subject"
	case ewap.GroupTopic:
		return "topic"
	case ewap.GroupSettings:
		return "settings"
	case ewap.GroupPhoto:
		return "photo"
	default:
		return fmt.Sprintf("kind(%d)", int(k))
	}
}
