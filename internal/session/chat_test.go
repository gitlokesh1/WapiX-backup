package session

// Aane wale message ka chat itihaas + voice note ke test.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// fakeStore ke chat method (asal store.DB ka nakli roop).
func (f *fakeStore) InsertChatMessage(_ context.Context, msg *store.ChatMessage, chatName string, _ bool) (*store.ChatMessage, bool, error) {
	f.chatMu.Lock()
	defer f.chatMu.Unlock()
	for i := range f.chatMsgs {
		old := &f.chatMsgs[i]
		if old.Direction == "in" && msg.WAMessageID != "" &&
			old.ChatJID == msg.ChatJID && old.WAMessageID == msg.WAMessageID {
			return old, false, nil
		}
	}
	saved := *msg
	saved.ID = fmt.Sprintf("chat-msg-%d", len(f.chatMsgs)+1)
	f.chatMsgs = append(f.chatMsgs, saved)
	if f.chatNames == nil {
		f.chatNames = map[string]string{}
	}
	if chatName != "" {
		f.chatNames[msg.ChatJID] = chatName
	}
	return &f.chatMsgs[len(f.chatMsgs)-1], true, nil
}

func (f *fakeStore) SetChatMessageMedia(_ context.Context, id, mediaPath, _, _ string) error {
	f.chatMu.Lock()
	defer f.chatMu.Unlock()
	for i := range f.chatMsgs {
		if f.chatMsgs[i].ID == id {
			f.chatMsgs[i].MediaPath = mediaPath
		}
	}
	return nil
}

func (f *fakeStore) SetChatMirrorMedia(_ context.Context, queueMessageID, mediaPath, _, _ string) error {
	f.chatMu.Lock()
	defer f.chatMu.Unlock()
	for i := range f.chatMsgs {
		m := &f.chatMsgs[i]
		if m.QueueMessageID != nil && *m.QueueMessageID == queueMessageID && m.MediaPath == "" {
			m.MediaPath = mediaPath
		}
	}
	return nil
}

func (f *fakeStore) chatSnapshot() []store.ChatMessage {
	f.chatMu.Lock()
	defer f.chatMu.Unlock()
	return append([]store.ChatMessage(nil), f.chatMsgs...)
}

func chatManager(t *testing.T, eng *fakeEngine) (*Manager, *fakeStore, string) {
	t.Helper()
	fs := &fakeStore{instances: map[string]*store.Instance{
		"inst-1": {ID: "inst-1", CustomerID: "c1", Phone: "918888888888", State: StateConnected},
	}}
	dir := t.TempDir()
	return New(fs, eng, nil, dir), fs, dir
}

