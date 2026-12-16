package api

// Message-settings validation without a DB; the full contract runs on real
// PostgreSQL par (WAPIX_TEST_DATABASE_URL set ho tabhi).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestValidateBatchMessageSettings(t *testing.T) {
	okCases := []struct {
		settings store.BatchSettings
		messages []string
	}{
		{store.BatchSettings{Kind: "poll", Poll: store.BatchPoll{
			Question: "Pasand?", Options: []string{"Haan", "Nahi"}}}, nil},
		{store.BatchSettings{Kind: "voice", VoiceURL: "https://example.com/v.ogg"}, nil},
		{store.BatchSettings{Kind: "location", Location: store.BatchLocation{
			Lat: 18.35, Lng: 82.1}}, nil},
		{store.BatchSettings{Kind: "contact", Contact: store.BatchContact{
			Name: "Support", Phone: "919999999999"}}, nil},
		{store.BatchSettings{Kind: "sticker", StickerURL: "https://example.com/s.webp"}, nil},
		{store.BatchSettings{Kind: "status", Status: store.BatchStatusSetting{
			Type: "image", MediaURL: "https://example.com/p.jpg", Text: "Offer"}}, nil},
		{store.BatchSettings{Kind: "text", GroupMentions: true, LinkPreview: true,
			NameImage: true, SegmentLabel: "vip",
			LanguageMessages: map[string]string{"en": "Hi", "hi": "Namaste", "zh": "Nihao"},
			Repeat:           store.BatchRepeat{Every: "weekly", Time: "09:30", Timezone: "Asia/Kolkata"},
			Followup: store.BatchFollowup{AfterDays: []int{1, 3},
				Messages: []string{"Yaad", "Aakhri"}},
			RecipientLimitDays: 7, RecipientLimitCount: 2,
			RequireApproval: true, PresetName: "mera-preset",
		}, []string{"Hi"}},
		{store.BatchSettings{Kind: "text", ABTest: true}, []string{"A", "B"}},
		// Dashboard hamesha teeno language chaabi bhejta hai,
		// khali wali samet — ye rukna nahi chahiye.
		{store.BatchSettings{Kind: "text",
			LanguageMessages: map[string]string{"en": "", "hi": "", "zh": ""}},
			[]string{"Hi"}},
		{store.BatchSettings{Kind: "text",
			LanguageMessages: map[string]string{"en": "Hi", "hi": "", "zh": ""}},
			nil},
		// Monthly repeat dashboard me hai, backend bhi chalata hai.
		{store.BatchSettings{Kind: "text",
			Repeat: store.BatchRepeat{Every: "monthly", Time: "09:00"}},
			[]string{"Hi"}},
		// Naam-photo akela content hai (caption bina).
		{store.BatchSettings{Kind: "text", NameImage: true}, nil},
	}
	for i, c := range okCases {
		if reason, valid := validateBatchMessageSettings(c.settings, c.messages); !valid {
			t.Errorf("sahi message-settings case %d ruk gaya: %s", i, reason)
		}
	}
	badCases := []struct {
		settings store.BatchSettings
		messages []string
	}{
		{store.BatchSettings{Kind: "video"}, nil},
		{store.BatchSettings{Kind: "poll", Poll: store.BatchPoll{
			Question: "?", Options: []string{"Ek"}}}, nil},
		{store.BatchSettings{Kind: "poll", Poll: store.BatchPoll{
			Question: "?", Options: []string{"Haan", "haan"}}}, nil},
		{store.BatchSettings{Kind: "voice", VoiceURL: "http://127.0.0.1/v.ogg"}, nil},
		{store.BatchSettings{Kind: "location", Location: store.BatchLocation{
			Lat: 91, Lng: 0}}, nil},
		{store.BatchSettings{Kind: "contact", Contact: store.BatchContact{
			Name: "X", Phone: "123"}}, nil},
		{store.BatchSettings{Kind: "status", Status: store.BatchStatusSetting{
			Type: "image"}}, nil},
		{store.BatchSettings{Kind: "poll", Media: store.BatchMedia{
			URL: "https://example.com/p.jpg"}, Poll: store.BatchPoll{
			Question: "?", Options: []string{"A", "B"}}}, nil},
		{store.BatchSettings{Kind: "text",
			LanguageMessages: map[string]string{"fr": "Bonjour"}}, nil},
		{store.BatchSettings{Kind: "text",
			Repeat: store.BatchRepeat{Every: "yearly", Time: "09:00"}}, []string{"Hi"}},
		{store.BatchSettings{Kind: "text",
			Repeat: store.BatchRepeat{Every: "monthly", Time: "09:00", Day: 32}},
			[]string{"Hi"}},
		{store.BatchSettings{Kind: "text",
			Repeat: store.BatchRepeat{Every: "daily", Time: "9 baje"}}, []string{"Hi"}},
		{store.BatchSettings{Kind: "location", Location: store.BatchLocation{
			Lat: 0, Lng: 0}}, nil},
		{store.BatchSettings{Kind: "poll", Poll: store.BatchPoll{
			Question: "?", Options: []string{"{{name}}", "Nahi"}}}, nil},
		{store.BatchSettings{Kind: "poll", ABTest: true, Poll: store.BatchPoll{
			Question: "?", Options: []string{"A", "B"}}}, []string{"A", "B"}},
		{store.BatchSettings{Kind: "poll", GroupMentions: true,
			Poll: store.BatchPoll{Question: "?", Options: []string{"A", "B"}}}, nil},
		{store.BatchSettings{Kind: "text",
			Media:    store.BatchMedia{URL: "https://example.com/p.jpg"},
			Sequence: []store.BatchSequenceStep{{Type: "text", Text: "Hi"}}},
			[]string{"Hi"}},
		{store.BatchSettings{Kind: "text",
			LanguageMessages: map[string]string{"hi": "Namaste"},
			Sequence:         []store.BatchSequenceStep{{Type: "text", Text: "Hi"}}},
			[]string{"Hi"}},
		{store.BatchSettings{Kind: "text",
			Followup: store.BatchFollowup{AfterDays: []int{3, 1},
				Messages: []string{"A", "B"}}}, []string{"Hi"}},
		{store.BatchSettings{Kind: "text", ABTest: true}, []string{"Ek"}},
		{store.BatchSettings{Kind: "text", RecipientLimitDays: 7}, []string{"Hi"}},
		{store.BatchSettings{Kind: "text", NameImage: true,
			Sequence: []store.BatchSequenceStep{{Type: "text", Text: "Hi"}}},
			[]string{"Hi"}},
	}
	for i, c := range badCases {
		if _, valid := validateBatchMessageSettings(c.settings, c.messages); valid {
			t.Errorf("galat message-settings case %d chal gaya: %+v", i, c.settings)
		}
	}
	if !settingsOnlyPresetName(store.BatchSettings{PresetName: "x"}) {
		t.Error("sirf preset_name pehchana nahi gaya")
	}
	if settingsOnlyPresetName(store.BatchSettings{
		PresetName: "x", DelayMinSeconds: 5}) {
		t.Error("settings ke saath preset_name load maana gaya")
	}
	// Dashboard ke khali language chaabi ke saath bhi sirf
	// preset_name pehchana jaye (normalize khali hata deta hai).
	if !settingsOnlyPresetName(store.BatchSettings{
		PresetName:       "x",
		LanguageMessages: map[string]string{"en": "", "hi": "", "zh": ""}}) {
		t.Error("khali language chaabi ke saath preset_name pehchana nahi gaya")
	}
	if !batchHasContent(nil, store.BatchSettings{NameImage: true}) {
		t.Error("name_image akela content nahi maana gaya")
	}
	if batchHasContent(nil, store.BatchSettings{
		LanguageMessages: map[string]string{"en": "", "hi": ""}}) {
		t.Error("khali language message content maana gaya")
	}
}

