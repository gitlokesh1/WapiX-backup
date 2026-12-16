package store

// Chat itihaas ke DB test — asal PostgreSQL par,
// WAPIX_TEST_DATABASE_URL set ho tabhi chalte hain. Unit hisse
// (ChatTypeOf/ChatJIDFor) hamesha chalte hain.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestChatTypeAndJIDHelpers(t *testing.T) {
	if ChatTypeOf("image") != "image" || ChatTypeOf("poll") != "poll" || ChatTypeOf("voice") != "voice" ||
		ChatTypeOf("") != "unknown" || ChatTypeOf(" TEXT ") != "text" {
		t.Fatal("ChatTypeOf galat hai")
	}
	if ChatJIDFor("+919999999999") != "919999999999@s.whatsapp.net" ||
		ChatJIDFor("120207123456789@g.us") != "120207123456789@g.us" {
		t.Fatal("ChatJIDFor galat hai")
	}
	if !IsGroupJID("120207123456789@g.us") || IsGroupJID("919999999999@s.whatsapp.net") {
		t.Fatal("IsGroupJID galat hai")
	}
}

func TestChatStoreIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("DB khula nahi: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migration fail: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	customer, err := db.CreateCustomer(ctx, "Chat Test "+suffix, "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := db.CreateInstance(ctx, customer.ID, "Chat")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DeleteInstance(ctx, inst.ID) }()

	chat := "919999999999@s.whatsapp.net"
	group := "120207123456789@g.us"

	// Aane wale message: 1-1 me naam push name se, group me khaali.
	in1, inserted, err := db.InsertChatMessage(ctx, &ChatMessage{
		InstanceID: inst.ID, ChatJID: chat, Direction: "in",
		FromJID: chat, ToJID: "918888888888@s.whatsapp.net",
		Type: "text", Text: "namaste", Status: "received",
		WAMessageID: "wa-in-1-" + suffix, PushName: "Ramesh",
	}, "Ramesh", false)
	if err != nil || !inserted {
		t.Fatalf("aane wala message darj nahi hua: %+v inserted=%v err=%v", in1, inserted, err)
	}
	// Dobara delivery: nayi row nahi, purani hi milegi.
	dup, inserted, err := db.InsertChatMessage(ctx, &ChatMessage{
		InstanceID: inst.ID, ChatJID: chat, Direction: "in",
		FromJID: chat, Type: "text", Text: "namaste", Status: "received",
		WAMessageID: "wa-in-1-" + suffix, PushName: "Ramesh",
	}, "Ramesh", false)
	if err != nil || inserted || dup.ID != in1.ID {
		t.Fatalf("dobara delivery par purani row milni chahiye thi: %+v inserted=%v err=%v", dup, inserted, err)
	}
	if _, _, err := db.InsertChatMessage(ctx, &ChatMessage{
		InstanceID: inst.ID, ChatJID: group, Direction: "in",
		FromJID: chat, Type: "image", Caption: "photo", Status: "received",
		WAMessageID: "wa-in-2-" + suffix, PushName: "Ramesh",
		MimeType: "image/jpeg",
	}, "", true); err != nil {
		t.Fatal(err)
	}

	// Jaane wala mirror Enqueue se: text + media + group + status.
	out1, err := db.Enqueue(ctx, &Message{
		InstanceID: inst.ID, ToPhone: "919999999999", Text: "jawab",
		Kind: "text", FromJID: "918888888888@s.whatsapp.net",
	})
	if err != nil {
		t.Fatal(err)
	}
	outMedia, err := db.Enqueue(ctx, &Message{
		InstanceID: inst.ID, ToPhone: "919999999999", Text: "bill",
		Kind: "media", MediaType: "document", FileName: "bill.pdf",
		MimeType: "application/pdf", MediaPath: "up1.pdf",
		ChatMediaPath: "chat/copy1.pdf",
		FromJID:       "918888888888@s.whatsapp.net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Enqueue(ctx, &Message{
		InstanceID: inst.ID, ToPhone: group, Text: "group jawab", Kind: "group",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Enqueue(ctx, &Message{
		InstanceID: inst.ID, ToPhone: "status@broadcast", Text: "story", Kind: "status",
	}); err != nil {
		t.Fatal(err)
	}

	// Chat suchi: group taaza pehle (aakhri mirror wahi hai),
	// status chat kahin nahi, unread sahi, naam sahi.
	chats, err := db.ListChats(ctx, inst.ID, "", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 2 {
		t.Fatalf("2 chat hone chahiye the, mile %d: %+v", len(chats), chats)
	}
	byJID := map[string]ChatSummary{}
	for _, c := range chats {
		byJID[c.ChatJID] = c
	}
	one := byJID[chat]
	if one.Name != "Ramesh" || one.IsGroup || one.Unread != 1 {
		t.Fatalf("1-1 chat galat: %+v", one)
	}
	if one.LastMessage == nil || one.LastMessage.Direction != "out" ||
		one.LastMessage.Type != "document" || one.LastMessage.Caption != "bill" ||
		one.LastMessage.MediaPath != "chat/copy1.pdf" || one.LastMessage.Status != "queued" {
		t.Fatalf("aakhri message (mirror) galat: %+v", one.LastMessage)
	}
	grp := byJID[group]
	if !grp.IsGroup || grp.Name != "" || grp.Unread != 1 {
		t.Fatalf("group chat galat: %+v", grp)
	}
	// Khoj: naam aur number dono par.
	if found, _ := db.ListChats(ctx, inst.ID, "ramesh", 50, 0); len(found) != 1 || found[0].ChatJID != chat {
		t.Fatalf("naam se khoj galat: %+v", found)
	}
	if found, _ := db.ListChats(ctx, inst.ID, "99999", 50, 0); len(found) != 1 || found[0].ChatJID != chat {
		t.Fatalf("number se khoj galat: %+v", found)
	}

	// Mirror status: claim -> sending, requeue -> queued,
	// claim -> sending, sent -> sent + wa id.
	claimed, err := db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != out1.ID {
		t.Fatalf("claim galat: %+v err=%v", claimed, err)
	}
	assertMirror := func(queueID, wantStatus, wantWA string) {
		t.Helper()
		msgs, err := db.ListChatMessages(ctx, inst.ID, chat, 50, "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if m.QueueMessageID != nil && *m.QueueMessageID == queueID {
				if m.Status != wantStatus || m.WAMessageID != wantWA {
					t.Fatalf("mirror status galat: %+v, chahiye %s/%s", m, wantStatus, wantWA)
				}
				return
			}
		}
		t.Fatalf("mirror nahi mila queue %s ke liye", queueID)
	}
	assertMirror(out1.ID, "sending", "")
	if err := db.RequeueMessage(ctx, out1.ID, "kata", time.Now()); err != nil {
		t.Fatal(err)
	}
	assertMirror(out1.ID, "queued", "")
	if _, err := db.ClaimNextMessage(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkMessageSent(ctx, out1.ID, "wa-out-1"); err != nil {
		t.Fatal(err)
	}
	assertMirror(out1.ID, "sent", "wa-out-1")
	// Agla claim media wala hai; fail par mirror failed.
	claimed, err = db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != outMedia.ID {
		t.Fatalf("media claim galat: %+v err=%v", claimed, err)
	}
	if err := db.MarkMessageFailed(ctx, outMedia.ID, "galat number"); err != nil {
		t.Fatal(err)
	}
	assertMirror(outMedia.ID, "failed", "")

	// Pagination: 1-1 chat me 3 message (in, out text, out media).
	msgs, err := db.ListChatMessages(ctx, inst.ID, chat, 2, "", "")
	if err != nil || len(msgs) != 2 {
		t.Fatalf("aakhri 2 message chahiye the: %d err=%v", len(msgs), err)
	}
	if msgs[0].Text != "jawab" || msgs[1].Type != "document" {
		t.Fatalf("kram galat (purane se naye chahiye): %+v", msgs)
	}
	older, err := db.ListChatMessages(ctx, inst.ID, chat, 50, msgs[0].ID, "")
	if err != nil || len(older) != 1 || older[0].ID != in1.ID {
		t.Fatalf("before_id page galat: %+v err=%v", older, err)
	}
	newer, err := db.ListChatMessages(ctx, inst.ID, chat, 50, "", in1.ID)
	if err != nil || len(newer) != 2 || newer[0].Text != "jawab" {
		t.Fatalf("after_id page galat: %+v err=%v", newer, err)
	}
	if _, err := db.ListChatMessages(ctx, inst.ID, chat, 50, "", out1.ID+"x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("galat cursor par ErrNotFound chahiye tha, mila %v", err)
	}

	// Unread/read.
	if err := db.MarkChatRead(ctx, inst.ID, chat); err != nil {
		t.Fatal(err)
	}
	chats, _ = db.ListChats(ctx, inst.ID, "", 50, 0)
	for _, c := range chats {
		if c.ChatJID == chat && c.Unread != 0 {
			t.Fatalf("read ke baad unread 0 hona chahiye tha: %+v", c)
		}
		if c.ChatJID == group && c.Unread != 1 {
			t.Fatalf("group unread 1 rehna chahiye tha: %+v", c)
		}
	}

	// Group naam bharna + khaali naam se purana na ude.
	if err := db.UpsertChatName(ctx, inst.ID, group, "Dukaan Group", true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertChatName(ctx, inst.ID, group, "", true); err != nil {
		t.Fatal(err)
	}
	chats, _ = db.ListChats(ctx, inst.ID, "dukaan", 50, 0)
	if len(chats) != 1 || chats[0].Name != "Dukaan Group" {
		t.Fatalf("group naam galat: %+v", chats)
	}

	// GetChatMessage doosre instance par nahi milega (IDOR).
	other, err := db.CreateInstance(ctx, customer.ID, "Doosra")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DeleteInstance(ctx, other.ID) }()
	if _, err := db.GetChatMessage(ctx, other.ID, in1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("doosre instance ka message mil gaya, err=%v", err)
	}
	if got, err := db.GetChatMessage(ctx, inst.ID, in1.ID); err != nil || got.Text != "namaste" {
		t.Fatalf("apna message nahi mila: %+v err=%v", got, err)
	}

	// Media raasta lagana.
	if err := db.SetChatMessageMedia(ctx, in1.ID, "chat/x.jpg", "image/jpeg", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetChatMessage(ctx, inst.ID, in1.ID); got.MediaPath != "chat/x.jpg" {
		t.Fatalf("media raasta nahi laga: %+v", got)
	}
}
