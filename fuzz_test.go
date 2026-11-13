package ewap

import (
	"testing"

	"go.mau.fi/whatsmeow"
)

// FuzzMediaTypeFromMime feeds arbitrary MIME strings to the classifier. It
// must always return one of the four known media types, never panic.
func FuzzMediaTypeFromMime(f *testing.F) {
	seeds := []string{
		"image/jpeg",
		"image/png",
		"IMAGE/JPEG",
		"image/png; q=0.9",
		" video/mp4 ",
		"audio/ogg",
		"application/pdf",
		"text/plain",
		"",
		"image",
		"image/",
		"/jpeg",
		"image/svg+xml",
		"application/octet-stream",
		"audio/mp4; codecs=mp4a.40.2",
		"iVBORw0KGgoAAAANSUhEUg",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, mime string) {
		got := mediaTypeFromMime(mime)
		switch got {
		case whatsmeow.MediaImage, whatsmeow.MediaVideo, whatsmeow.MediaAudio, whatsmeow.MediaDocument:
		default:
			t.Fatalf("mediaTypeFromMime(%q) = %q, not a known media type", mime, got)
		}
	})
}
