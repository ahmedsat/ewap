package ewap

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow"

	waE2E "go.mau.fi/whatsmeow/proto/waE2E"

	"github.com/ahmedsat/ewap/types"
)

// This file is the outgoing half of the media pipeline: reading a
// MediaSource, uploading it, and building the content payload that carries
// the CDN credentials. The incoming half (downloads, cache) is download.go.

// SendMedia uploads one attachment and sends it as a single message. It is
// Send for the case where there is nothing to say alongside the file.
func (c *Client) SendMedia(ctx context.Context, chat types.JID, src *types.MediaSource, opts ...types.SendOption) (types.MessageID, error) {
	return c.Send(ctx, chat, types.OutgoingMessage{Attachments: []*types.MediaSource{src}}, opts...)
}

// uploaded is a source that has been read, sized and pushed to the CDN: the
// content payload is assembled straight from it.
type uploaded struct {
	Kind      string
	MimeType  string
	Filename  string
	Thumbnail []byte
	Data      []byte
	Resp      whatsmeow.UploadResponse
}

// prepareUpload reads a source, enforces Config.MaxUploadSize, uploads the
// bytes and reports progress twice (0 and total): whatsmeow uploads in one
// call, so a single start and a single completion is the most honest
// progress the library can promise.
func (c *Client) prepareUpload(ctx context.Context, src *types.MediaSource) (*uploaded, error) {
	if src == nil {
		return nil, fmt.Errorf("ewap: nil attachment: %w", ErrMediaUpload)
	}
	data, err := readSource(src)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > c.cfg.MaxUploadSize {
		return nil, fmt.Errorf("ewap: %d bytes: %w", len(data), ErrMediaTooLarge)
	}

	kind, mimeType := classify(src, data)
	up := &uploaded{
		Kind:      kind,
		MimeType:  mimeType,
		Filename:  src.Filename,
		Thumbnail: src.Thumbnail,
		Data:      data,
	}

	tr := c.transport()
	if tr == nil {
		return nil, ErrNotConnected
	}
	c.emit(MediaProgress{Direction: "upload", Kind: kind, Transfer: 0, Total: int64(len(data))})
	resp, err := tr.Upload(ctx, data, kind)
	if err != nil {
		return nil, fmt.Errorf("ewap: upload: %w", err)
	}
	up.Resp = resp
	c.emit(MediaProgress{Direction: "upload", Kind: kind, Transfer: int64(len(data)), Total: int64(len(data))})
	return up, nil
}

// readSource prefers a buffer over a reader and fails loudly on a source that
// carries neither: silently uploading an empty file would be worse than an
// error.
func readSource(src *types.MediaSource) ([]byte, error) {
	if src.Data != nil {
		return src.Data, nil
	}
	if src.Reader != nil {
		data, err := io.ReadAll(src.Reader)
		if err != nil {
			return nil, fmt.Errorf("ewap: read attachment: %w", ErrMediaUpload)
		}
		return data, nil
	}
	return nil, fmt.Errorf("ewap: attachment has no bytes: %w", ErrMediaUpload)
}

// classify decides the WhatsApp kind and the mime type WhatsApp will be told.
// The kind comes from the mime type; a source that states neither gets the
// document treatment, which is the only safe guess.
func classify(src *types.MediaSource, data []byte) (kind, mimeType string) {
	mimeType = src.MimeType
	if mimeType == "" {
		mimeType = mime.TypeByExtension(strings.ToLower(filepath.Ext(src.Filename)))
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	kind = kindForMime(mimeType)
	if mimeType == "" {
		mimeType = defaultMime(kind)
	}
	return kind, mimeType
}

// kindForMime maps a mime type onto the media kinds WhatsApp understands;
// anything else travels as a document.
func kindForMime(mimeType string) string {
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "video/"):
		return "video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio"
	default:
		return "document"
	}
}

