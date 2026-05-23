package app

import (
	"context"
	"os"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
)

func (app *App) Handle(event any) {
	log := app.log

	switch v := event.(type) {
	case *events.QR:
		// log.Infof("QR code received")
		// app.HandleQR(v)
		// if !app.Connected {
		// 	log.Infof("reconnecting")
		// 	app.Connect()
		// }
		log.Debugf("qr code are handled by the back end.")
	case *events.PairSuccess:
		log.Infof("we successfully paired with the server (%+v)", v)
		log.Infof("waiting for connection")
	case *events.Connected:
		log.Infof("Connected")
		app.HideQRCode()
		jid := *app.Store.ID
		jid.Device = 0
		_, err := app.SendMessage(context.Background(), jid, &waE2E.Message{Conversation: new("whatsapp bot connected")})
		if err != nil {
			log.Errorf("We can not send a message: %s", err)
		}
	case *events.Disconnected:
		log.Infof("Disconnected")
	case *events.OfflineSyncCompleted:
		log.Infof("Offline Sync Completed (%d)", v.Count)
	case *events.Message:
		log.Infof("A message received")
		app.HandleMessage(v)
	case *events.HistorySync:
		app.HandleHistorySync(v)
	case *events.Receipt:
		app.HandleReceipt(v)
	case *events.UndecryptableMessage:
		app.HandleUndecryptableMessage(v)
	case *events.AppStateSyncComplete:
		log.Infof("App State SyncComplete (%+v)", v)
	case *events.OfflineSyncPreview:
		log.Infof("Offline Sync Preview (%+v)", v)
	case *events.AppState:
		log.Debugf("AppState: people from (whatsmeow) seas i should use a higher-level instead of this")
	case *events.IdentityChange:
		log.Infof("user (%s) %s changes their primary device at (%s)", v.JID, Ternary(v.Implicit, "Implicitly ", ""), v.Timestamp)
	case *events.GroupInfo:
		app.HandleGroupInfo(v)
	case *events.KeepAliveTimeout:
		log.Infof("we lost the connection since %s, heave tried to reconnect (%d time%s)",
			v.LastSuccess, v.ErrorCount, Ternary(v.ErrorCount == 1, "", "s"))
	case *events.KeepAliveRestored:
		log.Infof("we restored the connection")
	case *events.StreamReplaced:
		log.Infof("Stream replaced")
		os.Exit(1)
	case
		*events.Picture,
		*events.UserAbout,
		*events.Archive,
		*events.MarkChatAsRead,
		*events.Pin,
		*events.DeleteForMe,
		*events.Mute:
		log.Debugf("%T:is ignored for now", v)
	case *events.Contact:
		log.Debugf("we relay on whatsmeow to handel events.Contact for now: (%v)", *v.Action.LidJID)
	case *events.PushName, *events.BusinessName:
		log.Debugf("%T:we relay on whatsmeow to handel this for now", v)
	default:
		log.Warnf("event type: %T", v)
		path := app.DumpEvent_(event)
		log.Errorf("event path: %s", path)
	}
}

func (app *App) HandleQR(v *events.QR) {
	if app.IsConnected() {
		return
	}

	len := len(v.Codes)

	if len == 0 {
		app.Disconnect()
		app.Connect()
		return
	}

	if len > 6 {
		app.log.Errorf("max qr codes should be 6 but we got (%+v), code will be dumped", len)
		path := app.DumpEvent_(v)
		app.log.Errorf("dumped to: %s", path)
	}

	app.ShowQRCode(v.Codes[0])
	if len > 5 {
		time.Sleep(time.Second * 60)
	} else {
		time.Sleep(time.Second * 20)
	}
	app.HandleQR(&events.QR{Codes: v.Codes[1:]})
}
