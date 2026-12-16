package api

// Batch + opt-out API contract ke test: settings jaanch bina DB,
// poora contract asal PostgreSQL par (WAPIX_TEST_DATABASE_URL
// set ho tabhi) asal API key auth ke saath.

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

func TestValidBatchSettings(t *testing.T) {
	ok := store.BatchSettings{TypingSeconds: 3, DelayMinSeconds: 5, DelayMaxSeconds: 15,
		BatchSize: 50, RestSeconds: 300}
	if !validBatchSettings(ok) {
		t.Fatal("sahi settings ruk gayi")
	}
	for _, bad := range []store.BatchSettings{
		{TypingSeconds: 61},
		{DelayMinSeconds: 20, DelayMaxSeconds: 10},
		{DelayMaxSeconds: 3601},
		{BatchSize: 10001},
		{RestSeconds: 86401},
		{TypingSeconds: -1},
	} {
		if validBatchSettings(bad) {
			t.Errorf("galat settings chal gayi: %+v", bad)
		}
	}
}

// Delivery-settings validation without a DB.
func TestValidateBatchDeliverySettings(t *testing.T) {
	ok := store.BatchSettings{
		Preset: "safe", ScheduledAt: "2026-12-20T10:00:00+05:30",
		QuietHours: store.BatchQuietHours{Enabled: true, StartHour: 22,
			EndHour: 7, Timezone: "Asia/Kolkata"},
		HourlyLimit: 100, DailyLimit: 1000,
		InstanceIDs: []string{"a", "b"},
		Media: store.BatchMedia{Type: "image",
			URL: "https://example.com/a.jpg", CaptionRotation: true},
		MediaURLs: []string{"https://example.com/b.mp4"},
		Links:     []string{"https://example.com/x"},
		Sequence: []store.BatchSequenceStep{
			{Type: "text", Text: "hi"},
			{Type: "media", MediaURL: "https://example.com/p.jpg", GapSeconds: 5},
		},
		AutoDeleteSeconds: 3600, RetryCount: 3, RetryDelaySeconds: 60,
		AutoStopFailPercent: 50, AutoStopMinSent: 10,
	}
	if reason, valid := validateBatchDeliverySettings(ok); !valid {
		t.Fatalf("sahi delivery settings ruk gayi: %s", reason)
	}
	for _, bad := range []store.BatchSettings{
		{Preset: "turbo"},
		{ScheduledAt: "kal subah"},
		{QuietHours: store.BatchQuietHours{Enabled: true, StartHour: 24, EndHour: 7}},
		{QuietHours: store.BatchQuietHours{Enabled: true, StartHour: 7, EndHour: 7}},
		{QuietHours: store.BatchQuietHours{Enabled: true, StartHour: 22, EndHour: 7, Timezone: "Galat/Jagah"}},
		{HourlyLimit: -1},
		{Media: store.BatchMedia{Type: "audio", URL: "https://example.com/a.mp3"}},
		{Media: store.BatchMedia{Type: "image", URL: "http://127.0.0.1/a.jpg"}},
		{MediaURLs: []string{"ftp://example.com/a.jpg"}},
		{Links: []string{"javascript:alert(1)"}},
		{Sequence: []store.BatchSequenceStep{{Type: "text", Text: " "}}},
		{Sequence: []store.BatchSequenceStep{{Type: "media", MediaURL: ""}}},
		{Sequence: []store.BatchSequenceStep{{Type: "voice", Text: "hi"}}},
		{AutoDeleteSeconds: 604801},
		{RetryCount: 11},
		{AutoStopFailPercent: 101},
	} {
		if _, valid := validateBatchDeliverySettings(bad); valid {
			t.Errorf("galat delivery settings chal gayi: %+v", bad)
		}
	}
}

