package api

// Access-guard tests: admin key bina gupt
// header ke 401, scoped key ki rok, enqueue se pehle jaanch,
// galti ke status, catch-all JSON, multipart temp safai, aur
// admin customer me taarikh pehle parse hona.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
)

func scopedReq(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
	return req.WithContext(context.WithValue(req.Context(), ctxKey{},
		authInfo{customerID: "c1", instanceID: "i1"}))
}

// Admin key bina gupt header ke aam raaste par bhi 401; gupt header
// ke saath pehle ki tarah chalti hai (Lokesh ki test key na toote).
func TestAdminKeyNeedsSecretHeaderEverywhere(t *testing.T) {
	s := &server{
		deps:       Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1", AdminPath: "gupt-shabd-123456"},
		customerRL: newRateLimiter(120, time.Minute),
	}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authFrom(r.Context()).admin {
			t.Error("gupt header ke saath admin hona chahiye tha")
		}
		w.WriteHeader(http.StatusOK)
	})
	for _, path := range []string{"/api/v1/instances", "/api/v1/admin/overview"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer admin-secret")
		s.auth(ok).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s bina gupt header 401 chahiye tha, mila %d", path, rec.Code)
		}

		rec = httptest.NewRecorder()
		req = httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer admin-secret")
		req.Header.Set("X-Wapix-Admin-Path", "gupt-shabd-123456")
		s.auth(ok).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s gupt header ke saath 200 chahiye tha, mila %d", path, rec.Code)
		}
	}
}

// Anjaan raasta 404 JSON, galat method 405 JSON (Allow ke saath).
func TestCatchAllJSON(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1", AdminPath: "gupt-shabd-123456"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/koi-raasta-nahi", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("anjaan raasta 404 JSON chahiye tha, mila %d %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/instances", nil))
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("galat method 405 JSON chahiye tha, mila %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Allow") == "" {
		t.Fatal("405 par Allow header chahiye tha")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v2/instances", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("/api/v2 par 404 JSON chahiye tha, mila %d %s", rec.Code, rec.Body)
	}
}

// Instance-scoped key: key suchi, billing, webhook badalna/hatana
// aur logout — sab 403 (DB chhue bina, isliye nil DB par bhi).
func TestScopedKeyForbidden(t *testing.T) {
	s := &server{}
	cases := []struct {
		name string
		fn   func(http.ResponseWriter, *http.Request)
		req  *http.Request
	}{
		{"listAPIKeys", s.listAPIKeys, scopedReq("GET", "/api/v1/api-keys")},
		{"billingMe", s.billingMe, scopedReq("GET", "/api/v1/billing/me")},
		{"setWebhook", s.setWebhook, scopedReq("PUT", "/api/v1/instances/i1/webhook")},
		{"deleteWebhook", s.deleteWebhook, scopedReq("DELETE", "/api/v1/instances/i1/webhook")},
		{"logoutInstance", s.logoutInstance, scopedReq("POST", "/api/v1/instances/i1/logout")},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		c.fn(rec, c.req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s par scoped key ko 403 chahiye tha, mila %d", c.name, rec.Code)
		}
	}
}

func TestValidPhoneGroupURL(t *testing.T) {
	phones := map[string]bool{
		"919876543210": true, "+919876543210": true, "1234567": true,
		"": false, "12345": false, "9198765432101234": false,
		"98abc43210": false, "91 98765 43210": false, "+": false,
	}
	for in, want := range phones {
		if got := validPhone(in); got != want {
			t.Errorf("validPhone(%q) = %v, chahiye %v", in, got, want)
		}
	}
	groups := map[string]bool{
		"120363000000000000@g.us": true, "123-456@g.us": true,
		"@g.us": false, "abc@g.us": false, "919876543210": false,
		"120363@s.whatsapp.net": false,
	}
	for in, want := range groups {
		if got := validGroupID(in); got != want {
			t.Errorf("validGroupID(%q) = %v, chahiye %v", in, got, want)
		}
	}
	urls := map[string]bool{
		"https://example.com/a.jpg":     true,
		"http://8.8.8.8/a.jpg":          true,
		"ftp://example.com/a.jpg":       false,
		"https://127.0.0.1/a.jpg":       false,
		"http://10.0.0.5/a.jpg":         false,
		"http://192.168.1.1/a.jpg":      false,
		"http://169.254.169.254/latest": false,
		"http://[::1]/a.jpg":            false,
		"http://localhost:8080/a.jpg":   false,
		"http://server.local/a.jpg":     false,
		"http://db.internal/a.jpg":      false,
		"example.com/a.jpg":             false,
		"":                              false,
	}
	for in, want := range urls {
		if got := validPublicURL(in); got != want {
			t.Errorf("validPublicURL(%q) = %v, chahiye %v", in, got, want)
		}
	}
}

