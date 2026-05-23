package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
)

type Downloadable struct {
	DirectPath    string
	MediaKey      []byte
	FileSHA256    []byte
	FileEncSHA256 []byte
	URL           string
	LocalPath     string
}

// GetDirectPath implements [whatsmeow.DownloadableMessage].
func (d Downloadable) GetDirectPath() string { return d.DirectPath }

// GetFileEncSHA256 implements [whatsmeow.DownloadableMessage].
func (d Downloadable) GetFileEncSHA256() []byte { return d.FileEncSHA256 }

// GetFileSHA256 implements [whatsmeow.DownloadableMessage].
func (d Downloadable) GetFileSHA256() []byte { return d.FileSHA256 }

// GetMediaKey implements [whatsmeow.DownloadableMessage].
func (d Downloadable) GetMediaKey() []byte { return d.MediaKey }

func getFileSHA256(filePath string) (bytes []byte, err error) {
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return nil, nil
	}

	f, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer f.Close()

	hash := sha256.New()

	_, err = io.Copy(hash, f)
	if err != nil {
		return
	}

	bytes = hash.Sum(nil)

	return
}

func (app *App) download(msg DownloadableMessage, mimetype, base string) (filepath string, err error) {

	ext := ""
	switch mimetype {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	case "image/gif":
		ext = ".gif"
	case "video/mp4":
		ext = ".mp4"
	case "video/webm":
		ext = ".webm"
	case "audio/ogg; codecs=opus":
		ext = ".opus"
	case "application/pdf":
		ext = ".pdf"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		ext = ".xls"
	case "image/svg+xml":
		ext = ".svg"
	case "image/webp":
		ext = ".webp"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		ext = ".docx"
	default:
		app.log.Warnf("unknown mimetype: %s", mimetype)
		// let's try to download anyway
	}

	hash, err := getFileSHA256(base + ext)

	if err != nil && errors.Is(err, &fs.PathError{}) {
		return
	}

	if slices.Compare(hash, msg.GetFileSHA256()) == 0 {
		return
	}

	file, err := os.Create(base + ext)
	if err != nil {
		err = fmt.Errorf("os.Create: %s", err)
		return
	}
	defer file.Close()

	err = app.DownloadToFile(context.Background(), msg, file)
	if err != nil {
		err = fmt.Errorf("app.DownloadToFile: %s", err)
		return
	}

	return file.Name(), nil
}
