package engine

import (
	"encoding/json"
	"math"
	"time"

	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	ewapTypes "github.com/ahmedsat/ewap/types"
)

// MessageEvent is a normalized message or edit. Edit is true when Message.ID
// refers to an existing message and Message.Body is the new text.
type MessageEvent struct {
	Message ewapTypes.Message
	Edit    bool
}

// NewMessageEvent normalizes a whatsmeow message event into the ewap model.
// It returns nil when the payload is not a user-visible message (reactions,
// revokes, history-sync notifications, key shares, and similar protocol
// traffic).
func NewMessageEvent(ev *events.Message) *MessageEvent {
	if ev == nil || ev.Info.Chat.IsEmpty() || ev.Info.ID == "" {
		return nil
	}

	content := ev.Message
	if content == nil {
		content = ev.RawMessage
	}
	if content == nil {
		return nil
	}

	edit := ev.IsEdit
	target := waTypes.MessageID("")
	if proto := content.GetProtocolMessage(); proto != nil {
		if proto.GetEditedMessage() != nil {
			edit = true
			target = waTypes.MessageID(proto.GetKey().GetID())
			content = proto.GetEditedMessage()
		} else {
			// Revokes, history-sync notifications, key shares, and similar
			// protocol traffic are not user messages.
			return nil
		}
	}
	if edit && target == "" {
		target = ev.Info.ID
	}
	if content.GetReactionMessage() != nil {
		return nil
	}

	timestamp := ev.Info.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	msg := ewapTypes.Message{
		ID:        ev.Info.ID,
		Chat:      ev.Info.Chat,
		Sender:    ev.Info.Sender,
		Outgoing:  ev.Info.IsFromMe,
		Timestamp: timestamp,
		Status:    ewapTypes.StatusSent,
		ViewOnce:  ev.IsViewOnce,
	}
	if edit {
		msg.ID = target
	}

	applyContent(&msg, content)
	msg.RawJSON = marshalRaw(ev.RawMessage)
	return &MessageEvent{Message: msg, Edit: edit}
}

// parseMessage turns a whatsmeow message event into the public model. It
// returns nil for events that are not user-visible messages (reactions,
// revokes, receipts carried in protocol messages).
func parseMessage(ev *events.Message) *MessageEvent {
	return NewMessageEvent(ev)
}

// clampUint64 saturates a uint64 to int64, so an absurd file length from a
// hostile or corrupt payload maps to math.MaxInt64 instead of wrapping to a
// negative size.
func clampUint64(v uint64) int64 {
	if v > uint64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(v)
}

func applyContent(msg *ewapTypes.Message, content *waE2E.Message) {
	ctx := contentContext(content)
	applyContext(msg, ctx)
	if !msg.ViewOnce {
		msg.ViewOnce = contextViewOnce(content)
	}

	switch {
	case content.GetConversation() != "":
		msg.Type = ewapTypes.MessageText
		msg.Body = content.GetConversation()
	case content.GetExtendedTextMessage() != nil:
		msg.Type = ewapTypes.MessageText
		msg.Body = content.GetExtendedTextMessage().GetText()
	case content.GetImageMessage() != nil:
		m := content.GetImageMessage()
		msg.Type = ewapTypes.MessageImage
		msg.Body = m.GetCaption()
		msg.Media = &ewapTypes.Media{
			Kind:          "image",
			MimeType:      m.GetMimetype(),
			Size:          clampUint64(m.GetFileLength()),
			Caption:       m.GetCaption(),
			Width:         int(m.GetWidth()),
			Height:        int(m.GetHeight()),
			Thumbnail:     m.GetJPEGThumbnail(),
			DirectPath:    m.GetDirectPath(),
			MediaKey:      m.GetMediaKey(),
			FileSHA256:    m.GetFileSHA256(),
			FileEncSHA256: m.GetFileEncSHA256(),
		}
	case content.GetVideoMessage() != nil:
		m := content.GetVideoMessage()
		msg.Type = ewapTypes.MessageVideo
		msg.Body = m.GetCaption()
		msg.Media = &ewapTypes.Media{
			Kind:          "video",
			MimeType:      m.GetMimetype(),
			Size:          clampUint64(m.GetFileLength()),
			Caption:       m.GetCaption(),
			Duration:      time.Duration(m.GetSeconds()) * time.Second,
			Width:         int(m.GetWidth()),
			Height:        int(m.GetHeight()),
			Thumbnail:     m.GetJPEGThumbnail(),
			DirectPath:    m.GetDirectPath(),
			MediaKey:      m.GetMediaKey(),
			FileSHA256:    m.GetFileSHA256(),
			FileEncSHA256: m.GetFileEncSHA256(),
		}
	case content.GetAudioMessage() != nil:
		m := content.GetAudioMessage()
		msg.Type = ewapTypes.MessageAudio
		msg.Media = &ewapTypes.Media{
			Kind:          "audio",
			MimeType:      m.GetMimetype(),
			Size:          clampUint64(m.GetFileLength()),
			Duration:      time.Duration(m.GetSeconds()) * time.Second,
			DirectPath:    m.GetDirectPath(),
			MediaKey:      m.GetMediaKey(),
			FileSHA256:    m.GetFileSHA256(),
			FileEncSHA256: m.GetFileEncSHA256(),
		}
	case content.GetDocumentMessage() != nil:
		m := content.GetDocumentMessage()
		msg.Type = ewapTypes.MessageDocument
		msg.Body = m.GetCaption()
		if msg.Body == "" {
			msg.Body = m.GetFileName()
		}
		msg.Media = &ewapTypes.Media{
			Kind:          "document",
			MimeType:      m.GetMimetype(),
			Size:          clampUint64(m.GetFileLength()),
			Filename:      m.GetFileName(),
			Caption:       m.GetCaption(),
			Thumbnail:     m.GetJPEGThumbnail(),
			DirectPath:    m.GetDirectPath(),
			MediaKey:      m.GetMediaKey(),
			FileSHA256:    m.GetFileSHA256(),
			FileEncSHA256: m.GetFileEncSHA256(),
		}
	case content.GetStickerMessage() != nil:
		m := content.GetStickerMessage()
		msg.Type = ewapTypes.MessageSticker
		msg.Media = &ewapTypes.Media{
			Kind:          "sticker",
			MimeType:      m.GetMimetype(),
			Size:          clampUint64(m.GetFileLength()),
			Width:         int(m.GetWidth()),
			Height:        int(m.GetHeight()),
			Thumbnail:     m.GetPngThumbnail(),
			DirectPath:    m.GetDirectPath(),
			MediaKey:      m.GetMediaKey(),
			FileSHA256:    m.GetFileSHA256(),
			FileEncSHA256: m.GetFileEncSHA256(),
		}
	case content.GetLocationMessage() != nil:
		m := content.GetLocationMessage()
		msg.Type = ewapTypes.MessageLocation
		msg.Body = m.GetName()
		msg.Location = &ewapTypes.Location{
			Lat:  m.GetDegreesLatitude(),
			Lon:  m.GetDegreesLongitude(),
			Name: m.GetName(),
			URL:  m.GetURL(),
		}
	case content.GetContactMessage() != nil:
		msg.Type = ewapTypes.MessageContact
		msg.Body = content.GetContactMessage().GetDisplayName()
	case content.GetContactsArrayMessage() != nil:
		msg.Type = ewapTypes.MessageContact
		msg.Body = content.GetContactsArrayMessage().GetDisplayName()
	case content.GetPollCreationMessage() != nil:
		msg.Type = ewapTypes.MessagePoll
		msg.Body = content.GetPollCreationMessage().GetName()
	case content.GetPollCreationMessageV2() != nil:
		msg.Type = ewapTypes.MessagePoll
		msg.Body = content.GetPollCreationMessageV2().GetName()
	case content.GetPollCreationMessageV3() != nil:
		msg.Type = ewapTypes.MessagePoll
		msg.Body = content.GetPollCreationMessageV3().GetName()
	default:
		msg.Type = ewapTypes.MessageUnknown
	}
}

