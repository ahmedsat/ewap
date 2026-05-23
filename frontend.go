package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ahmedsat/ewap/app"
	"github.com/mdp/qrterminal/v3"
)

type Frontend struct {
	*app.App
}

func NewFrontend() (front *Frontend, err error) {

	front = new(Frontend)

	logFile, err := os.OpenFile("logs/app.log", os.O_RDWR|os.O_CREATE|os.O_APPEND, 0666)
	if err != nil {
		return
	}
	log := app.Logger{
		Module:      "app",
		Level:       app.LevelDebug,
		Files:       []*os.File{logFile},
		Location:    true,
		EnableFiles: true,
	}

	log.Infof("Starting ewap version %s", app.Version)
	log.Infof("Creating new app")
	app, err := app.New(context.Background(), front, "./ewap.db", &log, &app.SilentLogger, "./download")
	if err != nil {
		return
	}

	front.App = app

	return
}

// HideQRCode implements [app.FrontEnd].
func (f Frontend) HideQRCode() {
	fmt.Println("clearing terminal")
	fmt.Print("\033[H\033[2J")
}

// ShowQRCode implements [app.FrontEnd].
func (f Frontend) ShowQRCode(text string) {
	fmt.Println("showing qr code")
	qrterminal.GenerateHalfBlock(text, qrterminal.L, os.Stdout)
}

func (f Frontend) Start() (err error) {

	store, err := f.GetFirstDevice(context.Background())
	if err != nil {
		return
	}

	err = f.Run(context.Background(), &app.SilentLogger, store)
	if err != nil {
		return
	}

	// consumeDumped(f.App)

	// f.Wait() inlined
	// c := make(chan os.Signal, 1)
	// signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	// <-c
	// f.App.Disconnect()

	f.initRoutes()

	// Use a custom Server for better control in production
	server := &http.Server{
		Addr:         ":8080",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	return server.ListenAndServe()
}
