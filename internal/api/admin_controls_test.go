package api

// Admin controls ke test. Unit test hamesha chalte hain; poora
// contract test asal PostgreSQL maangta hai
// (WAPIX_TEST_DATABASE_URL set ho tabhi chalta hai).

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

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/queue"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

func TestRateLimiterDynamicLimit(t *testing.T) {
	rl := newRateLimiter(120, time.Minute)
	if !rl.allowWindow("c1", 2, time.Minute) || !rl.allowWindow("c1", 2, time.Minute) {
		t.Fatal("limit ke andar anumati milni chahiye thi")
	}
	if rl.allowWindow("c1", 2, time.Minute) {
		t.Fatal("limit ke baad bhi anumati mil gayi")
	}
	// Doosre customer ki apni seema hai.
	if !rl.allowWindow("c2", 2, time.Minute) {
		t.Fatal("doosre customer ko anumati milni chahiye thi")
	}
	// Limit badha do to phir anumati milegi.
	if !rl.allowWindow("c1", 120, time.Minute) {
		t.Fatal("limit badhne par anumati milni chahiye thi")
	}
}

func TestTemporaryPasswordAndPricesDefault(t *testing.T) {
	pw, err := temporaryPassword()
	if err != nil || len(pw) != 16 {
		t.Fatalf("asthayi password galat: %q err=%v", pw, err)
	}
	prices := defaultPlanPrices()
	for _, plan := range []string{"starter", "growth", "business"} {
		price, ok := prices[plan]
		if !ok || price.Amount != nil || price.Currency != "INR" {
			t.Fatalf("%s ki keemat null/INR honi chahiye thi: %+v", plan, price)
		}
	}
	if !validCurrencyCode("INR") || validCurrencyCode("inr") ||
		validCurrencyCode("RUPEE") || validCurrencyCode("I1R") {
		t.Fatal("currency jaanch galat hai")
	}
}

// nakliEngine admin instance kaam ke liye hai — asal WhatsApp
// connection nahi banta, bas bulaye gaye kaam darj hote hain.
type nakliEngine struct {
	engine.Engine
	deleted []string
}

func (e *nakliEngine) Connect(context.Context, string) error    { return nil }
func (e *nakliEngine) Disconnect(context.Context, string) error { return nil }
func (e *nakliEngine) DropClient(context.Context, string) error { return nil }
func (e *nakliEngine) Logout(context.Context, string) error     { return nil }
func (e *nakliEngine) DeleteSession(_ context.Context, id string) error {
	e.deleted = append(e.deleted, id)
	return nil
}
func (e *nakliEngine) IsReady(string) bool         { return false }
func (e *nakliEngine) Events() <-chan engine.Event { return make(chan engine.Event) }
func (e *nakliEngine) Close() error                { return nil }