func TestStoreIncomingTextAndGroup(t *testing.T) {
	m, fs, _ := chatManager(t, &fakeEngine{})
	ctx := context.Background()

	m.storeIncoming(ctx, engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "919999999999@s.whatsapp.net",
		Text: "namaste", MessageType: "text", WAMessageID: "wa-1",
		PushName: "Ramesh", Timestamp: time.Now(),
	})
	m.storeIncoming(ctx, engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "120207123456789@g.us",
		IsGroup: true, Text: "group me", MessageType: "text",
		WAMessageID: "wa-2", PushName: "Ramesh",
	})
	// Status broadcast chat me nahi jaayega.
	m.storeIncoming(ctx, engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "status@broadcast",
		Text: "story", MessageType: "text", WAMessageID: "wa-3",
	})
	// Dobara delivery — doosri row nahi.
	m.storeIncoming(ctx, engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "919999999999@s.whatsapp.net",
		Text: "namaste", MessageType: "text", WAMessageID: "wa-1", PushName: "Ramesh",
	})

	msgs := fs.chatSnapshot()
	if len(msgs) != 2 {
		t.Fatalf("2 message darj hone chahiye the, mile %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Direction != "in" || msgs[0].Status != "received" ||
		msgs[0].ToJID != "918888888888@s.whatsapp.net" || msgs[0].PushName != "Ramesh" {
		t.Fatalf("aane wala message galat: %+v", msgs[0])
	}
	if fs.chatNames["919999999999@s.whatsapp.net"] != "Ramesh" {
		t.Fatalf("1-1 chat naam push name hona chahiye tha: %v", fs.chatNames)
	}
	if fs.chatNames["120207123456789@g.us"] != "" {
		t.Fatalf("group ka naam sender ke naam se nahi bharna chahiye: %v", fs.chatNames)
	}
}

func TestStoreIncomingMediaDownload(t *testing.T) {
	eng := &fakeEngine{downloadData: []byte("fake-jpeg-bytes")}
	m, fs, dir := chatManager(t, eng)
	m.storeIncoming(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "919999999999@s.whatsapp.net",
		MessageType: "image", Caption: "photo", WAMessageID: "wa-img",
		MimeType: "image/jpeg", MediaSize: 15,
		MediaRef: &engine.MediaRef{},
	})
	// Download peeche chalta hai — media_path lagne tak ruko.
	deadline := time.Now().Add(3 * time.Second)
	for {
		msgs := fs.chatSnapshot()
		if len(msgs) == 1 && msgs[0].MediaPath != "" {
			if !strings.HasPrefix(msgs[0].MediaPath, "chat/") ||
				!strings.HasSuffix(msgs[0].MediaPath, ".jpg") {
				t.Fatalf("media raasta galat: %q", msgs[0].MediaPath)
			}
			data, err := os.ReadFile(filepath.Join(dir, msgs[0].MediaPath))
			if err != nil || string(data) != "fake-jpeg-bytes" {
				t.Fatalf("media file galat: %q err=%v", data, err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("media download pura nahi hua: %+v", msgs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStoreIncomingMediaFailAndOversize(t *testing.T) {
	eng := &fakeEngine{downloadErr: errors.New("network kata")}
	m, fs, _ := chatManager(t, eng)
	// Download fail: message bina media ke darj rahega.
	m.storeIncoming(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "919999999999@s.whatsapp.net",
		MessageType: "document", FileName: "bill.pdf", WAMessageID: "wa-doc",
		MimeType: "application/pdf", MediaRef: &engine.MediaRef{},
	})
	// Seema se bada: download ki koshish hi nahi hogi.
	m.storeIncoming(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919999999999@s.whatsapp.net", ChatJID: "919999999999@s.whatsapp.net",
		MessageType: "video", WAMessageID: "wa-big",
		MimeType: "video/mp4", MediaSize: MaxMediaBytes + 1,
		MediaRef: &engine.MediaRef{},
	})
	time.Sleep(100 * time.Millisecond)
	msgs := fs.chatSnapshot()
	if len(msgs) != 2 {
		t.Fatalf("dono message darj hone chahiye the: %+v", msgs)
	}
	for _, msg := range msgs {
		if msg.MediaPath != "" {
			t.Fatalf("media_path khaali hona chahiye tha: %+v", msg)
		}
	}
}

func TestVoiceNoteIntent(t *testing.T) {
	cases := []struct {
		mime, name string
		want       bool
	}{
		{"audio/ogg;codecs=opus", "voice-note.ogg", true},
		{"audio/webm;codecs=opus", "voice-note.webm", true},
		{"audio/mp4", "voice-note.m4a", true},
		{"audio/mp4", "gaana.m4a", false},
		{"audio/mpeg", "voice-note.mp3", false},
		{"audio/ogg", "", true},
	}
	for _, c := range cases {
		if got := voiceNoteIntent(c.mime, c.name); got != c.want {
			t.Errorf("voiceNoteIntent(%q,%q)=%v, chahiye %v", c.mime, c.name, got, c.want)
		}
	}
}

// ffmpeg ho to webm/m4a voice note ogg/opus ban jaata hai; na ho
// to asal file PTT ke saath rehti hai (bhejna nahi rukta).
func TestPrepareVoiceNoteTranscode(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg nahi hai — badlav wala test chhoda gaya")
	}
	// Asal webm/opus aur m4a sample ffmpeg se banao (1 second sine).
	makeSample := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command("ffmpeg", append([]string{
			"-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("sample banana fail: %v", err)
		}
		return out
	}
	webm := makeSample("-c:a", "libopus", "-f", "webm", "pipe:1")
	m4a := makeSample("-c:a", "aac", "-f", "mp4", "-movflags", "frag_keyframe+empty_moov", "pipe:1")

	for _, c := range []struct {
		mime, name string
		data       []byte
	}{
		{"audio/webm;codecs=opus", "voice-note.webm", webm},
		{"audio/mp4", "voice-note.m4a", m4a},
	} {
		media := &engine.MediaInput{
			Kind: engine.MediaAudio, Data: c.data,
			MimeType: c.mime, FileName: c.name,
		}
		prepareVoiceNote(context.Background(),
			&store.Message{ID: "m1", MediaType: "audio"}, media)
		if !media.VoiceNote {
			t.Fatalf("%s: VoiceNote flag lagna chahiye tha", c.mime)
		}
		if media.MimeType != "audio/ogg; codecs=opus" {
			t.Fatalf("%s: ogg/opus banna chahiye tha, mila %q", c.mime, media.MimeType)
		}
		if !strings.HasPrefix(string(media.Data), "OggS") {
			t.Fatalf("%s: data ogg nahi hai", c.mime)
		}
		if media.Seconds < 1 || media.Seconds > 2 {
			t.Fatalf("%s: lambai ~1s honi chahiye thi, mili %d", c.mime, media.Seconds)
		}
	}

	// Aam mp3 audio voice note nahi banta.
	media := &engine.MediaInput{Kind: engine.MediaAudio, Data: []byte("x"),
		MimeType: "audio/mpeg", FileName: "gaana.mp3"}
	prepareVoiceNote(context.Background(), &store.Message{ID: "m2", MediaType: "audio"}, media)
	if media.VoiceNote {
		t.Fatal("mp3 voice note nahi banna chahiye tha")
	}
}
