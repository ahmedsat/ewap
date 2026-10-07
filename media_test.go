package ewap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedsat/ewap/internal/whatstest"
	"github.com/ahmedsat/ewap/types"
)

// TestSendMediaUploadsOnceAndReportsProgress is the M4-media acceptance
// case: one upload, one message id, and a progress event whose Transfer
// trails to Total.
func TestSendMediaUploadsOnceAndReportsProgress(t *testing.T) {
	c, fake := connectedFakeClient(t)
	sub := c.Subscribe()
	defer sub.Close()
	ctx := context.Background()

	data := []byte("\xff\xd8\xff\xd9skjpeg")
	id, err := c.SendMedia(ctx, sendChat, &types.MediaSource{Filename: "photo.jpg", Data: data})
	if err != nil {
		t.Fatalf("SendMedia: %v", err)
	}

	if len(fake.Uploads) != 1 {
		t.Fatalf("uploaded %d blobs, want 1", len(fake.Uploads))
	}
	if fake.Uploads[0].Kind != "image" {
		t.Errorf("upload kind = %q, want image", fake.Uploads[0].Kind)
	}

	sent := fake.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	im := sent[0].Msg.GetImageMessage()
	if im == nil {
		t.Fatalf("payload = %v, want an image message", sent[0].Msg)
	}
	if im.GetDirectPath() == "" || im.GetMimetype() != "image/jpeg" {
		t.Errorf("image = path %q mime %q", im.GetDirectPath(), im.GetMimetype())
	}
	if sum := sha256.Sum256(data); string(im.FileSHA256) != string(sum[:]) {
		t.Error("uploaded hash does not match the bytes we sent")
	}

	start, _ := waitEvent[MediaProgress](t, sub, time.Second)
	end, _ := waitEvent[MediaProgress](t, sub, time.Second)
	total := int64(len(data))
	if start.Direction != "upload" || start.Kind != "image" || start.Transfer != 0 || start.Total != total {
		t.Errorf("start = %+v, want upload/image/0/%d", start, total)
	}
	if end.Direction != "upload" || end.Transfer != total || end.Total != total {
		t.Errorf("end = %+v, want upload/image/%d/%d", end, total, total)
	}

	row := storedRow(t, c, sendChat, id)
	if row.Type != types.MessageImage || row.Body != "" {
		t.Errorf("row = %s/%q, want an image line with no caption", row.Type, row.Body)
	}
	if row.Media == nil || row.Media.DirectPath == "" || len(row.Media.FileSHA256) == 0 {
		t.Fatalf("row media = %+v, needs the CDN credentials for a later download", row.Media)
	}
}

func TestSendMediaRejectsOversizedSource(t *testing.T) {
	c, fake := connectedFakeClient(t)
	c.cfg.MaxUploadSize = 4

	_, err := c.SendMedia(context.Background(), sendChat, &types.MediaSource{
		Filename: "big.jpg",
		Data:     []byte("0123456789"),
	})
	if !errors.Is(err, ErrMediaTooLarge) {
		t.Errorf("err = %v, want ErrMediaTooLarge", err)
	}
	if len(fake.Uploads) != 0 {
		t.Errorf("uploaded %d blobs that were too large", len(fake.Uploads))
	}
}

func TestSendMediaClassifiesKindAndMime(t *testing.T) {
	cases := []struct {
		name     string
		src      *types.MediaSource
		wantKind string
		wantMime string
	}{
		{"jpg by extension", &types.MediaSource{Filename: "photo.jpg", Data: []byte("x")}, "image", "image/jpeg"},
		{"mp4 by extension", &types.MediaSource{Filename: "clip.mp4", Data: []byte("x")}, "video", "video/mp4"},
		{"ogg by extension", &types.MediaSource{Filename: "note.ogg", Data: []byte("x")}, "audio", "audio/ogg"},
		{"txt becomes a document", &types.MediaSource{Filename: "notes.txt", Data: []byte("x")}, "document", "text/plain; charset=utf-8"},
		{"sniffed png", &types.MediaSource{Data: []byte("\x89PNG\r\n\x1a\nrest")}, "image", "image/png"},
		{"nothing at all", &types.MediaSource{Data: []byte("\x00\x01\x02")}, "document", "application/octet-stream"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, fake := connectedFakeClient(t)
			if _, err := c.SendMedia(context.Background(), sendChat, tc.src); err != nil {
				t.Fatalf("SendMedia: %v", err)
			}
			up := fake.Uploads[len(fake.Uploads)-1]
			if up.Kind != tc.wantKind {
				t.Errorf("kind = %q, want %q", up.Kind, tc.wantKind)
			}
			row := storedRow(t, c, sendChat, fake.SentMessages()[0].ID)
			if row.Media == nil || row.Media.MimeType != tc.wantMime {
				t.Errorf("mime = %+v, want %q", row.Media, tc.wantMime)
			}
			if row.Type != kindToType(tc.wantKind) {
				t.Errorf("type = %s, want %s", row.Type, kindToType(tc.wantKind))
			}
		})
	}
}

