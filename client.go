package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"time"

	"gioui.org/app"
	"gioui.org/io/system"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

type Client struct {
	*whatsmeow.Client
	eventHandlerID uint32
	log            waLog.Logger
	dumpEventsPath string
	dumpAllEvents  bool
	QrCode         string
	connected      bool
	w              *app.Window
}

type ClientOptions struct {
	client         *whatsmeow.Client
	logFilePath    string
	enableStdout   bool
	dumpEventsPath string
	dumpAllEvents  bool
}

func NewClient(opt ClientOptions) (c *Client, err error) {

	logFile, err := os.Create("logs/app.log")
	if err != nil {
		panic(err)
	}

	log := NewLogger(
		WithMinLevel(DebugLevel),
		WithWriter(logFile, false),
		Ternary(opt.enableStdout, WithWriter(os.Stdout, true), nil),
	)

	c = &Client{
		Client:        opt.client,
		log:           log,
		dumpAllEvents: opt.dumpAllEvents,
	}

	if opt.dumpEventsPath == "" {
		programName := os.Args[0]
		c.dumpEventsPath = path.Dir(programName)
	} else {
		c.dumpEventsPath = opt.dumpEventsPath
	}

	err = os.MkdirAll(c.dumpEventsPath, 0o755)
	if err != nil {
		return
	}

	c.register()
	return
}

func (c *Client) register() {
	c.eventHandlerID = c.AddEventHandler(c.myEventHandler)
}

func (c *Client) myEventHandler(evt any) {
	log := c.log.Sub("EventHandler")
	switch v := evt.(type) {
	case *events.QR:
		go func() {
			for i, code := range v.Codes {
				if c.connected {
					if c.w != nil {
						c.w.Perform(system.ActionClose)
					}
					break
				}
				fmt.Println(i, code)
				timeout := 20 * time.Second
				if i == 0 {
					timeout = 60 * time.Second
				}

				err := c.ShowQRCode()
				if err != nil {
					log.Errorf("Failed to show QR code: %s", err)
				}

				c.QrCode = code
				time.Sleep(timeout)
			}
			if c.w != nil {
				c.w.Perform(system.ActionClose)
			}
		}()
	case *events.PairSuccess:
		log.Infof("Pair success: %s", v.ID)
	case *events.Connected:
		if c.w != nil {
			c.w.Perform(system.ActionClose)
		}
		c.connected = true
	case *events.LoggedOut:
		c.Connect()
	default:
		log.Warnf("Unknown event: %T: %s", evt, c.dump(v))
	}
}

func (c *Client) dump(evt any) string {
	path := path.Join(c.dumpEventsPath, fmt.Sprintf("%T-%d.json", evt, time.Now().Unix()))
	f, err := os.Create(path)
	if err != nil {
		return "dump: failed to create file: " + err.Error()
	}
	defer f.Close()

	err = json.NewEncoder(f).Encode(evt)
	if err != nil {
		return "dump: failed to encode: " + err.Error()
	}

	return "dumped to " + path
}
