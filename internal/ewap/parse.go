package ewap

import (
	"encoding/json"
	"strings"
	"time"

	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/ahmedsat/ewap/types"
)

// This file parses the message protobuf into types.Message. Like translate.go
// it is part of internal/ewap on purpose: it is the second (and only other)
// place allowed to know whatsmeow's wire types.

// normalizeMessage turns one incoming whatsmeow message into the ewap events
// an app should see: IncomingMessage for chat lines, MessageUpdated for edits
// and reactions, MessageRevoked for revocations, MessageSystem for protocol
// chatter, and nothing at all for encryption plumbing we do not surface.
//
// whatsmeow dispatches the event with RawMessage already unwrapped
// (message.go calls UnwrapRaw before dispatch); the guard below only exists
// so a synthesized event in a test cannot panic the pipeline.
func normalizeMessage(evt *events.Message) []Event {
	if evt == nil {
		return nil
	}
	if evt.Message == nil {
		evt.UnwrapRaw()
	}
	if evt.Message == nil {
		return nil
	}
	info := evt.Info

	// A revocation and a reaction both describe *another* message, so they
	// are classified before the content is inspected.
	// The nil check matters: REVOKE is the enum's zero value, so testing the
	// getter alone would read every ordinary message as a revocation.
	if pm := evt.Message.GetProtocolMessage(); pm != nil && pm.GetType() == waE2E.ProtocolMessage_REVOKE {
		key := pm.GetKey()
		if key == nil || key.GetID() == "" {
			return nil
		}
		// The original sender is the protocol's participant when WhatsApp
		// sent one (group revocations); for direct chats it collapses into
		// the event's own sender, which is the best available answer.
		sender := info.Sender
		if p := key.GetParticipant(); p != "" {
			if jid, err := types.ParseJID(p); err == nil {
				sender = jid
			}
		}
		return []Event{MessageRevoked{
			Chat:         info.Chat,
			MessageID:    types.MessageID(key.GetID()),
			Sender:       sender,
			ViewOnceOnly: evt.IsViewOnce,
		}}
	}
	if r := evt.Message.GetReactionMessage(); r != nil && r.GetKey().GetID() != "" {
		// A reaction is not a line of its own — it edits the target's
		// reaction list. Only the change is reported; persist.go merges it
		// into the stored row so the emitted event carries the full record.
		return []Event{MessageUpdated{Message: types.Message{
			ID:        types.MessageID(r.GetKey().GetID()),
			Chat:      info.Chat,
			Timestamp: info.Timestamp,
			Reactions: []types.Reaction{{
				Emoji:     r.GetText(),
				Sender:    info.Sender,
				Timestamp: info.Timestamp,
			}},
		}}}
	}
	// Votes arrive as their own message per option chosen; the poll itself
	// was already reported when it was created, and whatsmeow folds the tallies
	// elsewhere, so there is nothing to emit.
	if evt.Message.GetPollUpdateMessage() != nil {
		return nil
	}

	m := types.Message{
		ID:        types.MessageID(info.ID),
		Chat:      info.Chat,
		Sender:    info.Sender,
		Outgoing:  info.IsFromMe,
		Timestamp: info.Timestamp,
		ViewOnce:  evt.IsViewOnce || evt.IsViewOnceV2,
	}
	kind := fillContent(&m, evt)
	SetRawJSON(&m)

	switch kind {
	case contentNone:
		if !isIgnorable(evt.Message) {
			// Something arrived that we cannot describe yet. Surface it as
			// unknown rather than dropping it: the phone will show it, so a
			// silent gap here reads as data loss to the user.
			m.Type = types.MessageUnknown
			return []Event{IncomingMessage{Message: m}}
		}
		return nil
	case contentSystem:
		m.Type = types.MessageSystem
		m.System = true
		return []Event{IncomingMessage{Message: m}}
	default:
		if evt.IsEdit {
			return []Event{MessageUpdated{Message: m}}
		}
		return []Event{IncomingMessage{Message: m}}
	}
}

// contentKind is how fillContent classified a message, which decides which
// ewap event (if any) it becomes.
type contentKind int

const (
	contentNone   contentKind = iota // no known payload: ignore or report unknown
	contentChat                      // a line in the conversation
	contentSystem                    // protocol chatter worth showing
)

