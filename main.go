package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/ahmedsat/ewap/app"
	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow/types/events"
)

func main() {

	f, err := NewFrontend()
	if err != nil {
		panic(err)
	}

	err = f.Start()
	if err != nil {
		panic(err)
	}

}

func consumeDumped(a *app.App) {
	logFile, err := os.OpenFile("logs/log.log", os.O_RDWR|os.O_CREATE|os.O_APPEND, 0666)
	if err != nil {
		return
	}
	log := app.Logger{
		Module:      "debug",
		Level:       app.LevelDebug,
		Files:       []*os.File{logFile},
		Location:    true,
		EnableFiles: true,
	}

	err = filepath.WalkDir(path.Join(a.DownloadDir, "dump"), func(path string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			return nil
		}

		parts := strings.Split(d.Name(), ".")
		if len(parts) != 3 {
			log.Errorf("unknown file (%s)", d.Name())
			return nil
		}

		err = handelDumped(a, parts[1], path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}

		return os.Remove(path)
	})
	if err != nil {
		fmt.Println(err)
	} else {
		fmt.Println("done")
	}
}

func handelDumped(a *app.App, typ string, path string) (err error) {
	log := a.Log
	fmt.Println(typ, path)
	switch t := typ; t {
	case "NewsletterJoin":
		result, err := app.MarshalFile[events.NewsletterJoin](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "CallOffer":
		result, err := app.MarshalFile[events.CallOffer](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "UnknownCallEvent":
		result, err := app.MarshalFile[events.UnknownCallEvent](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "UserAbout":
		result, err := app.MarshalFile[events.UserAbout](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "CallTerminate":
		result, err := app.MarshalFile[events.CallTerminate](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "Pin":
		result, err := app.MarshalFile[events.Pin](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "CallRelayLatency":
		result, err := app.MarshalFile[events.CallRelayLatency](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "MarkChatAsRead":
		result, err := app.MarshalFile[events.MarkChatAsRead](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "UndecryptableMessage":
		result, err := app.MarshalFile[events.UndecryptableMessage](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "GroupInfo":
		result, err := app.MarshalFile[events.GroupInfo](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "Archive":
		result, err := app.MarshalFile[events.Archive](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "DeleteForMe":
		result, err := app.MarshalFile[events.DeleteForMe](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "Picture":
		result, err := app.MarshalFile[events.Picture](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "Mute":
		result, err := app.MarshalFile[events.Mute](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "Message":
		result, err := app.MarshalFile[events.Message](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	case "Receipt":
		result, err := app.MarshalFile[events.Receipt](path)
		if err != nil {
			log.Errorf("%s - %s", err, path)
			return nil
		}
		a.Handle(&result)
	default:
		log.Errorf("unknown type (%s)", t)
		return nil
	}

	return nil
}
