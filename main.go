package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

func main() {

	fmt.Println("Starting...")
	dbLogFile, err := os.Create("logs/db.log")
	if err != nil {
		panic(err)
	}

	dbLog := NewLogger(
		WithMinLevel(DebugLevel),
		WithWriter(dbLogFile, false),
		WithWriter(os.Stdout, true),
	)

	ctx := context.Background()
	var dialect string = "sqlite3"
	db, err := sql.Open(dialect, "file:examplestore.db?_foreign_keys=on")
	if err != nil {
		panic(fmt.Errorf("failed to open database: %w", err))
	}
	container := sqlstore.NewWithDB(db, dialect, dbLog)
	err = container.Upgrade(ctx)
	if err != nil {
		panic(fmt.Errorf("failed to upgrade database: %w", err))
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		panic(err)
	}

	clientLogFile, err := os.Create("logs/client.log")
	if err != nil {
		panic(err)
	}
	clientLog := NewLogger(
		WithMinLevel(DebugLevel),
		WithWriter(clientLogFile, false),
		WithWriter(os.Stdout, true),
	)

	client, err := NewClient(ClientOptions{
		client:         whatsmeow.NewClient(deviceStore, clientLog),
		logFilePath:    "logs/client.log",
		enableStdout:   true,
		dumpEventsPath: "downloads/events",
		dumpAllEvents:  false,
	})
	if err != nil {
		panic(err)
	}

	// if client.Store.ID == nil {
	// 	qrChan, _ := client.GetQRChannel(context.Background())
	// 	err = client.Connect()
	// 	if err != nil {
	// 		panic(err)
	// 	}
	// 	for evt := range qrChan {
	// 		if evt.Event == "code" {
	// 			qrterminal.GenerateHalfBlock(evt.Code, qrterminal.L, os.Stdout)
	// 		} else {
	// 			fmt.Println("Login event:", evt.Event)
	// 		}
	// 	}
	// } else {
	err = client.Connect()
	if err != nil {
		panic(err)
	}
	// }

	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	<-c

	client.Disconnect()
}
