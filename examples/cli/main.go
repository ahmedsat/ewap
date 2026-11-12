// Command ewap is a thin example consumer of the ewap library. It proves the
// library's UX; it contains no library logic of its own.
//
// Usage:
//
//	ewap [--db PATH] [--account REF] <command> [args]
//
// The database defaults to ./ewap.db or $EWAP_DB. --account may be a phone
// number, a JID, a label, or a 1-based index ("2" or "#2"). When omitted and
// several accounts exist, the CLI prompts.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

const usageText = `ewap - easy WhatsApp CLI (example consumer of the ewap library)

usage: ewap [--db PATH] [--account REF] <command> [args]

global flags:
  --db PATH        database file (default ./ewap.db, or $EWAP_DB)
  --account REF    account reference: phone, JID, label, or 1-based index

commands:
  accounts                  list accounts in the database
  login [--phone NUM]       pair a new account (QR by default, or a phone code)
  logout                    unlink the selected account from WhatsApp
  chats [--unread]          list chats (offline)
  messages --chat JID       list messages, newest last (offline)
  read --chat JID [--last]  mark one message or the whole chat read
  send --chat JID --text T  send a text message
  reply --chat JID --id ID --text T
  send-file --chat JID --file PATH [--caption T]
  listen                    print events as JSON lines until interrupted
  groups <subcommand>       group operations; see 'ewap groups'

notes:
  chats/messages read from the local store and work offline. login, send,
  read, listen and groups sync with WhatsApp and need an authenticated
  session.
`

func main() { os.Exit(run(os.Args[1:])) }

func run(argv []string) int {
	fs := flag.NewFlagSet("ewap", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // we print our own usage
	dbPath := fs.String("db", envOr("EWAP_DB", "ewap.db"), "path to the ewap database file")
	account := fs.String("account", "", "account reference (phone, JID, label, or 1-based index)")
	if err := fs.Parse(argv); err != nil {
		fmt.Fprintf(os.Stderr, "ewap: %v\n\n%s", err, usageText)
		return 2
	}
	args := fs.Args()
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usageText)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	cmd, args := args[0], args[1:]
	switch cmd {
	case "accounts":
		err = cmdAccounts(ctx, *dbPath, args)
	case "login":
		err = cmdLogin(ctx, *dbPath, args)
	case "logout":
		err = cmdLogout(ctx, *dbPath, *account, args)
	case "chats":
		err = cmdChats(ctx, *dbPath, *account, args)
	case "messages":
		err = cmdMessages(ctx, *dbPath, *account, args)
	case "read":
		err = cmdRead(ctx, *dbPath, *account, args)
	case "send":
		err = cmdSend(ctx, *dbPath, *account, args)
	case "reply":
		err = cmdReply(ctx, *dbPath, *account, args)
	case "send-file":
		err = cmdSendFile(ctx, *dbPath, *account, args)
	case "listen":
		err = cmdListen(ctx, *dbPath, *account, args)
	case "groups":
		err = cmdGroups(ctx, *dbPath, *account, args)
	case "help", "--help", "-h":
		fmt.Print(usageText)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "ewap: unknown command %q\n\n%s", cmd, usageText)
		return 2
	}
	if err == nil {
		return 0
	}
	var exitErr *exitError
	if errors.As(err, &exitErr) {
		fmt.Fprintf(os.Stderr, "ewap: %s\n", stripEwapPrefix(exitErr.err))
		return exitErr.code
	}
	fmt.Fprintf(os.Stderr, "ewap: %s\n", stripEwapPrefix(err))
	return 1
}

// stripEwapPrefix avoids a doubled "ewap: " when the library already prefixes
// its errors.
func stripEwapPrefix(err error) string {
	return strings.TrimPrefix(err.Error(), "ewap: ")
}

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func fail(code int, format string, args ...any) *exitError {
	return &exitError{code: code, err: fmt.Errorf(format, args...)}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// newLogger silences chatty library info logs but keeps warnings and errors.
func newLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

// cmdFlagSet returns a FlagSet for a subcommand. On parse error it prints the
// command's usage to stderr.
func cmdFlagSet(name, line string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s\n\nflags:\n", line)
		fs.PrintDefaults()
	}
	return fs
}