// fillContent populates m from the protobuf and reports what it found.
func fillContent(m *types.Message, evt *events.Message) contentKind {
	msg := evt.Message
	applyContext(m, contextInfoOf(msg))

	switch {
	case msg.GetConversation() != "":
		m.Type = types.MessageText
		m.Body = msg.GetConversation()
		return contentChat

	case msg.GetExtendedTextMessage() != nil:
		ext := msg.GetExtendedTextMessage()
		m.Type = types.MessageText
		m.Body = ext.GetText()
		return contentChat

	case msg.GetImageMessage() != nil:
		im := msg.GetImageMessage()
		m.Type = types.MessageImage
		m.Body = im.GetCaption()
		m.ViewOnce = m.ViewOnce || im.GetViewOnce()
		m.Media = &types.Media{
			Kind:      "image",
			MimeType:  im.GetMimetype(),
			Size:      int64(im.GetFileLength()),
			Width:     int(im.GetWidth()),
			Height:    int(im.GetHeight()),
			Caption:   im.GetCaption(),
			Thumbnail: im.GetJPEGThumbnail(),
		}
		setCDN(m.Media, im.GetDirectPath(), im.GetMediaKey(), im.GetFileSHA256(), im.GetFileEncSHA256())
		return contentChat

	case msg.GetVideoMessage() != nil:
		vm := msg.GetVideoMessage()
		m.Type = types.MessageVideo
		m.Body = vm.GetCaption()
		m.ViewOnce = m.ViewOnce || vm.GetViewOnce()
		m.Media = &types.Media{
			Kind:      "video",
			MimeType:  vm.GetMimetype(),
			Size:      int64(vm.GetFileLength()),
			Width:     int(vm.GetWidth()),
			Height:    int(vm.GetHeight()),
			Duration:  seconds(vm.GetSeconds()),
			Caption:   vm.GetCaption(),
			Thumbnail: vm.GetJPEGThumbnail(),
		}
		setCDN(m.Media, vm.GetDirectPath(), vm.GetMediaKey(), vm.GetFileSHA256(), vm.GetFileEncSHA256())
		return contentChat

	case msg.GetAudioMessage() != nil:
		am := msg.GetAudioMessage()
		m.Type = types.MessageAudio
		m.Media = &types.Media{
			Kind:     "audio",
			MimeType: am.GetMimetype(),
			Size:     int64(am.GetFileLength()),
			Duration: seconds(am.GetSeconds()),
		}
		setCDN(m.Media, am.GetDirectPath(), am.GetMediaKey(), am.GetFileSHA256(), am.GetFileEncSHA256())
		m.Body = m.Media.MimeType // a voice note has no better description
		return contentChat

	case msg.GetDocumentMessage() != nil:
		dm := msg.GetDocumentMessage()
		m.Type = types.MessageDocument
		m.Body = dm.GetCaption()
		m.Media = &types.Media{
			Kind:      "document",
			MimeType:  dm.GetMimetype(),
			Size:      int64(dm.GetFileLength()),
			Filename:  dm.GetFileName(),
			Caption:   dm.GetCaption(),
			Thumbnail: dm.GetJPEGThumbnail(),
		}
		if m.Media.Filename == "" {
			m.Media.Filename = dm.GetTitle()
		}
		setCDN(m.Media, dm.GetDirectPath(), dm.GetMediaKey(), dm.GetFileSHA256(), dm.GetFileEncSHA256())
		return contentChat

	case msg.GetStickerMessage() != nil:
		sm := msg.GetStickerMessage()
		m.Type = types.MessageSticker
		m.Media = &types.Media{
			Kind:      "sticker",
			MimeType:  sm.GetMimetype(),
			Size:      int64(sm.GetFileLength()),
			Width:     int(sm.GetWidth()),
			Height:    int(sm.GetHeight()),
			Thumbnail: sm.GetPngThumbnail(),
		}
		setCDN(m.Media, sm.GetDirectPath(), sm.GetMediaKey(), sm.GetFileSHA256(), sm.GetFileEncSHA256())
		m.Body = "" // stickers carry no text; the media is the message
		return contentChat

	case msg.GetLocationMessage() != nil:
		lm := msg.GetLocationMessage()
		m.Type = types.MessageLocation
		m.Location = &types.Location{
			Lat:  lm.GetDegreesLatitude(),
			Lon:  lm.GetDegreesLongitude(),
			Name: lm.GetName(),
			URL:  lm.GetURL(),
		}
		m.Body = lm.GetName()
		return contentChat

	case msg.GetContactMessage() != nil:
		cm := msg.GetContactMessage()
		m.Type = types.MessageContact
		m.Body = cm.GetDisplayName()
		return contentChat

	case pollFrom(msg) != nil:
		p := pollFrom(msg)
		m.Type = types.MessagePoll
		m.Body = p.GetName()
		return contentChat

	case msg.GetProtocolMessage() != nil:
		// Group membership, subject changes and security notices arrive as
		// protocol messages. The name is enough of a description until the
		// group-aware normalizer (M7) turns them into real sentences.
		m.Body = protocolLabel(msg.GetProtocolMessage().GetType())
		return contentSystem
	}
	return contentNone
}

