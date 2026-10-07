package ewap

import (
	"log/slog"

	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/ahmedsat/ewap/internal/whatslog"
)

// NewWaLogger adapts a slog.Logger to the logger interface whatsmeow expects,
// so one logger and one level config drive both the library and the upstream
// transport. Hand its result to the client wherever the way to wire loggers in
// gets implemented (e.g. the ClientOption in Config).
func NewWaLogger(l *slog.Logger) waLog.Logger {
	return whatslog.New(l)
}