func TestBatchMessageSettingsAPIIntegration(t *testing.T) {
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
	cust, err := db.CreateCustomer(ctx, "Message Settings API "+suffix, "business", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust.ID)
	inst, err := db.CreateInstance(ctx, cust.ID, "Message Settings Instance "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := db.CreateAPIKey(ctx, cust.ID, nil, "message settings test")
	if err != nil {
		t.Fatal(err)
	}
	handler := Handler(Deps{DB: db})
	call := func(method, path, body string) (int, map[string]any, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	must := func(what string, got, want int, raw string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, chahiye %d — %s", what, got, want, raw)
		}
	}

	// Approval wala poll batch: awaiting_approval, phir approve.
	code, out, raw := call("POST", "/api/v1/batches", fmt.Sprintf(`{
		"instance_id": %q, "name": "Poll batch",
		"recipients": [{"phone": "919111111111", "name": "Asha"}],
		"settings": {"kind": "poll", "require_approval": true,
			"poll": {"question": "Pasand?", "options": ["Haan", "Nahi"]},
			"preset_name": "poll-preset"}
	}`, inst.ID))
	must("poll batch banao", code, http.StatusCreated, raw)
	batchID, _ := out["id"].(string)
	if out["status"] != "awaiting_approval" {
		t.Fatalf("approval batch sthiti galat: %s", raw)
	}
	settings, _ := out["settings"].(map[string]any)
	if settings["kind"] != "poll" || settings["require_approval"] != true {
		t.Fatalf("message settings jawab me nahi: %s", raw)
	}

	// Preset save ho gaya hoga (preset_name ke saath settings aayi).
	code, out, raw = call("GET", "/api/v1/batch-presets", "")
	must("preset suchi", code, http.StatusOK, raw)
	presets, _ := out["presets"].([]any)
	if len(presets) != 1 {
		t.Fatalf("preset 1 hona chahiye: %s", raw)
	}

	// Approve -> running; dobara approve 409.
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/approve", "")
	must("approve", code, http.StatusOK, raw)
	if out["status"] != "running" {
		t.Fatalf("approve ke baad running chahiye: %s", raw)
	}
	code, _, raw = call("POST", "/api/v1/batches/"+batchID+"/approve", "")
	must("dobara approve", code, http.StatusConflict, raw)

	// PATCH: naam + naya recipient + pending hatana.
	code, out, raw = call("PATCH", "/api/v1/batches/"+batchID, `{
		"name": "Poll batch 2",
		"add_recipients": [{"phone": "919222222222", "name": "Biren"}]
	}`)
	must("patch jodo", code, http.StatusOK, raw)
	if out["added_recipients"] != float64(1) || out["total"] != float64(2) {
		t.Fatalf("patch jawab galat: %s", raw)
	}
	code, out, raw = call("PATCH", "/api/v1/batches/"+batchID,
		`{"remove_recipients": ["919222222222"]}`)
	must("patch hatao", code, http.StatusOK, raw)
	if out["removed_recipients"] != float64(1) {
		t.Fatalf("patch hatana galat: %s", raw)
	}

	// Copy: naya batch, parent juda, approval nahi lagega.
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/copy", `{}`)
	must("copy", code, http.StatusCreated, raw)
	if out["parent_batch_id"] != batchID || out["status"] != "running" {
		t.Fatalf("copy jawab galat: %s", raw)
	}
	copyID, _ := out["id"].(string)

	// Report CSV + clicks + audit.
	req := httptest.NewRequest("GET", "/api/v1/batches/"+batchID+"/report.csv", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "919111111111") ||
		!strings.Contains(rec.Body.String(), "variant") {
		t.Fatalf("report.csv galat: %d %s", rec.Code, rec.Body.String())
	}
	code, out, raw = call("GET", "/api/v1/batches/"+batchID+"/clicks", "")
	must("clicks", code, http.StatusOK, raw)
	if out["total_clicks"] != float64(0) {
		t.Fatalf("clicks galat: %s", raw)
	}
	code, out, raw = call("GET", "/api/v1/batches/"+batchID+"/audit", "")
	must("audit", code, http.StatusOK, raw)
	audit, _ := out["audit"].([]any)
	actions := map[string]bool{}
	for _, e := range audit {
		if m, ok := e.(map[string]any); ok {
			actions[fmt.Sprint(m["action"])] = true
		}
	}
	for _, want := range []string{"created", "approved", "patched", "copied"} {
		if !actions[want] {
			t.Fatalf("audit me %q nahi hai: %s", want, raw)
		}
	}

	// Link click redirect: token banao, /r/ kholo, click gina jaye.
	if err := db.CreateBatchLink(ctx, "testtoken"+suffix, batchID, "",
		"https://example.com/offer"); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("GET", "/r/testtoken"+suffix, nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound ||
		rec.Header().Get("Location") != "https://example.com/offer" {
		t.Fatalf("redirect galat: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	code, out, raw = call("GET", "/api/v1/batches/"+batchID+"/clicks", "")
	must("clicks baad me", code, http.StatusOK, raw)
	if out["total_clicks"] != float64(1) {
		t.Fatalf("click gina nahi gaya: %s", raw)
	}

	// Poll vote ingest + poll_results.
	// Recipient ko kataar message se jodo jiska WA ID poll hai.
	recipients, err := db.ListBatchRecipients(ctx, batchID)
	if err != nil || len(recipients) == 0 {
		t.Fatalf("recipient nahi mile: %v", err)
	}
	msg, err := db.Enqueue(ctx, &store.Message{
		InstanceID: inst.ID, ToPhone: "919111111111",
		Kind: "poll", Text: "Pasand?",
		Payload: store.MarshalPayload(store.MessagePayload{
			PollQuestion: "Pasand?", PollOptions: []string{"Haan", "Nahi"}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	// WA message ID darj karo (asal me queue worker karta hai).
	if _, err := db.Pool().Exec(ctx,
		`UPDATE messages SET wa_message_id = $2, status = 'sent', sent_at = now() WHERE id = $1`,
		msg.ID, "poll-wa-"+suffix); err != nil {
		t.Fatal(err)
	}
	var target *store.BatchRecipient
	for i := range recipients {
		if recipients[i].Phone == "919111111111" {
			target = &recipients[i]
		}
	}
	if _, err := db.ClaimBatchRecipient(ctx, target.ID, "Pasand?", inst.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRecipientQueueMessage(ctx, target.ID, msg.ID); err != nil {
		t.Fatal(err)
	}
	recorded, err := db.RecordPollVoteForInstance(ctx, inst.ID,
		"poll-wa-"+suffix, "919111111111",
		[]string{store.PollOptionHash("Haan")})
	if err != nil || !recorded {
		t.Fatalf("poll vote darj nahi hua: %v %v", recorded, err)
	}
	code, out, raw = call("GET", "/api/v1/batches/"+batchID, "")
	must("batch report", code, http.StatusOK, raw)
	pollResults, _ := out["poll_results"].(map[string]any)
	if pollResults == nil || pollResults["total_voters"] != float64(1) {
		t.Fatalf("poll_results galat: %s", raw)
	}

	// Jawab aane par followup rukna (store parat).
	if _, err := db.MarkBatchReplyForInstance(ctx, inst.ID, "919111111111"); err != nil {
		t.Fatal(err)
	}

	// Preset load: sirf preset_name dekar batch banao.
	code, out, raw = call("POST", "/api/v1/batches", fmt.Sprintf(`{
		"instance_id": %q,
		"recipients": [{"phone": "919333333333"}],
		"settings": {"preset_name": "poll-preset"}
	}`, inst.ID))
	must("preset load batch", code, http.StatusCreated, raw)
	settings, _ = out["settings"].(map[string]any)
	if settings["kind"] != "poll" {
		t.Fatalf("preset load nahi hua: %s", raw)
	}

	// Preset hatao.
	code, out, raw = call("DELETE", "/api/v1/batch-presets?name=poll-preset", "")
	must("preset hatao", code, http.StatusOK, raw)
	if out["deleted"] != true {
		t.Fatalf("preset hata nahi: %s", raw)
	}

	// Galat kind 400, teen bhasha me se Hindi jawab.
	req = httptest.NewRequest("POST", "/api/v1/batches",
		strings.NewReader(fmt.Sprintf(`{
			"instance_id": %q,
			"recipients": [{"phone": "919111111111"}],
			"settings": {"kind": "video"}
		}`, inst.ID)))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept-Language", "hi")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "होना चाहिए") {
		t.Fatalf("Hindi error galat: %d %s", rec.Code, rec.Body.String())
	}
	_ = copyID
}
