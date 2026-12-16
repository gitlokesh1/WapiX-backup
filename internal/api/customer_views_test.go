package api

// Customer-view tests: jaanch wale hisse bina DB,
// poora contract asal PostgreSQL par (WAPIX_TEST_DATABASE_URL set
// ho tabhi). Route abhi coordinator bandhega, isliye handler
// seedhe auth context ke saath bulaye jaate hain.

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

	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

func TestValidStatusFilter(t *testing.T) {
	for _, s := range []string{"", "queued", "sending", "sent", "failed"} {
		if !validMessageStatus(s) {
			t.Errorf("message status %q sahi hona chahiye tha", s)
		}
	}
	for _, s := range []string{"pending", "dropped", "SENT", "kuch-bhi"} {
		if validMessageStatus(s) {
			t.Errorf("message status %q galat hona chahiye tha", s)
		}
	}
	for _, s := range []string{"", "pending", "delivered", "failed", "dropped"} {
		if !validDeliveryStatus(s) {
			t.Errorf("delivery status %q sahi hona chahiye tha", s)
		}
	}
	for _, s := range []string{"queued", "sent", "DELIVERED"} {
		if validDeliveryStatus(s) {
			t.Errorf("delivery status %q galat hona chahiye tha", s)
		}
	}
}

func TestValidInstanceName(t *testing.T) {
	if name, ok := validInstanceName("  Meri Dukaan  "); !ok || name != "Meri Dukaan" {
		t.Fatalf("saaf naam nahi mila: %q ok=%v", name, ok)
	}
	// 80 akshar (bahubytee bhi) chalega, 81 nahi.
	if _, ok := validInstanceName(strings.Repeat("द", 80)); !ok {
		t.Fatal("80 akshar ka naam ruk gaya")
	}
	for _, bad := range []string{
		"", "   ", strings.Repeat("a", 81),
		"beech\nme newline", "tab\twala", "del\x7fwala",
	} {
		if _, ok := validInstanceName(bad); ok {
			t.Errorf("galat naam %q chal gaya", bad)
		}
	}
}

func TestScopedInstanceFilter(t *testing.T) {
	cases := []struct {
		scoped, query, want string
		mismatch            bool
	}{
		{"", "", "", false},
		{"", "inst-1", "inst-1", false},
		{"inst-1", "", "inst-1", false},
		{"inst-1", "inst-1", "inst-1", false},
		{"inst-1", "inst-2", "", true},
	}
	for _, c := range cases {
		got, mismatch := scopedInstanceFilter(c.scoped, c.query)
		if got != c.want || mismatch != c.mismatch {
			t.Errorf("scoped=%q query=%q: mila (%q,%v), chahiye (%q,%v)",
				c.scoped, c.query, got, mismatch, c.want, c.mismatch)
		}
	}
}

// DB chhune se pehle wale rok: scoped key ke malik-kaam 403,
// scoped key ka doosra instance 404, galat status 400 — nil DB
// par bhi panic nahi hona chahiye.
func TestCustomerViewsRokBinaDB(t *testing.T) {
	s := &server{}
	scoped := authInfo{customerID: "c1", instanceID: "inst-1"}
	call := func(handler func(http.ResponseWriter, *http.Request),
		method, path, id, body string, auth authInfo) int {
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, reader)
		if id != "" {
			req.SetPathValue("id", id)
		}
		req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, auth))
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec.Code
	}

	if code := call(s.renameInstance, "PATCH", "/api/v1/instances/inst-1",
		"inst-1", `{"name":"Naya"}`, scoped); code != http.StatusForbidden {
		t.Fatalf("scoped rename par 403 chahiye tha, mila %d", code)
	}
	if code := call(s.disconnectInstance, "POST",
		"/api/v1/instances/inst-1/disconnect", "inst-1", "", scoped); code != http.StatusForbidden {
		t.Fatalf("scoped disconnect par 403 chahiye tha, mila %d", code)
	}
	if code := call(s.restartInstance, "POST",
		"/api/v1/instances/inst-1/restart", "inst-1", "", scoped); code != http.StatusForbidden {
		t.Fatalf("scoped restart par 403 chahiye tha, mila %d", code)
	}
	if code := call(s.listCustomerMessages, "GET",
		"/api/v1/messages?instance_id=inst-2", "", "", scoped); code != http.StatusNotFound {
		t.Fatalf("scoped doosra instance par 404 chahiye tha, mila %d", code)
	}
	if code := call(s.listCustomerMessages, "GET",
		"/api/v1/messages?status=pending", "", "", scoped); code != http.StatusBadRequest {
		t.Fatalf("galat message status par 400 chahiye tha, mila %d", code)
	}
	if code := call(s.customerWebhookDeliveries, "GET",
		"/api/v1/instances/inst-2/webhook/deliveries", "inst-2", "", scoped); code != http.StatusNotFound {
		t.Fatalf("scoped doosre ki delivery par 404 chahiye tha, mila %d", code)
	}
}

