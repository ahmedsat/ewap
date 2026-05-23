package app

import (
	"context"
	"fmt"
	"os"
	"path"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type DownloadableMessage interface {
	GetDirectPath() string
	GetFileEncSHA256() []byte
	GetFileSHA256() []byte
	GetMediaKey() []byte
	GetURL() string
}

type MessageType string

const (
	MessageTypeHeaderOnly          MessageType = ""
	MessageTypeConversation        MessageType = "conversation"
	MessageTypeImage               MessageType = "image"
	MessageTypeExtendedTextMessage MessageType = "extendedTextMessage"
	MessageTypeReactionMessage     MessageType = "reactionMessage"
	MessageTypeDocument            MessageType = "document"
	MessageTypeAudio               MessageType = "audio"
	MessageTypeVideo               MessageType = "video"
	MessageTypeUndecryptable       MessageType = "undecryptable"
	MessageTypeAlbum               MessageType = "album"
	MessageTypeContact             MessageType = "contact"
	MessageTypeSticker             MessageType = "sticker"
)

type MessageHeader struct {
	Model
	Chat          string
	Sender        string
	IsGroup       bool
	Timestamp     time.Time
	Type          MessageType
	DeliveredAt   time.Time
	SenderAt      time.Time
	RetryAt       time.Time
	ReadAt        time.Time
	ReadSelfAt    time.Time
	PlayedAt      time.Time
	PlayedSelfAt  time.Time
	ServerErrorAt time.Time
	InactiveAt    time.Time
	PeerMsgAt     time.Time
	HistorySyncAt time.Time
	PinInChat     int32
}

type ContextInfo struct {
	Model
	Expiration                               *uint32
	EphemeralSettingTimestamp                *int64
	DisappearingModeInitiator                *waE2E.DisappearingMode_Initiator
	DisappearingModeTrigger                  *waE2E.DisappearingMode_Trigger
	DisappearingModeInitiatedByMe            *bool
	FeatureEligibilitiesCannotBeReactedTo    *bool
	FeatureEligibilitiesCannotBeRanked       *bool
	FeatureEligibilitiesCanRequestFeedback   *bool
	FeatureEligibilitiesCanBeReshared        *bool
	FeatureEligibilitiesCanReceiveMultiReact *bool
	PairedMediaType                          *waE2E.ContextInfo_PairedMediaType
	StatusSourceType                         *waE2E.ContextInfo_StatusSourceType
	IsForwarded                              *bool
	ForwardOrigin                            *waE2E.ContextInfo_ForwardOrigin
	StanzaID                                 *string
	Participant                              *string
	QuotedMessageConversation                *string
	MentionedJID                             []string `gorm:"type:json"`
	RemoteJID                                *string
}

func UpdateMessageType(db *gorm.DB, id string, typ MessageType) error {
	h, err := gorm.G[MessageHeader](db).Where("id = ?", id).First(context.Background())
	if err != nil {
		return err
	}

	if h.Type != typ &&
		h.Type != MessageTypeHeaderOnly &&
		h.Type != MessageTypeUndecryptable {
		return fmt.Errorf("message type (%s) can not br updated", h.Type)
	}

	if h.Type == typ {
		return nil
	}

	h.Type = typ

	i, err := gorm.G[MessageHeader](db).Where("id = ?", id).Update(context.Background(), "type", typ)
	if err != nil {
		return err
	}
	Assert(i == 1, "effected rows should be 1 but we got %d", i)

	return nil
}

func NewMessageHeaderFromInfo(db *gorm.DB, info types.MessageInfo) (h MessageHeader, err error) {

	id := CreateMessageID(info.Chat.String(), info.ID)

	h.ID = id
	h.Chat = info.Chat.String()
	h.Sender = info.Sender.String()
	h.IsGroup = info.IsGroup
	h.Timestamp = info.Timestamp

	err = gorm.
		G[MessageHeader](db, clause.OnConflict{DoNothing: true}).
		Create(context.Background(), &h)

	if err != nil {
		return
	}

	if h.ID != "" {
		return
	}

	h, err = gorm.
		G[MessageHeader](db).
		Where("id = ?", id).
		First(context.Background())

	return
}

func (app *App) HandleReceipt(v *events.Receipt) {
	log := app.log
	dump := false

	info := types.MessageInfo{
		MessageSource: v.MessageSource,
	}

	for _, id := range v.MessageIDs {
		info.ID = id
		h, err := NewMessageHeaderFromInfo(app.DB, info)
		if err != nil {
			log.Errorf("can not create the message header for id (%s) %s", id, err)
			dump = true
		}

		switch v.Type {
		case types.ReceiptTypeDelivered:
			h.DeliveredAt = v.Timestamp
		case types.ReceiptTypeSender:
			h.SenderAt = v.Timestamp
		case types.ReceiptTypeRetry:
			h.RetryAt = v.Timestamp
		case types.ReceiptTypeRead:
			h.ReadAt = v.Timestamp
		case types.ReceiptTypeReadSelf:
			h.ReadSelfAt = v.Timestamp
		case types.ReceiptTypePlayed:
			h.PlayedAt = v.Timestamp
		case types.ReceiptTypePlayedSelf:
			h.PlayedSelfAt = v.Timestamp
		case types.ReceiptTypeServerError:
			h.ServerErrorAt = v.Timestamp
		case types.ReceiptTypeInactive:
			h.InactiveAt = v.Timestamp
		case types.ReceiptTypePeerMsg:
			h.PeerMsgAt = v.Timestamp
		case types.ReceiptTypeHistorySync:
			h.HistorySyncAt = v.Timestamp
		default:
			log.Errorf("unknown recept type (%s)", v.Type)
			dump = true
		}

		err = app.DB.Save(&h).Error
		if err != nil {
			log.Errorf("can not update the header: %s", err)
			dump = true
		}
	}

	if dump {
		path := app.DumpEvent_(v)
		log.Errorf("recept dumped to: %s", path)
	}

}

func CreateMessageID(chat string, id types.MessageID) string {
	return fmt.Sprintf("%s-%s", chat, id)
}

func (app *App) HandleMessage(v *events.Message) {

	log := app.log
	info := v.Info
	msg := v.Message

	log.Infof("events.Message: form (%s) chat (%s)", info.Sender, info.Chat)
	var dump = false

	defer func() {

		if dump {
			path := app.DumpEvent_(v)
			log.Errorf("message dumped to: %s", path)
		}
	}()

	header, err := NewMessageHeaderFromInfo(app.DB, info)
	if err != nil {
		log.Errorf("can not create message header: %s", err)
		dump = true
		return
	}

	if info.Type != "" {
		log.Debugf("info.Type (%s)", info.Type)
	}

	if info.Category != "" {
		log.Debugf("info.Category is (%s)", info.Category)
	}

	if info.Edit != "" {
		log.Debugf("info.Edit is not empty (%s) you may need to handel it", info.Edit)
	}

	if v.IsEphemeral {
		log.Warnf("dumping: the message IsEphemeral, you may need to handel it")
		dump = true
	}

	if v.IsViewOnce {
		log.Warnf("dumping: the message IsViewOnce, you may need to handel it")
		dump = true
	}

	if v.IsViewOnceV2 {
		log.Warnf("dumping: the message IsViewOnceV2, you may need to handel it")
		dump = true
	}

	if v.IsViewOnceV2Extension {
		log.Warnf("dumping: the message IsViewOnceV2Extension, you may need to handel it")
		dump = true
	}

	if v.IsLottieSticker {
		log.Warnf("dumping: the message IsLottieSticker, you may need to handel it")
		dump = true
	}

	if v.IsBotInvoke {
		log.Warnf("dumping: the message IsBotInvoke, you may need to handel it")
		dump = true
	}

	if v.IsEdit {
		log.Warnf("dumping: the message IsEdit, you may need to handel it")
		dump = true
	}

	if msg.MessageContextInfo != nil {

		if msg.MessageContextInfo.DeviceListMetadata != nil {
			log.Debugf("msg.MessageContextInfo.DeviceListMetadata is ignored")
		}

		if msg.MessageContextInfo.DeviceListMetadataVersion != nil {
			log.Debugf("msg.MessageContextInfo.DeviceListMetadataVersion is ignored")
		}

		if msg.MessageContextInfo.MessageSecret != nil {
			log.Debugf("msg.MessageContextInfo.MessageSecret is ignored")
		}
		if msg.MessageContextInfo.PaddingBytes != nil {
			log.Warnf("dumping: msg.MessageContextInfo.PaddingBytes is not nil")
			dump = true
		}
		if msg.MessageContextInfo.BotMessageSecret != nil {
			log.Warnf("dumping: msg.MessageContextInfo.BotMessageSecret is not nil")
			dump = true
		}

		if msg.MessageContextInfo.BotMetadata != nil {
			log.Debugf("msg.MessageContextInfo.BotMetadata is ignored")
		}

		if msg.MessageContextInfo.ReportingTokenVersion != nil {
			log.Warnf("dumping: msg.MessageContextInfo.ReportingTokenVersion is not nil")
			dump = true
		}

		if msg.MessageContextInfo.MessageAddOnExpiryType != nil {
			log.Debugf("msg.MessageContextInfo.MessageAddOnExpiryType is %v", msg.MessageContextInfo.MessageAddOnExpiryType)
		}
		if msg.MessageContextInfo.MessageAddOnDurationInSecs != nil {
			log.Debugf("msg.MessageContextInfo.MessageAddOnDurationInSecs is %v", msg.MessageContextInfo.MessageAddOnDurationInSecs)
		}

		if msg.MessageContextInfo.MessageAssociation != nil {
			log.Warnf("dumping: msg.MessageContextInfo.MessageAssociation is not nil")
			dump = true
		}
		if msg.MessageContextInfo.CapiCreatedGroup != nil {
			log.Warnf("dumping: msg.MessageContextInfo.CapiCreatedGroup is not nil")
			dump = true
		}
		if msg.MessageContextInfo.SupportPayload != nil {
			log.Warnf("dumping: msg.MessageContextInfo.SupportPayload is not nil")
			dump = true
		}
		if msg.MessageContextInfo.LimitSharing != nil {
			log.Warnf("dumping: msg.MessageContextInfo.LimitSharing is not nil")
			dump = true
		}

		if msg.MessageContextInfo.LimitSharingV2 != nil {
			log.Debugf("msg.MessageContextInfo.LimitSharingV2 is ignored")
		}

		if msg.MessageContextInfo.ThreadID != nil {
			log.Debugf("when having a chain of replays `ThreadID` holds the first message of the thread")
		}
		if msg.MessageContextInfo.WeblinkRenderConfig != nil {
			log.Warnf("dumping: msg.MessageContextInfo.WeblinkRenderConfig is not nil")
			dump = true
		}

	}

	if msg.Conversation != nil && !app.Conversation(msg.Conversation, header) {
		dump = true
	}

	if msg.SenderKeyDistributionMessage != nil {
		log.Debugf("msg.SenderKeyDistributionMessage is ignored")
	}

	if msg.ImageMessage != nil && !app.ImageMessage(msg.ImageMessage, header) {
		dump = true
	}

	if msg.StickerMessage != nil && !app.HandleStickerMessage(msg.StickerMessage, header) {
		dump = true
	}

	if msg.ContactMessage != nil && !app.ContactMessage(msg.ContactMessage, header) {
		dump = true
	}

	if msg.LocationMessage != nil {
		log.Warnf("dumping: msg.LocationMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ExtendedTextMessage != nil && !app.ExtendedTextMessage(msg.ExtendedTextMessage, header) {
		dump = true
	}

	if msg.DocumentMessage != nil && !app.DocumentMessage(msg.DocumentMessage, header) {
		dump = true
	}

	if msg.AudioMessage != nil && !app.AudioMessage(msg.AudioMessage, header) {
		dump = true
	}

	if msg.VideoMessage != nil && !app.VideoMessage(msg.VideoMessage, header) {
		dump = true
	}

	if msg.Call != nil {
		log.Warnf("dumping: msg.Call is not empty, you may need to handel it")
		dump = true
	}

	if msg.Chat != nil {
		log.Warnf("dumping: msg.Chat is not empty, you may need to handel it")
		dump = true
	}

	if msg.ProtocolMessage != nil {
		log.Debugf("msg.ProtocolMessage is ignored")
	}

	if msg.ContactsArrayMessage != nil {
		log.Warnf("dumping: msg.ContactsArrayMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.HighlyStructuredMessage != nil {
		log.Warnf("dumping: msg.HighlyStructuredMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.FastRatchetKeySenderKeyDistributionMessage != nil {
		log.Warnf("dumping: msg.FastRatchetKeySenderKeyDistributionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.SendPaymentMessage != nil {
		log.Warnf("dumping: msg.SendPaymentMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.LiveLocationMessage != nil {
		log.Warnf("dumping: msg.LiveLocationMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.RequestPaymentMessage != nil {
		log.Warnf("dumping: msg.RequestPaymentMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.DeclinePaymentRequestMessage != nil {
		log.Warnf("dumping: msg.DeclinePaymentRequestMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.CancelPaymentRequestMessage != nil {
		log.Warnf("dumping: msg.CancelPaymentRequestMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.TemplateMessage != nil {
		log.Warnf("dumping: msg.TemplateMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.GroupInviteMessage != nil {
		log.Warnf("dumping: msg.GroupInviteMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.TemplateButtonReplyMessage != nil {
		log.Warnf("dumping: msg.TemplateButtonReplyMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ProductMessage != nil {
		log.Warnf("dumping: msg.ProductMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.DeviceSentMessage != nil {
		log.Warnf("dumping: msg.DeviceSentMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ListMessage != nil {
		log.Warnf("dumping: msg.ListMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ViewOnceMessage != nil {
		log.Warnf("dumping: msg.ViewOnceMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.OrderMessage != nil {
		log.Warnf("dumping: msg.OrderMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ListResponseMessage != nil {
		log.Warnf("dumping: msg.ListResponseMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.EphemeralMessage != nil {
		log.Warnf("dumping: msg.EphemeralMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.InvoiceMessage != nil {
		log.Warnf("dumping: msg.InvoiceMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ButtonsMessage != nil {
		log.Warnf("dumping: msg.ButtonsMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ButtonsResponseMessage != nil {
		log.Warnf("dumping: msg.ButtonsResponseMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PaymentInviteMessage != nil {
		log.Warnf("dumping: msg.PaymentInviteMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.InteractiveMessage != nil {
		log.Warnf("dumping: msg.InteractiveMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ReactionMessage != nil && !app.ReactionMessage(msg.ReactionMessage, header) {
		dump = true
	}

	if msg.StickerSyncRmrMessage != nil {
		log.Warnf("dumping: msg.StickerSyncRmrMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.InteractiveResponseMessage != nil {
		log.Warnf("dumping: msg.InteractiveResponseMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollCreationMessage != nil {
		log.Warnf("dumping: msg.PollCreationMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollUpdateMessage != nil {
		log.Warnf("msg.PollUpdateMessage is ignored")
	}

	if msg.KeepInChatMessage != nil {
		log.Warnf("dumping: msg.KeepInChatMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.DocumentWithCaptionMessage != nil {
		log.Warnf("dumping: msg.DocumentWithCaptionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.RequestPhoneNumberMessage != nil {
		log.Warnf("dumping: msg.RequestPhoneNumberMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ViewOnceMessageV2 != nil {
		log.Warnf("dumping: msg.ViewOnceMessageV2 is not empty, you may need to handel it")
		dump = true
	}

	if msg.EncReactionMessage != nil {
		log.Warnf("dumping: msg.EncReactionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.EditedMessage != nil {
		log.Warnf("dumping: msg.EditedMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.ViewOnceMessageV2Extension != nil {
		log.Warnf("dumping: msg.ViewOnceMessageV2Extension is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollCreationMessageV2 != nil {
		log.Warnf("dumping: msg.PollCreationMessageV2 is not empty, you may need to handel it")
		dump = true
	}

	if msg.ScheduledCallCreationMessage != nil {
		log.Warnf("dumping: msg.ScheduledCallCreationMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.GroupMentionedMessage != nil {
		log.Warnf("dumping: msg.GroupMentionedMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PinInChatMessage != nil && !app.PinInChatMessage(msg.PinInChatMessage) {
		dump = true
	}

	if msg.PollCreationMessageV3 != nil {
		log.Warnf("dumping: msg.PollCreationMessageV3 is not empty, you may need to handel it")
		dump = true
	}

	if msg.ScheduledCallEditMessage != nil {
		log.Warnf("dumping: msg.ScheduledCallEditMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PtvMessage != nil {
		log.Warnf("dumping: msg.PtvMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.BotInvokeMessage != nil {
		log.Warnf("dumping: msg.BotInvokeMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.CallLogMesssage != nil {
		log.Warnf("dumping: msg.CallLogMesssage is not empty, you may need to handel it")
		dump = true
	}

	if msg.MessageHistoryBundle != nil {
		log.Warnf("dumping: msg.MessageHistoryBundle is not empty, you may need to handel it")
		dump = true
	}

	if msg.EncCommentMessage != nil {
		log.Warnf("dumping: msg.EncCommentMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.BcallMessage != nil {
		log.Warnf("dumping: msg.BcallMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.LottieStickerMessage != nil {
		log.Warnf("dumping: msg.LottieStickerMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.EventMessage != nil {
		log.Warnf("dumping: msg.EventMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.EncEventResponseMessage != nil {
		log.Warnf("dumping: msg.EncEventResponseMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.CommentMessage != nil {
		log.Warnf("dumping: msg.CommentMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.NewsletterAdminInviteMessage != nil {
		log.Warnf("dumping: msg.NewsletterAdminInviteMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PlaceholderMessage != nil {
		log.Warnf("dumping: msg.PlaceholderMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.SecretEncryptedMessage != nil {
		log.Debugf("msg.SecretEncryptedMessage is ignored")
	}

	if msg.AlbumMessage != nil && !app.IsAlbumMessage(msg.AlbumMessage, header) {
		dump = true
	}

	if msg.EventCoverImage != nil {
		log.Warnf("dumping: msg.EventCoverImage is not empty, you may need to handel it")
		dump = true
	}

	if msg.StickerPackMessage != nil {
		log.Warnf("dumping: msg.StickerPackMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.StatusMentionMessage != nil {
		log.Warnf("dumping: msg.StatusMentionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollResultSnapshotMessage != nil {
		log.Warnf("dumping: msg.PollResultSnapshotMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollCreationOptionImageMessage != nil {
		log.Warnf("dumping: msg.PollCreationOptionImageMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.AssociatedChildMessage != nil {
		log.Warnf("dumping: msg.AssociatedChildMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.GroupStatusMentionMessage != nil {
		log.Warnf("dumping: msg.GroupStatusMentionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollCreationMessageV4 != nil {
		log.Warnf("dumping: msg.PollCreationMessageV4 is not empty, you may need to handel it")
		dump = true
	}

	if msg.StatusAddYours != nil {
		log.Warnf("dumping: msg.StatusAddYours is not empty, you may need to handel it")
		dump = true
	}

	if msg.GroupStatusMessage != nil {
		log.Warnf("dumping: msg.GroupStatusMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.RichResponseMessage != nil {
		log.Debugf("msg.RichResponseMessage is an ai thing, we ignore it for now")
	}

	if msg.StatusNotificationMessage != nil {
		log.Warnf("dumping: msg.StatusNotificationMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.LimitSharingMessage != nil {
		log.Warnf("dumping: msg.LimitSharingMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.BotTaskMessage != nil {
		log.Warnf("dumping: msg.BotTaskMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.QuestionMessage != nil {
		log.Warnf("dumping: msg.QuestionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.MessageHistoryNotice != nil {
		log.Warnf("dumping: msg.MessageHistoryNotice is not empty, you may need to handel it")
		dump = true
	}

	if msg.GroupStatusMessageV2 != nil {
		log.Warnf("dumping: msg.GroupStatusMessageV2 is not empty, you may need to handel it")
		dump = true
	}

	if msg.BotForwardedMessage != nil {
		log.Warnf("dumping: msg.BotForwardedMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.StatusQuestionAnswerMessage != nil {
		log.Warnf("dumping: msg.StatusQuestionAnswerMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.QuestionReplyMessage != nil {
		log.Warnf("dumping: msg.QuestionReplyMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.QuestionResponseMessage != nil {
		log.Warnf("dumping: msg.QuestionResponseMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.StatusQuotedMessage != nil {
		log.Warnf("dumping: msg.StatusQuotedMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.StatusStickerInteractionMessage != nil {
		log.Warnf("dumping: msg.StatusStickerInteractionMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollCreationMessageV5 != nil {
		log.Warnf("dumping: msg.PollCreationMessageV5 is not empty, you may need to handel it")
		dump = true
	}

	if msg.NewsletterFollowerInviteMessageV2 != nil {
		log.Warnf("dumping: msg.NewsletterFollowerInviteMessageV2 is not empty, you may need to handel it")
		dump = true
	}

	if msg.PollResultSnapshotMessageV3 != nil {
		log.Warnf("dumping: msg.PollResultSnapshotMessageV3 is not empty, you may need to handel it")
		dump = true
	}

	if msg.NewsletterAdminProfileMessage != nil {
		log.Warnf("dumping: msg.NewsletterAdminProfileMessage is not empty, you may need to handel it")
		dump = true
	}

	if msg.NewsletterAdminProfileMessageV2 != nil {
		log.Warnf("dumping: msg.NewsletterAdminProfileMessageV2 is not empty, you may need to handel it")
		dump = true
	}

}

type ContactMessage struct {
	Model
	DisplayName *string
	Vcard       *string
}

func (app *App) ContactMessage(message *waE2E.ContactMessage, header MessageHeader) bool {
	log := app.log
	err := UpdateMessageType(app.DB, header.ID, MessageTypeContact)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	contact := &ContactMessage{
		Model:       Model{ID: header.ID},
		DisplayName: message.DisplayName,
		Vcard:       message.Vcard,
	}

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	err = app.DB.Create(contact).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return ok
}

func (app *App) PinInChatMessage(message *waE2E.PinInChatMessage) bool {
	log := app.log
	key := message.Key

	if key.RemoteJID == nil {
		log.Errorf("key.RemoteJID is nil")
		return false
	}

	if key.ID == nil {
		log.Errorf("key.ID is nil")
		return false
	}

	if message.Type == nil {
		log.Errorf("message.Type is nil")
		return false
	}

	id := CreateMessageID(*key.RemoteJID, *key.ID)

	n, err := gorm.G[MessageHeader](app.DB).Where("id = ?", id).Update(context.Background(), "pinInChat", message.Type)
	if err != nil {
		log.Errorf("can not get message (%s):%s", id, err)
		return false
	}

	Assert(n == 1, "effected rows should be 1 we got (%d)", n)

	return true
}

type AlbumMessage struct {
	Model
	ExpectedImageCount *uint32
	ExpectedVideoCount *uint32
}

func (app *App) IsAlbumMessage(message *waE2E.AlbumMessage, header MessageHeader) bool {
	log := app.log
	err := UpdateMessageType(app.DB, header.ID, MessageTypeAlbum)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	album := &AlbumMessage{
		Model:              Model{ID: header.ID},
		ExpectedImageCount: message.ExpectedImageCount,
		ExpectedVideoCount: message.ExpectedVideoCount,
	}

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	err = app.DB.Create(album).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return ok
}

type Conversation struct {
	Model
	Text *string
}

func (app *App) Conversation(message *string, header MessageHeader) bool {
	log := app.log
	err := UpdateMessageType(app.DB, header.ID, MessageTypeReactionMessage)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	conversation := &Conversation{
		Model: Model{ID: header.ID},
		Text:  message,
	}

	err = app.DB.Create(conversation).Error
	if err != nil {
		switch err {
		default:
			log.Errorf("app.DB.Create (%T): %s", err, err)
			return false
		}
	}

	return true

}

type ReactionMessage struct {
	Model
	MessageID string
	Text      *string
}

func (app *App) ReactionMessage(message *waE2E.ReactionMessage, header MessageHeader) bool {
	log := app.log
	err := UpdateMessageType(app.DB, header.ID, MessageTypeReactionMessage)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	id := CreateMessageID(header.Chat, *message.Key.ID)

	if message.GroupingKey != nil {
		log.Warnf("message.GroupingKey is not nil")
		return false
	}

	reactionMessage := &ReactionMessage{
		Model:     Model{ID: header.ID},
		MessageID: id,
		Text:      message.Text,
	}

	err = app.DB.Create(reactionMessage).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return true
}

type ExtendedTextMessage struct {
	Model
	Text                  *string
	Description           *string
	Title                 *string
	MatchedText           *string
	JPEGThumbnail         []byte
	PreviewType           *waE2E.ExtendedTextMessage_PreviewType
	InviteLinkGroupTypeV2 *waE2E.ExtendedTextMessage_InviteLinkGroupType
	TextArgb              *uint32
	BackgroundArgb        *uint32
	Font                  *waE2E.ExtendedTextMessage_FontType
}

func (app *App) ExtendedTextMessage(message *waE2E.ExtendedTextMessage, header MessageHeader) bool {
	log := app.log
	err := UpdateMessageType(app.DB, header.ID, MessageTypeExtendedTextMessage)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	extendedTextMessage := &ExtendedTextMessage{
		Model:                 Model{ID: header.ID},
		Text:                  message.Text,
		JPEGThumbnail:         message.JPEGThumbnail,
		PreviewType:           message.PreviewType,
		MatchedText:           message.MatchedText,
		InviteLinkGroupTypeV2: message.InviteLinkGroupTypeV2,
		TextArgb:              message.TextArgb,
		BackgroundArgb:        message.BackgroundArgb,
		Font:                  message.Font,
		Description:           message.Description,
		Title:                 message.Title,
	}

	ok := true

	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	if message.DoNotPlayInline != nil {
		log.Warnf("ExtendedTextMessage.DoNotPlayInline is not nil")
		ok = false
	}

	if message.ThumbnailDirectPath != nil {
		log.Warnf("ExtendedTextMessage.ThumbnailDirectPath is not nil")
		ok = false
	}

	if message.ThumbnailSHA256 != nil {
		log.Warnf("ExtendedTextMessage.ThumbnailSHA256 is not nil")
		ok = false
	}

	if message.ThumbnailEncSHA256 != nil {
		log.Warnf("ExtendedTextMessage.ThumbnailEncSHA256 is not nil")
		ok = false
	}

	if message.MediaKey != nil {
		log.Warnf("ExtendedTextMessage.MediaKey is not nil")
		ok = false
	}

	if message.MediaKeyTimestamp != nil {
		log.Warnf("ExtendedTextMessage.MediaKeyTimestamp is not nil")
		ok = false
	}

	if message.ThumbnailHeight != nil {
		log.Warnf("ExtendedTextMessage.ThumbnailHeight is not nil")
		ok = false
	}

	if message.ThumbnailWidth != nil {
		log.Warnf("ExtendedTextMessage.ThumbnailWidth is not nil")
		ok = false
	}

	if message.InviteLinkGroupType != nil {
		log.Warnf("ExtendedTextMessage.InviteLinkGroupType is not nil")
		ok = false
	}

	if message.InviteLinkParentGroupSubjectV2 != nil {
		log.Warnf("ExtendedTextMessage.InviteLinkParentGroupSubjectV2 is not nil")
		ok = false
	}

	if message.InviteLinkParentGroupThumbnailV2 != nil {
		log.Warnf("ExtendedTextMessage.InviteLinkParentGroupThumbnailV2 is not nil")
		ok = false
	}

	if message.ViewOnce != nil {
		log.Warnf("ExtendedTextMessage.ViewOnce is not nil")
		ok = false
	}

	if message.VideoHeight != nil {
		log.Warnf("ExtendedTextMessage.VideoHeight is not nil")
		ok = false
	}

	if message.VideoWidth != nil {
		log.Warnf("ExtendedTextMessage.VideoWidth is not nil")
		ok = false
	}

	if message.FaviconMMSMetadata != nil {
		log.Warnf("ExtendedTextMessage.FaviconMMSMetadata is not nil")
		ok = false
	}

	if message.LinkPreviewMetadata != nil {
		log.Warnf("ExtendedTextMessage.LinkPreviewMetadata is not nil")
		ok = false
	}

	if message.PaymentLinkMetadata != nil {
		log.Warnf("ExtendedTextMessage.PaymentLinkMetadata is not nil")
		ok = false
	}

	if message.EndCardTiles != nil {
		log.Warnf("ExtendedTextMessage.EndCardTiles is not nil")
		ok = false
	}

	if message.VideoContentURL != nil {
		log.Warnf("ExtendedTextMessage.VideoContentURL is not nil")
		ok = false
	}

	if message.MusicMetadata != nil {
		log.Warnf("ExtendedTextMessage.MusicMetadata is not nil")
		ok = false
	}

	if message.PaymentExtendedMetadata != nil {
		log.Warnf("ExtendedTextMessage.PaymentExtendedMetadata is not nil")
		ok = false
	}

	if ok {
		err = app.DB.Create(extendedTextMessage).Error
		if err != nil {
			log.Errorf("app.DB.Create: %s", err)
			return false
		}
	}

	return ok

}

func (app *App) MessageContextInfo(id string, info *waE2E.ContextInfo) bool {

	log := app.log

	ctx := ContextInfo{
		Model:                     Model{ID: id},
		Expiration:                info.Expiration,
		EphemeralSettingTimestamp: info.EphemeralSettingTimestamp,
		StanzaID:                  info.StanzaID,
		PairedMediaType:           info.PairedMediaType,
		StatusSourceType:          info.StatusSourceType,
		ForwardOrigin:             info.ForwardOrigin,
		IsForwarded:               info.IsForwarded,
		Participant:               info.Participant,
		MentionedJID:              info.MentionedJID,
		RemoteJID:                 info.RemoteJID,
	}

	ok := true

	if info.QuotedMessage != nil {
		// quoted message is a message, it should be saved separately
		log.Debugf("info.QuotedMessage is not nil, it should be saved separately")
	}

	if info.DisappearingMode != nil {
		ctx.DisappearingModeInitiator = info.DisappearingMode.Initiator
		ctx.DisappearingModeTrigger = info.DisappearingMode.Trigger
		ctx.DisappearingModeInitiatedByMe = info.DisappearingMode.InitiatedByMe
		if info.DisappearingMode.InitiatorDeviceJID != nil {
			log.Warnf("info.DisappearingMode.InitiatorDeviceJID is not nil")
			ok = false
		}

	}

	if info.FeatureEligibilities != nil {
		fe := info.FeatureEligibilities
		ctx.FeatureEligibilitiesCannotBeReactedTo = fe.CannotBeReactedTo
		ctx.FeatureEligibilitiesCannotBeRanked = fe.CannotBeRanked
		ctx.FeatureEligibilitiesCanRequestFeedback = fe.CanRequestFeedback
		ctx.FeatureEligibilitiesCanBeReshared = fe.CanBeReshared
		ctx.FeatureEligibilitiesCanReceiveMultiReact = fe.CanReceiveMultiReact
	}

	if info.ConversionSource != nil {
		log.Warnf("info.ConversionSource is not nil")
		ok = false
	}
	if info.ConversionData != nil {
		log.Warnf("info.ConversionData is not nil")
		ok = false
	}
	if info.ConversionDelaySeconds != nil {
		log.Warnf("info.ConversionDelaySeconds is not nil")
		ok = false
	}
	if info.ForwardingScore != nil {
		log.Debugf("info.ForwardingScore is ignored")
	}

	if info.QuotedAd != nil {
		log.Warnf("info.QuotedAd is not nil")
		ok = false
	}
	if info.PlaceholderKey != nil {
		log.Warnf("info.PlaceholderKey is not nil")
		ok = false
	}

	if info.EphemeralSharedSecret != nil {
		log.Warnf("info.EphemeralSharedSecret is not nil")
		ok = false
	}
	if info.ExternalAdReply != nil {
		log.Warnf("info.ExternalAdReply is not nil")
		ok = false
	}

	if info.EntryPointConversionSource != nil {
		log.Debugf("info.EntryPointConversionSource is %s", *info.EntryPointConversionSource)
	}

	if info.EntryPointConversionApp != nil {
		log.Debugf("info.EntryPointConversionApp is %s", *info.EntryPointConversionApp)
	}

	if info.EntryPointConversionDelaySeconds != nil {
		log.Debugf("info.EntryPointConversionDelaySeconds is %v", info.EntryPointConversionDelaySeconds)
	}

	if info.ActionLink != nil {
		log.Warnf("info.ActionLink is not nil")
		ok = false
	}
	if info.GroupSubject != nil {
		log.Warnf("info.GroupSubject is not nil")
		ok = false
	}
	if info.ParentGroupJID != nil {
		log.Warnf("info.ParentGroupJID is not nil")
		ok = false
	}
	if info.TrustBannerType != nil {
		log.Warnf("info.TrustBannerType is not nil")
		ok = false
	}
	if info.TrustBannerAction != nil {
		log.Warnf("info.TrustBannerAction is not nil")
		ok = false
	}
	if info.IsSampled != nil {
		log.Warnf("info.IsSampled is not nil")
		ok = false
	}
	if info.GroupMentions != nil {
		log.Warnf("info.GroupMentions is not nil")
		ok = false
	}
	if info.Utm != nil {
		log.Warnf("info.Utm is not nil")
		ok = false
	}
	if info.ForwardedNewsletterMessageInfo != nil {
		log.Warnf("info.ForwardedNewsletterMessageInfo is not nil")
		ok = false
	}
	if info.BusinessMessageForwardInfo != nil {
		log.Warnf("info.BusinessMessageForwardInfo is not nil")
		ok = false
	}
	if info.SmbClientCampaignID != nil {
		log.Warnf("info.SmbClientCampaignID is not nil")
		ok = false
	}
	if info.SmbServerCampaignID != nil {
		log.Warnf("info.SmbServerCampaignID is not nil")
		ok = false
	}
	if info.DataSharingContext != nil {
		log.Warnf("info.DataSharingContext is not nil")
		ok = false
	}
	if info.AlwaysShowAdAttribution != nil {
		log.Warnf("info.AlwaysShowAdAttribution is not nil")
		ok = false
	}

	if info.EntryPointConversionExternalSource != nil {
		log.Warnf("info.EntryPointConversionExternalSource is not nil")
		ok = false
	}
	if info.EntryPointConversionExternalMedium != nil {
		log.Warnf("info.EntryPointConversionExternalMedium is not nil")
		ok = false
	}
	if info.CtwaSignals != nil {
		log.Warnf("info.CtwaSignals is not nil")
		ok = false
	}
	if info.CtwaPayload != nil {
		log.Warnf("info.CtwaPayload is not nil")
		ok = false
	}
	if info.ForwardedAiBotMessageInfo != nil {
		log.Warnf("info.ForwardedAiBotMessageInfo is not nil")
		ok = false
	}

	if info.StatusAttributionType != nil {
		log.Warnf("info.StatusAttributionType is %v", info.StatusAttributionType)
	}

	if info.UrlTrackingMap != nil {
		log.Warnf("info.UrlTrackingMap is not nil")
		ok = false
	}

	if info.RankingVersion != nil {
		log.Warnf("info.RankingVersion is not nil")
		ok = false
	}
	if info.MemberLabel != nil {
		log.Warnf("info.MemberLabel is not nil")
		ok = false
	}
	if info.IsQuestion != nil {
		log.Warnf("info.IsQuestion is not nil")
		ok = false
	}

	if info.StatusAttributions != nil {
		for _, attr := range info.StatusAttributions {
			log.Debugf("info.StatusAttributions contains some extra information (%s) we ignore it for now", attr.Type)
		}
	}

	if info.IsGroupStatus != nil {
		log.Warnf("info.IsGroupStatus is not nil")
		ok = false
	}

	if info.QuestionReplyQuotedMessage != nil {
		log.Warnf("info.QuestionReplyQuotedMessage is not nil")
		ok = false
	}
	if info.StatusAudienceMetadata != nil {
		log.Warnf("info.StatusAudienceMetadata is not nil")
		ok = false
	}

	if info.NonJIDMentions != nil {
		log.Debugf("info.NonJIDMentions (%d)", info.NonJIDMentions)
	}

	if info.QuotedType != nil {
		log.Debugf("info.QuotedType is %s", info.QuotedType)
	}
	if info.BotMessageSharingInfo != nil {
		log.Warnf("info.BotMessageSharingInfo is not nil")
		ok = false
	}

	if err := app.DB.Save(&ctx).Error; err != nil {
		log.Errorf("can not create context info for message (%s): %s", id, err)
		ok = false
	}

	return ok
}

type DocumentMessage struct {
	DownloadableModel
	Title              *string
	PageCount          *uint32
	FileName           *string
	JPEGThumbnail      []byte
	Caption            *string
	AccessibilityLabel *string
}

func (app *App) DocumentMessage(message *waE2E.DocumentMessage, header MessageHeader) bool {
	log := app.log
	docDownloadPath := path.Join(app.DownloadDir, header.Chat, "documents")
	err := os.MkdirAll(docDownloadPath, 0700)
	if err != nil {
		log.Errorf("os.MkdirAll(%s): %s", docDownloadPath, err)
		return false
	}
	err = UpdateMessageType(app.DB, header.ID, MessageTypeDocument)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	Assert(message.Mimetype != nil, "message.Mimetype")
	filepath, err := app.download(message, *message.Mimetype, path.Join(docDownloadPath, header.ID))

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	doc := &DocumentMessage{
		DownloadableModel: DownloadableModel{
			Model: Model{ID: header.ID},
			Downloadable: Downloadable{
				DirectPath:    message.GetDirectPath(),
				MediaKey:      message.MediaKey,
				FileSHA256:    message.FileSHA256,
				FileEncSHA256: message.FileEncSHA256,
				URL:           message.GetURL(),
				LocalPath:     filepath,
			},
		},
		Title:              message.Title,
		PageCount:          message.PageCount,
		FileName:           message.FileName,
		JPEGThumbnail:      message.JPEGThumbnail,
		Caption:            message.Caption,
		AccessibilityLabel: message.AccessibilityLabel,
	}

	err = app.DB.Create(doc).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return ok
}

type AudioMessage struct {
	DownloadableModel
	PTT      *bool
	ViewOnce *bool
}

func (app *App) AudioMessage(message *waE2E.AudioMessage, header MessageHeader) bool {
	log := app.log
	audioDownloadPath := path.Join(app.DownloadDir, header.Chat, "audios")
	err := os.MkdirAll(audioDownloadPath, 0700)
	if err != nil {
		log.Errorf("os.MkdirAll(%s): %s", audioDownloadPath, err)
		return false
	}
	err = UpdateMessageType(app.DB, header.ID, MessageTypeAudio)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	Assert(message.Mimetype != nil, "message.Mimetype")
	filepath, err := app.download(message, *message.Mimetype, path.Join(audioDownloadPath, header.ID))

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	audio := &AudioMessage{
		DownloadableModel: DownloadableModel{
			Model: Model{ID: header.ID},
			Downloadable: Downloadable{

				DirectPath:    message.GetDirectPath(),
				MediaKey:      message.MediaKey,
				FileSHA256:    message.FileSHA256,
				FileEncSHA256: message.FileEncSHA256,
				URL:           message.GetURL(),
				LocalPath:     filepath,
			},
		},
		PTT:      message.PTT,
		ViewOnce: message.ViewOnce,
	}

	err = app.DB.Create(audio).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return ok
}

type VideoMessage struct {
	DownloadableModel
	Caption       *string
	JPEGThumbnail []byte
	ViewOnce      *bool
}

func (app *App) VideoMessage(message *waE2E.VideoMessage, header MessageHeader) bool {

	log := app.log
	videoDownloadPath := path.Join(app.DownloadDir, header.Chat, "videos")
	err := os.MkdirAll(videoDownloadPath, 0700)
	if err != nil {
		log.Errorf("os.MkdirAll(%s): %s", videoDownloadPath, err)
		return false
	}
	err = UpdateMessageType(app.DB, header.ID, MessageTypeVideo)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	Assert(message.Mimetype != nil, "message.Mimetype")
	filepath, err := app.download(message, *message.Mimetype, path.Join(videoDownloadPath, header.ID))

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	video := &VideoMessage{
		DownloadableModel: DownloadableModel{
			Model: Model{ID: header.ID},
			Downloadable: Downloadable{
				DirectPath:    message.GetDirectPath(),
				MediaKey:      message.MediaKey,
				FileSHA256:    message.FileSHA256,
				FileEncSHA256: message.FileEncSHA256,
				URL:           message.GetURL(),
				LocalPath:     filepath,
			},
		},
		Caption:       message.Caption,
		JPEGThumbnail: message.JPEGThumbnail,
		ViewOnce:      message.ViewOnce,
	}

	err = app.DB.Create(video).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return ok
}

type ImageMessage struct {
	DownloadableModel
	Caption       *string
	JPEGThumbnail []byte
	ViewOnce      *bool
}

func (app *App) ImageMessage(message *waE2E.ImageMessage, header MessageHeader) bool {
	log := app.log
	imgDownloadPath := path.Join(app.DownloadDir, header.Chat, "images")
	err := os.MkdirAll(imgDownloadPath, 0700)
	if err != nil {
		log.Errorf("os.MkdirAll(%s): %s", imgDownloadPath, err)
		return false
	}
	err = UpdateMessageType(app.DB, header.ID, MessageTypeImage)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	Assert(message.Mimetype != nil, "message.Mimetype")
	filepath, err := app.download(message, *message.Mimetype, path.Join(imgDownloadPath, header.ID))

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	image := &ImageMessage{
		DownloadableModel: DownloadableModel{
			Model: Model{ID: header.ID},
			Downloadable: Downloadable{
				DirectPath:    message.GetDirectPath(),
				MediaKey:      message.MediaKey,
				FileSHA256:    message.FileSHA256,
				FileEncSHA256: message.FileEncSHA256,
				URL:           message.GetURL(),
				LocalPath:     filepath,
			},
		},
		Caption:       message.Caption,
		JPEGThumbnail: message.JPEGThumbnail,
		ViewOnce:      message.ViewOnce,
	}

	err = app.DB.Create(image).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}

	return ok
}

type StickerMessage struct {
	DownloadableModel
	IsAnimated         bool
	IsAvatar           *bool
	IsAiSticker        *bool
	IsLottie           *bool
	AccessibilityLabel *string
	FirstFrameSidecar  []byte
	PngThumbnail       []byte
}

func (app *App) HandleStickerMessage(message *waE2E.StickerMessage, header MessageHeader) bool {
	log := app.log
	imgDownloadPath := path.Join(app.DownloadDir, header.Chat, "stickers")
	err := os.MkdirAll(imgDownloadPath, 0700)
	if err != nil {
		log.Errorf("os.MkdirAll(%s): %s", imgDownloadPath, err)
		return false
	}
	err = UpdateMessageType(app.DB, header.ID, MessageTypeSticker)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		return false
	}

	Assert(message.Mimetype != nil, "message.Mimetype")
	filepath, err := app.download(message, *message.Mimetype, path.Join(imgDownloadPath, header.ID))

	ok := true
	if message.ContextInfo != nil {
		ok = app.MessageContextInfo(header.ID, message.ContextInfo)
	}

	sticker := &StickerMessage{
		DownloadableModel: DownloadableModel{
			Model: Model{ID: header.ID},
			Downloadable: Downloadable{
				DirectPath:    message.GetDirectPath(),
				MediaKey:      message.MediaKey,
				FileSHA256:    message.FileSHA256,
				FileEncSHA256: message.FileEncSHA256,
				URL:           message.GetURL(),
				LocalPath:     filepath,
			},
		},
		IsAnimated:         *message.IsAnimated,
		IsAvatar:           message.IsAvatar,
		IsAiSticker:        message.IsAiSticker,
		IsLottie:           message.IsLottie,
		AccessibilityLabel: message.AccessibilityLabel,
		FirstFrameSidecar:  message.FirstFrameSidecar,
		PngThumbnail:       message.PngThumbnail,
	}

	err = app.DB.Create(sticker).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		return false
	}
	return ok
}

type UndecryptableMessage struct {
	Model
	IsUnavailable bool
	events.UnavailableType
	events.DecryptFailMode
}

func (app *App) HandleUndecryptableMessage(v *events.UndecryptableMessage) {
	log := app.log
	info := v.Info

	log.Infof("events.UndecryptableMessage: form (%s) chat (%s)", info.Sender, info.Chat)
	var dump = false

	defer func() {
		if dump {
			path := app.DumpEvent_(v)
			log.Errorf("undecryptableMessage dumped to: %s", path)
		}
	}()

	header, err := NewMessageHeaderFromInfo(app.DB, info)
	if err != nil {
		log.Errorf("can not create message header: %s", err)
		dump = true
		return
	}

	err = UpdateMessageType(app.DB, header.ID, MessageTypeUndecryptable)
	if err != nil {
		log.Errorf("updating message type: %s", err)
		dump = true
		return
	}

	undecryptable := &UndecryptableMessage{
		Model:           Model{ID: header.ID},
		IsUnavailable:   v.IsUnavailable,
		UnavailableType: v.UnavailableType,
		DecryptFailMode: v.DecryptFailMode,
	}

	err = app.DB.Create(undecryptable).Error
	if err != nil {
		log.Errorf("app.DB.Create: %s", err)
		dump = true
		return
	}

}
