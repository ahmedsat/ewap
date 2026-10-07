package ewap

// groups.go is the group surface from api-design.md §10: a compact, safe
// subset of whatsmeow's group helpers behind ewap's own types, plus the one
// roster reader (for MentionEveryone) that needs the same plumbing.

import (
	"context"
	"fmt"
	"time"

	whatsmeow "go.mau.fi/whatsmeow"
	waTypes "go.mau.fi/whatsmeow/types"

	"github.com/ahmedsat/ewap/types"
)

// groupTransport returns a live transport after checking that group really
// is a group JID. A phone number in the wrong slot should fail here with a
// typed error instead of costing an IQ round trip (and a server error).
func groupTransport(c *Client, group types.JID) (transport, error) {
	tr := c.transport()
	if tr == nil {
		return nil, ErrNotConnected
	}
	if group.Server != waTypes.GroupServer {
		return nil, fmt.Errorf("ewap: %s is not a group: %w", group, ErrInvalidJID)
	}
	return tr, nil
}

// CreateGroup creates a group chat and returns its JID. Options are the
// message-level ones; only WithDisappearingTimer applies here, since it is a
// chat setting rather than a property of one message. The JID is returned
// even when that timer could not be applied — the group exists either way.
func (c *Client) CreateGroup(ctx context.Context, subject string, participants []types.JID, opts ...types.SendOption) (types.JID, error) {
	tr := c.transport()
	if tr == nil {
		return types.JID{}, ErrNotConnected
	}
	info, err := tr.CreateGroup(ctx, whatsmeow.ReqCreateGroup{
		Name:         subject,
		Participants: participants,
	})
	if err != nil {
		return types.JID{}, fmt.Errorf("ewap: create group: %w", err)
	}
	if info == nil || info.JID.IsEmpty() {
		return types.JID{}, fmt.Errorf("ewap: create group: %w", ErrChatNotFound)
	}

	params := types.ApplySendOptions(opts)
	if params.DisappearingTimer > 0 {
		if err := tr.SetDisappearingTimer(ctx, info.JID, params.DisappearingTimer, time.Now().UTC()); err != nil {
			return info.JID, fmt.Errorf("ewap: create group: disappearing timer: %w", err)
		}
	}

	// The chat list should show the group before its first message (or the
	// JoinedGroup event) shows up.
	if st := c.cfg.Store; st != nil {
		if err := st.UpsertChat(ctx, &types.Chat{
			JID:             info.JID,
			Name:            subject,
			Type:            types.ChatGroup,
			LastInteraction: time.Now().UTC(),
		}); err != nil {
			c.cfg.Logger.Warn("store: create group chat", "group", info.JID, "err", err)
		}
	}
	return info.JID, nil
}

// GetGroupInfo fetches a group's metadata and flattens it for UIs. The
// subject backfills the chat's display name when we do not have one yet, so
// ResolveName starts working without waiting for the next message.
func (c *Client) GetGroupInfo(ctx context.Context, group types.JID) (*types.GroupInfo, error) {
	tr, err := groupTransport(c, group)
	if err != nil {
		return nil, err
	}
	raw, err := tr.GetGroupInfo(ctx, group)
	if err != nil {
		return nil, fmt.Errorf("ewap: get group info: %w", err)
	}
	info := flattenGroupInfo(raw)
	if info == nil {
		return nil, fmt.Errorf("ewap: get group info: %w", ErrChatNotFound)
	}
	if info.Subject != "" && c.cfg.Store != nil {
		if err := c.cfg.Store.FillChatName(ctx, group, info.Subject); err != nil {
			c.cfg.Logger.Warn("store: group subject", "group", group, "err", err)
		}
	}
	return info, nil
}

// AddParticipants adds members to a group.
func (c *Client) AddParticipants(ctx context.Context, group types.JID, ids []types.JID) error {
	return c.updateGroupParticipants(ctx, group, ids, whatsmeow.ParticipantChangeAdd, "add participants")
}

// RemoveParticipants removes members from a group (admins only).
func (c *Client) RemoveParticipants(ctx context.Context, group types.JID, ids []types.JID) error {
	return c.updateGroupParticipants(ctx, group, ids, whatsmeow.ParticipantChangeRemove, "remove participants")
}

// PromoteParticipants makes members admins.
func (c *Client) PromoteParticipants(ctx context.Context, group types.JID, ids []types.JID) error {
	return c.updateGroupParticipants(ctx, group, ids, whatsmeow.ParticipantChangePromote, "promote participants")
}

// DemoteParticipants strips admin rights from members.
func (c *Client) DemoteParticipants(ctx context.Context, group types.JID, ids []types.JID) error {
	return c.updateGroupParticipants(ctx, group, ids, whatsmeow.ParticipantChangeDemote, "demote participants")
}

func (c *Client) updateGroupParticipants(ctx context.Context, group types.JID, ids []types.JID, action whatsmeow.ParticipantChange, what string) error {
	tr, err := groupTransport(c, group)
	if err != nil {
		return err
	}
	if _, err := tr.UpdateGroupParticipants(ctx, group, ids, action); err != nil {
		return fmt.Errorf("ewap: %s: %w", what, err)
	}
	return nil
}