// Naye scoped sandesh teenon bhasha me badalte hain.
func TestScopedActionTranslations(t *testing.T) {
	for _, kaam := range []string{
		"instance ka naam badalna",
		"instance disconnect karna",
		"instance restart karna",
	} {
		msg := "instance-scoped key se " + kaam + " nahi ho sakta — customer key use karein"
		en, hi, zh := translateError(msg, "en"), translateError(msg, "hi"), translateError(msg, "zh")
		if en == msg || hi == msg || zh == msg || en == hi || hi == zh {
			t.Errorf("%q ka anuvaad adhoora: en=%q hi=%q zh=%q", kaam, en, hi, zh)
		}
		if strings.Contains(en, kaam) || strings.Contains(hi, kaam) || strings.Contains(zh, kaam) {
			t.Errorf("%q ka Hinglish hissa anuvaad me reh gaya: en=%q hi=%q zh=%q",
				kaam, en, hi, zh)
		}
	}
}

func TestCustomerViewsIntegration(t *testing.T) {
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
	custA, err := db.CreateCustomer(ctx, "Views A "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, custA.ID)
	custB, err := db.CreateCustomer(ctx, "Views B "+suffix, "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, custB.ID)

	instA1, err := db.CreateInstance(ctx, custA.ID, "Dukaan "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	instA2, err := db.CreateInstance(ctx, custA.ID, "Khali "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	instB, err := db.CreateInstance(ctx, custB.ID, "Doosra "+suffix)
	if err != nil {
		t.Fatal(err)
	}

	// Message seed: A1 par aaj ke sent/failed, 10 din purana sent,
	// 40 din purana queued; B par ek sent (A ko kabhi na dikhe).
	seedMsg := func(instanceID, to, text, status string, ageDays int) {
		t.Helper()
		_, err := db.Pool().Exec(ctx, `
			INSERT INTO messages (instance_id, to_phone, text, kind, status, created_at)
			VALUES ($1, $2, $3, 'text', $4, now() - make_interval(days => $5))`,
			instanceID, to, text, status, ageDays)
		if err != nil {
			t.Fatalf("message seed fail: %v", err)
		}
	}
	seedMsg(instA1.ID, "919000000001", "aaj wala 50% off "+suffix, "sent", 0)
	seedMsg(instA1.ID, "919000000002", "fail wala "+suffix, "failed", 0)
	seedMsg(instA1.ID, "919000000003", "das din purana "+suffix, "sent", 10)
	seedMsg(instA1.ID, "919000000004", "chalis din purana "+suffix, "queued", 40)
	seedMsg(instB.ID, "919000000005", "B ka message "+suffix, "sent", 0)

	// Webhook delivery seed: A1 par delivered + dropped (bandha
	// roop), B par ek delivered.
	if _, err := db.CreateWebhookDelivery(ctx, instA1.ID, instA1.Name,
		"message.sent", "https://example.com/hook"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateDroppedWebhookDelivery(ctx, instA1.ID, instA1.Name,
		"message.sent", "https://example.com/hook", "evt-"+suffix, "queue_full"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateWebhookDelivery(ctx, instB.ID, instB.Name,
		"message.sent", "https://example.com/hook"); err != nil {
		t.Fatal(err)
	}

	manager := session.New(db, &nakliEngine{}, webhook.NewDispatcher(db), t.TempDir())
	s := &server{deps: Deps{DB: db, Manager: manager}}

	call := func(handler func(http.ResponseWriter, *http.Request),
		method, path, id, body string, auth authInfo) (int, map[string]any, string) {
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, reader)
		if id != "" {
			req.SetPathValue("id", id)
		}
		req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, auth))
		rec := httptest.NewRecorder()
		handler(rec, req)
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
	ownerA := authInfo{customerID: custA.ID}
	scopedA1 := authInfo{customerID: custA.ID, instanceID: instA1.ID}

	// --- Message suchi: sirf apne, customer khana nahi ---
	code, out, raw := call(s.listCustomerMessages, "GET", "/api/v1/messages", "", "", ownerA)
	must("customer message suchi", code, 200, raw)
	if out["total"] != float64(4) {
		t.Fatalf("A ke kul 4 message chahiye the: %s", raw)
	}
	if strings.Contains(raw, "customer_id") || strings.Contains(raw, "customer_name") {
		t.Fatalf("jawab me customer khana aa gaya: %s", raw)
	}
	// Status filter + khoj (LIKE vishesh akshar aam akshar hai).
	code, out, raw = call(s.listCustomerMessages, "GET",
		"/api/v1/messages?status=sent", "", "", ownerA)
	must("status filter", code, 200, raw)
	if out["total"] != float64(2) {
		t.Fatalf("sent kul 2 chahiye the: %s", raw)
	}
	code, out, raw = call(s.listCustomerMessages, "GET",
		"/api/v1/messages?q=50%25", "", "", ownerA) // q=50%
	must("khoj 50%", code, 200, raw)
	if out["total"] != float64(1) {
		t.Fatalf("'50%%' khoj par sirf 1 message chahiye tha: %s", raw)
	}
	// Scoped key: bina filter bhi sirf apna instance; doosra 404.
	code, out, raw = call(s.listCustomerMessages, "GET", "/api/v1/messages", "", "", scopedA1)
	must("scoped message suchi", code, 200, raw)
	if out["total"] != float64(4) {
		t.Fatalf("scoped A1 ke 4 message chahiye the: %s", raw)
	}
	code, _, raw = call(s.listCustomerMessages, "GET",
		"/api/v1/messages?instance_id="+instA2.ID, "", "", scopedA1)
	must("scoped doosra instance", code, 404, raw)
	// Doosre customer ka instance filter: khali suchi, leak nahi.
	code, out, raw = call(s.listCustomerMessages, "GET",
		"/api/v1/messages?instance_id="+instB.ID, "", "", ownerA)
	must("doosre ka instance filter", code, 200, raw)
	if out["total"] != float64(0) {
		t.Fatalf("doosre ke message dikh gaye: %s", raw)
	}

	// --- Usage ankde ---
	code, out, raw = call(s.customerUsage, "GET", "/api/v1/usage", "", "", ownerA)
	must("usage", code, 200, raw)
	window := func(key string) map[string]any {
		t.Helper()
		w, _ := out[key].(map[string]any)
		if w == nil {
			t.Fatalf("usage me %s khidki nahi: %s", key, raw)
		}
		return w
	}
	if w := window("last_24h"); w["total"] != float64(2) ||
		w["sent"] != float64(1) || w["failed"] != float64(1) {
		t.Fatalf("last_24h galat: %s", raw)
	}
	if w := window("last_7_days"); w["total"] != float64(2) {
		t.Fatalf("last_7_days galat: %s", raw)
	}
	if w := window("last_30_days"); w["total"] != float64(3) || w["sent"] != float64(2) {
		t.Fatalf("last_30_days galat: %s", raw)
	}
	if w := window("all_time"); w["total"] != float64(4) || w["queued"] != float64(1) {
		t.Fatalf("all_time galat: %s", raw)
	}
	insts, _ := out["instances"].([]any)
	if len(insts) != 2 {
		t.Fatalf("usage me A ke 2 instance chahiye the (khali samet): %s", raw)
	}
	// Scoped usage: sirf apna instance.
	code, out, raw = call(s.customerUsage, "GET", "/api/v1/usage", "", "", scopedA1)
	must("scoped usage", code, 200, raw)
	if insts, _ := out["instances"].([]any); len(insts) != 1 {
		t.Fatalf("scoped usage me sirf 1 instance chahiye tha: %s", raw)
	}

	// --- Webhook delivery suchi ---
	code, out, raw = call(s.customerWebhookDeliveries, "GET",
		"/api/v1/instances/"+instA1.ID+"/webhook/deliveries", instA1.ID, "", ownerA)
	must("delivery suchi", code, 200, raw)
	if out["total"] != float64(2) {
		t.Fatalf("A1 ki 2 delivery chahiye thi: %s", raw)
	}
	code, out, raw = call(s.customerWebhookDeliveries, "GET",
		"/api/v1/instances/"+instA1.ID+"/webhook/deliveries?status=dropped",
		instA1.ID, "", ownerA)
	must("dropped filter", code, 200, raw)
	if out["total"] != float64(1) || !strings.Contains(raw, "evt-"+suffix) {
		t.Fatalf("dropped delivery/event_id galat: %s", raw)
	}
	code, _, raw = call(s.customerWebhookDeliveries, "GET",
		"/api/v1/instances/"+instA1.ID+"/webhook/deliveries?status=queued",
		instA1.ID, "", ownerA)
	must("galat delivery status", code, 400, raw)
	// Doosre ka instance: 404.
	code, _, raw = call(s.customerWebhookDeliveries, "GET",
		"/api/v1/instances/"+instB.ID+"/webhook/deliveries", instB.ID, "", ownerA)
	must("doosre ki delivery", code, 404, raw)

	// --- Naam badalna ---
	code, out, raw = call(s.renameInstance, "PATCH",
		"/api/v1/instances/"+instA1.ID, instA1.ID,
		`{"name":"  Nayi Dukaan `+suffix+`  "}`, ownerA)
	must("rename", code, 200, raw)
	if out["name"] != "Nayi Dukaan "+suffix {
		t.Fatalf("rename ke baad naam galat: %s", raw)
	}
	code, _, raw = call(s.renameInstance, "PATCH",
		"/api/v1/instances/"+instA1.ID, instA1.ID, `{"name":"   "}`, ownerA)
	must("khali naam", code, 400, raw)
	code, _, raw = call(s.renameInstance, "PATCH",
		"/api/v1/instances/"+instB.ID, instB.ID, `{"name":"Kabza"}`, ownerA)
	must("doosre ka rename", code, 404, raw)

	// --- Disconnect / restart ---
	// Link nahi hai: restart 409, disconnect chalega.
	code, _, raw = call(s.restartInstance, "POST",
		"/api/v1/instances/"+instA1.ID+"/restart", instA1.ID, "", ownerA)
	must("bina link restart", code, 409, raw)
	code, out, raw = call(s.disconnectInstance, "POST",
		"/api/v1/instances/"+instA1.ID+"/disconnect", instA1.ID, "", ownerA)
	must("disconnect", code, 200, raw)
	if out["state"] != session.StateDisconnected {
		t.Fatalf("disconnect ke baad sthiti galat: %s", raw)
	}
	// Pehchan bandh do to restart chalega (nakli engine).
	if err := db.SetADJID(ctx, instA1.ID, "919000000001:1@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	code, out, raw = call(s.restartInstance, "POST",
		"/api/v1/instances/"+instA1.ID+"/restart", instA1.ID, "", ownerA)
	must("restart", code, 200, raw)
	if out["id"] != instA1.ID {
		t.Fatalf("restart jawab galat: %s", raw)
	}
	// Doosre ka disconnect: 404.
	code, _, raw = call(s.disconnectInstance, "POST",
		"/api/v1/instances/"+instB.ID+"/disconnect", instB.ID, "", ownerA)
	must("doosre ka disconnect", code, 404, raw)
}
