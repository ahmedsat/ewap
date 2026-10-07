package ewap

import (
	"log/slog"
	"time"

	"github.com/ahmedsat/ewap/store"
)

// Config is required configuration. Zero fields pick safe defaults.
type Config struct {
	// Store is the persistence object (sqlite on-disk or in-memory). Required.
	Store *store.SQLStore
	// Logger is the single logger for the library. If nil, slog.Default() is
	// used (and the whatsmeow adapter is built from it).
	Logger *slog.Logger

	// ClientName / ClientVersion are the app identity we announce to
	// WhatsApp. Defaults: "ewap" / "0.1.0".
	ClientName    string
	ClientVersion string

	// Reconnect tunes the automatic reconnection policy.
	Reconnect ReconnectPolicy

	// MediaCacheDir, when set, causes downloaded media to be cached on disk
	// under this directory (see DownloadToCache). Empty means the default
	// "media/" under the store's directory.
	MediaCacheDir string
	// MediaCacheMaxBytes caps the cache: once it is exceeded the oldest
	// files are deleted (0 means the 512 MiB default; a negative value
	// turns eviction off entirely).
	MediaCacheMaxBytes int64

	// MaxUploadSize caps outgoing media uploads in bytes (default 100 MiB).
	MaxUploadSize int64
}

// ReconnectPolicy tunes backoff for the automatic reconnect loop. The zero
// value is replaced by the recommended defaults (Enabled, 1s..2m backoff,
// unlimited attempts).
type ReconnectPolicy struct {
	Enabled     bool          // default true
	MinBackoff  time.Duration // default 1 second
	MaxBackoff  time.Duration // default 2 minutes
	MaxAttempts int           // 0 = unlimited
}

// ClientOption is used by NewSQLiteClient (kept for apps that prefer
// functional options over a Config literal).
type ClientOption func(*Config)

// WithLogger sets Config.Logger.
func WithLogger(l *slog.Logger) ClientOption {
	return func(c *Config) { c.Logger = l }
}

// WithReconnect sets Config.Reconnect.
func WithReconnect(p ReconnectPolicy) ClientOption {
	return func(c *Config) { c.Reconnect = p }
}

// WithMediaCache sets Config.MediaCacheDir.
func WithMediaCache(dir string) ClientOption {
	return func(c *Config) { c.MediaCacheDir = dir }
}

// WithMaxUpload sets Config.MaxUploadSize.
func WithMaxUpload(n int64) ClientOption {
	return func(c *Config) { c.MaxUploadSize = n }
}

// WithMediaCacheMax sets Config.MediaCacheMaxBytes.
func WithMediaCacheMax(n int64) ClientOption {
	return func(c *Config) { c.MediaCacheMaxBytes = n }
}

// applyOptions mutates cfg in place. Unexported: only constructors call it.
func applyOptions(cfg *Config, opts []ClientOption) {
	for _, o := range opts {
		o(cfg)
	}
}

// defaults fills the zero fields of cfg with the values api-design.md §5
// documents, so a Config with only Store set is valid.
func (cfg *Config) defaults() {
	if cfg.Logger == nil {
		cfg.Logger = defaultLogger()
	}
	if cfg.ClientName == "" {
		cfg.ClientName = "ewap"
	}
	if cfg.ClientVersion == "" {
		cfg.ClientVersion = "0.1.0"
	}
	if cfg.MaxUploadSize == 0 {
		cfg.MaxUploadSize = 100 << 20
	}
	if cfg.MediaCacheMaxBytes == 0 {
		cfg.MediaCacheMaxBytes = 512 << 20
	}
	if cfg.Reconnect == (ReconnectPolicy{}) {
		cfg.Reconnect = ReconnectPolicy{
			Enabled:    true,
			MinBackoff: time.Second,
			MaxBackoff: 2 * time.Minute,
		}
	}
}
