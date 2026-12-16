package session

// Virtual WhatsApp chat ka session hissa: aane wala message
// chat_messages me darj karna aur uska media download karke
// mediaDir/chat/ me rakhna.
//
// Kram ka dhyaan: message row pehle (synchronous) likhti hai taaki
// chat ka kram aane ke kram jaisa rahe; media download peeche
// (goroutine) hota hai aur file aane par row par media_path lag
// jaata hai. Download fail ho ya file seema se badi ho to message
// bina media ke rehta hai — crash kabhi nahi, webhook dispatch bhi
// isse rukta nahi.

import (
	"context"
	"log"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// chatStore chat itihaas likhne ka anubandh hai — asal store.DB ise
// pura karta hai. Session Store interface me ye jaan-boojhkar nahi
// hai taaki purane nakli store (test) na tootein; Manager type
// assertion se jaanchta hai, jaise CreateInstance me Pool ke saath
// hota hai.
type chatStore interface {
	InsertChatMessage(ctx context.Context, msg *store.ChatMessage, chatName string, isGroup bool) (*store.ChatMessage, bool, error)
	SetChatMessageMedia(ctx context.Context, id, mediaPath, mimeType, fileName string) error
	SetChatMirrorMedia(ctx context.Context, queueMessageID, mediaPath, mimeType, fileName string) error
}

// chatMediaSubdir mediaDir ke andar chat media ka folder hai.
// Upload file yahan nahi aati — chat copy aur aane wala media hi
// yahan rehta hai, isliye cleanupUpload ise kabhi nahi chhoota.
const chatMediaSubdir = "chat"

// optoutStore STOP par opt-out jodne ka anubandh hai — asal
// store.DB ise pura karta hai. Session Store interface me
// jaan-boojhkar nahi hai taaki purane nakli store na tootein
// (chatStore wala hi pattern).
type optoutStore interface {
	AddOptoutForInstance(ctx context.Context, instanceID, phone, source string) (bool, error)
}

// applyStopOptout aane wala akela "STOP" (chhota-bada akshar
// chalega) pehchankar bhejne wale number ko instance ke malik
// customer ki opt-out suchi me jodta hai — aage se use batch
// message nahi jayega. Group ka STOP nahi chalega (wahan bolne
// wala aur chat alag hain, aur group me kisi ka STOP poore
// customer ke liye bandish nahi banani chahiye), LID JID par bhi
// nahi (uske ank asal number nahi hote). Nakami sirf log hogi —
// chat/webhook ka raasta nahi rukega.
func (m *Manager) applyStopOptout(ctx context.Context, ev engine.Event) {
	if ev.IsGroup || !store.IsStopMessage(ev.Text) {
		return
	}
	phone, ok := store.PhoneFromJID(ev.From)
	if !ok {
		return
	}
	os_, ok := m.db.(optoutStore)
	if !ok {
		return
	}
	added, err := os_.AddOptoutForInstance(ctx, ev.InstanceID, phone, "stop")
	if err != nil {
		log.Printf("session: STOP opt-out darj fail (instance %s): %v", ev.InstanceID, err)
		return
	}
	if added {
		log.Printf("session: STOP aaya, number opt-out suchi me gaya (instance %s)", ev.InstanceID)
	}
}

// storeIncoming aane wale message ko chat itihaas me darj karta hai
// aur media ho to download peeche shuru kar deta hai. Status
// (story) broadcast chat me nahi jaata. Store chat na jaanta ho
// (nakli store) to chup-chaap chhod deta hai — webhook phir bhi
// jaayega.
func (m *Manager) storeIncoming(ctx context.Context, ev engine.Event) {
	cs, ok := m.db.(chatStore)
	if !ok {
		return
	}
	chatJID := ev.ChatJID
	if chatJID == "" {
		chatJID = ev.From
	}
	if chatJID == "" || chatJID == "status@broadcast" {
		return
	}
	// Apna JID instance ke phone se — na mile to khaali, message
	// phir bhi darj hoga.
	ownJID := ""
	if inst, err := m.db.GetInstance(ctx, ev.InstanceID); err == nil && inst.Phone != "" {
		ownJID = store.ChatJIDFor(inst.Phone)
	}
	msg := &store.ChatMessage{
		InstanceID:  ev.InstanceID,
		ChatJID:     chatJID,
		Direction:   "in",
		FromJID:     ev.From,
		ToJID:       ownJID,
		Type:        store.ChatTypeOf(ev.MessageType),
		Text:        ev.Text,
		Caption:     ev.Caption,
		FileName:    ev.FileName,
		MimeType:    ev.MimeType,
		Status:      "received",
		WAMessageID: ev.WAMessageID,
		PushName:    ev.PushName,
		CreatedAt:   ev.Timestamp,
	}
	// Chat ka naam: 1-1 me bhejne wale ka push name; group me
	// khaali (group ka naam ListGroups se bharta hai, sender ka
	// naam group ka naam kabhi nahi banta).
	chatName := ""
	if !ev.IsGroup {
		chatName = ev.PushName
	}
	saved, inserted, err := cs.InsertChatMessage(ctx, msg, chatName, ev.IsGroup)
	if err != nil {
		log.Printf("session: aane wala message chat me darj fail (instance %s): %v", ev.InstanceID, err)
		return
	}
	if !inserted || ev.MediaRef == nil {
		return // dobara delivery, ya media hai hi nahi
	}
	if ev.MediaSize > MaxMediaBytes {
		log.Printf("session: aane wala media seema se bada hai (%d byte, instance %s) — bina media ke darj raha",
			ev.MediaSize, ev.InstanceID)
		return
	}
	go m.downloadIncomingMedia(ev, saved)
}

// downloadIncomingMedia media download karke mediaDir/chat/ me
// rakhta hai aur row par raasta lagata hai. Har nakami sirf log
// hoti hai — message bina media ke pehle se darj hai.
func (m *Manager) downloadIncomingMedia(ev engine.Event, saved *store.ChatMessage) {
	cs, ok := m.db.(chatStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	data, err := m.engine.DownloadMedia(ctx, ev.InstanceID, ev.MediaRef)
	if err != nil {
		log.Printf("session: aane wala media download fail (instance %s, message %s): %v",
			ev.InstanceID, saved.ID, err)
		return
	}
	if len(data) > MaxMediaBytes {
		log.Printf("session: aane wala media seema se bada hai (%d byte, instance %s) — bina media ke darj raha",
			len(data), ev.InstanceID)
		return
	}
	rel, err := m.writeChatMediaFile(saved.ID, saved.FileName, saved.MimeType, data)
	if err != nil {
		log.Printf("session: aane wala media rakhna fail (instance %s, message %s): %v",
			ev.InstanceID, saved.ID, err)
		return
	}
	if err := cs.SetChatMessageMedia(ctx, saved.ID, rel, saved.MimeType, saved.FileName); err != nil {
		log.Printf("session: aane wale media ka raasta darj fail (message %s): %v", saved.ID, err)
	}
}

// saveOutgoingChatMedia URL se aaye media ki chat copy rakhta hai
// taaki bhejne ke baad bhi chat me media dikhe. Upload wale media
// ki copy API parat pehle se bana deti hai, isliye ye sirf URL
// wale par chalta hai (SendQueued bulata hai). Nakami sirf log —
// bhejna isse nahi rukta.
func (m *Manager) saveOutgoingChatMedia(ctx context.Context, msg *store.Message, media engine.MediaInput) {
	cs, ok := m.db.(chatStore)
	if !ok || len(media.Data) == 0 {
		return
	}
	rel, err := m.writeChatMediaFile(msg.ID, media.FileName, media.MimeType, media.Data)
	if err != nil {
		log.Printf("session: jaane wale media ki chat copy fail (message %s): %v", msg.ID, err)
		return
	}
	if err := cs.SetChatMirrorMedia(ctx, msg.ID, rel, media.MimeType, media.FileName); err != nil {
		log.Printf("session: jaane wale media ka raasta darj fail (message %s): %v", msg.ID, err)
	}
}

// writeChatMediaFile data ko mediaDir/chat/<id><ext> par likhta hai
// aur mediaDir ke saapeksh raasta (chat/<file>) lautata hai. ID
// server ki banayi UUID hai, isliye raasta hamesha folder ke andar
// rehta hai; phir bhi Base se pakka kiya jaata hai.
func (m *Manager) writeChatMediaFile(id, fileName, mimeType string, data []byte) (string, error) {
	dir := filepath.Join(m.mediaDir, chatMediaSubdir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	name := filepath.Base(id) + chatMediaExt(fileName, mimeType)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o640); err != nil {
		return "", err
	}
	return chatMediaSubdir + "/" + name, nil
}

var knownMediaExt = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp",
	"image/gif": ".gif", "video/mp4": ".mp4", "video/3gpp": ".3gp",
	"audio/ogg": ".ogg", "audio/mpeg": ".mp3", "audio/mp4": ".m4a",
	"audio/webm": ".webm", "application/pdf": ".pdf",
}

// chatMediaExt file ke naam ya mime se surakshit extension deta
// hai (na mile to khaali). Extension me sirf chhote akshar/ank
// rahenge — raaste me kuch aur ghus hi nahi sakta.
func chatMediaExt(fileName, mimeType string) string {
	ext := strings.ToLower(filepath.Ext(fileName))
	if ext == "" && mimeType != "" {
		mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
		// Aam mime ka pakka extension pehle — ExtensionsByType
		// image/jpeg par .jfif jaisa ajeeb jawab de sakta hai.
		if known, ok := knownMediaExt[mt]; ok {
			ext = known
		} else if exts, err := mime.ExtensionsByType(mt); err == nil && len(exts) > 0 {
			ext = exts[0]
		}
	}
	if len(ext) < 2 || len(ext) > 10 {
		return ""
	}
	for _, r := range ext[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return ext
}

// batchReplyStore jawab/poll-vote darj karne ka anubandh hai —
// asal store.DB ise pura karta hai (optoutStore wala pattern).
type batchReplyStore interface {
	MarkBatchReplyForInstance(ctx context.Context, instanceID, phone string) (int64, error)
	RecordPollVoteForInstance(ctx context.Context, instanceID, pollWAMessageID, voterPhone string, optionHashes []string) (bool, error)
}

// applyBatchReply aane wale message ko batch jawab maanta hai:
// followup rukega, recipient par replied_at lagega. Poll vote
// alag se darj hota hai. Group message par jawab nahi maana
// jaata (bolne wala aur chat alag hain — followup 1-1 ke liye
// hai); poll vote group me bhi ginna hai kyunki poll group me
// bhi ja sakta hai. Nakami sirf log hogi.
func (m *Manager) applyBatchReply(ctx context.Context, ev engine.Event) {
	bs, ok := m.db.(batchReplyStore)
	if !ok {
		return
	}
	phone, ok := store.PhoneFromJID(ev.From)
	if !ok {
		if ev.MessageType == "poll_vote" {
			log.Printf("session: poll vote LID pate se aaya, number nahi mila — vote darj nahi hua (instance %s)", ev.InstanceID)
		}
		return
	}
	if ev.MessageType == "poll_vote" {
		recorded, err := bs.RecordPollVoteForInstance(ctx, ev.InstanceID,
			ev.PollCreationID, phone, ev.PollVoteHashes)
		if err != nil {
			log.Printf("session: poll vote darj fail (instance %s): %v", ev.InstanceID, err)
		} else if !recorded {
			log.Printf("session: poll vote kisi batch se nahi juda (instance %s, poll %s)", ev.InstanceID, ev.PollCreationID)
		}
		return
	}
	if ev.IsGroup {
		return
	}
	if _, err := bs.MarkBatchReplyForInstance(ctx, ev.InstanceID, phone); err != nil {
		log.Printf("session: batch jawab darj fail (instance %s): %v", ev.InstanceID, err)
	}
}
