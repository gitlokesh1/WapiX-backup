package api

// Virtual WhatsApp chat endpoints ke test. Path traversal wala
// unit test hamesha chalta hai; poora contract test asal
// PostgreSQL maangta hai (WAPIX_TEST_DATABASE_URL set ho tabhi).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/queue"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

func TestChatMediaFilePathTraversal(t *testing.T) {
	dir := t.TempDir()
	good, ok := chatMediaFilePath(dir, "chat/abc.jpg")
	if !ok || good != filepath.Join(dir, "chat", "abc.jpg") {
		t.Fatalf("sahi raasta ruk gaya: %q ok=%v", good, ok)
	}
	for _, bad := range []string{
		"../secret.txt", "chat/../../secret.txt", "/etc/passwd",
		"chat", "", "upload.jpg", "chat/../upload.jpg",
	} {
		if _, ok := chatMediaFilePath(dir, bad); ok {
			t.Errorf("khatarnak raasta chal gaya: %q", bad)
		}
	}
}

// chatFakeEngine group suchi deta hai (group naam bharne ke liye).
type chatFakeEngine struct {
	nakliEngine
	groups []engine.Group
}

func (e *chatFakeEngine) ListGroups(context.Context, string) ([]engine.Group, error) {
	return e.groups, nil
}
func (e *chatFakeEngine) IsReady(string) bool { return true }

func TestChatAPIIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("DB khula nahi: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migration fail: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	adminKey := "test-admin-key-" + suffix
	adminPath := "test-admin-path-" + suffix
	defaultCustomer, err := db.CreateCustomer(ctx, "Default "+suffix, "business", 20)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, defaultCustomer.ID)

	customer, err := db.CreateCustomer(ctx, "Chat "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, customer.ID)
	inst, err := db.CreateInstance(ctx, customer.ID, "Dukaan")
	if err != nil {
		t.Fatal(err)
	}
	otherInst, err := db.CreateInstance(ctx, customer.ID, "Doosra")
	if err != nil {
		t.Fatal(err)
	}
	// Instance connected + phone, taaki group naam bhar sake aur
	// mirror ka from sahi aaye.
	if err := db.UpdateInstanceState(ctx, inst.ID, "connected",
		"918888888888", "918888888888:1@s.whatsapp.net", "", nil); err != nil {
		t.Fatal(err)
	}

	customerKey, _, err := db.CreateAPIKey(ctx, customer.ID, nil, "customer")
	if err != nil {
		t.Fatal(err)
	}
	scopedKey, _, err := db.CreateAPIKey(ctx, customer.ID, &inst.ID, "scoped")
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := db.CreateCustomer(ctx, "Stranger "+suffix, "starter", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, stranger.ID)
	strangerKey, _, err := db.CreateAPIKey(ctx, stranger.ID, nil, "stranger")
	if err != nil {
		t.Fatal(err)
	}

	mediaDir := t.TempDir()
	eng := &chatFakeEngine{groups: []engine.Group{
		{JID: "120207123456789@g.us", Name: "Dukaan Group"},
	}}
	wh := webhook.NewDispatcher(db)
	manager := session.New(db, eng, wh, mediaDir)
	worker := queue.NewWorker(db, manager, wh, 0)
	handler := Handler(Deps{
		DB: db, Manager: manager, Queue: worker, Webhook: wh,
		AdminKey: adminKey, DefaultCustomerID: defaultCustomer.ID,
		AdminPath: adminPath,
	})

	do := func(method, path, body string, headers map[string]string) (int, map[string]any, string, http.Header) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.ContentLength = int64(len(body))
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String(), rec.Header()
	}
	bearer := func(token string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + token}
	}
	must := func(name string, got, want int, raw string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, chahiye %d — %s", name, got, want, raw)
		}
	}

	chat := "919999999999@s.whatsapp.net"
	group := "120207123456789@g.us"

	// Aane wale message seed karo (media file ke saath ek document).
	if err := os.MkdirAll(filepath.Join(mediaDir, "chat"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "chat", "bill.pdf"),
		[]byte("%PDF-fake"), 0o640); err != nil {
		t.Fatal(err)
	}
	docMsg, _, err := db.InsertChatMessage(ctx, &store.ChatMessage{
		InstanceID: inst.ID, ChatJID: chat, Direction: "in", FromJID: chat,
		Type: "document", Caption: "bill", FileName: "bill.pdf",
		MimeType: "application/pdf", MediaPath: "chat/bill.pdf",
		Status: "received", WAMessageID: "wa-doc-" + suffix, PushName: "Ramesh",
	}, "Ramesh", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.InsertChatMessage(ctx, &store.ChatMessage{
		InstanceID: inst.ID, ChatJID: group, Direction: "in", FromJID: chat,
		Type: "text", Text: "group namaste", Status: "received",
		WAMessageID: "wa-grp-" + suffix, PushName: "Ramesh",
	}, "", true); err != nil {
		t.Fatal(err)
	}

	// Chat suchi: naam, unread, group naam ListGroups se.
	code, out, raw, _ := do("GET", "/api/v1/instances/"+inst.ID+"/chats", "", bearer(customerKey))
	must("chat suchi", code, 200, raw)
	chats, _ := out["chats"].([]any)
	if len(chats) != 2 {
		t.Fatalf("2 chat chahiye the: %s", raw)
	}
	byJID := map[string]map[string]any{}
	for _, c := range chats {
		cm, _ := c.(map[string]any)
		byJID[cm["chat_jid"].(string)] = cm
	}
	one := byJID[chat]
	if one["name"] != "Ramesh" || one["phone"] != "919999999999" ||
		one["is_group"] != false || one["unread"] != float64(1) {
		t.Fatalf("1-1 chat galat: %v", one)
	}
	lastMsg, _ := one["last_message"].(map[string]any)
	if lastMsg["type"] != "document" || lastMsg["has_media"] != true ||
		lastMsg["direction"] != "in" || lastMsg["status"] != "received" {
		t.Fatalf("last_message galat: %v", lastMsg)
	}
	grp := byJID[group]
	if grp["is_group"] != true || grp["name"] != "Dukaan Group" || grp["phone"] != "" {
		t.Fatalf("group chat galat (naam ListGroups se bharna chahiye tha): %v", grp)
	}

	// IDOR: doosre customer ko 404, scoped key doosre instance par 404.
	code, _, raw, _ = do("GET", "/api/v1/instances/"+inst.ID+"/chats", "", bearer(strangerKey))
	must("IDOR chat suchi", code, 404, raw)
	code, _, raw, _ = do("GET", "/api/v1/instances/"+otherInst.ID+"/chats", "", bearer(scopedKey))
	must("scoped key doosra instance", code, 404, raw)
	code, _, raw, _ = do("GET", "/api/v1/instances/"+inst.ID+"/chats", "", bearer(scopedKey))
	must("scoped key apna instance", code, 200, raw)

	// Bhejna maujooda raaste se — chat me mirror dikhega.
	code, out, raw, _ = do("POST", "/api/v1/instances/"+inst.ID+"/messages/text",
		`{"to":"919999999999","text":"jawab"}`, bearer(customerKey))
	must("text bhejna", code, 202, raw)
	code, out, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/messages?chat_jid="+chat, "", bearer(customerKey))
	must("chat message", code, 200, raw)
	msgs, _ := out["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("2 message chahiye the: %s", raw)
	}
	sent, _ := msgs[1].(map[string]any)
	if sent["direction"] != "out" || sent["text"] != "jawab" ||
		sent["status"] != "queued" || sent["chat_jid"] != chat ||
		sent["from"] != "918888888888@s.whatsapp.net" || sent["to"] != chat {
		t.Fatalf("mirror galat: %v", sent)
	}
	// Pagination: after_id polling + before_id.
	firstID := msgs[0].(map[string]any)["id"].(string)
	code, out, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/messages?chat_jid="+chat+"&after_id="+firstID,
		"", bearer(customerKey))
	must("after_id", code, 200, raw)
	if got := out["messages"].([]any); len(got) != 1 {
		t.Fatalf("after_id se 1 naya message chahiye tha: %s", raw)
	}
	code, _, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/messages?chat_jid="+chat+"&before_id="+firstID+"&after_id="+firstID,
		"", bearer(customerKey))
	must("before+after ek saath", code, 400, raw)
	code, _, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/messages", "", bearer(customerKey))
	must("chat_jid bina", code, 400, raw)

	// Unread saaf.
	code, out, raw, _ = do("POST", "/api/v1/instances/"+inst.ID+"/chats/read",
		`{"chat_jid":"`+chat+`"}`, bearer(customerKey))
	must("chat read", code, 200, raw)
	if out["ok"] != true {
		t.Fatalf("read jawab galat: %s", raw)
	}
	code, out, raw, _ = do("GET", "/api/v1/instances/"+inst.ID+"/chats?q=ramesh", "", bearer(customerKey))
	must("khoj", code, 200, raw)
	found := out["chats"].([]any)
	if len(found) != 1 || found[0].(map[string]any)["unread"] != float64(0) {
		t.Fatalf("read ke baad unread 0 hona chahiye tha: %s", raw)
	}

	// Media file: bytes + Content-Type + document attachment.
	code, _, raw, header := do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/media/"+docMsg.ID, "", bearer(customerKey))
	must("media file", code, 200, raw)
	if raw != "%PDF-fake" || header.Get("Content-Type") != "application/pdf" ||
		!strings.Contains(header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(header.Get("Content-Disposition"), "bill.pdf") {
		t.Fatalf("media jawab galat: body=%q headers=%v", raw, header)
	}
	// IDOR media + bina media wala message.
	code, _, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/media/"+docMsg.ID, "", bearer(strangerKey))
	must("IDOR media", code, 404, raw)
	textMsgID := sent["id"].(string)
	code, _, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/media/"+textMsgID, "", bearer(customerKey))
	must("bina media wala", code, 404, raw)
	code, _, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/media/galat-id", "", bearer(customerKey))
	must("galat message id", code, 404, raw)

	// Multipart voice note upload: chat copy bane, asal upload
	// delete hone par bhi media route chale.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("to", "919999999999")
	_ = mw.WriteField("type", "audio")
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition",
		`form-data; name="file"; filename="voice-note.webm"`)
	partHeader.Set("Content-Type", "audio/webm;codecs=opus")
	part, err := mw.CreatePart(partHeader)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("fake-webm-audio"))
	_ = mw.Close()
	req := httptest.NewRequest("POST",
		"/api/v1/instances/"+inst.ID+"/messages/media", &buf)
	req.Header.Set("Authorization", "Bearer "+customerKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	must("voice note upload", rec.Code, 202, rec.Body.String())

	code, out, raw, _ = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/messages?chat_jid="+chat+"&limit=1",
		"", bearer(customerKey))
	must("voice note mirror", code, 200, raw)
	voiceMsgs := out["messages"].([]any)
	voice := voiceMsgs[len(voiceMsgs)-1].(map[string]any)
	if voice["type"] != "audio" || voice["has_media"] != true ||
		voice["direction"] != "out" {
		t.Fatalf("voice note mirror galat: %v", voice)
	}
	// Asal upload file hata do (cleanupUpload ka kaam) — chat
	// copy se media phir bhi milna chahiye.
	entries, _ := os.ReadDir(mediaDir)
	for _, e := range entries {
		if !e.IsDir() {
			_ = os.Remove(filepath.Join(mediaDir, e.Name()))
		}
	}
	code, _, raw, header = do("GET",
		"/api/v1/instances/"+inst.ID+"/chats/media/"+voice["id"].(string),
		"", bearer(customerKey))
	must("chat copy media", code, 200, raw)
	if raw != "fake-webm-audio" ||
		!strings.HasPrefix(header.Get("Content-Type"), "audio/webm") {
		t.Fatalf("chat copy galat: body=%q type=%q", raw, header.Get("Content-Type"))
	}

	// View-as: GET chalega, read/bhejna 403.
	admin := map[string]string{
		"Authorization":      "Bearer " + adminKey,
		"X-Wapix-Admin-Path": adminPath,
	}
	code, out, raw, _ = do("POST", "/api/v1/admin/customers/"+customer.ID+"/view-as", "", admin)
	must("view-as", code, 200, raw)
	viewToken, _ := out["token"].(string)
	code, _, raw, _ = do("GET", "/api/v1/instances/"+inst.ID+"/chats", "", bearer(viewToken))
	must("view-as chat suchi", code, 200, raw)
	code, _, raw, _ = do("POST", "/api/v1/instances/"+inst.ID+"/chats/read",
		`{"chat_jid":"`+chat+`"}`, bearer(viewToken))
	must("view-as read", code, 403, raw)
	code, _, raw, _ = do("POST", "/api/v1/instances/"+inst.ID+"/messages/text",
		`{"to":"919999999999","text":"nahi"}`, bearer(viewToken))
	must("view-as bhejna", code, 403, raw)
}
