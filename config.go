package ewap

import (
	"log/slog"
	"path/filepath"
	"time"
)

// ReconnectPolicy tunes the automatic reconnection loop.
type ReconnectPolicy struct {
	Enabled     bool          // default true
	MinBackoff  time.Duration // default 1s
	MaxBackoff  time.Duration // default 2m
	MaxAttempts int           // 0 = unlimited
}

// Options configures an App. Zero fields pick safe defaults.
type Options struct {
	Logger             *slog.Logger
	MediaCacheDir      string // default: "<db dir>/media"
	MediaCacheMaxBytes int64  // default 512 MiB; negative disables eviction
	MaxUploadSize      int64  // default 100 MiB
	Reconnect          ReconnectPolicy
	ClientName         string // default "ewap"
	ClientVersion      string // default module version
}

// Option mutates Options.
type Option func(*Options)

// AccountOptions configures a new account handle.
type AccountOptions struct {
	Label string // optional human alias; defaults to the phone number
}

func WithLogger(l *slog.Logger) Option        { return func(o *Options) { o.Logger = l } }
func WithMediaCacheDir(dir string) Option     { return func(o *Options) { o.MediaCacheDir = dir } }
func WithMediaCacheMaxBytes(n int64) Option   { return func(o *Options) { o.MediaCacheMaxBytes = n } }
func WithMaxUploadSize(n int64) Option        { return func(o *Options) { o.MaxUploadSize = n } }
func WithReconnect(p ReconnectPolicy) Option  { return func(o *Options) { o.Reconnect = p } }
func WithClientName(name string) Option       { return func(o *Options) { o.ClientName = name } }
func WithClientVersion(version string) Option { return func(o *Options) { o.ClientVersion = version } }

func (o *Options) applyDefaults(dbPath string) {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.MaxUploadSize <= 0 {
		o.MaxUploadSize = 100 << 20
	}
	if o.MediaCacheMaxBytes == 0 {
		o.MediaCacheMaxBytes = 512 << 20
	}
	if o.MediaCacheDir == "" {
		dir := "."
		if dbPath != "" && dbPath != ":memory:" {
			dir = filepath.Dir(dbPath)
		}
		o.MediaCacheDir = filepath.Join(dir, "media")
	}
	if o.ClientName == "" {
		o.ClientName = "ewap"
	}
	if o.ClientVersion == "" {
		o.ClientVersion = "0.0.0"
	}
	if o.Reconnect.MinBackoff <= 0 {
		o.Reconnect.MinBackoff = time.Second
	}
	if o.Reconnect.MaxBackoff <= 0 {
		o.Reconnect.MaxBackoff = 2 * time.Minute
	}
	if o.Reconnect.MaxBackoff < o.Reconnect.MinBackoff {
		o.Reconnect.MaxBackoff = o.Reconnect.MinBackoff
	}
}
