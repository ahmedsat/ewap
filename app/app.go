package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"syscall"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var Version = "0.0.1"

type App struct {
	//
	log *Logger
	*whatsmeow.Client
	*sqlstore.Container
	*gorm.DB
	FrontEnd
	DownloadDir string
}

func (app *App) DumpEvent_(event any) string {
	// TODO: (ahmedsat) create a new file for each event and log it's path.
	bytes, err := json.MarshalIndent(event, "", "  ")
	if err != nil {
		panic(err)
	}
	_, file, line, _ := runtime.Caller(1)

	dumpPath := path.Join(app.DownloadDir, "dump")
	err = os.MkdirAll(dumpPath, 0700)
	if err != nil {
		panic(err)
	}

	out, err := os.CreateTemp(dumpPath, fmt.Sprintf("%T.json", event))
	if err != nil {
		panic(err)
	}
	defer out.Close()

	_, err = out.Write(bytes)
	if err != nil {
		panic(err)
	}

	app.log.Errorf("dumped by %s:%d", file, line)

	abs, err := filepath.Abs(out.Name())
	if err != nil {
		app.log.Errorf("can not get the absolute path revert to relative path")
		abs = out.Name()
	}
	return abs
}

func New(
	ctx context.Context,
	frontEnd FrontEnd,
	dbPath string,
	backEndLogger *Logger,
	DBLogger *Logger,
	DownloadDir string,
) (app *App, err error) {

	app = &App{
		log:         backEndLogger,
		FrontEnd:    frontEnd,
		DownloadDir: DownloadDir,
	}

	app.log.Infof("Open data base connection")
	var dialect string = "sqlite3"
	app.DB, err = gorm.Open(sqlite.Open("file:"+dbPath+"?_foreign_keys=on"), &gorm.Config{})
	if err != nil {
		panic("failed to connect database")
	}

	app.DB.Logger = logger.Discard

	err = app.AutoMigrate(
		&MessageHeader{},
		&ExtendedTextMessage{},
		&ImageMessage{},
		&VideoMessage{},
		&ReactionMessage{},
		&AudioMessage{},
		&DocumentMessage{},
		&Group{},
		&UndecryptableMessage{},
		&AlbumMessage{},
		&Conversation{},
		&ContextInfo{},
		&StickerMessage{},
		&ContactMessage{},
	)
	if err != nil {
		panic(err)
	}

	// some structs that been saved just incuse
	err = app.AutoMigrate(
	// &UserAbout{},
	// &IdentityChange{},
	)
	if err != nil {
		panic(err)
	}

	rowDB, err := app.DB.DB()
	if err != nil {
		panic(err)
	}

	store.DeviceProps.RequireFullSync = new(true)
	store.DeviceProps.Os = new("ahmed sat's whats app bot")

	container := sqlstore.NewWithDB(rowDB, dialect, DBLogger)
	err = container.Upgrade(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to upgrade database: %w", err)
	}

	app.Container = container

	return
}

func (app *App) Run(ctx context.Context, log *Logger, deviceStore *store.Device) (err error) {

	if deviceStore == nil {
		return fmt.Errorf("deviceStore is nil")
	}

	if app.FrontEnd == nil {
		return fmt.Errorf("frontEnd is nil")
	}

	app.Client = whatsmeow.NewClient(deviceStore, log)
	app.AddEventHandler(app.Handle)

	app.log.Debugf("new client id is: (%s)", app.Store.ID)
	if app.Store.ID == nil {
		qrChan, _ := app.GetQRChannel(context.Background())
		err = app.Connect()
		if err != nil {
			return
		}

		for evt := range qrChan {
			if evt.Event == "code" {
				app.ShowQRCode(evt.Code)
			} else {
				fmt.Println("Login event:", evt.Event)
			}
		}
		app.HideQRCode()
	} else {
		err = app.Connect()
		if err != nil {
			return
		}
	}

	// err = app.Connect()
	// if err != nil {
	// 	return
	// }

	return
}

func (app *App) Wait() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	<-c
	app.Disconnect()
}
