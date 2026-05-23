package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func (f Frontend) SendMessageHandler(w http.ResponseWriter, r *http.Request) {

	reqMap := map[string]string{}
	err := json.NewDecoder(r.Body).Decode(&reqMap)
	if err != nil {
		fmt.Fprintf(w, "%s", err)
		return
	}

	msg, ok := reqMap["message"]
	if !ok {
		fmt.Fprintf(w, "missing message")
		return
	}

	pn, ok := reqMap["phone"]
	if !ok {
		fmt.Fprintf(w, "missing phone")
		return
	}

	var jid = types.JID{
		User:       pn,
		RawAgent:   0,
		Device:     0,
		Integrator: 0,
		Server:     types.DefaultUserServer,
	}

	res, err := f.App.SendMessage(
		context.Background(), jid,
		&waE2E.Message{Conversation: &msg},
	)

	if err != nil {
		fmt.Fprintf(w, "%s", err)
	} else {
		fmt.Fprintf(w, "%+v", res)
	}
}

func (f Frontend) initRoutes() {
	http.HandleFunc("POST /send-message", f.SendMessageHandler)
}