// applyContext copies the reply target and @mentions, which WhatsApp hangs
// off the content payload rather than the envelope.
func applyContext(m *types.Message, ci *waE2E.ContextInfo) {
	if ci == nil {
		return
	}
	if id := ci.GetStanzaID(); id != "" {
		quoted := types.MessageID(id)
		m.ReplyTo = &quoted
	}
	for _, s := range ci.GetMentionedJID() {
		jid, err := types.ParseJID(s)
		if err != nil {
			continue // a malformed mention must not drop the whole message
		}
		if jid.User == "" {
			// The upstream parser accepts anything without "@", so an empty
			// user part is how a bogus entry shows up.
			continue
		}
		m.Mentions = append(m.Mentions, jid)
	}
}

// contextInfoOf finds the ContextInfo block, which lives on the typed content
// payload (extended text, media, ...) and never on the envelope itself.
func contextInfoOf(msg *waE2E.Message) *waE2E.ContextInfo {
	switch {
	case msg.GetExtendedTextMessage() != nil:
		return msg.GetExtendedTextMessage().GetContextInfo()
	case msg.GetImageMessage() != nil:
		return msg.GetImageMessage().GetContextInfo()
	case msg.GetVideoMessage() != nil:
		return msg.GetVideoMessage().GetContextInfo()
	case msg.GetAudioMessage() != nil:
		return msg.GetAudioMessage().GetContextInfo()
	case msg.GetDocumentMessage() != nil:
		return msg.GetDocumentMessage().GetContextInfo()
	case msg.GetLocationMessage() != nil:
		return msg.GetLocationMessage().GetContextInfo()
	case msg.GetContactMessage() != nil:
		return msg.GetContactMessage().GetContextInfo()
	case msg.GetPollCreationMessage() != nil:
		return msg.GetPollCreationMessage().GetContextInfo()
	default:
		return nil
	}
}

// pollFrom picks whichever poll-creation version the sender used. WhatsApp
// bumps the wrapper often; the payload shape we care about has not changed.
func pollFrom(msg *waE2E.Message) *waE2E.PollCreationMessage {
	for _, p := range []*waE2E.PollCreationMessage{
		msg.GetPollCreationMessage(),
		msg.GetPollCreationMessageV2(),
		msg.GetPollCreationMessageV3(),
		msg.GetPollCreationMessageV5(),
		msg.GetPollCreationMessageV6(),
	} {
		if p != nil {
			return p
		}
	}
	return nil
}

// isIgnorable reports whether an unmatched message is encryption plumbing
// that must never reach the app (WhatsApp re-sends it constantly). Protocol
// chatter never reaches this check: fillContent already classifies it as a
// system line.
func isIgnorable(msg *waE2E.Message) bool {
	return msg.GetSenderKeyDistributionMessage() != nil
}

// setCDN records the credentials a download needs. They live on the message
// record so a restart can still fetch the file: the event that carried them
// is long gone by the time someone taps the image again.
func setCDN(m *types.Media, directPath string, key, fileSHA, encSHA []byte) {
	m.DirectPath = directPath
	m.MediaKey = key
	m.FileSHA256 = fileSHA
	m.FileEncSHA256 = encSHA
}

// seconds converts protobuf durations (which are plain uint32) into the type
// the rest of the library speaks.
func seconds(s uint32) time.Duration { return time.Duration(s) * time.Second }

// protocolLabel renders a protocol message type as a short human sentence.
func protocolLabel(t waE2E.ProtocolMessage_Type) string {
	name, ok := waE2E.ProtocolMessage_Type_name[int32(t)]
	if !ok {
		return "system message"
	}
	name = strings.TrimPrefix(name, "MESSAGE_")
	return strings.ToLower(strings.ReplaceAll(name, "_", " "))
}

// SetRawJSON stores the message record as JSON. Marshalling a types.Message
// cannot fail (no channels, funcs, or cycles), so a failure is swallowed
// rather than turned into a half-filled message.
func SetRawJSON(m *types.Message) {
	if b, err := json.Marshal(m); err == nil {
		m.RawJSON = b
	}
}