// ingestMessageViaStore builds a record the way a cold download sees one:
// credentials present, never fetched. Used after Stop, where events are no
// longer delivered.
func ingestMessageViaStore(t *testing.T, c *Client, chat, peer types.JID, id string) *types.Message {
	t.Helper()
	sum := sha256.Sum256([]byte("uncached payload"))
	m := &types.Message{
		ID:        id,
		Chat:      chat,
		Sender:    peer,
		Timestamp: time.Now(),
		Type:      types.MessageImage,
		Media: &types.Media{
			Kind:          "image",
			MimeType:      "image/jpeg",
			DirectPath:    "/v/" + id,
			MediaKey:      bytes.Repeat([]byte{0x0a}, 32),
			FileSHA256:    sum[:],
			FileEncSHA256: bytes.Repeat([]byte{0x0b}, 32),
		},
	}
	if err := c.cfg.Store.UpsertMessage(context.Background(), m); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	return m
}

// downloadBytes pulls a message's media the way an app would: open the
// stream, read it to the end, close it.
func downloadBytes(t *testing.T, m *types.Message, ctx context.Context) []byte {
	t.Helper()
	rc, err := m.Download(ctx)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read media: %v", err)
	}
	return data
}

// ingestImage stores an image message through the real pipeline and returns
// the record an app would hold.
func ingestImage(t *testing.T, c *Client, fake *whatstest.Fake, id string, payload []byte) *types.Message {
	t.Helper()
	sub := c.Subscribe()
	defer sub.Close()
	fake.EmitImageMessage(sendChat.String(), sendPeer.String(), id, "the photo", "/v/"+id, payload)
	in, _ := waitEvent[IncomingMessage](t, sub, time.Second)
	return &in.Message
}

func TestDownloadReturnsTheFixtureAndCachesIt(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fixture := []byte("pretend jpeg bytes, honestly")
	fake.DownloadData = fixture
	m := ingestImage(t, c, fake, "IMG1", fixture)

	// The ingest must have recorded the hash of exactly these bytes.
	if sum := sha256.Sum256(fixture); string(m.Media.FileSHA256) != string(sum[:]) {
		t.Fatal("ingest stored a hash that does not match the fixture")
	}

	data := downloadBytes(t, m, ctx)
	if string(data) != string(fixture) {
		t.Errorf("download returned %q, want the fixture", data)
	}
	if fake.Downloads != 1 {
		t.Errorf("network calls = %d, want 1", fake.Downloads)
	}

	// Second read: straight from the cache, no second network call.
	again := downloadBytes(t, m, ctx)
	if string(again) != string(fixture) {
		t.Error("cached read returned different bytes")
	}
	if fake.Downloads != 1 {
		t.Errorf("network calls after cached read = %d, want 1", fake.Downloads)
	}
}

