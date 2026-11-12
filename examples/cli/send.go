package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ahmedsat/ewap/types"
)

func cmdSend(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("send", "ewap [--db PATH] [--account REF] send --chat JID --text T")
	chatFlag := fs.String("chat", "", "chat JID (required)")
	text := fs.String("text", "", "message text (required)")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "send takes no positional arguments")
	}
	chat, err := parseChatJID(*chatFlag)
	if err != nil {
		return fail(2, "%v", err)
	}
	if *text == "" {
		return fail(2, "--text is required")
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

	id, err := acc.SendText(ctx, chat, *text)
	if err != nil {
		return fmt.Errorf("send: %w", err)
	}
	fmt.Fprintf(os.Stderr, "sent (id %s)\n", id)
	return nil
}

func cmdReply(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("reply", "ewap [--db PATH] [--account REF] reply --chat JID --id ID --text T")
	chatFlag := fs.String("chat", "", "chat JID (required)")
	idFlag := fs.String("id", "", "message ID to reply to (required)")
	text := fs.String("text", "", "message text (required)")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "reply takes no positional arguments")
	}
	chat, err := parseChatJID(*chatFlag)
	if err != nil {
		return fail(2, "%v", err)
	}
	if *idFlag == "" {
		return fail(2, "--id is required")
	}
	if *text == "" {
		return fail(2, "--text is required")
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

	id, err := acc.Reply(ctx, chat, types.MessageID(*idFlag), *text)
	if err != nil {
		return fmt.Errorf("reply: %w", err)
	}
	fmt.Fprintf(os.Stderr, "sent (id %s)\n", id)
	return nil
}

func cmdSendFile(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("send-file", "ewap [--db PATH] [--account REF] send-file --chat JID --file PATH [--caption T]")
	chatFlag := fs.String("chat", "", "chat JID (required)")
	file := fs.String("file", "", "path of the file to send (required)")
	caption := fs.String("caption", "", "caption for image and video messages")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "send-file takes no positional arguments")
	}
	chat, err := parseChatJID(*chatFlag)
	if err != nil {
		return fail(2, "%v", err)
	}
	if *file == "" {
		return fail(2, "--file is required")
	}
	src, err := types.File(*file)
	if err != nil {
		return fmt.Errorf("read %s: %w", *file, err)
	}
	// types.File does not sniff the MIME type; do it here.
	if src.MimeType == "" {
		if mt := mimeTypeForPath(*file); mt != "" {
			src.MimeType = mt
		}
	}
	src.Caption = *caption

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

	id, err := acc.SendMedia(ctx, chat, src)
	if err != nil {
		return fmt.Errorf("send-file: %w", err)
	}
	fmt.Fprintf(os.Stderr, "sent (id %s)\n", id)
	return nil
}

// mimeTypeForPath guesses a MIME type from the extension, falling back to
// content sniffing for common media types.
func mimeTypeForPath(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".mp4":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".m4a":
		return "audio/mp4"
	case ".pdf":
		return "application/pdf"
	case ".txt":
		return "text/plain"
	case ".zip":
		return "application/zip"
	}
	// Fall back to sniffing the first 512 bytes.
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	return http.DetectContentType(buf[:n])
}
