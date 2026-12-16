package engine

// Chat ke liye engine hisse: PushName, media jaankari, voice-note
// mime pehchan.

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestMessageReceivedPushNameAndMedia(t *testing.T) {
	e := testEngine(&fakeDevices{})
	client := e.newClient("inst-1", &store.Device{})
	chat := types.NewJID("919999999999", types.DefaultUserServer)
	sender := types.JID{User: "919999999999", Device: 5, Server: types.DefaultUserServer}

	e.handleEvent("inst-1", client, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender},
			ID:            "wamid-9",
			PushName:      "Ramesh",
			Timestamp:     time.Now(),
		},
		Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			Caption:    proto.String("bill"),
			FileName:   proto.String("bill.pdf"),
			Mimetype:   proto.String("application/pdf"),
			FileLength: proto.Uint64(12345),
		}},
	})

	ev := nextEvent(t, e)
	if ev.PushName != "Ramesh" || ev.FileName != "bill.pdf" ||
		ev.MimeType != "application/pdf" || ev.MediaSize != 12345 ||
		ev.MediaRef == nil {
		t.Fatalf("push name/media jaankari galat: %+v", ev)
	}
	// Device wala hissa hat jaana chahiye — chat JID saaf rahe.
	if ev.From != "919999999999@s.whatsapp.net" {
		t.Fatalf("from me device hissa reh gaya: %q", ev.From)
	}
}

func TestDescribeMessageLocationContact(t *testing.T) {
	loc := &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		Name:             proto.String("Dukaan"),
		Address:          proto.String("Main Road"),
		DegreesLatitude:  proto.Float64(18.5),
		DegreesLongitude: proto.Float64(82.5),
	}}
	if typ, text, _ := describeMessage(loc); typ != "location" || text != "Dukaan — Main Road" {
		t.Fatalf("location galat: %q %q", typ, text)
	}
	bare := &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: proto.Float64(18.5), DegreesLongitude: proto.Float64(82.5),
	}}
	if typ, text, _ := describeMessage(bare); typ != "location" || text == "" {
		t.Fatalf("khali location par nirdeshank chahiye the: %q %q", typ, text)
	}
	contact := &waE2E.Message{ContactMessage: &waE2E.ContactMessage{
		DisplayName: proto.String("Suresh"),
	}}
	if typ, text, _ := describeMessage(contact); typ != "contact" || text != "Suresh" {
		t.Fatalf("contact galat: %q %q", typ, text)
	}
}

func TestIsVoiceNoteMime(t *testing.T) {
	for mime, want := range map[string]bool{
		"audio/ogg; codecs=opus": true,
		"audio/webm;codecs=opus": true,
		"audio/ogg":              true,
		"audio/mp4":              false,
		"audio/mpeg":             false,
		"":                       false,
	} {
		if got := isVoiceNoteMime(mime); got != want {
			t.Errorf("isVoiceNoteMime(%q)=%v, chahiye %v", mime, got, want)
		}
	}
}
