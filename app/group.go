package app

import (
	"context"
	"slices"

	"go.mau.fi/whatsmeow/types/events"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Group struct {
	Model
	Members     []string `gorm:"type:json"`
	PrevMembers []string `gorm:"type:json"`
}

func NewGroup(db *gorm.DB, id string) (g Group, err error) {

	g.ID = id
	err = gorm.
		G[Group](db, clause.OnConflict{DoNothing: true}).
		Create(context.Background(), &g)
	if err != nil {
		return
	}

	if g.ID != "" {
		return
	}

	g, err = gorm.
		G[Group](db).
		Where("id = ?", id).
		First(context.Background())

	return
}

func (app *App) HandleGroupInfo(v *events.GroupInfo) {
	log := app.log
	log.Infof("group (%s) info is updated", v.JID)
	g, err := NewGroup(app.DB, v.JID.String())
	if err != nil {
		log.Errorf("Can not get group info: %s", err)
		return
	}

	dump := false
	defer func() {
		if dump {
			path := app.DumpEvent_(v)
			log.Errorf("group (%s) info dumped to: %s", g.ID, path)
		} else {
			err = app.DB.Save(g).Error
			if err != nil {
				log.Errorf("Can not update group info: %s", err)
				return
			}
		}
	}()

	if v.ParticipantVersionID != "" {
		log.Debugf("ParticipantVersionID is (%s)", v.ParticipantVersionID)
	}
	if v.PrevParticipantVersionID != "" {
		log.Debugf("PrevParticipantVersionID is (%s)", v.PrevParticipantVersionID)
	}

	if len(v.Leave) != 0 {
		for _, mem := range v.Leave {
			g.Members = slices.DeleteFunc(g.Members, func(s string) bool { return mem.String() == s })
			g.PrevMembers = append(g.PrevMembers, mem.String())
		}
	}

	if len(v.Join) != 0 {
		for _, mem := range v.Join {
			g.PrevMembers = slices.DeleteFunc(g.PrevMembers, func(s string) bool { return mem.String() == s })
			g.Members = append(g.Members, mem.String())
		}
	}

	if v.Name != nil {
		log.Warnf("dumping: Name is not nil: (%+v)", v.Name)
		dump = true
	}

	if v.Topic != nil {
		log.Warnf("dumping: Topic is not nil: (%+v)", v.Topic)
		dump = true
	}

	if v.Locked != nil {
		log.Warnf("dumping: Locked is not nil: (%+v)", v.Locked)
		dump = true
	}

	if v.Announce != nil {
		log.Warnf("dumping: Announce is not nil: (%+v)", v.Announce)
		dump = true
	}

	if v.Ephemeral != nil {
		log.Warnf("dumping: Ephemeral is not nil: (%+v)", v.Ephemeral)
		dump = true
	}

	if v.MembershipApprovalMode != nil {
		log.Warnf("dumping: MembershipApprovalMode is not nil: (%+v)", v.MembershipApprovalMode)
		dump = true
	}

	if v.Delete != nil {
		log.Warnf("dumping: Delete is not nil: (%+v)", v.Delete)
		dump = true
	}

	if v.Link != nil {
		log.Warnf("dumping: Link is not nil: (%+v)", v.Link)
		dump = true
	}

	if v.Unlink != nil {
		log.Warnf("dumping: Unlink is not nil: (%+v)", v.Unlink)
		dump = true
	}

	if v.NewInviteLink != nil {
		log.Warnf("dumping: NewInviteLink is not nil: (%+v)", v.NewInviteLink)
		dump = true
	}

	if v.JoinReason != "" {
		log.Debugf("JoinReason is not empty (%s)", v.JoinReason)
	}

	if len(v.Promote) != 0 {
		log.Warnf("dumping: Promote is not empty (%+v)", v.Promote)
		dump = true
	}

	if len(v.Demote) != 0 {
		log.Warnf("dumping: Demote is not empty (%+v)", v.Demote)
		dump = true
	}

	if v.Suspended {
		log.Warnf("the group is Suspended")
		dump = true
	}

	if v.Unsuspended {
		log.Warnf("the group is Unsuspended")
		dump = true
	}

	if len(v.UnknownChanges) > 0 {
		log.Warnf("UnknownChanges")
		dump = true
	}

}