func applyContext(msg *ewapTypes.Message, ctx *waE2E.ContextInfo) {
	if ctx == nil {
		return
	}
	if id := ctx.GetStanzaID(); id != "" && id != string(msg.ID) {
		reply := waTypes.MessageID(id)
		msg.ReplyTo = &reply
	}
	for _, raw := range ctx.GetMentionedJID() {
		jid, err := waTypes.ParseJID(raw)
		if err == nil {
			msg.Mentions = append(msg.Mentions, jid)
		}
	}
}

func contentContext(content *waE2E.Message) *waE2E.ContextInfo {
	switch {
	case content.GetExtendedTextMessage() != nil:
		return content.GetExtendedTextMessage().GetContextInfo()
	case content.GetImageMessage() != nil:
		return content.GetImageMessage().GetContextInfo()
	case content.GetVideoMessage() != nil:
		return content.GetVideoMessage().GetContextInfo()
	case content.GetAudioMessage() != nil:
		return content.GetAudioMessage().GetContextInfo()
	case content.GetDocumentMessage() != nil:
		return content.GetDocumentMessage().GetContextInfo()
	case content.GetStickerMessage() != nil:
		return content.GetStickerMessage().GetContextInfo()
	case content.GetLocationMessage() != nil:
		return content.GetLocationMessage().GetContextInfo()
	case content.GetContactMessage() != nil:
		return content.GetContactMessage().GetContextInfo()
	case content.GetContactsArrayMessage() != nil:
		return content.GetContactsArrayMessage().GetContextInfo()
	case content.GetPollCreationMessage() != nil:
		return content.GetPollCreationMessage().GetContextInfo()
	case content.GetPollCreationMessageV2() != nil:
		return content.GetPollCreationMessageV2().GetContextInfo()
	case content.GetPollCreationMessageV3() != nil:
		return content.GetPollCreationMessageV3().GetContextInfo()
	default:
		return nil
	}
}

func contextViewOnce(content *waE2E.Message) bool {
	switch {
	case content.GetImageMessage() != nil:
		return content.GetImageMessage().GetViewOnce()
	case content.GetVideoMessage() != nil:
		return content.GetVideoMessage().GetViewOnce()
	case content.GetAudioMessage() != nil:
		return content.GetAudioMessage().GetViewOnce()
	case content.GetExtendedTextMessage() != nil:
		return content.GetExtendedTextMessage().GetViewOnce()
	default:
		return false
	}
}

func marshalRaw(msg *waE2E.Message) json.RawMessage {
	if msg == nil {
		return json.RawMessage("{}")
	}
	data, err := json.Marshal(msg)
	if err != nil || len(data) == 0 {
		return json.RawMessage("{}")
	}
	return data
}