// SetGroupSubject renames a group. The chat list picks the new name up from
// the same event the phone gets, but writing it here means a UI that calls
// SetGroupSubject sees the result without waiting for a round trip back.
func (c *Client) SetGroupSubject(ctx context.Context, group types.JID, subject string) error {
	tr, err := groupTransport(c, group)
	if err != nil {
		return err
	}
	if err := tr.SetGroupName(ctx, group, subject); err != nil {
		return fmt.Errorf("ewap: set group subject: %w", err)
	}
	if st := c.cfg.Store; st != nil {
		if err := st.FillChatName(ctx, group, subject); err != nil {
			c.cfg.Logger.Warn("store: group subject", "group", group, "err", err)
		}
	}
	return nil
}

// SetGroupTopic sets a group's description. previousID/newID thread the
// change to the previous topic; upstream fetches the current one and
// generates an id when they are empty, which is always the case here.
func (c *Client) SetGroupTopic(ctx context.Context, group types.JID, topic string) error {
	tr, err := groupTransport(c, group)
	if err != nil {
		return err
	}
	if err := tr.SetGroupTopic(ctx, group, "", "", topic); err != nil {
		return fmt.Errorf("ewap: set group topic: %w", err)
	}
	return nil
}

// SetGroupPhoto replaces a group's picture with a PNG.
func (c *Client) SetGroupPhoto(ctx context.Context, group types.JID, png []byte) error {
	tr, err := groupTransport(c, group)
	if err != nil {
		return err
	}
	if _, err := tr.SetGroupPhoto(ctx, group, png); err != nil {
		return fmt.Errorf("ewap: set group photo: %w", err)
	}
	return nil
}

// JoinGroupWithLink joins a group from an invite link and returns its JID.
func (c *Client) JoinGroupWithLink(ctx context.Context, code string) (types.JID, error) {
	tr := c.transport()
	if tr == nil {
		return types.JID{}, ErrNotConnected
	}
	group, err := tr.JoinGroupWithLink(ctx, code)
	if err != nil {
		return types.JID{}, fmt.Errorf("ewap: join group: %w", err)
	}
	// Same reason as CreateGroup: show the chat before its first message.
	if st := c.cfg.Store; st != nil {
		if err := st.UpsertChat(ctx, &types.Chat{
			JID: group, Type: types.ChatGroup, LastInteraction: time.Now().UTC(),
		}); err != nil {
			c.cfg.Logger.Warn("store: join group chat", "group", group, "err", err)
		}
	}
	return group, nil
}

// GetGroupInviteLink returns the group's invite link. reset=false keeps the
// link the phone already has, so a shared invite does not stop working.
func (c *Client) GetGroupInviteLink(ctx context.Context, group types.JID) (string, error) {
	tr, err := groupTransport(c, group)
	if err != nil {
		return "", err
	}
	link, err := tr.GetGroupInviteLink(ctx, group, false)
	if err != nil {
		return "", fmt.Errorf("ewap: get invite link: %w", err)
	}
	return link, nil
}

// LeaveGroup makes us leave the group.
func (c *Client) LeaveGroup(ctx context.Context, group types.JID) error {
	tr, err := groupTransport(c, group)
	if err != nil {
		return err
	}
	if err := tr.LeaveGroup(ctx, group); err != nil {
		return fmt.Errorf("ewap: leave group: %w", err)
	}
	return nil
}

// groupParticipants expands a group's roster — what MentionEveryone needs.
func (c *Client) groupParticipants(ctx context.Context, group types.JID) ([]types.JID, error) {
	info, err := c.GetGroupInfo(ctx, group)
	if err != nil {
		return nil, err
	}
	ids := make([]types.JID, 0, len(info.Participants))
	for _, p := range info.Participants {
		ids = append(ids, p.JID)
	}
	return ids, nil
}

// flattenGroupInfo converts whatsmeow's group snapshot into the JSON-safe
// model apps get. It lives here rather than in types/ so that package stays
// pure data (AGENTS.md), and it returns nil for an empty answer instead of
// handing back a pointer to a half-built struct.
func flattenGroupInfo(raw *waTypes.GroupInfo) *types.GroupInfo {
	if raw == nil {
		return nil
	}
	out := &types.GroupInfo{
		JID:                  raw.JID,
		Owner:                raw.OwnerJID,
		Subject:              raw.GroupName.Name,
		Topic:                raw.GroupTopic.Topic,
		Locked:               raw.GroupLocked.IsLocked,
		Announce:             raw.GroupAnnounce.IsAnnounce,
		Created:              raw.GroupCreated,
		ParticipantVersionID: raw.ParticipantVersionID,
		ParticipantCount:     raw.ParticipantCount,
	}
	if out.ParticipantCount == 0 {
		out.ParticipantCount = len(raw.Participants)
	}
	out.Participants = make([]types.GroupParticipant, 0, len(raw.Participants))
	for _, p := range raw.Participants {
		out.Participants = append(out.Participants, types.GroupParticipant{
			JID:         p.JID,
			PhoneNumber: p.PhoneNumber,
			Admin:       p.IsAdmin || p.IsSuperAdmin,
			SuperAdmin:  p.IsSuperAdmin,
			DisplayName: p.DisplayName,
		})
	}
	return out
}
