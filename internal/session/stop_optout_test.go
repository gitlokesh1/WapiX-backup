package session

// Aane wala akela "STOP" opt-out suchi me jaye; group ka STOP
// aur "STOP please" na jaye.

import (
	"context"
	"testing"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

type optoutFakeStore struct {
	*fakeStore
	added []string
}

func (f *optoutFakeStore) AddOptoutForInstance(_ context.Context, instanceID, phone, source string) (bool, error) {
	f.added = append(f.added, instanceID+"/"+phone+"/"+source)
	return true, nil
}

func TestStopOptout(t *testing.T) {
	fs := &optoutFakeStore{fakeStore: &fakeStore{
		instances: map[string]*store.Instance{
			"inst-1": {ID: "inst-1", CustomerID: "cust-1", Phone: "919999999999"},
		},
		chatNames: map[string]string{},
	}}
	m := New(fs, &fakeEngine{}, nil, "")

	// Akela STOP (chhote akshar) — opt-out lagega.
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919876543210@s.whatsapp.net", ChatJID: "919876543210@s.whatsapp.net",
		Text: "stop", MessageType: "text", WAMessageID: "wa-1",
	})
	if len(fs.added) != 1 || fs.added[0] != "inst-1/919876543210/stop" {
		t.Fatalf("STOP opt-out darj nahi hua: %v", fs.added)
	}

	// "STOP please" akela shabd nahi hai.
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919876543210@s.whatsapp.net", ChatJID: "919876543210@s.whatsapp.net",
		Text: "STOP please", MessageType: "text", WAMessageID: "wa-2",
	})
	// Group ka STOP bhi nahi chalega.
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "919876543210@s.whatsapp.net", ChatJID: "120363000000000000@g.us",
		IsGroup: true, Text: "STOP", MessageType: "text", WAMessageID: "wa-3",
	})
	// LID JID ke ank asal number nahi — opt-out nahi lagega.
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: "inst-1", Kind: "message_received",
		From: "123456789012345@lid", ChatJID: "123456789012345@lid",
		Text: "STOP", MessageType: "text", WAMessageID: "wa-4",
	})
	if len(fs.added) != 1 {
		t.Fatalf("galat opt-out lag gaya: %v", fs.added)
	}
}