func TestDownloadToCacheAndToFile(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fixture := []byte("cached payload")
	fake.DownloadData = fixture
	m := ingestImage(t, c, fake, "IMG2", fixture)

	path, err := m.DownloadToCache(ctx)
	if err != nil {
		t.Fatalf("DownloadToCache: %v", err)
	}
	if filepath.Dir(path) != c.mediaCacheDir() {
		t.Errorf("cached at %q, want it under %q", path, c.mediaCacheDir())
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(fixture) {
		t.Errorf("cache file = %q, %v; want the fixture", got, err)
	}
	again, err := m.DownloadToCache(ctx)
	if err != nil || again != path {
		t.Errorf("second call = %q, %v; want the same path without re-downloading", again, err)
	}
	if fake.Downloads != 1 {
		t.Errorf("network calls = %d, want 1", fake.Downloads)
	}

	target := filepath.Join(t.TempDir(), "nested", "out.jpg")
	written, err := m.DownloadToFile(ctx, target)
	if err != nil {
		t.Fatalf("DownloadToFile: %v", err)
	}
	if written != target {
		t.Errorf("returned %q, want the path we asked for", written)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != string(fixture) {
		t.Errorf("file = %q, %v; want the fixture", got, err)
	}
	if fake.Downloads != 1 {
		t.Errorf("network calls after file writes = %d, want 1", fake.Downloads)
	}
}

func TestCacheEvictsTheOldestFilesFirst(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fixture := []byte("tenbytes!")
	fake.DownloadData = fixture

	first := ingestImage(t, c, fake, "IMG-A", fixture)
	if _, err := first.Download(ctx); err != nil {
		t.Fatalf("Download(A): %v", err)
	}
	// Make sure the two files cannot tie on modification time.
	time.Sleep(20 * time.Millisecond)
	second := ingestImage(t, c, fake, "IMG-B", fixture)
	if _, err := second.Download(ctx); err != nil {
		t.Fatalf("Download(B): %v", err)
	}

	// Room for two files: the third write tips the cache over the limit and
	// evicts only the oldest entry.
	c.cfg.MediaCacheMaxBytes = int64(len(fixture))*2 + 1
	third := ingestImage(t, c, fake, "IMG-C", fixture)
	if _, err := third.Download(ctx); err != nil {
		t.Fatalf("Download(C): %v", err)
	}

	_, errA := os.Stat(c.cachedPath("IMG-A"))
	_, errB := os.Stat(c.cachedPath("IMG-B"))
	_, errC := os.Stat(c.cachedPath("IMG-C"))
	if !os.IsNotExist(errA) {
		t.Errorf("oldest file still present (err=%v); it should have been evicted", errA)
	}
	if errB != nil {
		t.Errorf("middle file missing (err=%v); eviction must stop at the limit", errB)
	}
	if errC != nil {
		t.Errorf("newest file missing (err=%v)", errC)
	}
}

func TestDownloadWithoutCredentialsFailsWithTheSentinel(t *testing.T) {
	_, fake := connectedFakeClient(t)
	row := &types.Message{ID: "BARE", Chat: sendChat, Type: types.MessageText, Body: "no file here"}

	rc, err := row.Download(context.Background())
	if !errors.Is(err, ErrMediaDownload) || rc != nil {
		t.Errorf("Download = %v, %v; want ErrMediaDownload", rc, err)
	}
	if _, err := row.DownloadToCache(context.Background()); !errors.Is(err, ErrMediaDownload) {
		t.Errorf("DownloadToCache err = %v, want ErrMediaDownload", err)
	}
	if fake.Downloads != 0 {
		t.Errorf("network calls = %d, want none without credentials", fake.Downloads)
	}
}

func TestDownloadWhileStoppedServesTheCacheOnly(t *testing.T) {
	c, fake := connectedFakeClient(t)
	ctx := context.Background()
	fixture := []byte("offline bytes")
	fake.DownloadData = fixture
	m := ingestImage(t, c, fake, "IMG3", fixture)

	if _, err := m.Download(ctx); err != nil {
		t.Fatalf("Download: %v", err)
	}
	c.Stop() // the transport is gone now

	data := downloadBytes(t, m, ctx)
	if string(data) != string(fixture) {
		t.Errorf("cached bytes = %q, want the fixture", data)
	}

	// A message whose bytes were never cached cannot be fetched without a
	// transport — but subscribing while stopped must stay harmless.
	fresh := ingestMessageViaStore(t, c, sendChat, sendPeer, "IMG4")
	if sub := c.Subscribe(); sub != nil {
		sub.Close()
		sub.Close() // still a no-op
	}
	if rc, err := fresh.Download(ctx); !errors.Is(err, ErrNotConnected) || rc != nil {
		t.Errorf("cold Download after Stop = %v, %v; want ErrNotConnected", err, rc)
	}
}
