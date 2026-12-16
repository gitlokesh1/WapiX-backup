// Package engine WhatsApp se asal baat karne wali sabse neeche ki parat hai.
//
// Yahan Go + hamara whatsmeow fork judega (teen session-suraksha patch ke
// saath: 515->401 guard, 403 par session-delete rokna,
// SkipBrokenAppStatePatches). Upar ki paratein engine ko seedha nahi
// chhooti — Session Manager ke zariye baat karti hain, taaki kal ko
// official Cloud API doosra engine bankar jud sake.
// (docs/architecture.md, Section 2)
package engine

import (
	"context"
	"time"
)

// State ek instance ke connection ki sthiti hai.
// (docs/architecture.md, Section 3.1)
type State string

const (
	StateCreated      State = "created"
	StateLinkPending  State = "link-pending"
	StateConnected    State = "connected"
	StateDisconnected State = "disconnected"
	StateRestricted   State = "restricted"
	StateLoggedOut    State = "logged-out"
	StateClosed       State = "closed"
)

// Event engine se upar ki parat ko jaane wala sanket hai
// (connected, disconnected karan ke saath, message aaya, aadi).
type Event struct {
	InstanceID string
	// Kind: "connected", "disconnected", "restricted", "logged_out",
	// "message_received", "pair_success", "stream_replaced",
	// "link_failed" (QR/pairing code ka samay khatm ya link fail).
	Kind string
	// ReasonCode disconnect/restriction ka karan code hai
	// (401 logged-out, 402 temp-ban, 403 lock, 515 restart, ...).
	// Jahan karan lagu nahi, wahan 0.
	ReasonCode int
	Detail     string // saral bhasha me matlab

	// Phone aur ADJID pair_success aur connected par milte hain.
	// ADJID poori companion pehchan hai (number:device@server) — slot ka
	// milan hamesha isi se hoga, sirf number se kabhi nahi (Section 3.2).
	Phone string
	ADJID string

	// ExpiresAt restricted (temporary ban) ke khulne ka samay hai;
	// baaki event par nil.
	ExpiresAt *time.Time

	// From, Text aur WAMessageID message_received par milte hain.
	From        string // bhejne wale ka JID
	Text        string
	WAMessageID string
	// MessageType message ka prakar hai (text/image/video/document/
	// audio/sticker/location/contact/reaction/...), Caption media ke
	// saath aaya caption, ChatJID jis chat me message aaya (group me
	// bhejne wala aur chat alag hote hain), IsGroup chat group hai
	// ya nahi, Timestamp message ka samay.
	MessageType string
	Caption     string
	ChatJID     string
	IsGroup     bool
	Timestamp   time.Time
	// PushName bhejne wale ka WhatsApp display naam hai (chat suchi
	// me naam dikhane ke liye); na mile to khaali.
	PushName string
	// FileName/MimeType/MediaSize media message par milte hain.
	// MediaSize WhatsApp ka bataya file aakaar hai (byte); 0 matlab
	// pata nahi. MediaRef download ke liye bandha hua sandarbh hai —
	// media ho tabhi bhara hota hai, warna nil. Upar ki parat use
	// DownloadMedia ko wapas degi; uske andar kya hai ye engine ka
	// kaam hai.
	FileName  string
	MimeType  string
	MediaSize uint64
	MediaRef  *MediaRef
	// Poll vote (message_received, MessageType "poll_vote"):
	// PollCreationID asal poll message ki WA ID hai,
	// PollVoteHashes chune hue option ke SHA-256 hash (hex) hain.
	// Option ke naam upar ki parat batch settings se milayegi.
	PollCreationID string
	PollVoteHashes []string
}

// MediaRef aaye hue media message ka download sandarbh hai. Asal
// protobuf hissa engine ke andar band rehta hai taaki upar ki parat
// whatsmeow ko seedha na chhue.
type MediaRef struct {
	downloadable any // whatsmeow.DownloadableMessage
}

// LinkResult StartLink ka jawab hai — phone khali diya ho to QR,
// phone diya ho to PairingCode bhara hoga.
type LinkResult struct {
	QR          string
	PairingCode string
}

// MediaKind media ka prakar hai.
type MediaKind string

const (
	MediaImage    MediaKind = "image"
	MediaVideo    MediaKind = "video"
	MediaDocument MediaKind = "document"
	MediaAudio    MediaKind = "audio"
)

