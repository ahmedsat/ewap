package ewap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

type classifiedMessage struct {
	Type         MessageType
	Text         string
	Downloadable whatsmeow.DownloadableMessage
	MimeType     string
	Filename     string
	Size         int64
}

type mimetypeGetter interface{ GetMimetype() string }
type fileLengthGetter interface{ GetFileLength() uint64 }
type fileNameGetter interface{ GetFileName() string }
type captionGetter interface{ GetCaption() string }

func classifyMessage(msg *waE2E.Message) classifiedMessage {
	if msg == nil {
		return classifiedMessage{Type: MessageTypeFailed, Text: "message content is empty"}
	}
	if protoMsg := msg.GetProtocolMessage(); protoMsg != nil {
		if protoMsg.GetType() == waE2E.ProtocolMessage_REVOKE {
			return classifiedMessage{Type: MessageTypeDeleted}
		}
		return classifiedMessage{Type: MessageTypeUnsupported}
	}
	if text := msg.GetConversation(); text != "" {
		return classifiedMessage{Type: MessageTypeText, Text: text}
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		return classifiedMessage{Type: MessageTypeText, Text: ext.GetText()}
	}
	if image := msg.GetImageMessage(); image != nil {
		return mediaClassification(MessageTypeImage, image)
	}
	if video := msg.GetVideoMessage(); video != nil {
		return mediaClassification(MessageTypeVideo, video)
	}
	if ptv := msg.GetPtvMessage(); ptv != nil {
		return mediaClassification(MessageTypeVideo, ptv)
	}
	if instantVideo := msg.GetInstantVideoMessage(); instantVideo != nil {
		return mediaClassification(MessageTypeVideo, instantVideo)
	}
	if audio := msg.GetAudioMessage(); audio != nil {
		return mediaClassification(MessageTypeAudio, audio)
	}
	if document := msg.GetDocumentMessage(); document != nil {
		return mediaClassification(MessageTypeDocument, document)
	}
	if sticker := msg.GetStickerMessage(); sticker != nil {
		return mediaClassification(MessageTypeSticker, sticker)
	}
	if contact := msg.GetContactMessage(); contact != nil {
		return classifiedMessage{Type: MessageTypeContact, Text: contact.GetDisplayName()}
	}
	if contacts := msg.GetContactsArrayMessage(); contacts != nil {
		names := make([]string, 0, len(contacts.GetContacts()))
		for _, contact := range contacts.GetContacts() {
			if name := contact.GetDisplayName(); name != "" {
				names = append(names, name)
			}
		}
		return classifiedMessage{Type: MessageTypeContact, Text: strings.Join(names, ", ")}
	}
	if location := msg.GetLocationMessage(); location != nil {
		return classifiedMessage{Type: MessageTypeLocation, Text: strings.TrimSpace(location.GetName() + " " + location.GetAddress())}
	}
	if liveLocation := msg.GetLiveLocationMessage(); liveLocation != nil {
		return classifiedMessage{Type: MessageTypeLocation, Text: liveLocation.GetCaption()}
	}
	if msg.GetPollCreationMessage() != nil || msg.GetPollCreationMessageV2() != nil ||
		msg.GetPollCreationMessageV3() != nil || msg.GetPollCreationMessageV4() != nil ||
		msg.GetPollCreationMessageV5() != nil || msg.GetPollCreationMessageV6() != nil ||
		msg.GetPollUpdateMessage() != nil || msg.GetPollAddOptionMessage() != nil {
		return classifiedMessage{Type: MessageTypePoll}
	}
	if reaction := msg.GetReactionMessage(); reaction != nil {
		return classifiedMessage{Type: MessageTypeReaction, Text: reaction.GetText()}
	}
	return classifiedMessage{Type: MessageTypeUnknown}
}

func mediaClassification(typ MessageType, downloadable whatsmeow.DownloadableMessage) classifiedMessage {
	var text, filename, mimeType string
	var size int64
	if getter, ok := downloadable.(captionGetter); ok {
		text = getter.GetCaption()
	}
	if getter, ok := downloadable.(fileNameGetter); ok {
		filename = getter.GetFileName()
	}
	if getter, ok := downloadable.(mimetypeGetter); ok {
		mimeType = getter.GetMimetype()
	}
	if getter, ok := downloadable.(fileLengthGetter); ok {
		size = int64(getter.GetFileLength())
	}
	return classifiedMessage{
		Type:         typ,
		Text:         text,
		Downloadable: downloadable,
		MimeType:     mimeType,
		Filename:     filename,
		Size:         size,
	}
}

func internalMediaFrom(downloadable whatsmeow.DownloadableMessage) internalMedia {
	if downloadable == nil {
		return internalMedia{}
	}
	return internalMedia{
		MediaKey:   append([]byte(nil), downloadable.GetMediaKey()...),
		EncSHA256:  append([]byte(nil), downloadable.GetFileEncSHA256()...),
		SHA256:     append([]byte(nil), downloadable.GetFileSHA256()...),
		MediaType:  string(whatsmeow.GetMediaType(downloadable)),
		DirectPath: downloadable.GetDirectPath(),
	}
}

