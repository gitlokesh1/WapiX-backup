package engine

// Media, group, status aur check-number — whatsmeow fork par asal
// implementation (docs/architecture.md, Section 4.1).
//
// Siddhant wahi hai jo text par hai: message queue se hokar aayega,
// engine seedha nahi bhejega bina kataar ke. Group/status/check jaise
// seedhe kaam API parat se aate hain, lekin instance taiyaar (connected +
// logged-in) na ho to saaf error milega — aadha kaam chup-chaap nahi hoga.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// readyClient taiyaar client deta hai ya saaf error.
func (e *WhatsmeowEngine) readyClient(instanceID string) (*whatsmeow.Client, error) {
	client := e.getClient(instanceID)
	if client == nil {
		return nil, fmt.Errorf("engine: instance %s ka client nahi hai", instanceID)
	}
	if !client.IsConnected() || !client.IsLoggedIn() {
		return nil, fmt.Errorf("engine: instance %s taiyaar nahi hai (connected/logged-in nahi)", instanceID)
	}
	return client, nil
}

// recipientJID paane wale ko JID me badalta hai: number (sirf ank) ho to
// user JID, '@' wala ho to jaisa hai waisa parse (group …@g.us aadi).
func recipientJID(to string) (types.JID, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return types.JID{}, errors.New("engine: paane wala khali hai")
	}
	if strings.Contains(to, "@") {
		jid, err := types.ParseJID(to)
		if err != nil {
			return types.JID{}, fmt.Errorf("engine: pata %q galat hai: %w", to, err)
		}
		return jid, nil
	}
	digits := digitsOnly(to)
	if digits == "" {
		return types.JID{}, errors.New("engine: paane wale ka number khali hai")
	}
	return types.NewJID(digits, types.DefaultUserServer), nil
}

// groupJID group pate ko jaanchta hai — …@g.us hona hi chahiye.
func groupJID(s string) (types.JID, error) {
	jid, err := types.ParseJID(strings.TrimSpace(s))
	if err != nil {
		return types.JID{}, fmt.Errorf("engine: group pata %q galat hai: %w", s, err)
	}
	if jid.Server != types.GroupServer {
		return types.JID{}, fmt.Errorf("engine: %q group ka pata nahi hai (…@g.us hona chahiye)", s)
	}
	return jid, nil
}

func participantJIDs(phones []string) ([]types.JID, error) {
	out := make([]types.JID, 0, len(phones))
	for _, p := range phones {
		jid, err := recipientJID(p)
		if err != nil {
			return nil, err
		}
		out = append(out, jid.ToNonAD())
	}
	return out, nil
}

// mediaTypeOf engine MediaKind ko whatsmeow MediaType me badalta hai.
func mediaTypeOf(kind MediaKind) (whatsmeow.MediaType, error) {
	switch kind {
	case MediaImage:
		return whatsmeow.MediaImage, nil
	case MediaVideo:
		return whatsmeow.MediaVideo, nil
	case MediaDocument:
		return whatsmeow.MediaDocument, nil
	case MediaAudio:
		return whatsmeow.MediaAudio, nil
	default:
		return "", fmt.Errorf("engine: media prakar %q sahi nahi hai (image/video/document/audio)", kind)
	}
}

func defaultMime(kind MediaKind) string {
	switch kind {
	case MediaImage:
		return "image/jpeg"
	case MediaVideo:
		return "video/mp4"
	case MediaAudio:
		return "audio/ogg"
	default:
		return "application/octet-stream"
	}
}

