package store

// PageOptions is the store-level paging input. The public ewap.PageOptions
// (docs/api-design.md §9) carries *types.MessageID; the store keys pages by
// message ID strings so it does not depend on the root package.
type PageOptions struct {
	Limit    int    // <= 0 means 50
	BeforeID string // paginate backward (older than this message)
	AfterID  string // paginate forward
}

// ListOptions is the store-level filter for chats/contacts.
type ListOptions struct {
	Limit      int // <= 0 means a per-callsite default
	Offset     int
	Query      string // substring filter on names / JIDs
	UnreadOnly bool   // chats only
}

// boolInt converts a bool to the 0/1 SQLite stores it as. Keeping it here
// means no call site has to remember the convention.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// joinAND glues WHERE conditions together; a tiny helper so query building
// above stays readable without strings.Join noise at each call site.
func joinAND(conds []string) string {
	out := ""
	for i, c := range conds {
		if i > 0 {
			out += " AND "
		}
		out += c
	}
	return out
}
