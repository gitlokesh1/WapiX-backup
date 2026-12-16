package engine

// Rich messages: poll, location, contact, sticker, aur
// mention/link-preview wala text — whatsmeow fork par asal
// implementation. Message kataar se hokar hi yahan aayega.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var _ RichEngine = (*WhatsmeowEngine)(nil)

var urlInText = regexp.MustCompile(`https?://[^\s<>"']+`)

// FirstURL text ka pehla http/https link deta hai (link preview
// ke liye); na ho to khali string.
func FirstURL(text string) string {
	return strings.TrimRight(urlInText.FindString(text), ".,;:!?)\u201d")
}

// buildRichMessage poll/location/contact/text ka protobuf banata
// hai. Sticker aur group-mention ko client chahiye (upload/group
// jaankari), wo SendRich me bante hain. Poll ko bhi client
// chahiye (BuildPollCreation message secret banata hai) — yahan
// poll par error milega.
func buildRichMessage(msg RichMessage) (*waE2E.Message, error) {
	switch msg.Kind {
	case "text", "":
		if strings.TrimSpace(msg.Text) == "" {
			return nil, errors.New("engine: text khali hai")
		}
		ext := &waE2E.ExtendedTextMessage{Text: proto.String(msg.Text)}
		if msg.LinkURL != "" {
			ext.MatchedText = proto.String(msg.LinkURL)
			if msg.LinkTitle != "" {
				ext.Title = proto.String(msg.LinkTitle)
			}
			if msg.LinkDescription != "" {
				ext.Description = proto.String(msg.LinkDescription)
			}
		}
		return &waE2E.Message{ExtendedTextMessage: ext}, nil
	case "location":
		loc := &waE2E.LocationMessage{
			DegreesLatitude:  proto.Float64(msg.Lat),
			DegreesLongitude: proto.Float64(msg.Lng),
		}
		if msg.LocationName != "" {
			loc.Name = proto.String(msg.LocationName)
		}
		if msg.LocationAddress != "" {
			loc.Address = proto.String(msg.LocationAddress)
		}
		return &waE2E.Message{LocationMessage: loc}, nil
	case "contact":
		name := strings.TrimSpace(msg.ContactName)
		phone := digitsOnly(msg.ContactPhone)
		if name == "" || phone == "" {
			return nil, errors.New("engine: contact ka naam aur number dono zaroori hain")
		}
		vcard := buildVCard(name, phone)
		return &waE2E.Message{ContactMessage: &waE2E.ContactMessage{
			DisplayName: proto.String(name),
			Vcard:       proto.String(vcard),
		}}, nil
	default:
		return nil, fmt.Errorf("engine: rich message prakar %q yahan nahi banta", msg.Kind)
	}
}

// buildVCard contact card ka vCard 3.0 roop banata hai, WhatsApp
// ke waid ke saath taaki number seedha chat khol sake.
func buildVCard(name, phone string) string {
	esc := strings.NewReplacer("\\", "\\\\", ";", "\\;", ",", "\\,",
		"\n", "\\n").Replace(name)
	return "BEGIN:VCARD\nVERSION:3.0\n" +
		"N:;" + esc + ";;;\n" +
		"FN:" + esc + "\n" +
		"TEL;type=CELL;type=VOICE;waid=" + phone + ":+" + phone + "\n" +
		"END:VCARD"
}