// MediaInput bhejne ke liye taiyaar media hai — asal bytes yahin aate hain
// (URL download ya upload file padhna upar ki parat ka kaam hai).
// Audio par VoiceNote true ho (ya MimeType audio/ogg / audio/webm
// ho, jaise browser ke MediaRecorder se aata hai) to engine use PTT
// voice note ki tarah bhejta hai; baaki audio aam audio message
// jaata hai. Seconds voice note ki lambai hai (0 = pata nahi).
type MediaInput struct {
	Kind      MediaKind
	Data      []byte
	MimeType  string
	FileName  string // document ke liye
	Caption   string // audio par caption nahi lagta
	VoiceNote bool
	Seconds   uint32
	// GroupMentions true ho aur paane wala group ho to caption
	// me saare sadasya mention honge.
	GroupMentions bool
}

// Group ek WhatsApp group ki jaankari hai.
type Group struct {
	JID              string
	Name             string
	Topic            string
	ParticipantCount int
	CreatedAt        time.Time
}

// GroupMember group ka ek sadasya hai.
type GroupMember struct {
	JID          string
	Phone        string
	IsAdmin      bool
	IsSuperAdmin bool
	// ErrorCode group banate/sadasya jodte samay is sadasya ke liye
	// WhatsApp ka error code hai (0 = koi galti nahi).
	ErrorCode int
}

// NumberCheck check-number ka jawab hai.
type NumberCheck struct {
	Phone string // jo number poochha gaya (sirf ank)
	JID   string // WhatsApp par ho to uski pehchan, warna khali
	IsIn  bool
}

// DeviceMap instance (slot) aur uske WhatsApp device (AD JID) ka sambandh
// rakhta hai. Asal implementation store parat degi; engine sirf is
// anubandh ko jaanta hai.
type DeviceMap interface {
	// GetADJID slot se bandha AD JID lautaata hai; link na hua ho to
	// khali string (bina error ke) lautaana hai.
	GetADJID(ctx context.Context, instanceID string) (string, error)
	// SetADJID pair safal hone par slot ko naye AD JID se baandhta hai.
	SetADJID(ctx context.Context, instanceID, adJID string) error
}

// TypingEngine typing (composing) presence bhejne ka alag
// anubandh hai — Engine me jaan-boojhkar nahi joda taaki purane
// nakli engine (test) na tootein; jise chahiye wo type assertion
// se jaanchega. Asal WhatsmeowEngine ise pura karta hai.
type TypingEngine interface {
	// SendTyping chat me "typing..." dikhata (composing=true) ya
	// hatata (false) hai. to me sirf ank (desh-code samet).
	SendTyping(ctx context.Context, instanceID, to string, composing bool) error
}

// RevokeEngine bheja hua message sabke liye delete (delete for
// everyone) karne ka alag anubandh hai — TypingEngine wala hi
// pattern, Engine me jaan-boojhkar nahi joda taaki purane nakli
// engine (test) na tootein. Asal WhatsmeowEngine ise pura karta
// hai. Dhyaan: WhatsApp delete-for-everyone ki apni samay-seema
// rakhta hai (lagbhag 2 din) — uske baad revoke fail hoga aur
// caller use imaandaari se darj karega.
type RevokeEngine interface {
	// RevokeMessage to (sirf ank) wale chat me waMessageID wala
	// apna bheja message sabke liye delete karta hai.
	RevokeMessage(ctx context.Context, instanceID, to, waMessageID string) error
}

// RichMessage is the data for a rich message: poll, location,
// contact, sticker, aur mention/link-preview wala text. Kind:
// "text" | "poll" | "location" | "contact" | "sticker".
type RichMessage struct {
	Kind string
	Text string
	// GroupMentions true ho aur paane wala group ho to saare
	// sadasya mention honge (@number text me + ContextInfo).
	GroupMentions bool
	// LinkPreview ke liye pehla link aur uska title/description
	// (upar ki parat surakshit tareeke se laakar degi; khali ho
	// to sirf MatchedText jayega).
	LinkURL         string
	LinkTitle       string
	LinkDescription string
	// Poll.
	PollQuestion string
	PollOptions  []string
	// Location.
	Lat, Lng        float64
	LocationName    string
	LocationAddress string
	// Contact card.
	ContactName  string
	ContactPhone string // sirf ank, desh-code samet
	// Sticker (asal bytes; webp hona chahiye, WhatsApp sticker
	// ka aakar 512x512 hota hai — galat aakar par client dikha
	// nahi bhi sakta hai).
	StickerData []byte
	StickerMime string
}

// RichEngine rich message bhejne ka alag anubandh hai —
// TypingEngine wala hi pattern, Engine me jaan-boojhkar nahi joda
// taaki purane nakli engine (test) na tootein.
type RichEngine interface {
	SendRich(ctx context.Context, instanceID, to string, msg RichMessage) (string, error)
}

