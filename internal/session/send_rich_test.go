package session

// Queued rich-message dispatch tests on a fake engine — asal
// number par kuch nahi jaata.

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

type richFakeEngine struct {
	*fakeEngine
	rich []engine.RichMessage
	tos  []string
}

func (e *richFakeEngine) SendRich(_ context.Context, _, to string, msg engine.RichMessage) (string, error) {
	e.rich = append(e.rich, msg)
	e.tos = append(e.tos, to)
	return "wa-rich", nil
}

func TestSendQueuedRichKinds(t *testing.T) {
	eng := &richFakeEngine{fakeEngine: &fakeEngine{ready: true}}
	m := New(nil, eng, nil, t.TempDir())
	ctx := context.Background()

	// Poll / location / contact rich raaste se.
	for _, msg := range []*store.Message{
		{InstanceID: "i1", ToPhone: "919111111111", Kind: "poll",
			Payload: store.MarshalPayload(store.MessagePayload{
				PollQuestion: "Pasand?", PollOptions: []string{"Haan", "Nahi"}})},
		{InstanceID: "i1", ToPhone: "919111111111", Kind: "location",
			Payload: store.MarshalPayload(store.MessagePayload{
				Lat: 18.35, Lng: 82.1, LocationName: "Dukaan"})},
		{InstanceID: "i1", ToPhone: "120207123456789012@g.us", Kind: "text",
			Text: "Sab dekho",
			Payload: store.MarshalPayload(store.MessagePayload{
				GroupMentions: true})},
	} {
		if _, err := m.SendQueued(ctx, msg); err != nil {
			t.Fatalf("%s bhejna fail: %v", msg.Kind, err)
		}
	}
	if len(eng.rich) != 3 || eng.rich[0].PollQuestion != "Pasand?" ||
		eng.rich[1].Lat != 18.35 || !eng.rich[2].GroupMentions ||
		eng.tos[2] != "120207123456789012@g.us" {
		t.Fatalf("rich dispatch galat: %+v %v", eng.rich, eng.tos)
	}

	// Naam photo: payload bytes media bankar jayenge.
	pngB64 := base64.StdEncoding.EncodeToString([]byte("fake-png"))
	if _, err := m.SendQueued(ctx, &store.Message{
		InstanceID: "i1", ToPhone: "919111111111", Kind: "media",
		MediaType: "image", Text: "Namaste Asha",
		Payload: store.MarshalPayload(store.MessagePayload{ImageB64: pngB64}),
	}); err != nil {
		t.Fatalf("naam photo bhejna fail: %v", err)
	}

	// Rich engine na ho to poll saaf error dega, text nahi banega.
	m2 := New(nil, &fakeEngine{ready: true}, nil, t.TempDir())
	_, err := m2.SendQueued(ctx, &store.Message{
		InstanceID: "i1", ToPhone: "919111111111", Kind: "poll",
		Payload: store.MarshalPayload(store.MessagePayload{
			PollQuestion: "Pasand?", PollOptions: []string{"Haan", "Nahi"}}),
	})
	if err == nil || !strings.Contains(err.Error(), "rich") {
		t.Fatalf("bina rich engine poll par saaf error chahiye, mila %v", err)
	}
}

func TestParseLinkPreview(t *testing.T) {
	title, desc := parseLinkPreview([]byte(
		`<html><head><title>Offer &amp; Sale</title>` +
			`<meta name="description" content="Aaj ka bada offer">` +
			`</head><body>x</body></html>`))
	if title != "Offer &amp; Sale" || desc != "Aaj ka bada offer" {
		t.Fatalf("link preview parse galat: %q %q", title, desc)
	}
	title, desc = parseLinkPreview([]byte(`<meta content="Ulta kram" property="og:description"><title>T</title>`))
	if title != "T" || desc != "Ulta kram" {
		t.Fatalf("link preview ulta kram galat: %q %q", title, desc)
	}
}