// uploadAndBuild media WhatsApp server par chadhakar bhejne layak
// protobuf message banata hai.
func uploadAndBuild(ctx context.Context, client *whatsmeow.Client, media MediaInput) (*waE2E.Message, error) {
	if len(media.Data) == 0 {
		return nil, errors.New("engine: media khali hai")
	}
	mt, err := mediaTypeOf(media.Kind)
	if err != nil {
		return nil, err
	}
	resp, err := client.Upload(ctx, media.Data, mt)
	if err != nil {
		return nil, fmt.Errorf("engine: media upload fail: %w", err)
	}
	mime := media.MimeType
	if mime == "" {
		mime = defaultMime(media.Kind)
	}
	var caption *string
	if media.Caption != "" {
		caption = proto.String(media.Caption)
	}

	switch media.Kind {
	case MediaImage:
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			Caption:       caption,
			Mimetype:      proto.String(mime),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}}, nil
	case MediaVideo:
		return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			Caption:       caption,
			Mimetype:      proto.String(mime),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}}, nil
	case MediaDocument:
		name := media.FileName
		if name == "" {
			name = "document"
		}
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			Caption:       caption,
			Mimetype:      proto.String(mime),
			FileName:      proto.String(name),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}}, nil
	case MediaAudio:
		audio := &waE2E.AudioMessage{
			Mimetype:      proto.String(mime),
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
		}
		// Voice note: upar ki parat ne VoiceNote kaha ho, ya
		// mime browser ke MediaRecorder wala ho (audio/ogg /
		// audio/webm), to PTT flag lagta hai taaki WhatsApp use
		// voice note ki tarah dikhaye. Baaki audio (mp3 aadi)
		// aam audio message rehta hai.
		if media.VoiceNote || isVoiceNoteMime(mime) {
			audio.PTT = proto.Bool(true)
			if media.Seconds > 0 {
				audio.Seconds = proto.Uint32(media.Seconds)
			}
		}
		return &waE2E.Message{AudioMessage: audio}, nil
	}
	return nil, fmt.Errorf("engine: media prakar %q sahi nahi hai", media.Kind)
}

// SendMedia media message bhejta hai — number par bhi, group me bhi.
func (e *WhatsmeowEngine) SendMedia(ctx context.Context, instanceID, to string, media MediaInput) (string, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return "", err
	}
	jid, err := recipientJID(to)
	if err != nil {
		return "", err
	}
	var mentioned []string
	if media.GroupMentions && jid.Server == types.GroupServer {
		mentioned, media.Caption, err = groupMentionTags(ctx, client, jid, media.Caption)
		if err != nil {
			return "", err
		}
	}
	msg, err := uploadAndBuild(ctx, client, media)
	if err != nil {
		return "", err
	}
	if len(mentioned) > 0 {
		setMediaContextInfo(msg, mentioned)
	}
	resp, err := client.SendMessage(ctx, jid, msg)
	if err != nil {
		return "", fmt.Errorf("engine: media bhejna fail: %w", err)
	}
	return string(resp.ID), nil
}

// setMediaContextInfo media message par mention pehchan lagata hai.
func setMediaContextInfo(msg *waE2E.Message, mentioned []string) {
	ci := &waE2E.ContextInfo{MentionedJID: mentioned}
	switch {
	case msg.ImageMessage != nil:
		msg.ImageMessage.ContextInfo = ci
	case msg.VideoMessage != nil:
		msg.VideoMessage.ContextInfo = ci
	case msg.DocumentMessage != nil:
		msg.DocumentMessage.ContextInfo = ci
	case msg.AudioMessage != nil:
		msg.AudioMessage.ContextInfo = ci
	}
}

// SendGroupText group me text bhejta hai.
func (e *WhatsmeowEngine) SendGroupText(ctx context.Context, instanceID, group, text string) (string, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return "", err
	}
	jid, err := groupJID(group)
	if err != nil {
		return "", err
	}
	resp, err := client.SendMessage(ctx, jid, &waE2E.Message{Conversation: &text})
	if err != nil {
		return "", fmt.Errorf("engine: group message bhejna fail: %w", err)
	}
	return string(resp.ID), nil
}

// SendStatus status (story) lagata hai. Media diya ho to media status,
// warna text status (gehera neela background, safed akshar).
func (e *WhatsmeowEngine) SendStatus(ctx context.Context, instanceID, text string, media *MediaInput) (string, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return "", err
	}
	var msg *waE2E.Message
	if media != nil {
		if media.Caption == "" {
			media.Caption = text
		}
		msg, err = uploadAndBuild(ctx, client, *media)
		if err != nil {
			return "", err
		}
	} else {
		if strings.TrimSpace(text) == "" {
			return "", errors.New("engine: status ka text khali hai")
		}
		msg = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:           proto.String(text),
			BackgroundArgb: proto.Uint32(0xFF0B5394),
			Font:           waE2E.ExtendedTextMessage_SYSTEM.Enum(),
		}}
	}
	resp, err := client.SendMessage(ctx, types.StatusBroadcastJID, msg)
	if err != nil {
		return "", fmt.Errorf("engine: status lagana fail: %w", err)
	}
	return string(resp.ID), nil
}

