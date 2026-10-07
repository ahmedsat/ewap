package ewap

import (
	"context"

	"github.com/ahmedsat/ewap/store"
	"github.com/ahmedsat/ewap/types"
)

// This file folds contact facts pushed by WhatsApp (push name, about text,
// picture, block state) into the local contacts table. The event that
// arrives afterwards is the same one apps get: ContactChanged tells them
// which user to re-read; the store already holds the new value.

// foldContact applies one ContactChanged to the store. It is deliberately
// forgiving: an unknown contact becomes a row, an unchanged field is a no-op,
// and a picture change alone (avatar URLs are the app's cache to fetch) needs
// no write at all.
func foldContact(ctx context.Context, st *store.SQLStore, e ContactChanged) error {
	contact, err := st.GetContact(ctx, e.User)
	if err != nil {
		return err
	}
	created := contact == nil
	if created {
		contact = &types.Contact{JID: e.User}
	}

	named := false
	if e.PushName != "" && contact.PushName != e.PushName {
		contact.PushName = e.PushName
		// Display name: a push name is the best name we have, so it wins
		// over anything older (docs/api-design.md §4.3).
		contact.Name = e.PushName
		named = true
	}
	if e.About != "" && contact.About != e.About {
		contact.About = e.About
	}
	if e.Blocked != nil && contact.Blocked != *e.Blocked {
		contact.Blocked = *e.Blocked
	}

	if created || named || e.About != "" || e.Blocked != nil {
		if err := st.UpsertContact(ctx, contact); err != nil {
			return err
		}
	}
	if named {
		// A chat row often exists before anyone knew this contact's name
		// (the first message creates it); now it can catch up.
		return st.FillChatName(ctx, e.User, contact.Name)
	}
	return nil
}