// SendRich rich message bhejta hai. to number (sirf ank) ya group
// JID (…@g.us) ho sakta hai.
func (e *WhatsmeowEngine) SendRich(ctx context.Context, instanceID, to string, msg RichMessage) (string, error) {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return "", err
	}
	jid, err := recipientJID(to)
	if err != nil {
		return "", err
	}
	var waMsg *waE2E.Message
	switch msg.Kind {
	case "poll":
		question := strings.TrimSpace(msg.PollQuestion)
		options := make([]string, 0, len(msg.PollOptions))
		for _, o := range msg.PollOptions {
			if strings.TrimSpace(o) != "" {
				options = append(options, strings.TrimSpace(o))
			}
		}
		if question == "" || len(options) < 2 {
			return "", errors.New("engine: poll ka sawal aur kam se kam 2 option zaroori hain")
		}
		// Ek hi option chun sakte hain (selectable=1) — batch
		// poll ka aam istemal yahi hai.
		waMsg = client.BuildPollCreation(question, options, 1)
	case "sticker":
		if len(msg.StickerData) == 0 {
			return "", errors.New("engine: sticker khali hai")
		}
		resp, err := client.Upload(ctx, msg.StickerData, whatsmeow.MediaImage)
		if err != nil {
			return "", fmt.Errorf("engine: sticker upload fail: %w", err)
		}
		mime := msg.StickerMime
		if mime == "" {
			mime = "image/webp"
		}
		waMsg = &waE2E.Message{StickerMessage: &waE2E.StickerMessage{
			URL:           &resp.URL,
			DirectPath:    &resp.DirectPath,
			MediaKey:      resp.MediaKey,
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    &resp.FileLength,
			Mimetype:      proto.String(mime),
		}}
	case "text", "":
		if msg.GroupMentions && jid.Server == types.GroupServer {
			waMsg, err = e.buildMentionMessage(ctx, client, jid, msg)
			if err != nil {
				return "", err
			}
		} else {
			waMsg, err = buildRichMessage(msg)
			if err != nil {
				return "", err
			}
		}
	default:
		waMsg, err = buildRichMessage(msg)
		if err != nil {
			return "", err
		}
	}
	resp, err := client.SendMessage(ctx, jid, waMsg)
	if err != nil {
		return "", fmt.Errorf("engine: rich message bhejna fail: %w", err)
	}
	return string(resp.ID), nil
}

// buildMentionMessage group ke saare sadasyon ko mention karta
// hai: text ke ant me @number aur ContextInfo.MentionedJID me
// unki pehchan. Sadasya suchi na mile to saaf error — aadha
// mention chup-chaap nahi jayega.
func (e *WhatsmeowEngine) buildMentionMessage(ctx context.Context, client *whatsmeow.Client, groupJID types.JID, msg RichMessage) (*waE2E.Message, error) {
	mentioned, text, err := groupMentionTags(ctx, client, groupJID, msg.Text)
	if err != nil {
		return nil, err
	}
	waMsg, err := buildRichMessage(RichMessage{
		Kind: "text", Text: text,
		LinkURL: msg.LinkURL, LinkTitle: msg.LinkTitle,
		LinkDescription: msg.LinkDescription,
	})
	if err != nil {
		return nil, err
	}
	waMsg.ExtendedTextMessage.ContextInfo = &waE2E.ContextInfo{
		MentionedJID: mentioned,
	}
	return waMsg, nil
}

// pollVoteHashes vote ke chune option hash hex me deta hai.
func pollVoteHashes(selected [][]byte) []string {
	out := make([]string, 0, len(selected))
	for _, h := range selected {
		out = append(out, hex.EncodeToString(h))
	}
	return out
}

// groupMentionTags group ke saare sadasyon ki pehchan aur text ke
// ant me @number tag jodkar deta hai.
func groupMentionTags(ctx context.Context, client *whatsmeow.Client, groupJID types.JID, text string) ([]string, string, error) {
	info, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil {
		return nil, "", fmt.Errorf("engine: group sadasya suchi nahi mili, mention nahi ho paya: %w", err)
	}
	mentioned := make([]string, 0, len(info.Participants))
	tags := make([]string, 0, len(info.Participants))
	for _, p := range info.Participants {
		jid := p.JID.ToNonAD()
		if p.PhoneNumber.User != "" {
			jid = types.NewJID(p.PhoneNumber.User, types.DefaultUserServer)
		}
		mentioned = append(mentioned, jid.String())
		tags = append(tags, "@"+jid.User)
	}
	text = strings.TrimSpace(text)
	if len(tags) > 0 {
		if text != "" {
			text += "\n"
		}
		text += strings.Join(tags, " ")
	}
	return mentioned, text, nil
}
