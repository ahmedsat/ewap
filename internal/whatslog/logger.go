// Package whatslog adapts a *slog.Logger to whatsmeow's waLog.Logger, so the
// library and the engine write to the same destination with the same levels.
package whatslog

import (
	"context"
	"fmt"
	"log/slog"

	waLog "go.mau.fi/whatsmeow/util/log"
)

// Logger is a waLog.Logger backed by slog.
type Logger struct {
	l *slog.Logger
}

// New wraps l. A nil logger falls back to slog.Default().
func New(l *slog.Logger) waLog.Logger {
	if l == nil {
		l = slog.Default()
	}
	return &Logger{l: l}
}

func (l *Logger) log(level slog.Level, msg string, args ...any) {
	ctx := context.Background()
	if !l.l.Enabled(ctx, level) {
		return
	}
	l.l.Log(ctx, level, fmt.Sprintf(msg, args...))
}

func (l *Logger) Errorf(msg string, args ...any) { l.log(slog.LevelError, msg, args...) }
func (l *Logger) Warnf(msg string, args ...any)  { l.log(slog.LevelWarn, msg, args...) }
func (l *Logger) Infof(msg string, args ...any)  { l.log(slog.LevelInfo, msg, args...) }
func (l *Logger) Debugf(msg string, args ...any) { l.log(slog.LevelDebug, msg, args...) }

// Sub returns a logger tagged with the module name.
func (l *Logger) Sub(module string) waLog.Logger {
	return &Logger{l: l.l.With("module", module)}
}
