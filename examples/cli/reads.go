package main

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/ahmedsat/ewap"
	"github.com/ahmedsat/ewap/types"
)

func cmdChats(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("chats", "ewap [--db PATH] [--account REF] chats [--unread] [--limit N]")
	unread := fs.Bool("unread", false, "only chats with unread messages")
	limit := fs.Int("limit", 50, "maximum number of chats to print")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "chats takes no positional arguments")
	}

	app, err := openApp(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()
	acc, err := resolveAccount(ctx, app, ref)
	if err != nil {
		return err
	}

	chats, err := acc.Chats(ctx, types.ListOptions{Limit: *limit, UnreadOnly: *unread})
	if err != nil {
		return err
	}
	if len(chats) == 0 {
		fmt.Println("no chats stored; pair and sync with `ewap listen`")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "JID\tTYPE\tNAME\tUNREAD\tPINNED\tLAST")
	for _, c := range chats {
		name := c.Name
		if name == "" {
			name = acc.ResolveName(ctx, c.JID)
		}
		if name == c.JID.String() {
			name = "-" // no better name known; don't echo the raw JID
		}
		last := "-"
		if c.LastMessage != nil {
			last = formatMessageTime(c.LastMessage.Timestamp)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%t\t%s\n", c.JID, c.Type, name, c.Unread, c.Pinned, last)
	}
	return w.Flush()
}

func cmdMessages(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("messages", "ewap [--db PATH] [--account REF] messages --chat JID [--limit N] [--before ID]")
	chatFlag := fs.String("chat", "", "chat JID (required)")
	limit := fs.Int("limit", 30, "number of messages to print (newest last)")
	before := fs.String("before", "", "only messages older than this message ID")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "messages takes no positional arguments")
	}
	chat, err := parseChatJID(*chatFlag)
	if err != nil {
		return fail(2, "%v", err)
	}

	app, err := openApp(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()
	acc, err := resolveAccount(ctx, app, ref)
	if err != nil {
		return err
	}

	page := types.Page{Limit: *limit}
	if *before != "" {
		id := types.MessageID(*before)
		page.Before = &id
	}
	msgs, err := acc.Messages(ctx, chat, page)
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		fmt.Println("no messages stored for this chat; sync with `ewap listen`")
		return nil
	}
	// Messages are stored newest first; print oldest to newest.
	for i := len(msgs) - 1; i >= 0; i-- {
		fmt.Println(formatMessageLine(ctx, acc, msgs[i]))
	}
	return nil
}

// formatMessageLine renders one message as a single line.
func formatMessageLine(ctx context.Context, acc *ewap.Account, m types.Message) string {
	who := "me"
	if !m.Outgoing {
		who = acc.ResolveName(ctx, m.Sender)
	}
	body := m.Body
	switch m.Type {
	case types.MessageImage, types.MessageVideo, types.MessageAudio,
		types.MessageDocument, types.MessageSticker:
		kind := m.Type.String()
		if m.Media != nil && m.Media.Filename != "" {
			kind += " " + m.Media.Filename
		}
		if body != "" {
			body = "[" + kind + "] " + body
		} else {
			body = "[" + kind + "]"
		}
	case types.MessageLocation:
		if m.Location != nil {
			body = fmt.Sprintf("[location] %.5f,%.5f", m.Location.Lat, m.Location.Lon)
		} else {
			body = "[location]"
		}
	}
	edited := ""
	if m.Edited {
		edited = " (edited)"
	}
	return fmt.Sprintf("[%s] %s: %s%s", formatMessageTime(m.Timestamp), who, body, edited)
}

func cmdRead(ctx context.Context, dbPath string, ref string, args []string) error {
	fs := cmdFlagSet("read", "ewap [--db PATH] [--account REF] read --chat JID [--last]")
	chatFlag := fs.String("chat", "", "chat JID (required)")
	last := fs.Bool("last", false, "mark only the newest message as read")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "read takes no positional arguments")
	}
	chat, err := parseChatJID(*chatFlag)
	if err != nil {
		return fail(2, "%v", err)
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

	if !*last {
		if err := acc.MarkChatRead(ctx, chat); err != nil {
			return fmt.Errorf("mark read: %w", err)
		}
		fmt.Fprintf(os.Stderr, "chat marked read\n")
		return nil
	}
	msgs, err := acc.Messages(ctx, chat, types.Page{Limit: 1})
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		return fmt.Errorf("no messages stored for %s", chat)
	}
	if err := acc.MarkRead(ctx, chat, msgs[0].ID); err != nil {
		return fmt.Errorf("mark read: %w", err)
	}
	fmt.Fprintf(os.Stderr, "marked message %s as read\n", msgs[0].ID)
	return nil
}
