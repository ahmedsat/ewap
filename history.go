package ewap

import (
	"context"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// This file is the read side of the library: the lists an app draws before
// it has done anything else. Everything here reads the store and returns —
// no network, no waiting (docs/api-design.md §9). Live events keep the store
// fresh; these calls never have to.

// PageOptions pages one conversation. Before walks backward (older than the
// named message), After walks forward (newer); both key off the message's
// stored timestamp, so a page window survives messages arriving while the
// user is scrolling. Limit defaults to 50.
type PageOptions struct {
	Limit  int
	Before *types.MessageID
	After  *types.MessageID
}

// ListOptions filters chat and contact lists. It is the store's type under
// the root package's name: one definition, because the query is the same
// whether an app or the library asks for it.
type ListOptions = store.ListOptions

// Chats returns the chat list, newest interaction first.
func (c *Client) Chats(ctx context.Context, opts ListOptions) ([]types.Chat, error) {
	if c.cfg.Store == nil {
		return nil, ErrNoStore
	}
	return c.cfg.Store.ListChats(ctx, opts)
}

// ChatByJID returns one chat's snapshot, or (nil, nil) when the chat is
// unknown — an unknown chat is not an error, it is an empty list of one.
func (c *Client) ChatByJID(ctx context.Context, jid types.JID) (*types.Chat, error) {
	if c.cfg.Store == nil {
		return nil, ErrNoStore
	}
	return c.cfg.Store.GetChat(ctx, jid)
}

// Messages returns a page of one conversation, newest first.
func (c *Client) Messages(ctx context.Context, chat types.JID, opts PageOptions) ([]types.Message, error) {
	if c.cfg.Store == nil {
		return nil, ErrNoStore
	}
	sopts := store.PageOptions{Limit: opts.Limit}
	if opts.Before != nil {
		sopts.BeforeID = string(*opts.Before)
	}
	if opts.After != nil {
		sopts.AfterID = string(*opts.After)
	}
	return c.cfg.Store.ListMessages(ctx, chat, sopts)
}

// Contacts returns known contacts, ordered by display name.
func (c *Client) Contacts(ctx context.Context, opts ListOptions) ([]types.Contact, error) {
	if c.cfg.Store == nil {
		return nil, ErrNoStore
	}
	return c.cfg.Store.ListContacts(ctx, opts)
}

// ContactByJID returns one contact, or (nil, nil) when unknown.
func (c *Client) ContactByJID(ctx context.Context, jid types.JID) (*types.Contact, error) {
	if c.cfg.Store == nil {
		return nil, ErrNoStore
	}
	return c.cfg.Store.GetContact(ctx, jid)
}

// ResolveName is the best display name this client already knows for a JID,
// falling back to the bare phone number. It reads the store only: a chat
// list must never stall on a directory lookup (docs/api-design.md §9).
func (c *Client) ResolveName(ctx context.Context, jid types.JID) string {
	if c.cfg.Store == nil {
		return jid.User
	}
	if contact, err := c.cfg.Store.GetContact(ctx, jid); err == nil && contact != nil {
		switch {
		case contact.Name != "":
			return contact.Name
		case contact.PushName != "":
			return contact.PushName
		}
	}
	// Groups have no contact row: their subject lives on the chat.
	if chat, err := c.cfg.Store.GetChat(ctx, jid); err == nil && chat != nil && chat.Name != "" {
		return chat.Name
	}
	return jid.User
}