func TestBatchOptoutAPIIntegration(t *testing.T) {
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
	custA, err := db.CreateCustomer(ctx, "Batch API A "+suffix, "business", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, custA.ID)
	custB, err := db.CreateCustomer(ctx, "Batch API B "+suffix, "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, custB.ID)
	inst, err := db.CreateInstance(ctx, custA.ID, "Batch Instance "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	keyA, _, err := db.CreateAPIKey(ctx, custA.ID, nil, "batch test")
	if err != nil {
		t.Fatal(err)
	}
	keyB, _, err := db.CreateAPIKey(ctx, custB.ID, nil, "batch test")
	if err != nil {
		t.Fatal(err)
	}

	handler := Handler(Deps{DB: db})
	call := func(method, path, key, body string) (int, map[string]any, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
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

	// Bina auth 401, anjaan raasta 404.
	code, _, raw := call("GET", "/api/v1/batches", "", "")
	must("bina auth", code, http.StatusUnauthorized, raw)

	// Opt-out jodo + suchi.
	code, out, raw := call("POST", "/api/v1/optouts", keyA, `{"phone":"+91 92222-22222"}`)
	must("opt-out jodo", code, http.StatusCreated, raw)
	if out["phone"] != "919222222222" || out["source"] != "manual" {
		t.Fatalf("opt-out jawab galat: %s", raw)
	}
	code, out, raw = call("GET", "/api/v1/optouts", keyA, "")
	must("opt-out suchi", code, http.StatusOK, raw)
	if list, _ := out["optouts"].([]any); len(list) != 1 {
		t.Fatalf("opt-out suchi me 1 hona chahiye: %s", raw)
	}

	// Estimate.
	code, out, raw = call("POST", "/api/v1/batches/estimate", keyA,
		`{"count":10,"settings":{"typing_seconds":2,"delay_min_seconds":10,"delay_max_seconds":20,"batch_size":5,"rest_seconds":60}}`)
	must("estimate", code, http.StatusOK, raw)
	if out["estimate_seconds"] != float64(215) {
		t.Fatalf("estimate galat: %s", raw)
	}

	// Batch banao: 1 pending, 1 opt-out skipped, 1 duplicate skipped.
	createBody := fmt.Sprintf(`{
		"instance_id": %q, "name": "December offer",
		"recipients": [
			{"phone":"919111111111","name":"Asha","vars":{"city":"Mathili"}},
			{"phone":"919222222222","name":"Band"},
			{"phone":"919111111111","name":"Asha dobara"}
		],
		"messages": ["Hello {{name}}, {{city}} offer", "Hi {{name}}"],
		"settings": {"typing_seconds":2,"delay_min_seconds":5,"delay_max_seconds":10,"batch_size":50,"rest_seconds":60,"check_numbers":false,"dedupe":true}
	}`, inst.ID)
	code, out, raw = call("POST", "/api/v1/batches", keyA, createBody)
	must("batch banao", code, http.StatusCreated, raw)
	batchID, _ := out["id"].(string)
	if batchID == "" || out["status"] != "running" ||
		out["total"] != float64(3) || out["pending"] != float64(1) ||
		out["skipped"] != float64(2) || out["sent"] != float64(0) {
		t.Fatalf("batch jawab galat: %s", raw)
	}
	if _, ok := out["estimate_seconds"]; !ok {
		t.Fatalf("estimate_seconds gayab: %s", raw)
	}
	if _, ok := out["created_at"]; !ok {
		t.Fatalf("created_at gayab: %s", raw)
	}

	// Suchi + report.
	code, out, raw = call("GET", "/api/v1/batches", keyA, "")
	must("batch suchi", code, http.StatusOK, raw)
	if list, _ := out["batches"].([]any); len(list) != 1 {
		t.Fatalf("batch suchi me 1 hona chahiye: %s", raw)
	}
	code, out, raw = call("GET", "/api/v1/batches/"+batchID, keyA, "")
	must("batch report", code, http.StatusOK, raw)
	report, _ := out["recipients"].([]any)
	if len(report) != 3 {
		t.Fatalf("report me 3 recipient hone chahiye: %s", raw)
	}
	second, _ := report[1].(map[string]any)
	if second["status"] != "skipped" || second["error"] != "opted_out" {
		t.Fatalf("report dusra recipient galat: %s", raw)
	}

	// Doosra customer batch nahi dekhega, pause bhi nahi karega.
	code, _, raw = call("GET", "/api/v1/batches/"+batchID, keyB, "")
	must("doosre ka batch", code, http.StatusNotFound, raw)
	code, _, raw = call("POST", "/api/v1/batches/"+batchID+"/pause", keyB, "")
	must("doosre ka pause", code, http.StatusNotFound, raw)

	// Pause -> resume -> cancel; cancel ke baad pause 409.
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/pause", keyA, "")
	must("pause", code, http.StatusOK, raw)
	if out["status"] != "paused" {
		t.Fatalf("pause sthiti galat: %s", raw)
	}
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/resume", keyA, "")
	must("resume", code, http.StatusOK, raw)
	if out["status"] != "running" {
		t.Fatalf("resume sthiti galat: %s", raw)
	}
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/cancel", keyA, "")
	must("cancel", code, http.StatusOK, raw)
	if out["status"] != "cancelled" || out["pending"] != float64(0) ||
		out["skipped"] != float64(3) {
		t.Fatalf("cancel ke baad ginati galat: %s", raw)
	}
	code, _, raw = call("POST", "/api/v1/batches/"+batchID+"/pause", keyA, "")
	must("cancel ke baad pause", code, http.StatusConflict, raw)

	// Test message: opt-out par 403, aam number par 202 queued.
	testBody := fmt.Sprintf(`{"instance_id":%q,"phone":"919222222222","message":"test"}`, inst.ID)
	code, _, raw = call("POST", "/api/v1/batches/test", keyA, testBody)
	must("opt-out par test", code, http.StatusForbidden, raw)
	testBody = fmt.Sprintf(`{"instance_id":%q,"phone":"919111111111","message":"test sandesh"}`, inst.ID)
	code, out, raw = call("POST", "/api/v1/batches/test", keyA, testBody)
	must("test message", code, http.StatusAccepted, raw)
	if out["status"] != "queued" || out["message_id"] == "" {
		t.Fatalf("test jawab galat: %s", raw)
	}

	// Galat batch: khali recipients 400, doosre ka instance 404.
	code, _, raw = call("POST", "/api/v1/batches", keyA,
		fmt.Sprintf(`{"instance_id":%q,"recipients":[],"messages":["hi"]}`, inst.ID))
	must("khali recipients", code, http.StatusBadRequest, raw)
	code, _, raw = call("POST", "/api/v1/batches", keyB, createBody)
	must("doosre ke instance par batch", code, http.StatusNotFound, raw)

	// Opt-out hatao.
	code, out, raw = call("DELETE", "/api/v1/optouts", keyA, `{"phone":"919222222222"}`)
	must("opt-out hatao", code, http.StatusOK, raw)
	if out["deleted"] != true {
		t.Fatalf("deleted true hona chahiye: %s", raw)
	}
}

// Delivery-settings API contract on real PostgreSQL: scheduled status,
// settings echo, preset bharna, number rotation malik jaanch,
// galat settings 400 teen bhasha ke saath.
func TestBatchDeliverySettingsAPIIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	cust, err := db.CreateCustomer(ctx, "Delivery Settings API "+suffix, "business", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust.ID)
	inst1, err := db.CreateInstance(ctx, cust.ID, "W2A-1 "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	inst2, err := db.CreateInstance(ctx, cust.ID, "W2A-2 "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := db.CreateAPIKey(ctx, cust.ID, nil, "delivery settings test")
	if err != nil {
		t.Fatal(err)
	}
	handler := Handler(Deps{DB: db})
	call := func(method, path, body, lang string) (int, map[string]any, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		if lang != "" {
			req.Header.Set("Accept-Language", lang)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}

	scheduledAt := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`{
		"instance_id": %q,
		"name": "delivery-settings",
		"recipients": [{"phone":"919111111111","name":"Asha"}],
		"messages": ["Offer {{name}} {{link}}"],
		"settings": {
			"scheduled_at": %q,
			"quiet_hours": {"enabled": true, "start_hour": 22, "end_hour": 7, "timezone": "Asia/Kolkata"},
			"hourly_limit": 100, "daily_limit": 1000,
			"preset": "safe",
			"instance_ids": [%q, %q],
			"media": {"type": "image", "url": "https://example.com/a.jpg", "caption_rotation": true},
			"links": ["https://example.com/x"],
			"auto_delete_seconds": 3600,
			"retry_count": 2, "retry_delay_seconds": 30,
			"auto_stop_fail_percent": 50, "auto_stop_min_sent": 10
		}
	}`, inst1.ID, scheduledAt, inst1.ID, inst2.ID)
	code, out, raw := call("POST", "/api/v1/batches", body, "")
	if code != http.StatusCreated {
		t.Fatalf("delivery-settings batch: %d — %s", code, raw)
	}
	if out["status"] != "scheduled" {
		t.Fatalf("status scheduled chahiye: %s", raw)
	}
	settings, _ := out["settings"].(map[string]any)
	if settings["preset"] != "safe" ||
		settings["delay_min_seconds"] != float64(30) ||
		settings["delay_max_seconds"] != float64(60) ||
		settings["batch_size"] != float64(20) ||
		settings["rest_seconds"] != float64(600) ||
		settings["hourly_limit"] != float64(100) ||
		settings["auto_delete_seconds"] != float64(3600) ||
		settings["retry_count"] != float64(2) ||
		settings["scheduled_at"] == "" || settings["scheduled_at"] == nil {
		t.Fatalf("settings echo/preset galat: %s", raw)
	}
	if ids, _ := out["instance_ids"].([]any); len(ids) != 2 {
		t.Fatalf("instance_ids echo galat: %s", raw)
	}
	if out["scheduled_at"] == nil || out["stop_reason"] != "" {
		t.Fatalf("scheduled_at/stop_reason galat: %s", raw)
	}
	batchID, _ := out["id"].(string)

	// Scheduled pause -> resume (wapas scheduled) -> cancel.
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/pause", "", "")
	if code != http.StatusOK || out["status"] != "paused" {
		t.Fatalf("scheduled pause: %d %s", code, raw)
	}
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/resume", "", "")
	if code != http.StatusOK || out["status"] != "scheduled" {
		t.Fatalf("resume wapas scheduled: %d %s", code, raw)
	}
	code, out, raw = call("POST", "/api/v1/batches/"+batchID+"/cancel", "", "")
	if code != http.StatusOK || out["status"] != "cancelled" {
		t.Fatalf("scheduled cancel: %d %s", code, raw)
	}

	// Sequence-only batch (messages khali chalega).
	seqBody := fmt.Sprintf(`{
		"instance_ids": [%q],
		"recipients": [{"phone":"919111111111","name":"Asha"}],
		"settings": {"sequence": [
			{"type": "text", "text": "Namaste {{name}}"},
			{"type": "media", "media_url": "https://example.com/p.jpg", "text": "photo", "gap_seconds": 5}
		]}
	}`, inst2.ID)
	code, out, raw = call("POST", "/api/v1/batches", seqBody, "")
	if code != http.StatusCreated || out["status"] != "running" ||
		out["instance_id"] != inst2.ID {
		t.Fatalf("sequence batch: %d %s", code, raw)
	}
	seqID, _ := out["id"].(string)
	code, _, raw = call("POST", "/api/v1/batches/"+seqID+"/cancel", "", "")
	if code != http.StatusOK {
		t.Fatalf("sequence cancel: %d %s", code, raw)
	}

	// Galat preset 400, Hindi me bhi.
	badBody := fmt.Sprintf(`{
		"instance_id": %q,
		"recipients": [{"phone":"919111111111"}],
		"messages": ["hi"],
		"settings": {"preset": "turbo"}
	}`, inst1.ID)
	code, out, raw = call("POST", "/api/v1/batches", badBody, "hi")
	if code != http.StatusBadRequest ||
		!strings.Contains(fmt.Sprint(out["error"]), "Preset") {
		t.Fatalf("galat preset Hindi 400 chahiye: %d %s", code, raw)
	}

	// Estimate preset ke saath settings wapas.
	code, out, raw = call("POST", "/api/v1/batches/estimate",
		`{"count":10,"settings":{"preset":"normal"}}`, "")
	if code != http.StatusOK {
		t.Fatalf("estimate: %d %s", code, raw)
	}
	estSettings, _ := out["settings"].(map[string]any)
	if estSettings["delay_min_seconds"] != float64(10) {
		t.Fatalf("estimate preset nahi bhara: %s", raw)
	}
}