// Status type sirf text/image/video; media URL private ho to
// enqueue se pehle 400.
func TestBuildMediaMessageValidation(t *testing.T) {
	s := &server{}
	inst := &store.Instance{ID: "i1"}

	rec := httptest.NewRecorder()
	if _, ok := s.buildMediaMessage(rec, inst,
		&mediaRequest{Type: "document", URL: "https://example.com/a.pdf"},
		"status", "status@broadcast"); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("document status par 400 chahiye tha, mila ok=%v code=%d", ok, rec.Code)
	}

	rec = httptest.NewRecorder()
	if _, ok := s.buildMediaMessage(rec, inst,
		&mediaRequest{Type: "image", URL: "http://127.0.0.1/a.jpg"},
		"media", "919876543210"); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("private media URL par 400 chahiye tha, mila ok=%v code=%d", ok, rec.Code)
	}

	rec = httptest.NewRecorder()
	msg, ok := s.buildMediaMessage(rec, inst,
		&mediaRequest{Type: "image", URL: "https://example.com/a.jpg"},
		"status", "status@broadcast")
	if !ok || msg.MediaType != "image" {
		t.Fatalf("sahi image status banna chahiye tha, mila ok=%v msg=%+v", ok, msg)
	}
}

// Galti ke status: pehle se linked / connected-nahi 409, grahak ki
// galti 400, asal engine fail 502 — aur andar ki detail jawab me nahi.
func TestEngineErrorStatus(t *testing.T) {
	cases := []struct {
		err  string
		want int
	}{
		{"link shuru karna: engine: instance i1 pehle se link hai", http.StatusConflict},
		{"engine: instance i1 taiyaar nahi hai (connected/logged-in nahi)", http.StatusConflict},
		{"engine: instance i1 ka client nahi hai", http.StatusConflict},
		{"engine: instance i1 link nahi hai (AD JID nahi mila)", http.StatusConflict},
		{`engine: group pata "abc" galat hai: kuch`, http.StatusBadRequest},
		{`engine: number "abc" sahi nahi hai`, http.StatusBadRequest},
		{"engine: group suchi fail: dial tcp 10.0.0.1:443 i/o timeout", http.StatusBadGateway},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		engineError(rec, errors.New(c.err), "kaam nahi ho paya")
		if rec.Code != c.want {
			t.Errorf("engineError(%q) = %d, chahiye %d", c.err, rec.Code, c.want)
		}
		if strings.Contains(rec.Body.String(), "10.0.0.1") ||
			strings.Contains(rec.Body.String(), "AD JID") {
			t.Errorf("andar ki detail jawab me gayi: %s", rec.Body)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == nil {
			t.Errorf("jawab JSON error roop me chahiye tha: %s", rec.Body)
		}
	}
}

// Admin customer: galat taarikh par 400 customer bane bina —
// nil DB par bhi panic nahi hona chahiye (parse pehle hai).
func TestAdminCreateCustomerBadDateFirst(t *testing.T) {
	s := &server{}
	req := httptest.NewRequest("POST", "/api/v1/admin/customers",
		strings.NewReader(`{"name":"Dukaan","plan":"growth","subscription_ends_at":"kal"}`))
	req = req.WithContext(context.WithValue(req.Context(), ctxKey{},
		authInfo{customerID: "c1", admin: true}))
	rec := httptest.NewRecorder()
	s.adminCreateCustomer(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("galat taarikh par 400 chahiye tha, mila %d (%s)", rec.Code, rec.Body)
	}
}

// Multipart badi file ki asthayi file kaam ke baad saaf ho jati hai,
// asal upload media folder me rehta hai.
func TestParseMultipartRemovesTempFile(t *testing.T) {
	dir := t.TempDir()
	s := &server{deps: Deps{Manager: session.New(nil, nil, nil, dir)}}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("to", "919876543210")
	fw, err := mw.CreateFormFile("file", "badi.bin")
	if err != nil {
		t.Fatal(err)
	}
	// 8 MiB ki memory seema se badi file disk par asthayi banti hai.
	if _, err := fw.Write(bytes.Repeat([]byte("x"), 9<<20)); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()

	req := httptest.NewRequest("POST", "/api/v1/instances/i1/messages/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	body, ok := s.parseMultipart(rec, req)
	if !ok {
		t.Fatalf("multipart parse fail: %d %s", rec.Code, rec.Body)
	}
	if body.uploadPath == "" {
		t.Fatal("uploadPath khali hai")
	}
	if _, err := os.Stat(filepath.Join(dir, body.uploadPath)); err != nil {
		t.Fatalf("media folder me upload nahi mila: %v", err)
	}
	// Asthayi file saaf ho chuki honi chahiye — dobara kholna fail ho.
	fh := req.MultipartForm.File["file"][0]
	if f, err := fh.Open(); err == nil {
		_ = f.Close()
		t.Fatal("multipart asthayi file saaf nahi hui")
	}
}

// Invite-link reset GET par mana hai (400), POST raasta pehchana hai.
func TestInviteLinkResetNotGET(t *testing.T) {
	s := &server{}
	rec := httptest.NewRecorder()
	s.groupInviteLink(rec, httptest.NewRequest("GET",
		"/api/v1/instances/i1/groups/123@g.us/invite-link?reset=true", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET reset par 400 chahiye tha, mila %d", rec.Code)
	}
	if !knownRoute("POST", "/api/v1/instances/i1/groups/123@g.us/invite-link/reset") {
		t.Fatal("POST invite-link/reset raasta pehchana nahi gaya")
	}
	if knownRoute("GET", "/api/v1/instances/i1/groups/123@g.us/invite-link/reset") {
		t.Fatal("GET invite-link/reset raasta nahi hona chahiye")
	}
}

// Suspended par service kaam rukne chahiye, padhna/saaf-safai nahi.
func TestIsServiceOperation(t *testing.T) {
	blocked := [][2]string{
		{"POST", "/api/v1/instances"},
		{"POST", "/api/v1/api-keys"},
		{"POST", "/api/v1/instances/abc/link"},
		{"POST", "/api/v1/instances/abc/messages/text"},
		{"POST", "/api/v1/instances/abc/status"},
		{"GET", "/api/v1/instances/abc/check-number"},
		{"POST", "/api/v1/instances/abc/groups"},
		{"POST", "/api/v1/instances/abc/groups/g1/participants"},
		{"GET", "/api/v1/instances/abc/groups/g1/invite-link"},
		{"POST", "/api/v1/instances/abc/groups/g1/invite-link/reset"},
		{"PUT", "/api/v1/instances/abc/webhook"},
		{"POST", "/api/v1/instances/abc/webhook/test"},
		{"POST", "/api/v1/instances/abc/checkpoint/export"},
		{"POST", "/api/v1/instances/abc/checkpoint/import"},
		{"POST", "/api/v1/instances/abc/chats/read"},
	}
	for _, c := range blocked {
		if !isServiceOperation(c[0], c[1]) {
			t.Errorf("%s %s service kaam maana jaana chahiye tha", c[0], c[1])
		}
	}
	allowed := [][2]string{
		{"GET", "/api/v1/instances"},
		{"GET", "/api/v1/instances/abc"},
		{"DELETE", "/api/v1/instances/abc"},
		{"POST", "/api/v1/instances/abc/logout"},
		{"GET", "/api/v1/instances/abc/chats"},
		{"GET", "/api/v1/instances/abc/groups"},
		{"GET", "/api/v1/instances/abc/webhook"},
		{"DELETE", "/api/v1/instances/abc/webhook"},
		{"GET", "/api/v1/api-keys"},
		{"DELETE", "/api/v1/api-keys/k1"},
		{"GET", "/api/v1/billing/me"},
	}
	for _, c := range allowed {
		if isServiceOperation(c[0], c[1]) {
			t.Errorf("%s %s service kaam nahi maana jaana chahiye tha", c[0], c[1])
		}
	}
}

// Rate limiter ka map seema se aage nahi badhna chahiye, aur
// lambi key bhi chhoti hash bankar rahe.
func TestRateLimiterBounded(t *testing.T) {
	rl := newRateLimiter(10, time.Hour)
	for i := 0; i < rateLimiterMaxBuckets+500; i++ {
		rl.allowWindow(fmt.Sprintf("key-%d", i), 10, time.Hour)
	}
	if len(rl.buckets) > rateLimiterMaxBuckets {
		t.Fatalf("map seema se bada ho gaya: %d", len(rl.buckets))
	}
	for k := range rl.buckets {
		if len(k) != 32 {
			t.Fatalf("key hash roop me nahi hai: %q", k)
		}
		break
	}
	// Seema par naya key roka jaye, purana chalta rahe.
	if rl.allowWindow("bilkul-naya-key", 10, time.Hour) {
		t.Fatal("seema par naya key rukna chahiye tha")
	}
	if !rl.allowWindow("key-0", 10, time.Hour) {
		t.Fatal("purana key chalna chahiye tha")
	}
}
