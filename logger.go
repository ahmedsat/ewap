package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	waLog "go.mau.fi/whatsmeow/util/log"
)

type Level int

const (
	NoLevel Level = iota - 1
	DebugLevel
	InfoLevel
	WarnLevel
	ErrorLevel
)

func (l Level) String() string {
	switch l {
	case NoLevel:
		return ""
	case DebugLevel:
		return "DEBUG"
	case InfoLevel:
		return "INFO"
	case WarnLevel:
		return "WARN"
	case ErrorLevel:
		return "ERROR"
	default:
		return "UNKNOWN"
	}
}

// ANSI colors
const (
	colorReset  = "\033[0m"
	colorGray   = "\033[90m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorRed    = "\033[31m"
)

func levelColor(l Level) string {
	switch l {
	case DebugLevel:
		return colorGray
	case InfoLevel:
		return colorGreen
	case WarnLevel:
		return colorYellow
	case ErrorLevel:
		return colorRed
	default:
		return ""
	}
}

type LogFile struct {
	io.Writer
	colorable bool
}

type FilesLogger struct {
	Files    []LogFile
	prefix   string
	minLevel Level
	mu       *sync.Mutex
}

// ---- Options ----

type Option func(*FilesLogger)

func WithMinLevel(l Level) Option {
	return func(f *FilesLogger) {
		f.minLevel = l
	}
}

func WithPrefix(p string) Option {
	return func(f *FilesLogger) {
		f.prefix = p
	}
}

func WithWriter(w io.Writer, colorable bool) Option {
	return func(f *FilesLogger) {
		f.Files = append(f.Files, LogFile{
			Writer:    w,
			colorable: colorable,
		})
	}
}

// ---- Core constructor ----

func NewLogger(opts ...Option) *FilesLogger {
	l := &FilesLogger{
		minLevel: DebugLevel, // default
		mu:       &sync.Mutex{},
	}

	for _, opt := range opts {
		opt(l)
	}

	return l
}

// ---- Common constructors ----

// Stdout logger (color enabled)
func NewStdout(min Level) *FilesLogger {
	return NewLogger(
		WithMinLevel(min),
		WithWriter(os.Stdout, true),
	)
}

// Stderr logger (color enabled)
func NewStderr(min Level) *FilesLogger {
	return NewLogger(
		WithMinLevel(min),
		WithWriter(os.Stderr, true),
	)
}

// File-only logger (no color)
func NewFile(path string, min Level) (*FilesLogger, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}

	return NewLogger(
		WithMinLevel(min),
		WithWriter(f, false),
	), nil
}

// Multi-writer (mix anything)
func NewMulti(min Level, outputs ...LogFile) *FilesLogger {
	return &FilesLogger{
		Files:    outputs,
		minLevel: min,
	}
}

func (f *FilesLogger) log(level Level, msg string, args ...any) {
	if level < f.minLevel {
		return
	}

	formatted := fmt.Sprintf(msg, args...)

	var base strings.Builder
	if f.prefix != "" {
		base.WriteString("[")
		base.WriteString(f.prefix)
		base.WriteString("] ")
	}
	base.WriteString(level.String())
	base.WriteString(": ")
	base.WriteString(formatted)
	base.WriteByte('\n')

	plain := base.String()

	f.mu.Lock()
	defer f.mu.Unlock()

	for _, file := range f.Files {
		if file.colorable {
			col := levelColor(level)
			if col != "" {
				_, _ = file.Write([]byte(col + plain + colorReset))
				continue
			}
		}
		_, _ = file.Write([]byte(plain))
	}
}

// Debugf implements [waLog.Logger].
func (f *FilesLogger) Debugf(msg string, args ...any) {
	f.log(DebugLevel, msg, args...)
}

// Infof implements [waLog.Logger].
func (f *FilesLogger) Infof(msg string, args ...any) {
	f.log(InfoLevel, msg, args...)
}

// Warnf implements [waLog.Logger].
func (f *FilesLogger) Warnf(msg string, args ...any) {
	f.log(WarnLevel, msg, args...)
}

// Errorf implements [waLog.Logger].
func (f *FilesLogger) Errorf(msg string, args ...any) {
	f.log(ErrorLevel, msg, args...)
}

// Sub implements [waLog.Logger].
func (f *FilesLogger) Sub(module string) waLog.Logger {
	var newPrefix string
	if f.prefix == "" {
		newPrefix = module
	} else {
		newPrefix = f.prefix + "/" + module
	}

	return &FilesLogger{
		Files:    f.Files,
		prefix:   newPrefix,
		minLevel: f.minLevel,
		mu:       f.mu, // shared lock for safety across sub-loggers
	}
}

var _ waLog.Logger = &FilesLogger{}