// Engine ek WhatsApp connection chalane ka anubandh (interface) hai.
// Asal implementation whatsmeow fork par bani hai (whatsmeow.go); test ke
// liye nakli implementation bhi ban sakti hai.
type Engine interface {
	// StartLink link shuru karta hai. phone khali ho to QR code,
	// phone diya ho (desh-code samet, sirf ank) to pairing code
	// lautaata hai. Link safal hone par pair_success aur phir
	// connected event Events() par aayega.
	StartLink(ctx context.Context, instanceID, phone string) (LinkResult, error)
	// Connect pehle se link session ko connect karta hai
	// (restart orchestration yahi bulayega).
	Connect(ctx context.Context, instanceID string) error
	// Disconnect shaant tareeke se kataav karta hai — session
	// mitana NAHI hai.
	Disconnect(ctx context.Context, instanceID string) error
	// DropClient instance ke client ko Disconnect karke engine ki
	// yaad (map) se hata deta hai — session store ko haath nahi
	// lagta. Checkpoint import ke baad purani pehchan wala client
	// hatane ke liye hai, taaki agli Connect nayi pehchan load kare.
	// Client ho hi na to bhi safalta hai (idempotent).
	DropClient(ctx context.Context, instanceID string) error
	// Logout device ko unlink karta hai. Slot record bacha rahega —
	// ye upar ki parat ka kaam hai; re-link usi slot me hoga.
	Logout(ctx context.Context, instanceID string) error
	// DeleteSession device store saaf karta hai. Sirf customer ke
	// spasht band karne par bulaya jayega, chup-chaap kabhi nahi.
	DeleteSession(ctx context.Context, instanceID string) error
	// SendText text message bhejta hai aur WhatsApp message ID
	// lautaata hai. Queue se hokar hi yahan aayega, seedha kabhi nahi.
	// to me sirf ank (desh-code samet) hone chahiye.
	SendText(ctx context.Context, instanceID, to, text string) (string, error)
	// SendMedia media message bhejta hai. to number (sirf ank) ya group
	// JID (…@g.us) ho sakta hai. Queue se hokar hi yahan aayega.
	SendMedia(ctx context.Context, instanceID, to string, media MediaInput) (string, error)
	// SendGroupText group me text bhejta hai; groupJID …@g.us roop me ho.
	SendGroupText(ctx context.Context, instanceID, groupJID, text string) (string, error)
	// SendStatus status (story) lagata hai — text ho ya media, dono me
	// se ek. Media nil ho to text status lagega.
	SendStatus(ctx context.Context, instanceID, text string, media *MediaInput) (string, error)
	// ListGroups instance ke saare group deta hai.
	ListGroups(ctx context.Context, instanceID string) ([]Group, error)
	// CreateGroup naya group banata hai. participants me sirf ank wale
	// number (desh-code samet); apna number jodna zaroori nahi.
	CreateGroup(ctx context.Context, instanceID, name string, participants []string) (*Group, error)
	// GroupMembers group ke sadasya deta hai.
	GroupMembers(ctx context.Context, instanceID, groupJID string) ([]GroupMember, error)
	// UpdateGroupParticipants sadasya jodta (action "add") ya hatata
	// ("remove") hai; badle hue sadasya lautaata hai.
	UpdateGroupParticipants(ctx context.Context, instanceID, groupJID string, participants []string, action string) ([]GroupMember, error)
	// GroupInviteLink group ka invite link deta hai; reset true ho to
	// purana link band karke naya banta hai.
	GroupInviteLink(ctx context.Context, instanceID, groupJID string, reset bool) (string, error)
	// CheckNumbers batata hai kaun se number WhatsApp par hain.
	CheckNumbers(ctx context.Context, instanceID string, phones []string) ([]NumberCheck, error)
	// DownloadMedia aaye hue message ka media data laata hai.
	// ref message_received event ka MediaRef hai; media na ho ya
	// download fail ho to error milega — caller message ko bina
	// media ke bhi darj karega, crash nahi hoga.
	DownloadMedia(ctx context.Context, instanceID string, ref *MediaRef) ([]byte, error)
	// IsReady batata hai ki instance asal me connected aur logged-in
	// hai ya nahi.
	IsReady(instanceID string) bool
	// Probe active jaanch hai: instance asal me jawab de raha hai ya
	// nahi. IsReady sirf local haal dekhta hai; zombie session
	// (connected dikhta hai par server se baat band) wahan pakad me
	// nahi aata — Probe asal roundtrip karke pakadta hai. Timeout
	// caller ctx se dega.
	Probe(ctx context.Context, instanceID string) error
	// Events ka channel — Session Manager yahan se sunega.
	Events() <-chan Event
	// Close saare client disconnect karke engine band karta hai.
	Close() error
}