// defaultMime is what the receiving phone is told when the source was silent.
// Guessing the platform's usual type per kind beats no type at all, because
// WhatsApp renders by mime type.
func defaultMime(kind string) string {
	switch kind {
	case "image":
		return "image/jpeg"
	case "video":
		return "video/mp4"
	case "audio":
		return "audio/ogg"
	default:
		return "application/octet-stream"
	}
}

// mediaMessage wraps the uploaded credentials as the content payload the
// receiving phone decrypts with. Every field here is part of the contract
// that makes the download possible later — drop one and the file is junk.
func (u *uploaded) mediaMessage(caption string, ci *waE2E.ContextInfo) *waE2E.Message {
	length := proto.Uint64(u.Resp.FileLength)
	if u.Resp.FileLength == 0 {
		length = proto.Uint64(uint64(len(u.Data)))
	}
	switch u.Kind {
	case "image":
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			URL:           proto.String(u.Resp.URL),
			DirectPath:    proto.String(u.Resp.DirectPath),
			MediaKey:      u.Resp.MediaKey,
			FileSHA256:    u.Resp.FileSHA256,
			FileEncSHA256: u.Resp.FileEncSHA256,
			FileLength:    length,
			Mimetype:      proto.String(u.MimeType),
			Caption:       nonEmpty(caption),
			JPEGThumbnail: u.Thumbnail,
			ContextInfo:   ci,
		}}
	case "video":
		return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			URL:           proto.String(u.Resp.URL),
			DirectPath:    proto.String(u.Resp.DirectPath),
			MediaKey:      u.Resp.MediaKey,
			FileSHA256:    u.Resp.FileSHA256,
			FileEncSHA256: u.Resp.FileEncSHA256,
			FileLength:    length,
			Mimetype:      proto.String(u.MimeType),
			Caption:       nonEmpty(caption),
			JPEGThumbnail: u.Thumbnail,
			ContextInfo:   ci,
		}}
	case "audio":
		return &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			URL:           proto.String(u.Resp.URL),
			DirectPath:    proto.String(u.Resp.DirectPath),
			MediaKey:      u.Resp.MediaKey,
			FileSHA256:    u.Resp.FileSHA256,
			FileEncSHA256: u.Resp.FileEncSHA256,
			FileLength:    length,
			Mimetype:      proto.String(u.MimeType),
			ContextInfo:   ci,
		}}
	default:
		name := u.Filename
		if name == "" {
			name = "attachment"
		}
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL:           proto.String(u.Resp.URL),
			DirectPath:    proto.String(u.Resp.DirectPath),
			MediaKey:      u.Resp.MediaKey,
			FileSHA256:    u.Resp.FileSHA256,
			FileEncSHA256: u.Resp.FileEncSHA256,
			FileLength:    length,
			Mimetype:      proto.String(u.MimeType),
			FileName:      proto.String(name),
			Title:         proto.String(name),
			Caption:       nonEmpty(caption),
			JPEGThumbnail: u.Thumbnail,
			ContextInfo:   ci,
		}}
	}
}

// mediaRecord is the half of an upload that belongs on the stored message, so
// a later Download finds the credentials without re-reading the wire.
func (u *uploaded) mediaRecord(caption string) *types.Media {
	return &types.Media{
		Kind:          u.Kind,
		MimeType:      u.MimeType,
		Size:          int64(len(u.Data)),
		Filename:      u.Filename,
		Caption:       caption,
		Thumbnail:     u.Thumbnail,
		DirectPath:    u.Resp.DirectPath,
		MediaKey:      u.Resp.MediaKey,
		FileSHA256:    u.Resp.FileSHA256,
		FileEncSHA256: u.Resp.FileEncSHA256,
	}
}

// kindToType turns a media kind into the message type the app renders.
func kindToType(kind string) types.MessageType {
	switch kind {
	case "image":
		return types.MessageImage
	case "video":
		return types.MessageVideo
	case "audio":
		return types.MessageAudio
	case "sticker":
		return types.MessageSticker
	default:
		return types.MessageDocument
	}
}

// nonEmpty keeps protobuf fields unset when there is nothing to say, which is
// what the wire format uses for "absent".
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
