package engine

// Engine tests — asal WhatsApp/DB nahi chhoota:
// nakli DeviceMap aur khali device wale client se event handling,
// link-fail aur logout ke raaste jaanche jaate hain.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type fakeDevices struct {
	adJID    string
	setErr   error
	setCalls int
}

func (f *fakeDevices) GetADJID(context.Context, string) (string, error) {
	return f.adJID, nil
}
func (f *fakeDevices) SetADJID(_ context.Context, _, adJID string) error {
	f.setCalls++
	if f.setErr != nil {
		return f.setErr
	}
	f.adJID = adJID
	return nil
}

func testEngine(devices DeviceMap) *WhatsmeowEngine {
	return &WhatsmeowEngine{
		devices: devices,
		clients: make(map[string]*whatsmeow.Client),
		events:  make(chan Event, 16),
		done:    make(chan struct{}),
	}
}

func nextEvent(t *testing.T, e *WhatsmeowEngine) Event {
	t.Helper()
	select {
	case ev := <-e.events:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("event nahi aaya")
		return Event{}
	}
}

// StreamReplaced: alag kind/detail, client map se hata, auto-reconnect band.
func TestStreamReplacedDropsClient(t *testing.T) {
	e := testEngine(&fakeDevices{})
	client := e.newClient("inst-1", &store.Device{})
	client.EnableAutoReconnect = true

	e.handleEvent("inst-1", client, &events.StreamReplaced{})

	ev := nextEvent(t, e)
	if ev.Kind != "stream_replaced" {
		t.Fatalf("kind stream_replaced chahiye, mila %q", ev.Kind)
	}
	if !strings.HasPrefix(ev.Detail, "stream-replaced:") {
		t.Fatalf("detail me saaf karan chahiye: %q", ev.Detail)
	}
	if e.getClient("inst-1") != nil {
		t.Fatal("stream replaced par client map se hatna chahiye tha")
	}
	if client.EnableAutoReconnect {
		t.Fatal("stream replaced par auto-reconnect band hona chahiye tha")
	}
}

// LoggedOut: client map se hata, taaki purani pehchan dobara na jude.
func TestLoggedOutDropsClient(t *testing.T) {
	e := testEngine(&fakeDevices{})
	client := e.newClient("inst-1", &store.Device{})

	e.handleEvent("inst-1", client, &events.LoggedOut{Reason: events.ConnectFailureLoggedOut})

	ev := nextEvent(t, e)
	if ev.Kind != "logged_out" || ev.ReasonCode != 401 {
		t.Fatalf("logged_out 401 chahiye, mila %+v", ev)
	}
	if e.getClient("inst-1") != nil {
		t.Fatal("logged out par client map se hatna chahiye tha")
	}
}

// PairSuccess: pehchan bandhti hai; bandhna fail ho to wajah Detail me.
func TestPairSuccessBindsAndReportsFailure(t *testing.T) {
	devices := &fakeDevices{}
	e := testEngine(devices)
	client := e.newClient("inst-1", &store.Device{})
	jid := types.NewADJID("919999999999", 0, 3)

	e.handleEvent("inst-1", client, &events.PairSuccess{ID: jid})
	ev := nextEvent(t, e)
	if ev.Kind != "pair_success" || ev.ADJID != jid.String() || ev.Phone != "919999999999" {
		t.Fatalf("pair_success galat: %+v", ev)
	}
	if devices.adJID != jid.String() || ev.Detail != "" {
		t.Fatalf("pehchan bandhni chahiye thi: adJID=%q detail=%q", devices.adJID, ev.Detail)
	}

	devices.setErr = errors.New("DB band hai")
	e.handleEvent("inst-1", client, &events.PairSuccess{ID: jid})
	ev = nextEvent(t, e)
	if !strings.Contains(ev.Detail, "pehchan slot me nahi bandhi") {
		t.Fatalf("SetADJID fail Detail me dikhna chahiye: %q", ev.Detail)
	}
	if devices.setCalls < 3 {
		t.Fatalf("SetADJID par dobara koshish honi chahiye thi, calls=%d", devices.setCalls)
	}
}

// MessageReceived: type, caption, chat JID, is_group saath jayein.
func TestMessageReceivedPayloadFields(t *testing.T) {
	e := testEngine(&fakeDevices{})
	client := e.newClient("inst-1", &store.Device{})
	chat := types.NewJID("120207123456789", types.GroupServer)
	sender := types.NewJID("919999999999", types.DefaultUserServer)
	caption := "photo dekho"
	ts := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	e.handleEvent("inst-1", client, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true},
			ID:            "wamid-1",
			Timestamp:     ts,
		},
		Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: &caption}},
	})

	ev := nextEvent(t, e)
	if ev.Kind != "message_received" || ev.MessageType != "image" || ev.Caption != caption {
		t.Fatalf("message type/caption galat: %+v", ev)
	}
	if ev.ChatJID != chat.String() || !ev.IsGroup || ev.From != sender.String() {
		t.Fatalf("chat/from/is_group galat: %+v", ev)
	}
	if !ev.Timestamp.Equal(ts) || ev.WAMessageID != "wamid-1" {
		t.Fatalf("timestamp/id galat: %+v", ev)
	}
}

