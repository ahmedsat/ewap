package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/ahmedsat/ewap/types"
)

const groupsUsage = `usage: ewap [--db PATH] [--account REF] groups <subcommand> [flags]

subcommands:
  create --subject S --participants JID[,JID...]   create a group
  info   --group JID                               show group metadata and roster
  invite --group JID                               print the invite link
  join   --code CODE                               join a group via an invite link
  leave  --group JID                               leave a group
  subject --group JID --text T                     rename a group
  add|remove|promote|demote --group JID --participants JID[,JID...]
  photo  --group JID --file PNG                    set the group photo
`

func cmdGroups(ctx context.Context, dbPath string, ref string, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, groupsUsage)
		return fail(2, "groups subcommand required")
	}
	sub, args := args[0], args[1:]
	fs := cmdFlagSet("groups "+sub, "ewap [--db PATH] [--account REF] groups "+sub+" [flags]")

	groupFlag := fs.String("group", "", "group JID")
	subject := fs.String("subject", "", "group subject")
	participants := fs.String("participants", "", "comma-separated participant JIDs")
	code := fs.String("code", "", "invite code")
	text := fs.String("text", "", "text value (subject)")
	file := fs.String("file", "", "path of a PNG image")

	switch sub {
	case "create", "info", "invite", "join", "leave", "subject",
		"add", "remove", "promote", "demote", "photo":
		// parse below
	default:
		fmt.Fprint(os.Stderr, groupsUsage)
		return fail(2, "unknown groups subcommand %q", sub)
	}
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "unexpected arguments: %v", fs.Args())
	}

	parseGroup := func() (types.JID, error) {
		if *groupFlag == "" {
			return types.JID{}, errors.New("--group is required")
		}
		gid, err := types.ParseJID(*groupFlag)
		if err != nil {
			return types.JID{}, fmt.Errorf("invalid --group JID %q: %w", *groupFlag, err)
		}
		return gid, nil
	}
	parseParticipants := func() ([]types.JID, error) {
		if *participants == "" {
			return nil, errors.New("--participants is required")
		}
		return splitCSV(*participants)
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

	switch sub {
	case "create":
		if *subject == "" {
			return fail(2, "--subject is required")
		}
		parts, err := parseParticipants()
		if err != nil {
			return fail(2, "%v", err)
		}
		jid, err := acc.CreateGroup(ctx, *subject, parts)
		if err != nil {
			return fmt.Errorf("create group: %w", err)
		}
		fmt.Fprintf(os.Stderr, "created group %s\n", jid)
		return nil

	case "info":
		gid, err := parseGroup()
		if err != nil {
			return fail(2, "%v", err)
		}
		info, err := acc.GroupInfo(ctx, gid)
		if err != nil {
			return fmt.Errorf("group info: %w", err)
		}
		printGroupInfo(os.Stdout, info)
		return nil

	case "invite":
		gid, err := parseGroup()
		if err != nil {
			return fail(2, "%v", err)
		}
		link, err := acc.GroupInviteLink(ctx, gid)
		if err != nil {
			return fmt.Errorf("invite link: %w", err)
		}
		fmt.Println(link)
		return nil

	case "join":
		if *code == "" {
			return fail(2, "--code is required")
		}
		jid, err := acc.JoinGroup(ctx, *code)
		if err != nil {
			return fmt.Errorf("join group: %w", err)
		}
		fmt.Fprintf(os.Stderr, "joined %s\n", jid)
		return nil

	case "leave":
		gid, err := parseGroup()
		if err != nil {
			return fail(2, "%v", err)
		}
		if err := acc.LeaveGroup(ctx, gid); err != nil {
			return fmt.Errorf("leave group: %w", err)
		}
		fmt.Fprintf(os.Stderr, "left %s\n", gid)
		return nil

	case "subject":
		gid, err := parseGroup()
		if err != nil {
			return fail(2, "%v", err)
		}
		if *text == "" {
			return fail(2, "--text is required")
		}
		if err := acc.SetGroupSubject(ctx, gid, *text); err != nil {
			return fmt.Errorf("set subject: %w", err)
		}
		fmt.Fprintf(os.Stderr, "subject updated for %s\n", gid)
		return nil

	case "photo":
		gid, err := parseGroup()
		if err != nil {
			return fail(2, "%v", err)
		}
		if *file == "" {
			return fail(2, "--file is required")
		}
		png, err := os.ReadFile(*file) // #nosec G304 -- path is user-supplied CLI input
		if err != nil {
			return fmt.Errorf("read %s: %w", *file, err)
		}
		if err := acc.SetGroupPhoto(ctx, gid, png); err != nil {
			return fmt.Errorf("set photo: %w", err)
		}
		fmt.Fprintf(os.Stderr, "photo updated for %s\n", gid)
		return nil

	case "add", "remove", "promote", "demote":
		gid, err := parseGroup()
		if err != nil {
			return fail(2, "%v", err)
		}
		parts, err := parseParticipants()
		if err != nil {
			return fail(2, "%v", err)
		}
		var op func(context.Context, types.JID, []types.JID) error
		switch sub {
		case "add":
			op = acc.AddParticipants
		case "remove":
			op = acc.RemoveParticipants
		case "promote":
			op = acc.Promote
		case "demote":
			op = acc.Demote
		}
		if err := op(ctx, gid, parts); err != nil {
			return fmt.Errorf("%s: %w", sub, err)
		}
		fmt.Fprintf(os.Stderr, "%s done for %s\n", sub, gid)
		return nil
	}
	// The switch above restricts sub to the handled set, so reaching here is
	// impossible; guard anyway.
	return fmt.Errorf("unknown groups subcommand %q", sub)
}

func printGroupInfo(out io.Writer, info *types.GroupInfo) {
	fmt.Fprintf(out, "group:   %s\n", info.JID)
	fmt.Fprintf(out, "subject: %s\n", info.Subject)
	fmt.Fprintf(out, "topic:   %s\n", orDash(info.Topic))
	fmt.Fprintf(out, "mode:    announce=%t locked=%t\n", info.Announce, info.Locked)
	fmt.Fprintf(out, "roster (%d):\n", len(info.Participants))
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "JID\tADMIN\tOWNER")
	for _, p := range info.Participants {
		fmt.Fprintf(w, "%s\t%t\t%t\n", p.JID, p.Admin, p.Owner)
	}
	_ = w.Flush()
}
