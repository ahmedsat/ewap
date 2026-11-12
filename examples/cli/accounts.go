package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ahmedsat/ewap"
	"github.com/ahmedsat/ewap/types"
)

// openApp opens the database and selects minimal logging.
func openApp(ctx context.Context, dbPath string) (*ewap.App, error) {
	return ewap.Open(ctx, dbPath, ewap.WithLogger(newLogger()))
}

// resolveRef picks the account reference to use: the flag when set, the only
// account otherwise, or an interactive prompt when several exist.
func resolveRef(ctx context.Context, app *ewap.App, ref string, in io.Reader, out io.Writer) (string, error) {
	if ref != "" {
		return ref, nil
	}
	accts, err := app.Accounts(ctx)
	if err != nil {
		return "", err
	}
	switch len(accts) {
	case 0:
		return "", errors.New("no accounts in the database; run `ewap login` first")
	case 1:
		return accts[0].JID.String(), nil
	}
	fmt.Fprintln(out, "multiple accounts:")
	for i, a := range accts {
		fmt.Fprintf(out, "  %d) %s  %s  %s\n", i+1, a.Phone, orDash(a.Label), a.State)
	}
	fmt.Fprintf(out, "account [1-%d]: ", len(accts))
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(accts) {
		return "", fmt.Errorf("invalid selection %q", strings.TrimSpace(line))
	}
	return accts[n-1].JID.String(), nil
}

// resolveAccount resolves the account handle for the command, honoring the
// global --account flag and the interactive prompt.
func resolveAccount(ctx context.Context, app *ewap.App, ref string) (*ewap.Account, error) {
	chosen, err := resolveRef(ctx, app, ref, os.Stdin, os.Stderr)
	if err != nil {
		return nil, err
	}
	return app.Account(ctx, chosen)
}

// startLive resolves the account, connects it, and returns a stop function.
// Start blocks until the account is authenticated or ctx is cancelled.
func startLive(ctx context.Context, app *ewap.App, ref string) (*ewap.Account, func(), error) {
	acc, err := resolveAccount(ctx, app, ref)
	if err != nil {
		return nil, nil, err
	}
	if err := acc.Start(ctx); err != nil {
		return nil, nil, fmt.Errorf("connect: %w", err)
	}
	return acc, func() { acc.Stop() }, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func orUnknown(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// parseChatJID parses and validates a chat JID flag value.
func parseChatJID(raw string) (types.JID, error) {
	if raw == "" {
		return types.JID{}, errors.New("--chat is required")
	}
	jid, err := types.ParseJID(raw)
	if err != nil {
		return types.JID{}, fmt.Errorf("invalid --chat JID %q: %w", raw, err)
	}
	return jid, nil
}

// splitCSV parses a comma-separated list of JIDs.
func splitCSV(raw string) ([]types.JID, error) {
	var out []types.JID
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		jid, err := types.ParseJID(part)
		if err != nil {
			return nil, fmt.Errorf("invalid JID %q: %w", part, err)
		}
		out = append(out, jid)
	}
	if len(out) == 0 {
		return nil, errors.New("no JIDs given")
	}
	return out, nil
}

func cmdAccounts(ctx context.Context, dbPath string, args []string) error {
	fs := cmdFlagSet("accounts", "ewap [--db PATH] accounts")
	if err := fs.Parse(args); err != nil {
		return fail(2, "%v", err)
	}
	if fs.NArg() != 0 {
		return fail(2, "accounts takes no arguments")
	}
	app, err := openApp(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()

	accts, err := app.Accounts(ctx)
	if err != nil {
		return err
	}
	if len(accts) == 0 {
		fmt.Println("no accounts; run `ewap login` to link one")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "#\tPHONE\tLABEL\tSTATE\tLAST SEEN")
	for i, a := range accts {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n",
			i+1, orUnknown(a.Phone), orDash(a.Label), a.State, formatTime(a.LastSeen))
	}
	return w.Flush()
}

// formatTime renders a timestamp in local time, or "-" for the zero value.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// formatMessageTime renders a message timestamp with seconds.
func formatMessageTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}
