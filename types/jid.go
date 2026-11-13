// Package types holds ewap's public data model.
//
// It deliberately contains no behaviour that needs a client or a store: these
// are the values an application reads, renders, and passes back to the API.
package types

import (
	"fmt"
	"strings"
	"unicode"

	waTypes "go.mau.fi/whatsmeow/types"
)

// JID is WhatsApp's universal identifier for a user, group, broadcast list, or
// newsletter. It aliases whatsmeow's type so advanced callers can interoperate.
type JID = waTypes.JID

// MessageID identifies a message within a chat.
type MessageID = waTypes.MessageID

// EmptyJID is the zero JID.
var EmptyJID = waTypes.EmptyJID

// ParseJID parses a full JID such as "201234567890@s.whatsapp.net" or
// "123456789-123456@g.us". A bare phone number is rejected; use ParseUserJID.
func ParseJID(s string) (JID, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return waTypes.EmptyJID, fmt.Errorf("ewap: empty JID")
	}
	if !strings.Contains(s, "@") {
		return waTypes.EmptyJID, fmt.Errorf("ewap: JID %q has no server", s)
	}
	jid, err := waTypes.ParseJID(s)
	if err != nil {
		return waTypes.EmptyJID, fmt.Errorf("ewap: parse JID %q: %w", s, err)
	}
	if jid.User == "" || jid.Server == "" {
		return waTypes.EmptyJID, fmt.Errorf("ewap: JID %q is incomplete", s)
	}
	// WhatsApp identifiers never contain whitespace. Reject it explicitly:
	// a server like " @" would otherwise parse but not survive String(),
	// losing the trailing space to TrimSpace on reparse.
	if strings.IndexFunc(jid.User, unicode.IsSpace) != -1 || strings.IndexFunc(jid.Server, unicode.IsSpace) != -1 {
		return waTypes.EmptyJID, fmt.Errorf("ewap: JID %q contains whitespace", s)
	}
	// whatsmeow's parser consumes "." and ":" in the user part into the
	// agent/device fields. A leftover separator in the user is not
	// canonical: String() would emit it, and reparsing would interpret it
	// differently.
	if strings.ContainsAny(jid.User, ".:") {
		return waTypes.EmptyJID, fmt.Errorf("ewap: JID %q has an ambiguous user", s)
	}
	return jid, nil
}

// MustParseJID parses a JID and panics on error. It is intended for JIDs that
// are known to be valid, such as those read from our own database.
func MustParseJID(s string) JID {
	jid, err := ParseJID(s)
	if err != nil {
		panic(fmt.Errorf("ewap: invalid JID %q: %w", s, err))
	}
	return jid
}

// ParseUserJID turns a phone number into a user JID. It accepts the usual
// formatting: "+20 123 456 7890", "(201) 234-5678", and so on.
func ParseUserJID(phone string) (JID, error) {
	user, err := NormalizePhone(phone)
	if err != nil {
		return waTypes.EmptyJID, err
	}
	return waTypes.NewJID(user, waTypes.DefaultUserServer), nil
}

// NormalizePhone strips formatting from a phone number and returns its digits.
func NormalizePhone(phone string) (string, error) {
	var b strings.Builder
	for _, r := range phone {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' || r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
			// formatting, skip
		default:
			return "", fmt.Errorf("ewap: invalid phone number %q", phone)
		}
	}
	user := b.String()
	if len(user) < 5 || len(user) > 20 {
		return "", fmt.Errorf("ewap: invalid phone number %q", phone)
	}
	return user, nil
}

// Phone renders a user JID as a dialable phone number. Non-user JIDs are
// returned in their canonical string form.
func Phone(jid JID) string {
	if jid.Server == waTypes.DefaultUserServer && jid.User != "" {
		return "+" + jid.User
	}
	return jid.String()
}

// IsUser reports whether jid is a regular user JID.
func IsUser(jid JID) bool { return jid.Server == waTypes.DefaultUserServer }

// IsGroup reports whether jid is a group JID.
func IsGroup(jid JID) bool { return jid.Server == waTypes.GroupServer }

// IsBroadcast reports whether jid is a broadcast list (or the status feed).
func IsBroadcast(jid JID) bool { return jid.Server == waTypes.BroadcastServer }

// IsNewsletter reports whether jid is a newsletter/channel JID.
func IsNewsletter(jid JID) bool { return jid.Server == waTypes.NewsletterServer }