func deleteTargetID(msg *waE2E.Message) string {
	if msg == nil || msg.GetProtocolMessage() == nil {
		return ""
	}
	return msg.GetProtocolMessage().GetKey().GetID()
}

func downloadMedia(
	ctx context.Context,
	client *whatsmeow.Client,
	store *ewapStore,
	msg StoredMessage,
	internal internalMedia,
	downloadable whatsmeow.DownloadableMessage,
) (bool, error) {
	if downloadable == nil {
		return false, nil
	}
	if err := store.updateMedia(ctx, msg.ID, msg.Version, MediaInfo{
		Status:   MediaStatusPending,
		MimeType: msg.Media.MimeType,
		Filename: msg.Media.Filename,
		Size:     msg.Media.Size,
	}, &internal); err != nil {
		return false, err
	}
	data, err := client.Download(ctx, downloadable)
	if err != nil {
		mediaErr := MediaInfo{
			Status:   MediaStatusFailed,
			MimeType: msg.Media.MimeType,
			Filename: msg.Media.Filename,
			Size:     msg.Media.Size,
			Error:    err.Error(),
		}
		if updateErr := store.updateMedia(ctx, msg.ID, msg.Version, mediaErr, nil); updateErr != nil {
			return false, updateErr
		}
		retryable := errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) ||
			errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410)
		return retryable, nil
	}
	return false, persistMediaBytes(ctx, store, msg, internal, mediaInfoForBytes(data, msg.Media), data)
}

func persistMediaBytes(ctx context.Context, store *ewapStore, msg StoredMessage, internal internalMedia, media MediaInfo, data []byte) error {
	name := fmt.Sprintf("%s-%d-%s%s", safeFilePart(msg.ID), msg.Version, safeFilePart(string(msg.Type)), extensionForMedia(media))
	path := filepath.Join(store.mediaDir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		media.Status = MediaStatusFailed
		media.Error = fmt.Sprintf("save media: %v", err)
		return store.updateMedia(ctx, msg.ID, msg.Version, media, nil)
	}
	sum := sha256.Sum256(data)
	media.Path = path
	media.SHA256 = hex.EncodeToString(sum[:])
	media.Size = int64(len(data))
	media.Status = MediaStatusStored
	media.Error = ""
	return store.updateMedia(ctx, msg.ID, msg.Version, media, &internal)
}

func mediaInfoForBytes(data []byte, fallback *MediaInfo) MediaInfo {
	if fallback != nil {
		return MediaInfo{MimeType: fallback.MimeType, Filename: fallback.Filename, Size: int64(len(data))}
	}
	return MediaInfo{Size: int64(len(data))}
}

var commonMIMEExtensions = map[string]string{
	"image/jpeg":         ".jpg",
	"image/jpg":          ".jpg",
	"image/png":          ".png",
	"image/gif":          ".gif",
	"image/webp":         ".webp",
	"image/heic":         ".heic",
	"image/heif":         ".heif",
	"video/mp4":          ".mp4",
	"video/3gpp":         ".3gp",
	"video/webm":         ".webm",
	"video/quicktime":    ".mov",
	"audio/mpeg":         ".mp3",
	"audio/mp3":          ".mp3",
	"audio/mp4":          ".m4a",
	"audio/ogg":          ".ogg",
	"audio/opus":         ".ogg",
	"audio/wav":          ".wav",
	"audio/x-wav":        ".wav",
	"audio/aac":          ".aac",
	"application/pdf":    ".pdf",
	"application/zip":    ".zip",
	"application/gzip":   ".gz",
	"text/plain":         ".txt",
	"text/csv":           ".csv",
	"application/msword": ".doc",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": ".docx",
	"application/vnd.ms-excel": ".xls",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.ms-powerpoint":                                             ".ppt",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
}

var preferredExtensions = []string{
	".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic", ".heif",
	".mp4", ".3gp", ".webm", ".mov",
	".mp3", ".m4a", ".ogg", ".wav", ".aac",
	".pdf", ".zip", ".gz", ".txt", ".csv",
	".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx",
}

func extensionForMedia(media MediaInfo) string {
	if ext := extensionForMIME(media.MimeType); ext != "" {
		return ext
	}
	return safeFilenameExtension(media.Filename)
}

func extensionForMIME(mimeType string) string {
	mt := normalizeMIME(mimeType)
	if mt == "" {
		return ""
	}
	if ext, ok := commonMIMEExtensions[mt]; ok {
		return ext
	}
	exts, err := mime.ExtensionsByType(mt)
	if err != nil || len(exts) == 0 {
		return ""
	}
	for _, preferred := range preferredExtensions {
		for _, ext := range exts {
			if strings.EqualFold(ext, preferred) {
				return preferred
			}
		}
	}
	return exts[0]
}

func normalizeMIME(mimeType string) string {
	mt := strings.TrimSpace(mimeType)
	if mt == "" {
		return ""
	}
	if parsed, _, err := mime.ParseMediaType(mt); err == nil {
		mt = parsed
	}
	return strings.ToLower(mt)
}

func safeFilenameExtension(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if len(ext) < 2 || len(ext) > 10 {
		return ""
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return ""
		}
	}
	return ext
}

func safeFilePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" {
		return "media"
	}
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}
