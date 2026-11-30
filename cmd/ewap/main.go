package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ahmedsat/ewap"
	"github.com/ahmedsat/ewap/internal/daemon"
)

const defaultAddr = "127.0.0.1:2817"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "daemon":
		err = runDaemon(args)
	case "send":
		err = runSend(args)
	case "status":
		err = runStatus(args)
	case "logout":
		err = runLogout(args)
	case "stop":
		err = runStop(args)
	case "help", "-h", "--help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  ewap daemon --db <path> [--addr 127.0.0.1:2817]
  ewap send text --to <phone-or-jid> --text <message> [--addr 127.0.0.1:2817]
  ewap status [--addr 127.0.0.1:2817]
  ewap logout [--addr 127.0.0.1:2817]
  ewap stop [--addr 127.0.0.1:2817]`)
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	db := fs.String("db", "ewap.db", "SQLite database path")
	addr := fs.String("addr", defaultAddr, "HTTP listen address")
	if err := fs.Parse(args); err != nil {
		return err
	}

	app, err := ewap.New(ewap.Config{DBPath: *db, QROut: os.Stdout})
	if err != nil {
		return err
	}
	defer app.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := app.Connect(ctx); err != nil {
		return err
	}

	stopCh := make(chan struct{}, 1)
	srv := daemon.New(daemon.Config{
		Addr: *addr,
		App:  app,
		Stop: func() {
			select {
			case stopCh <- struct{}{}:
			default:
			}
		},
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	fmt.Fprintf(os.Stderr, "ewap daemon listening on http://%s\n", *addr)

	select {
	case sig := <-sigCh:
		fmt.Fprintf(os.Stderr, "received %s, shutting down\n", sig)
	case <-stopCh:
		fmt.Fprintln(os.Stderr, "stop requested, shutting down")
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)
	cancel()
	_ = app.Close()
	return nil
}

func runSend(args []string) error {
	if len(args) < 1 || args[0] != "text" {
		return fmt.Errorf("usage: ewap send text --to <phone-or-jid> --text <message> [--addr %s]", defaultAddr)
	}
	fs := flag.NewFlagSet("send text", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "recipient phone number or JID")
	text := fs.String("text", "", "message text")
	addr := fs.String("addr", defaultAddr, "daemon address")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	body := map[string]string{"to": *to, "text": *text}
	var resp struct {
		MessageID string    `json:"message_id"`
		Timestamp time.Time `json:"timestamp"`
		Error     string    `json:"error"`
		Code      string    `json:"code"`
	}
	if err := doJSON(context.Background(), *addr, http.MethodPost, "/send/text", body, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("%s (%s)", resp.Error, resp.Code)
	}
	fmt.Printf("sent message_id=%s timestamp=%s\n", resp.MessageID, resp.Timestamp.Format(time.RFC3339))
	return nil
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", defaultAddr, "daemon address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var resp struct {
		LoggedIn        bool      `json:"logged_in"`
		Connected       bool      `json:"connected"`
		Device          string    `json:"device"`
		Restricted      bool      `json:"restricted"`
		RestrictionEnds time.Time `json:"restriction_ends"`
		Error           string    `json:"error"`
		Code            string    `json:"code"`
	}
	if err := doJSON(context.Background(), *addr, http.MethodGet, "/status", nil, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("%s (%s)", resp.Error, resp.Code)
	}
	fmt.Printf("logged_in=%t connected=%t device=%s restricted=%t", resp.LoggedIn, resp.Connected, resp.Device, resp.Restricted)
	if !resp.RestrictionEnds.IsZero() {
		fmt.Printf(" restriction_ends=%s", resp.RestrictionEnds.Format(time.RFC3339))
	}
	fmt.Println()
	return nil
}

func runLogout(args []string) error {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", defaultAddr, "daemon address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := doJSON(context.Background(), *addr, http.MethodPost, "/logout", nil, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("%s (%s)", resp.Error, resp.Code)
	}
	fmt.Println("logged out")
	return nil
}

func runStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", defaultAddr, "daemon address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := doJSON(context.Background(), *addr, http.MethodPost, "/stop", nil, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("%s (%s)", resp.Error, resp.Code)
	}
	fmt.Println("stop requested")
	return nil
}

func doJSON(ctx context.Context, addr, method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	url := "http://" + strings.TrimRight(addr, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	res, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("empty response from daemon (%s)", res.Status)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("invalid daemon response (%s): %w", res.Status, err)
	}
	if res.StatusCode >= 400 {
		// try to surface structured error if present
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error != "" {
			return fmt.Errorf("%s (%s)", e.Error, e.Code)
		}
		return fmt.Errorf("daemon returned %s: %s", res.Status, strings.TrimSpace(string(data)))
	}
	return nil
}