func TestAdminControlsIntegration(t *testing.T) {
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

	eng := &nakliEngine{}
	wh := webhook.NewDispatcher(db)
	manager := session.New(db, eng, wh, t.TempDir())
	worker := queue.NewWorker(db, manager, wh, 3*time.Second)
	handler := Handler(Deps{
		DB: db, Manager: manager, Queue: worker, Webhook: wh,
		AdminKey: adminKey, DefaultCustomerID: defaultCustomer.ID,
		AdminPath: adminPath,
	})

	do := func(method, path, body string, headers map[string]string) (int, map[string]any, string, http.Header) {
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, reader)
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
	admin := map[string]string{
		"Authorization":      "Bearer " + adminKey,
		"X-Wapix-Admin-Path": adminPath,
	}
	bearer := func(token string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + token}
	}
	mustStatus := func(what string, got, want int, raw string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, chahiye %d — %s", what, got, want, raw)
		}
	}

	// --- Auth guard ---
	code, _, raw, _ := do("GET", "/api/v1/admin/customers", "", nil)
	mustStatus("bina auth admin suchi", code, 401, raw)
	code, _, raw, _ = do("GET", "/api/v1/admin/customers", "",
		map[string]string{"Authorization": "Bearer " + adminKey})
	mustStatus("bina gupt header admin key", code, 401, raw)

	// Customer banao (admin se) — audit me bhi jayega.
	code, created, raw, _ := do("POST", "/api/v1/admin/customers",
		`{"name":"Controls Test `+suffix+`","plan":"growth"}`, admin)
	mustStatus("admin customer banana", code, 201, raw)
	customerID, _ := created["id"].(string)
	customerKey, _ := created["api_key"].(string)
	if customerID == "" || customerKey == "" {
		t.Fatalf("customer/key nahi mila: %s", raw)
	}
	defer db.DeleteCustomer(ctx, customerID)
	if created["requests_per_minute"] != nil || created["messages_per_minute"] != nil {
		t.Fatalf("naye customer ki rate limit null honi chahiye thi: %s", raw)
	}

	code, _, raw, _ = do("GET", "/api/v1/admin/overview", "", bearer(customerKey))
	mustStatus("customer key se admin", code, 403, raw)

	// --- Suspend / activate ---
	code, out, raw, _ := do("POST", "/api/v1/admin/customers/"+customerID+"/suspend", "", admin)
	mustStatus("suspend", code, 200, raw)
	if out["subscription_status"] != "suspended" {
		t.Fatalf("suspend ke baad sthiti: %s", raw)
	}
	code, out, raw, _ = do("POST", "/api/v1/admin/customers/"+customerID+"/activate", "", admin)
	mustStatus("activate", code, 200, raw)
	if out["subscription_status"] != "active" {
		t.Fatalf("activate ke baad sthiti: %s", raw)
	}

	// --- Rate limit: lagao, asal limiter maane, phir default ---
	rlCustomer, err := db.CreateCustomer(ctx, "RL "+suffix, "starter", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, rlCustomer.ID)
	rlKey, _, err := db.CreateAPIKey(ctx, rlCustomer.ID, nil, "rl key")
	if err != nil {
		t.Fatal(err)
	}
	code, out, raw, _ = do("PATCH", "/api/v1/admin/customers/"+rlCustomer.ID+"/rate-limit",
		`{"requests_per_minute":2,"messages_per_minute":1}`, admin)
	mustStatus("rate limit lagana", code, 200, raw)
	if out["requests_per_minute"] != float64(2) || out["messages_per_minute"] != float64(1) {
		t.Fatalf("rate limit jawab galat: %s", raw)
	}
	for i := 0; i < 2; i++ {
		code, _, raw, _ = do("GET", "/api/v1/instances", "", bearer(rlKey))
		mustStatus("limit ke andar request", code, 200, raw)
	}
	code, _, raw, _ = do("GET", "/api/v1/instances", "", bearer(rlKey))
	mustStatus("limit ke baad request", code, 429, raw)
	code, out, raw, _ = do("PATCH", "/api/v1/admin/customers/"+rlCustomer.ID+"/rate-limit",
		`{"requests_per_minute":0,"messages_per_minute":null}`, admin)
	mustStatus("rate limit default", code, 200, raw)
	if out["requests_per_minute"] != nil || out["messages_per_minute"] != nil {
		t.Fatalf("0/null par default (null) hona chahiye tha: %s", raw)
	}
	code, _, raw, _ = do("PATCH", "/api/v1/admin/customers/"+rlCustomer.ID+"/rate-limit",
		`{"requests_per_minute":-5}`, admin)
	mustStatus("negative rate limit", code, 400, raw)

	// --- View-as: sirf GET, admin raaste band ---
	code, out, raw, _ = do("POST", "/api/v1/admin/customers/"+customerID+"/view-as", "", admin)
	mustStatus("view-as", code, 200, raw)
	viewToken, _ := out["token"].(string)
	viewCustomer, _ := out["customer"].(map[string]any)
	if viewToken == "" || viewCustomer["id"] != customerID {
		t.Fatalf("view-as jawab galat: %s", raw)
	}
	code, _, raw, _ = do("GET", "/api/v1/instances", "", bearer(viewToken))
	mustStatus("view-as GET", code, 200, raw)
	code, _, raw, _ = do("POST", "/api/v1/instances", `{"name":"Naya"}`, bearer(viewToken))
	mustStatus("view-as POST", code, 403, raw)
	code, _, raw, _ = do("DELETE", "/api/v1/api-keys/kuch-bhi", "", bearer(viewToken))
	mustStatus("view-as DELETE", code, 403, raw)
	code, _, raw, _ = do("GET", "/api/v1/admin/customers", "", bearer(viewToken))
	mustStatus("view-as admin raasta", code, 403, raw)

	// --- Password reset: asthayi + diya hua, purana session band ---
	email := "controls-" + suffix + "@example.com"
	hash, err := store.HashPassword("purana-password-1")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := db.CreateCustomerAccount(ctx, "Reset Test", email, hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, acc.ID)
	code, loginOut, raw, _ := do("POST", "/api/v1/auth/login",
		`{"email":"`+email+`","password":"purana-password-1"}`, nil)
	mustStatus("customer login", code, 200, raw)
	oldSession, _ := loginOut["session_token"].(string)

	code, out, raw, _ = do("POST", "/api/v1/admin/customers/"+acc.ID+"/reset-password", "", admin)
	mustStatus("reset (asthayi)", code, 200, raw)
	temporary, _ := out["temporary_password"].(string)
	if out["ok"] != true || temporary == "" {
		t.Fatalf("asthayi password nahi mila: %s", raw)
	}
	code, _, raw, _ = do("GET", "/api/v1/auth/me", "", bearer(oldSession))
	mustStatus("purana session band", code, 401, raw)
	code, _, raw, _ = do("POST", "/api/v1/auth/login",
		`{"email":"`+email+`","password":"`+temporary+`"}`, nil)
	mustStatus("asthayi password se login", code, 200, raw)

	code, out, raw, _ = do("POST", "/api/v1/admin/customers/"+acc.ID+"/reset-password",
		`{"password":"naya-password-2"}`, admin)
	mustStatus("reset (diya hua)", code, 200, raw)
	if _, has := out["temporary_password"]; has {
		t.Fatalf("diye password par asthayi nahi aana chahiye tha: %s", raw)
	}
	code, _, raw, _ = do("POST", "/api/v1/auth/login",
		`{"email":"`+email+`","password":"naya-password-2"}`, nil)
	mustStatus("naye password se login", code, 200, raw)

	// --- Announcement ---
	defer db.DeleteSetting(ctx, store.SettingAnnouncement)
	code, out, raw, _ = do("PUT", "/api/v1/admin/announcement",
		`{"title":"Test Ghoshna","body":"Kal band rahega","active":true}`, admin)
	mustStatus("announcement set", code, 200, raw)
	if out["active"] != true || out["updated_at"] == nil {
		t.Fatalf("announcement jawab galat: %s", raw)
	}
	code, out, raw, _ = do("GET", "/api/v1/announcement", "", bearer(customerKey))
	mustStatus("customer announcement", code, 200, raw)
	if out["title"] != "Test Ghoshna" || out["active"] != true {
		t.Fatalf("customer announcement galat: %s", raw)
	}
	code, _, raw, _ = do("GET", "/api/v1/announcement", "", nil)
	mustStatus("bina login announcement", code, 401, raw)
	code, _, raw, _ = do("PUT", "/api/v1/admin/announcement",
		`{"title":"Test Ghoshna","body":"Kal band rahega","active":false}`, admin)
	mustStatus("announcement band", code, 200, raw)
	code, out, raw, _ = do("GET", "/api/v1/announcement", "", bearer(customerKey))
	mustStatus("band announcement customer ko", code, 200, raw)
	if out["active"] != false {
		t.Fatalf("band announcement active dikha: %s", raw)
	}
	code, _, raw, _ = do("DELETE", "/api/v1/admin/announcement", "", admin)
	mustStatus("announcement delete", code, 200, raw)
	code, out, raw, _ = do("GET", "/api/v1/admin/announcement", "", admin)
	mustStatus("announcement khaali", code, 200, raw)
	if out["active"] != false {
		t.Fatalf("khaali announcement: %s", raw)
	}

	// --- Settings (send interval) ---
	defer func() {
		_ = db.DeleteSetting(ctx, store.SettingSendIntervalMs)
		worker.SetInterval(3 * time.Second)
	}()
	code, out, raw, _ = do("PUT", "/api/v1/admin/settings",
		`{"send_interval_ms":1500}`, admin)
	mustStatus("settings set", code, 200, raw)
	if out["send_interval_ms"] != float64(1500) || worker.Interval() != 1500*time.Millisecond {
		t.Fatalf("send interval nahi laga: %s worker=%v", raw, worker.Interval())
	}
	code, out, raw, _ = do("GET", "/api/v1/admin/settings", "", admin)
	mustStatus("settings padhna", code, 200, raw)
	if out["send_interval_ms"] != float64(1500) {
		t.Fatalf("settings jawab galat: %s", raw)
	}
	code, _, raw, _ = do("PUT", "/api/v1/admin/settings",
		`{"send_interval_ms":999999}`, admin)
	mustStatus("settings seema se bahar", code, 400, raw)

	// --- Plan prices: null default, set, wapas null ---
	_ = db.DeleteSetting(ctx, store.SettingPlanPrices)
	defer db.DeleteSetting(ctx, store.SettingPlanPrices)
	code, out, raw, _ = do("GET", "/api/v1/admin/plan-prices", "", admin)
	mustStatus("plan prices default", code, 200, raw)
	for _, plan := range []string{"starter", "growth", "business"} {
		price, _ := out[plan].(map[string]any)
		if price == nil || price["amount"] != nil || price["currency"] != "INR" {
			t.Fatalf("%s keemat null/INR honi chahiye thi: %s", plan, raw)
		}
	}
	code, out, raw, _ = do("PUT", "/api/v1/admin/plan-prices",
		`{"starter":{"amount":499,"currency":"INR"},"growth":{"amount":null,"currency":"INR"},"business":{"amount":1999.5,"currency":"usd"}}`, admin)
	mustStatus("plan prices set", code, 200, raw)
	starter, _ := out["starter"].(map[string]any)
	business, _ := out["business"].(map[string]any)
	if starter["amount"] != float64(499) || business["currency"] != "USD" {
		t.Fatalf("plan prices jawab galat: %s", raw)
	}
	code, _, raw, _ = do("PUT", "/api/v1/admin/plan-prices",
		`{"starter":{"amount":-1,"currency":"INR"}}`, admin)
	mustStatus("negative keemat", code, 400, raw)
	code, _, raw, _ = do("PUT", "/api/v1/admin/plan-prices",
		`{"starter":{"amount":10,"currency":"RUPEE"}}`, admin)
	mustStatus("galat currency", code, 400, raw)

	// --- Queue pause/resume (DB me yaad) ---
	defer func() {
		_ = db.SetSetting(ctx, store.SettingQueuePaused, "false")
		worker.SetPaused(false)
	}()
	code, out, raw, _ = do("POST", "/api/v1/admin/queue", `{"paused":true}`, admin)
	mustStatus("queue pause", code, 200, raw)
	if out["paused"] != true || !worker.Paused() {
		t.Fatalf("queue pause nahi laga: %s", raw)
	}
	if paused, err := db.QueuePaused(ctx); err != nil || !paused {
		t.Fatalf("DB me pause yaad nahi: paused=%v err=%v", paused, err)
	}
	code, out, raw, _ = do("GET", "/api/v1/admin/queue", "", admin)
	mustStatus("queue sthiti", code, 200, raw)
	if out["paused"] != true {
		t.Fatalf("queue sthiti galat: %s", raw)
	}
	code, out, raw, _ = do("POST", "/api/v1/admin/queue", `{"paused":false}`, admin)
	mustStatus("queue resume", code, 200, raw)
	if out["paused"] != false || worker.Paused() {
		t.Fatalf("queue resume nahi hua: %s", raw)
	}

	// --- Instance: filter, disconnect/restart/logout/delete ---
	inst, err := db.CreateInstance(ctx, customerID, "Controls Instance")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetADJID(ctx, inst.ID, "919999999999:1@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateInstanceState(ctx, inst.ID, "restricted",
		"919999999999", "", "rok lagi hai", nil); err != nil {
		t.Fatal(err)
	}
	code, out, raw, _ = do("GET", "/api/v1/admin/instances?state=restricted", "", admin)
	mustStatus("instance filter restricted", code, 200, raw)
	if !strings.Contains(raw, inst.ID) {
		t.Fatalf("restricted suchi me instance nahi: %s", raw)
	}
	code, out, raw, _ = do("GET", "/api/v1/admin/instances?state=connected", "", admin)
	mustStatus("instance filter connected", code, 200, raw)
	if strings.Contains(raw, inst.ID) {
		t.Fatalf("connected suchi me restricted instance aa gaya: %s", raw)
	}
	code, _, raw, _ = do("GET", "/api/v1/admin/instances?state=galat", "", admin)
	mustStatus("instance filter galat", code, 400, raw)

	// Message suchi ke liye ek message kataar me daalo.
	if _, err := db.EnqueueMessage(ctx, inst.ID, "918888888888", "namaste test "+suffix); err != nil {
		t.Fatal(err)
	}
	code, out, raw, _ = do("GET",
		"/api/v1/admin/messages?customer_id="+customerID+"&q="+suffix, "", admin)
	mustStatus("admin message suchi", code, 200, raw)
	messages, _ := out["messages"].([]any)
	if out["total"] != float64(1) || len(messages) != 1 {
		t.Fatalf("message suchi galat: %s", raw)
	}
	first, _ := messages[0].(map[string]any)
	if first["instance_name"] != "Controls Instance" || first["to"] != "918888888888" ||
		first["status"] != "queued" {
		t.Fatalf("message record galat: %s", raw)
	}

	code, out, raw, _ = do("POST", "/api/v1/admin/instances/"+inst.ID+"/disconnect", "", admin)
	mustStatus("instance disconnect", code, 200, raw)
	if out["state"] != "disconnected" {
		t.Fatalf("disconnect ke baad sthiti: %s", raw)
	}
	code, out, raw, _ = do("POST", "/api/v1/admin/instances/"+inst.ID+"/restart", "", admin)
	mustStatus("instance restart", code, 200, raw)
	if out["id"] != inst.ID {
		t.Fatalf("restart jawab galat: %s", raw)
	}
	code, out, raw, _ = do("POST", "/api/v1/admin/instances/"+inst.ID+"/logout", "", admin)
	mustStatus("instance logout", code, 200, raw)
	if out["state"] != "logged-out" {
		t.Fatalf("logout ke baad sthiti: %s", raw)
	}

	// Webhook delivery record.
	deliveryID, err := db.CreateWebhookDelivery(ctx, inst.ID, inst.Name,
		"message.sent", "https://example.com/hook")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateWebhookDelivery(ctx, deliveryID, "failed", 3, "jawab 500"); err != nil {
		t.Fatal(err)
	}
	code, out, raw, _ = do("GET", "/api/v1/admin/webhook-deliveries?status=failed", "", admin)
	mustStatus("webhook delivery suchi", code, 200, raw)
	if !strings.Contains(raw, deliveryID) {
		t.Fatalf("delivery record nahi mila: %s", raw)
	}

	// Webhook secret backup me nahi jaana chahiye.
	webhookSecret := "whsec-test-" + suffix
	if err := db.SetWebhook(ctx, inst.ID, "https://example.com/hook", webhookSecret); err != nil {
		t.Fatal(err)
	}

	// --- Audit log: saare badlav darj, actor admin-key ---
	code, out, raw, _ = do("GET", "/api/v1/admin/audit-log?limit=100", "", admin)
	mustStatus("audit suchi", code, 200, raw)
	for _, action := range []string{
		"customer.create", "customer.suspend", "customer.activate",
		"customer.rate_limit", "customer.view_as", "customer.reset_password",
		"announcement.set", "settings.update", "plan_prices.update",
		"queue.pause", "queue.resume", "instance.disconnect",
		"instance.restart", "instance.logout",
	} {
		if !strings.Contains(raw, `"`+action+`"`) {
			t.Fatalf("audit me %s nahi mila", action)
		}
	}
	if !strings.Contains(raw, `"actor":"admin-key"`) {
		t.Fatalf("audit actor admin-key nahi: %s", raw)
	}
	if strings.Contains(raw, temporary) || strings.Contains(raw, viewToken) {
		t.Fatal("audit me secret chala gaya")
	}

	// --- Backup: file, hash hai, secret nahi ---
	code, _, raw, header := do("GET", "/api/v1/admin/backup", "", admin)
	mustStatus("backup", code, 200, raw[:min(len(raw), 200)])
	disposition := header.Get("Content-Disposition")
	if !strings.Contains(disposition, "attachment") ||
		!strings.Contains(disposition, "wapix-backup-") ||
		!strings.Contains(disposition, ".json") {
		t.Fatalf("backup header galat: %q", disposition)
	}
	for _, want := range []string{`"customers"`, `"instances"`, `"api_keys"`,
		`"key_hash"`, `"messages"`, `"webhooks"`, `"settings"`,
		`"audit_log"`, customerID} {
		if !strings.Contains(raw, want) {
			t.Fatalf("backup me %s nahi mila", want)
		}
	}
	for _, secret := range []string{customerKey, viewToken, webhookSecret,
		temporary, "auth_sessions", adminKey} {
		if strings.Contains(raw, secret) {
			t.Fatalf("backup me secret chala gaya: %s", secret)
		}
	}

	// Manifest: file ki SHA-256 jaanch pass ho, trailer hash
	// manifest ke overall hash se mile.
	manifest, err := store.VerifyBackup(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("backup manifest jaanch fail: %v", err)
	}
	if header.Get("X-Backup-Sha256") != manifest.OverallSHA256 {
		t.Fatalf("backup trailer hash manifest se nahi milta: %q != %q",
			header.Get("X-Backup-Sha256"), manifest.OverallSHA256)
	}
	if manifest.Sections["customers"].Rows < 1 {
		t.Fatalf("manifest me customers rows nahi: %+v", manifest.Sections)
	}

	// --- Instance delete + customer delete saaf ---
	code, out, raw, _ = do("DELETE", "/api/v1/admin/instances/"+inst.ID, "", admin)
	mustStatus("instance delete", code, 200, raw)
	if out["ok"] != true {
		t.Fatalf("instance delete jawab: %s", raw)
	}
	if _, err := db.GetInstance(ctx, inst.ID); err == nil {
		t.Fatal("instance delete ke baad bhi mila")
	}

	code, _, raw, _ = do("DELETE", "/api/v1/admin/customers/"+defaultCustomer.ID, "", admin)
	mustStatus("default customer delete rok", code, 409, raw)

	code, out, raw, _ = do("DELETE", "/api/v1/admin/customers/"+customerID, "", admin)
	mustStatus("customer delete", code, 200, raw)
	if out["ok"] != true {
		t.Fatalf("customer delete jawab: %s", raw)
	}
	if _, err := db.GetCustomer(ctx, customerID); err == nil {
		t.Fatal("customer delete ke baad bhi mila")
	}
	if _, err := db.LookupAPIKey(ctx, customerKey); err == nil {
		t.Fatal("delete customer ki key ab bhi chal rahi hai")
	}
	code, _, raw, _ = do("GET", "/api/v1/instances", "", bearer(viewToken))
	mustStatus("delete ke baad view-as session", code, 401, raw)
}
