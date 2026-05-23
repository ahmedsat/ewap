package app

import (
	"fmt"
	"os"
	"runtime"
	"sync"

	waLog "go.mau.fi/whatsmeow/util/log"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func (l Level) String() string {
	return [...]string{"DEBUG", "INFO", "WARN", "ERROR"}[l]
}

var colors = map[Level]string{
	LevelDebug: "\033[37m",
	LevelInfo:  "\033[36m",
	LevelWarn:  "\033[33m",
	LevelError: "\033[31m",
}

const colorReset = "\033[0m"

type Logger struct {
	Module string
	Level

	Location bool
	Color    bool

	EnableStdout bool
	EnableStderr bool
	EnableFiles  bool

	Files []*os.File

	mutex sync.Mutex
}

var SilentLogger = Logger{Level: LevelError}

func (l *Logger) Logf(level Level, msg string, args ...any) {
	if level < l.Level {
		return
	}

	l.mutex.Lock()
	defer l.mutex.Unlock()

	// Build message first
	message := fmt.Sprintf(msg, args...)

	// Optional location
	location := ""
	if l.Location {
		if _, file, line, ok := runtime.Caller(2); ok {
			location = fmt.Sprintf("%s:%d ", file, line)
		}
	}

	// Base line (no color)
	line := fmt.Sprintf("[%s %s] %s%s\n",
		l.Module,
		level.String(),
		location,
		message,
	)

	// Colored version
	coloredLine := line
	if l.Color {
		if c, ok := colors[level]; ok {
			coloredLine = c + line + colorReset
		}
	}

	// Stdout
	if l.EnableStdout {
		if l.Color {
			fmt.Print(coloredLine)
		} else {
			fmt.Print(line)
		}
	}

	// Stderr
	if l.EnableStderr {
		if l.Color {
			fmt.Fprint(os.Stderr, coloredLine)
		} else {
			fmt.Fprint(os.Stderr, line)
		}
	}

	// Files (never colored)
	if l.EnableFiles {
		for _, f := range l.Files {
			fmt.Fprint(f, line)
		}
	}
}

// Debugf implements waLog.Logger
func (l *Logger) Debugf(msg string, args ...any) {
	l.Logf(LevelDebug, msg, args...)
}

// Infof implements waLog.Logger
func (l *Logger) Infof(msg string, args ...any) {
	l.Logf(LevelInfo, msg, args...)
}

// Warnf implements waLog.Logger
func (l *Logger) Warnf(msg string, args ...any) {
	l.Logf(LevelWarn, msg, args...)
}

// Errorf implements waLog.Logger
func (l *Logger) Errorf(msg string, args ...any) {
	l.Logf(LevelError, msg, args...)
}

// Sub implements waLog.Logger
func (l *Logger) Sub(module string) waLog.Logger {
	return &Logger{
		Module:       fmt.Sprintf("%s/%s", l.Module, module),
		Level:        l.Level,
		Location:     l.Location,
		Color:        l.Color,
		EnableStdout: l.EnableStdout,
		EnableStderr: l.EnableStderr,
		EnableFiles:  l.EnableFiles,
		Files:        l.Files,
	}
}

func (l *Logger) IsNull() bool { return l == nil }