func TestDescribeMessage(t *testing.T) {
	text := "namaste"
	cases := []struct {
		msg                *waE2E.Message
		wantType, wantText string
	}{
		{&waE2E.Message{Conversation: &text}, "text", "namaste"},
		{&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi")}}, "text", "hi"},
		{&waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}, "audio", ""},
		{&waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}, "sticker", ""},
		{nil, "unknown", ""},
	}
	for _, c := range cases {
		gotType, gotText, _ := describeMessage(c.msg)
		if gotType != c.wantType || gotText != c.wantText {
			t.Errorf("describeMessage = (%q,%q), chahiye (%q,%q)", gotType, gotText, c.wantType, c.wantText)
		}
	}
}

// QR samay khatm: link_failed event + client hata. Safalta par kuch nahi.
func TestWatchLinkTimeoutAndSuccess(t *testing.T) {
	e := testEngine(&fakeDevices{})
	client := e.newClient("inst-1", &store.Device{})
	qr := make(chan whatsmeow.QRChannelItem, 2)
	qr <- whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "qr2"}
	qr <- whatsmeow.QRChannelTimeout
	close(qr)
	e.watchLink("inst-1", client, qr)

	ev := nextEvent(t, e)
	if ev.Kind != "link_failed" || !strings.Contains(ev.Detail, "samay khatm") {
		t.Fatalf("link_failed chahiye tha: %+v", ev)
	}
	if e.getClient("inst-1") != nil {
		t.Fatal("QR expiry par client hatna chahiye tha")
	}

	client2 := e.newClient("inst-1", &store.Device{})
	qr2 := make(chan whatsmeow.QRChannelItem, 1)
	qr2 <- whatsmeow.QRChannelSuccess
	close(qr2)
	e.watchLink("inst-1", client2, qr2)
	if e.getClient("inst-1") != client2 {
		t.Fatal("safal link par client bacha rehna chahiye tha")
	}
	select {
	case ev := <-e.events:
		t.Fatalf("safalta par event nahi aana chahiye tha: %+v", ev)
	default:
	}
}

// DropClient idempotent hai; onlyIf wala roop naye client ko nahi chhoota.
func TestDropClient(t *testing.T) {
	e := testEngine(&fakeDevices{})
	if err := e.DropClient(context.Background(), "inst-1"); err != nil {
		t.Fatalf("bina client DropClient safal hona chahiye: %v", err)
	}
	client := e.newClient("inst-1", &store.Device{})
	other := whatsmeow.NewClient(&store.Device{}, nil)
	if dropped := e.dropClient("inst-1", other); dropped != nil || e.getClient("inst-1") != client {
		t.Fatal("onlyIf mel na khaye to client bacha rehna chahiye tha")
	}
	if err := e.DropClient(context.Background(), "inst-1"); err != nil {
		t.Fatal(err)
	}
	if e.getClient("inst-1") != nil {
		t.Fatal("DropClient ke baad map khali hona chahiye tha")
	}
}

// Kabhi link na hua logout idempotent safalta hai.
func TestLogoutNeverLinked(t *testing.T) {
	e := testEngine(&fakeDevices{adJID: ""})
	if err := e.Logout(context.Background(), "inst-1"); err != nil {
		t.Fatalf("kabhi-link-na-hua logout safal hona chahiye: %v", err)
	}
	// Aadha link prayas (pehchan nahi bandhi) bhi safalta + safaai.
	e.newClient("inst-1", &store.Device{})
	if err := e.Logout(context.Background(), "inst-1"); err != nil {
		t.Fatalf("aadhe link ka logout safal hona chahiye: %v", err)
	}
	if e.getClient("inst-1") != nil {
		t.Fatal("aadha link client hatna chahiye tha")
	}
}

// Logger nil nahi hai aur star env se tay hota hai.
func TestClientLogger(t *testing.T) {
	if clientLogger("inst-123456789") == nil {
		t.Fatal("logger nil nahi hona chahiye")
	}
	t.Setenv("WAPIX_WHATSAPP_LOG_LEVEL", "warn")
	if got := whatsmeowLogLevel(); got != "WARN" {
		t.Fatalf("log level WARN chahiye, mila %q", got)
	}
	t.Setenv("WAPIX_WHATSAPP_LOG_LEVEL", "galat")
	if got := whatsmeowLogLevel(); got != "INFO" {
		t.Fatalf("galat level par INFO chahiye, mila %q", got)
	}
}
