package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmedsat/ewap"
)

// App is the subset of ewap.App used by the daemon HTTP handlers.
type App interface {
	Status() ewap.Status
	SendText(ctx context.Context, req ewap.SendTextRequest) (ewap.SendResult, error)
	Logout(ctx context.Context) error
	GetMessage(ctx context.Context, id string) (ewap.StoredMessage, error)
	ListMessages(ctx context.Context, query ewap.MessageQuery) ([]ewap.StoredMessage, error)
	MessageVersions(ctx context.Context, id string) ([]ewap.StoredMessage, error)
}

type Server struct {
	addr   string
	app    App
	stop   func()
	server *http.Server
	mu     sync.Mutex
}

type Config struct {
	Addr string
	App  App
	Stop func() // called to initiate daemon shutdown; server also shuts down HTTP
}

func New(cfg Config) *Server {
	s := &Server{addr: cfg.Addr, app: cfg.App, stop: cfg.Stop}
	mux := http.NewServeMux()
	mux.HandleFunc("/status", s.handleStatus)
	mux.HandleFunc("/send/text", s.handleSendText)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/stop", s.handleStop)
	mux.HandleFunc("/messages", s.handleMessages)
	mux.HandleFunc("/message", s.handleMessage)
	mux.HandleFunc("/message/versions", s.handleMessageVersions)
	s.server = &http.Server{
		Addr:              cfg.Addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s
}

func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	return s.server.Serve(ln)
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.server
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.app.Status())
}

type sendTextRequest struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

type sendTextResponse struct {
	MessageID string    `json:"message_id"`
	Timestamp time.Time `json:"timestamp"`
}

func (s *Server) handleSendText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	var req sendTextRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	req.To = strings.TrimSpace(req.To)
	req.Text = strings.TrimSpace(req.Text)
	if req.To == "" || req.Text == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "to and text are required")
		return
	}

	res, err := s.app.SendText(r.Context(), ewap.SendTextRequest{To: req.To, Text: req.Text})
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sendTextResponse{MessageID: res.MessageID, Timestamp: res.Timestamp})
}

type okResponse struct {
	OK bool `json:"ok"`
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	if err := s.app.Logout(r.Context()); err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
	go func() {
		if s.stop != nil {
			s.stop()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	}()
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	q := r.URL.Query()
	query := ewap.MessageQuery{
		Chat:      q.Get("chat"),
		From:      q.Get("from"),
		Type:      ewap.MessageType(q.Get("type")),
		Status:    ewap.MessageStatus(q.Get("status")),
		Direction: ewap.Direction(q.Get("direction")),
		Ascending: q.Get("asc") == "1" || strings.EqualFold(q.Get("asc"), "true"),
	}
	if raw := q.Get("since"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid since timestamp")
			return
		}
		query.Since = t
	}
	if raw := q.Get("until"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid until timestamp")
			return
		}
		query.Until = t
	}
	if raw := q.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid limit")
			return
		}
		query.Limit = limit
	}
	if raw := q.Get("offset"); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid offset")
			return
		}
		query.Offset = offset
	}
	msgs, err := s.app.ListMessages(r.Context(), query)
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msgs)
}

func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "id is required")
		return
	}
	msg, err := s.app.GetMessage(r.Context(), id)
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleMessageVersions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "id is required")
		return
	}
	msgs, err := s.app.MessageVersions(r.Context(), id)
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msgs)
}

type errorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func writeAppError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ewap.ErrNotLoggedIn):
		writeError(w, http.StatusConflict, "not_logged_in", "daemon is not logged in; complete QR login in daemon terminal")
	case errors.Is(err, ewap.ErrInvalidRecipient), errors.Is(err, ewap.ErrInvalidMessage):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ewap.ErrAlreadyClosed), errors.Is(err, ewap.ErrNotConnected):
		writeError(w, http.StatusConflict, "unavailable", err.Error())
	case errors.Is(err, ewap.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ewap.ErrInvalidQuery):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorResponse{Error: msg, Code: code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