func toGroup(info *types.GroupInfo) Group {
	count := info.ParticipantCount
	if count == 0 {
		count = len(info.Participants)
	}
	return Group{
		JID:              info.JID.String(),
		Name:             info.Name,
		Topic:            info.Topic,
		ParticipantCount: count,
		CreatedAt:        info.GroupCreated,
	}
}

func toMembers(participants []types.GroupParticipant) []GroupMember {
	out := make([]GroupMember, 0, len(participants))
	for _, p := range participants {
		phone := p.PhoneNumber.User
		if phone == "" && p.JID.Server == types.DefaultUserServer {
			phone = p.JID.User
		}
		out = append(out, GroupMember{
			JID:          p.JID.String(),
			Phone:        phone,
			IsAdmin:      p.IsAdmin,
			IsSuperAdmin: p.IsSuperAdmin,
			ErrorCode:    p.Error,
		})
	}
	return out
}

// ListGroups instance ke saare group deta hai.
func (e *WhatsmeowEngine) ListGroups(ctx context.Context, instanceID string) ([]Group, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return nil, err
	}
	infos, err := client.GetJoinedGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: group suchi fail: %w", err)
	}
	out := make([]Group, 0, len(infos))
	for _, info := range infos {
		out = append(out, toGroup(info))
	}
	return out, nil
}

// CreateGroup naya group banata hai.
func (e *WhatsmeowEngine) CreateGroup(ctx context.Context, instanceID, name string, participants []string) (*Group, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return nil, err
	}
	jids, err := participantJIDs(participants)
	if err != nil {
		return nil, err
	}
	info, err := client.CreateGroup(ctx, whatsmeow.ReqCreateGroup{
		Name:         name,
		Participants: jids,
	})
	if err != nil {
		return nil, fmt.Errorf("engine: group banana fail: %w", err)
	}
	g := toGroup(info)
	return &g, nil
}

// GroupMembers group ke sadasya deta hai.
func (e *WhatsmeowEngine) GroupMembers(ctx context.Context, instanceID, group string) ([]GroupMember, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return nil, err
	}
	jid, err := groupJID(group)
	if err != nil {
		return nil, err
	}
	info, err := client.GetGroupInfo(ctx, jid)
	if err != nil {
		return nil, fmt.Errorf("engine: group jaankari fail: %w", err)
	}
	return toMembers(info.Participants), nil
}

// UpdateGroupParticipants sadasya jodta ya hatata hai.
func (e *WhatsmeowEngine) UpdateGroupParticipants(ctx context.Context, instanceID, group string, participants []string, action string) ([]GroupMember, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return nil, err
	}
	jid, err := groupJID(group)
	if err != nil {
		return nil, err
	}
	var change whatsmeow.ParticipantChange
	switch action {
	case "add":
		change = whatsmeow.ParticipantChangeAdd
	case "remove":
		change = whatsmeow.ParticipantChangeRemove
	default:
		return nil, fmt.Errorf("engine: action %q sahi nahi hai (add/remove)", action)
	}
	jids, err := participantJIDs(participants)
	if err != nil {
		return nil, err
	}
	updated, err := client.UpdateGroupParticipants(ctx, jid, jids, change)
	if err != nil {
		return nil, fmt.Errorf("engine: sadasya badalna fail: %w", err)
	}
	return toMembers(updated), nil
}

// GroupInviteLink group ka invite link deta hai.
func (e *WhatsmeowEngine) GroupInviteLink(ctx context.Context, instanceID, group string, reset bool) (string, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return "", err
	}
	jid, err := groupJID(group)
	if err != nil {
		return "", err
	}
	link, err := client.GetGroupInviteLink(ctx, jid, reset)
	if err != nil {
		return "", fmt.Errorf("engine: invite link fail: %w", err)
	}
	return link, nil
}

