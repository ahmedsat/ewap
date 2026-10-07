// Package whatslog is the small adapter between slog and whatsmeow's waLog
// interface. It exists so no app ever sees waLog's printf-style calls; ewap
// speaks only slog. Internal to the library (import path starts with
// internal/), apps must not import it.
package whatslog

import (
	"context"
	"fmt"

	"log/slog"

	waLog "go.mau.fi/whatsmeow/util/log"
)

// Logger adapts one slog.Logger to waLog.Logger. Sub() fans out to dotted
// module prefixes, mirroring whatsmeow's convention ("client/conn").
type Logger struct {
	log *slog.Logger
	mod string
}

// New wraps l. Pass it to the ewap client where waLog is expected.
func New(l *slog.Logger) waLog.Logger {
	if l == nil {
		l = slog.Default()
	}
	return &Logger{log: l}
}

func (l *Logger) logf(level slog.Level, msg string, args ...any) {
	mod := l.mod
	if mod != "" {
		msg = "[" + mod + "] " + msg
	}
	l.log.Log(context.Background(), level, fmt.Sprintf(msg, args...))
}

func (l *Logger) Debugf(msg string, args ...any) { l.logf(slog.LevelDebug, msg, args...) }
func (l *Logger) Infof(msg string, args ...any)  { l.logf(slog.LevelInfo, msg, args...) }
func (l *Logger) Warnf(msg string, args ...any)  { l.logf(slog.LevelWarn, msg, args...) }
func (l *Logger) Errorf(msg string, args ...any) { l.logf(slog.LevelError, msg, args...) }

func (l *Logger) Sub(module string) waLog.Logger {
	mod := module
	if l.mod != "" {
		mod = l.mod + "/" + module
	}
	return &Logger{log: l.log, mod: mod}
}
