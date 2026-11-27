package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
)

type App struct {
	connected     bool
	ctx           context.Context
	signalChannel chan os.Signal
	container     *sqlstore.Container
	deviceStore   *store.Device
	client        *whatsmeow.Client
}

func newApp(ctx context.Context, dbFileName string) (app App, err error) {
	app.ctx = ctx

	app.container, err = sqlstore.New(app.ctx, "sqlite3", "file:"+dbFileName+"?_foreign_keys=on", nil)
	if err != nil {
		return
	}

	app.deviceStore, err = app.container.GetFirstDevice(ctx)
	if err != nil {
		return
	}

	app.client = whatsmeow.NewClient(app.deviceStore, nil)
	app.client.AddEventHandler(app.eventHandler)

	err = app.client.Connect()
	if err != nil {
		return
	}

	app.signalChannel = make(chan os.Signal, 1)
	signal.Notify(app.signalChannel, os.Interrupt, syscall.SIGTERM)

	return
}

func (app *App) Wait() {
	<-app.signalChannel
	app.client.Disconnect()

}

func (app *App) eventHandler(evt any) {
	switch v := evt.(type) {
	case *events.QR:
		go app.handleQr(v)
	case *events.PairSuccess:
		fmt.Printf("logged in with: %v\n", v.ID.User)
	case *events.Connected:
		app.connected = true
	case *events.OfflineSyncCompleted:
		fmt.Printf("Offline sync completed (%v)\n", v.Count)
	case *events.LoggedOut:
		fmt.Printf("LoggedOut.OnConnect: %v\n", v.OnConnect)
		fmt.Printf("LoggedOut.Reason: %v\n", v.Reason)
		time.Sleep(time.Second) //NOTE - wait for whatsmeow to cleanup
		app.signalChannel <- syscall.SIGTERM

	default:
		fmt.Fprintf(os.Stderr, "Unhandled Event: %T\n", v)
	}
}

func (app *App) handleQr(qr *events.QR) {

	for i, c := range qr.Codes {
		if app.connected {
			return
		}
		timeout := 20 * time.Second
		if i == 0 {
			timeout = 60 * time.Second
		}

		qrterminal.GenerateHalfBlock(c, qrterminal.L, os.Stdout)

		time.Sleep(timeout)
	}

	app.client.Disconnect()
	app.client.Connect()
}