// CheckNumbers batata hai kaun se number WhatsApp par hain.
func (e *WhatsmeowEngine) CheckNumbers(ctx context.Context, instanceID string, phones []string) ([]NumberCheck, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return nil, err
	}
	clean := make([]string, 0, len(phones))
	for _, p := range phones {
		d := digitsOnly(p)
		if d == "" {
			return nil, fmt.Errorf("engine: number %q sahi nahi hai", p)
		}
		clean = append(clean, d)
	}
	resps, err := client.IsOnWhatsApp(ctx, clean)
	if err != nil {
		return nil, fmt.Errorf("engine: number jaanch fail: %w", err)
	}
	byQuery := make(map[string]types.IsOnWhatsAppResponse, len(resps))
	for _, r := range resps {
		byQuery[digitsOnly(r.Query)] = r
	}
	out := make([]NumberCheck, 0, len(clean))
	for _, d := range clean {
		nc := NumberCheck{Phone: d}
		if r, ok := byQuery[d]; ok {
			nc.IsIn = r.IsIn
			if r.IsIn {
				nc.JID = r.JID.String()
			}
		}
		out = append(out, nc)
	}
	return out, nil
}

// isVoiceNoteMime batata hai audio mime voice note wala hai ya nahi.
// MediaRecorder aam taur par audio/webm;codecs=opus (Chrome) ya
// audio/ogg;codecs=opus deta hai — dono voice note maane jaate hain.
func isVoiceNoteMime(mime string) bool {
	m := strings.ToLower(strings.TrimSpace(mime))
	return strings.HasPrefix(m, "audio/ogg") || strings.HasPrefix(m, "audio/webm")
}

// describeMedia aaye hue message ke media hisse ki jaankari deta
// hai: file ka naam, mime, bataya gaya aakaar aur download sandarbh.
// Media na ho to sab khaali/nil.
func describeMedia(msg *waE2E.Message) (fileName, mimeType string, size uint64, downloadable whatsmeow.DownloadableMessage) {
	if msg == nil {
		return "", "", 0, nil
	}
	switch {
	case msg.GetImageMessage() != nil:
		m := msg.GetImageMessage()
		return "", m.GetMimetype(), m.GetFileLength(), m
	case msg.GetVideoMessage() != nil:
		m := msg.GetVideoMessage()
		return "", m.GetMimetype(), m.GetFileLength(), m
	case msg.GetDocumentMessage() != nil:
		m := msg.GetDocumentMessage()
		return m.GetFileName(), m.GetMimetype(), m.GetFileLength(), m
	case msg.GetAudioMessage() != nil:
		m := msg.GetAudioMessage()
		return "", m.GetMimetype(), m.GetFileLength(), m
	case msg.GetStickerMessage() != nil:
		m := msg.GetStickerMessage()
		return "", m.GetMimetype(), m.GetFileLength(), m
	default:
		return "", "", 0, nil
	}
}

// incomingMediaSlots ek saath chalti aane-wale-media download ki
// seema hai. Har download poori file (64 MiB tak) RAM me laata hai
// aur upar ki parat har message par alag goroutine chalati hai —
// bina seema ke media ki baadh (kai instance/group ek saath) RAM
// bhar degi. 4 ek saath: zyada se zyada ~256 MiB download buffer.
// Baaki kataar me rukte hain; caller ka context (2 minute) khatm
// ho to wo message bina media ke darj rehta hai, server nahi girta.
var incomingMediaSlots = make(chan struct{}, 4)

// DownloadMedia aaye hue message ka media data WhatsApp server se
// laata hai. Client taiyaar na ho, sandarbh khaali ho ya download
// fail ho to error — caller message bina media ke darj karega.
func (e *WhatsmeowEngine) DownloadMedia(ctx context.Context, instanceID string, ref *MediaRef) ([]byte, error) {
	if ref == nil || ref.downloadable == nil {
		return nil, errors.New("engine: is message me download karne layak media nahi hai")
	}
	downloadable, ok := ref.downloadable.(whatsmeow.DownloadableMessage)
	if !ok {
		return nil, errors.New("engine: media sandarbh sahi nahi hai")
	}
	client := e.getClient(instanceID)
	if client == nil {
		return nil, fmt.Errorf("engine: instance %s ka client nahi hai", instanceID)
	}
	select {
	case incomingMediaSlots <- struct{}{}:
		defer func() { <-incomingMediaSlots }()
	case <-ctx.Done():
		return nil, fmt.Errorf("engine: media download ki kataar me intezaar khatm: %w", ctx.Err())
	}
	data, err := client.Download(ctx, downloadable)
	if err != nil {
		return nil, fmt.Errorf("engine: media download fail: %w", err)
	}
	if len(data) == 0 {
		return nil, errors.New("engine: media download se khali file aayi")
	}
	return data, nil
}
