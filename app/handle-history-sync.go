package app

import (
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func (app *App) HandleHistorySync(history *events.HistorySync) {
	data := history.Data
	if data == nil {
		return
	}

	log := app.log

	log.Infof("HistorySync")

	var dump = false
	defer func() {
		if dump {
			path := app.DumpEvent_(history)
			log.Errorf("history sync dumped to: %s", path)
		}
	}()

	if data.SyncType != nil {
		log.Infof("history sync type: %+v", data.SyncType)
	}

	if len(data.Conversations) > 0 {
		log.Debugf("handling history sync conversations")
		for _, conversation := range data.Conversations {
			if app.HandleHistorySyncConversation(conversation) {
				continue
			}
			log.Warnf("enable to handle Conversations")
			dump = true
		}
	}

	if len(data.StatusV3Messages) > 0 && !app.StatusV3Messages(data.StatusV3Messages) {
		dump = true
	}

	if data.ChunkOrder != nil {
		log.Warnf("dumping:history sync chunk order: %+v", *data.ChunkOrder)
		dump = true
	}

	if data.Progress != nil {
		log.Warnf("dumping:history sync progress: %+v", *data.Progress)
		dump = true
	}

	if len(data.Pushnames) > 0 {
		log.Debugf("history sync pushnames is been handled by whatsmeow")
	}

	if data.GlobalSettings != nil {
		log.Warnf("dumping:history sync global settings: %+v", data.GlobalSettings)
		dump = true
	}

	if len(data.ThreadIDUserSecret) > 0 {
		log.Warnf("dumping:history sync thread id user secret: %+v", len(data.ThreadIDUserSecret))
		dump = true
	}

	if data.ThreadDsTimeframeOffset != nil {
		log.Warnf("dumping:history sync thread ds timeframe offset: %+v", *data.ThreadDsTimeframeOffset)
		dump = true
	}

	if len(data.RecentStickers) > 0 {
		log.Debugf("data.RecentStickers is ignored for now")
	}

	if len(data.PastParticipants) > 0 {
		log.Debugf("data.PastParticipants is been ignored for now")
	}

	if len(data.CallLogRecords) > 0 {
		log.Warnf("dumping:history sync call log records: %+v", len(data.CallLogRecords))
		dump = true
	}

	if data.AiWaitListState != nil {
		log.Warnf("dumping:history sync ai wait list state: %+v", *data.AiWaitListState)
		dump = true
	}

	if len(data.PhoneNumberToLidMappings) > 0 {
		log.Debugf("data.PhoneNumberToLidMappings is been handled by whatsmeow")
	}

	if data.CompanionMetaNonce != nil {
		log.Warnf("dumping:history sync companion meta nonce: %+v", *data.CompanionMetaNonce)
		dump = true
	}

	if len(data.ShareableChatIdentifierEncryptionKey) > 0 {
		log.Warnf("dumping:history sync shareable chat identifier encryption key: %+v", len(data.ShareableChatIdentifierEncryptionKey))
		dump = true
	}

	if len(data.Accounts) > 0 {
		log.Warnf("dumping:history sync accounts: %+v", len(data.Accounts))
		dump = true
	}

}

func (app *App) StatusV3Messages(messages []*waWeb.WebMessageInfo) bool {

	log := app.log
	ok := true

	for _, message := range messages {

		if message.Key.RemoteJID == nil {
			log.Errorf("message.Key.RemoteJID is nil")
			return false
		}
		chat, err := types.ParseJID(*message.Key.RemoteJID)
		if err != nil {
			log.Errorf("message.Key.RemoteJID is not a valid JID: %s", err)
			return false
		}

		if message.Participant == nil {
			log.Errorf("message.Participant is nil")
			return false
		}

		sender, err := types.ParseJID(*message.Participant)
		if err != nil {
			log.Errorf("message.Participant is not a valid JID: %s", err)
			return false
		}

		if message.Key.FromMe == nil {
			log.Errorf("message.Key.FromMe is nil")
			return false
		}

		if message.Key.ID == nil {
			log.Errorf("message.Key.ID is nil")
			return false
		}

		if message.MessageTimestamp == nil {
			log.Errorf("message.MessageTimestamp is nil")
			return false
		}

		info := types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     chat,
				Sender:   sender,
				IsFromMe: *message.Key.FromMe,
				IsGroup:  false,
			},
			ID:        *message.Key.ID,
			Timestamp: time.Unix(int64(*message.MessageTimestamp), 0),
		}
		if message.Message == nil {
			log.Errorf("message.Message is nil")
			return false
		}
		msg := message.Message

		if message.Key != nil {
			log.Warnf("message.Key is not nil")
			ok = false
		}

		if message.Message != nil {
			log.Warnf("message.Message is not nil")
			ok = false
		}

		if message.MessageTimestamp != nil {
			log.Warnf("message.MessageTimestamp is not nil")
			ok = false
		}

		if message.Status != nil {
			log.Warnf("message.Status is not nil")
			ok = false
		}

		if message.Participant != nil {
			log.Warnf("message.Participant is not nil")
			ok = false
		}

		if message.MessageC2STimestamp != nil {
			log.Warnf("message.MessageC2STimestamp is not nil")
			ok = false
		}

		if message.Ignore != nil {
			log.Warnf("message.Ignore is not nil")
			ok = false
		}

		if message.Starred != nil {
			log.Warnf("message.Starred is not nil")
			ok = false
		}

		if message.Broadcast != nil {
			log.Warnf("message.Broadcast is not nil")
			ok = false
		}

		if message.PushName != nil {
			log.Warnf("message.PushName is not nil")
			ok = false
		}

		if message.MediaCiphertextSHA256 != nil {
			log.Warnf("message.MediaCiphertextSHA256 is not nil")
			ok = false
		}

		if message.Multicast != nil {
			log.Warnf("message.Multicast is not nil")
			ok = false
		}

		if message.UrlText != nil {
			log.Warnf("message.UrlText is not nil")
			ok = false
		}

		if message.UrlNumber != nil {
			log.Warnf("message.UrlNumber is not nil")
			ok = false
		}

		if message.MessageStubType != nil {
			log.Warnf("message.MessageStubType is not nil")
			ok = false
		}

		if message.ClearMedia != nil {
			log.Warnf("message.ClearMedia is not nil")
			ok = false
		}

		if message.MessageStubParameters != nil {
			log.Warnf("message.MessageStubParameters is not nil")
			ok = false
		}

		if message.Duration != nil {
			log.Warnf("message.Duration is not nil")
			ok = false
		}

		if message.Labels != nil {
			log.Warnf("message.Labels is not nil")
			ok = false
		}

		if message.PaymentInfo != nil {
			log.Warnf("message.PaymentInfo is not nil")
			ok = false
		}

		if message.FinalLiveLocation != nil {
			log.Warnf("message.FinalLiveLocation is not nil")
			ok = false
		}

		if message.QuotedPaymentInfo != nil {
			log.Warnf("message.QuotedPaymentInfo is not nil")
			ok = false
		}

		if message.EphemeralStartTimestamp != nil {
			log.Warnf("message.EphemeralStartTimestamp is not nil")
			ok = false
		}

		if message.EphemeralDuration != nil {
			log.Warnf("message.EphemeralDuration is not nil")
			ok = false
		}

		if message.EphemeralOffToOn != nil {
			log.Warnf("message.EphemeralOffToOn is not nil")
			ok = false
		}

		if message.EphemeralOutOfSync != nil {
			log.Warnf("message.EphemeralOutOfSync is not nil")
			ok = false
		}

		if message.BizPrivacyStatus != nil {
			log.Warnf("message.BizPrivacyStatus is not nil")
			ok = false
		}

		if message.VerifiedBizName != nil {
			log.Warnf("message.VerifiedBizName is not nil")
			ok = false
		}

		if message.MediaData != nil {
			log.Warnf("message.MediaData is not nil")
			ok = false
		}

		if message.PhotoChange != nil {
			log.Warnf("message.PhotoChange is not nil")
			ok = false
		}

		if message.UserReceipt != nil {
			log.Warnf("message.UserReceipt is not nil")
			ok = false
		}

		if message.Reactions != nil {
			log.Warnf("message.Reactions is not nil")
			ok = false
		}

		if message.QuotedStickerData != nil {
			log.Warnf("message.QuotedStickerData is not nil")
			ok = false
		}

		if message.FutureproofData != nil {
			log.Warnf("message.FutureproofData is not nil")
			ok = false
		}

		if message.StatusPsa != nil {
			log.Warnf("message.StatusPsa is not nil")
			ok = false
		}

		if message.PollUpdates != nil {
			log.Warnf("message.PollUpdates is not nil")
			ok = false
		}

		if message.PollAdditionalMetadata != nil {
			log.Warnf("message.PollAdditionalMetadata is not nil")
			ok = false
		}

		if message.AgentID != nil {
			log.Warnf("message.AgentID is not nil")
			ok = false
		}

		if message.StatusAlreadyViewed != nil {
			log.Warnf("message.StatusAlreadyViewed is not nil")
			ok = false
		}

		if message.MessageSecret != nil {
			log.Warnf("message.MessageSecret is not nil")
			ok = false
		}

		if message.KeepInChat != nil {
			log.Warnf("message.KeepInChat is not nil")
			ok = false
		}

		if message.OriginalSelfAuthorUserJIDString != nil {
			log.Warnf("message.OriginalSelfAuthorUserJIDString is not nil")
			ok = false
		}

		if message.RevokeMessageTimestamp != nil {
			log.Warnf("message.RevokeMessageTimestamp is not nil")
			ok = false
		}

		if message.PinInChat != nil {
			log.Warnf("message.PinInChat is not nil")
			ok = false
		}

		if message.PremiumMessageInfo != nil {
			log.Warnf("message.PremiumMessageInfo is not nil")
			ok = false
		}

		if message.Is1PBizBotMessage != nil {
			log.Warnf("message.Is1PBizBotMessage is not nil")
			ok = false
		}

		if message.IsGroupHistoryMessage != nil {
			log.Warnf("message.IsGroupHistoryMessage is not nil")
			ok = false
		}

		if message.BotMessageInvokerJID != nil {
			log.Warnf("message.BotMessageInvokerJID is not nil")
			ok = false
		}

		if message.CommentMetadata != nil {
			log.Warnf("message.CommentMetadata is not nil")
			ok = false
		}

		if message.EventResponses != nil {
			log.Warnf("message.EventResponses is not nil")
			ok = false
		}

		if message.ReportingTokenInfo != nil {
			log.Warnf("message.ReportingTokenInfo is not nil")
			ok = false
		}

		if message.NewsletterServerID != nil {
			log.Warnf("message.NewsletterServerID is not nil")
			ok = false
		}

		if message.EventAdditionalMetadata != nil {
			log.Warnf("message.EventAdditionalMetadata is not nil")
			ok = false
		}

		if message.IsMentionedInStatus != nil {
			log.Warnf("message.IsMentionedInStatus is not nil")
			ok = false
		}

		if message.StatusMentions != nil {
			log.Warnf("message.StatusMentions is not nil")
			ok = false
		}

		if message.TargetMessageID != nil {
			log.Warnf("message.TargetMessageID is not nil")
			ok = false
		}

		if message.MessageAddOns != nil {
			log.Warnf("message.MessageAddOns is not nil")
			ok = false
		}

		if message.StatusMentionMessageInfo != nil {
			log.Warnf("message.StatusMentionMessageInfo is not nil")
			ok = false
		}

		if message.IsSupportAiMessage != nil {
			log.Warnf("message.IsSupportAiMessage is not nil")
			ok = false
		}

		if message.StatusMentionSources != nil {
			log.Warnf("message.StatusMentionSources is not nil")
			ok = false
		}

		if message.SupportAiCitations != nil {
			log.Warnf("message.SupportAiCitations is not nil")
			ok = false
		}

		if message.BotTargetID != nil {
			log.Warnf("message.BotTargetID is not nil")
			ok = false
		}

		if message.GroupHistoryIndividualMessageInfo != nil {
			log.Warnf("message.GroupHistoryIndividualMessageInfo is not nil")
			ok = false
		}

		if message.GroupHistoryBundleInfo != nil {
			log.Warnf("message.GroupHistoryBundleInfo is not nil")
			ok = false
		}

		if message.InteractiveMessageAdditionalMetadata != nil {
			log.Warnf("message.InteractiveMessageAdditionalMetadata is not nil")
			ok = false
		}

		if message.QuarantinedMessage != nil {
			log.Warnf("message.QuarantinedMessage is not nil")
			ok = false
		}

		if message.NonJIDMentions != nil {
			log.Warnf("message.NonJIDMentions is not nil")
			ok = false
		}

		app.HandleMessage(&events.Message{
			Info:    info,
			Message: msg,
		})

	}

	return ok
}

func (app *App) HandleHistorySyncConversation(conversation *waHistorySync.Conversation) bool {
	jidString := ""
	if conversation.OldJID != nil {
		jidString = *conversation.OldJID
	}
	if conversation.NewJID != nil {
		jidString = *conversation.NewJID
	}
	if conversation.PnJID != nil {
		jidString = *conversation.PnJID
	}
	if conversation.LidJID != nil {
		jidString = *conversation.LidJID
	}

	jid, err := types.ParseJID(jidString)
	if err != nil {
		app.log.Errorf("enable to pares jid: %s", err)
		return false
	}

	ok := true
	for _, msg := range conversation.Messages {
		msg, err := app.ParseWebMessage(jid, msg.Message)
		if err != nil {
			app.log.Errorf("enable to parse message: %s", err)
			ok = false
			continue
		}
		app.Handle(msg)
	}
	return ok
}
