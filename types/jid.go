// Package types contains the data models shared by the ewap library and every
// app built on it. It depends only on the standard library, whatsmeow's type
// aliases, and never talks to WhatsApp or the network.
package types

import (
	"fmt"
	"strings"

	waTypes "go.mau.fi/whatsmeow/types"
)

// JID is the universal WhatsApp identity: a user, group, broadcast list, or
// newsletter. It aliases whatsmeow's JID so apps can interoperate with
// upstream packages when they truly need to.
type JID = waTypes.JID

// MessageID identifies a message inside a chat. It aliases whatsmeow's type
// (usually a base64 string).
type MessageID = waTypes.MessageID

// ParseJID parses the string form of a JID ("123@example.server").
func ParseJID(s string) (JID, error) {
	jid, err := waTypes.ParseJID(s)
	if err != nil {
		return JID{}, fmt.Errorf("ewap/types: parse JID %q: %w", s, err)
	}
	return jid, nil
}

// ChatTypeFor classifies a chat from its JID alone: the server part is the
// only signal a bare id carries. Anything we do not recognise is an
// individual chat rather than an error, so a odd id still renders.
func ChatTypeFor(jid JID) ChatType {
	switch jid.Server {
	case waTypes.GroupServer:
		return ChatGroup
	case waTypes.BroadcastServer:
		return ChatBroadcast
	case waTypes.NewsletterServer:
		return ChatNewsletter
	default:
		return ChatIndividual
	}
}

// ParseUserJID converts a phone number ("+201234567890" or "0123 456") to a
// direct-message JID on WhatsApp's default user server.
func ParseUserJID(phone string) (JID, error) {
	var b strings.Builder
	b.Grow(len(phone))
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return JID{}, fmt.Errorf("ewap/types: %q contains no digits", phone)
	}
	return waTypes.NewJID(b.String(), waTypes.DefaultUserServer), nil
}
