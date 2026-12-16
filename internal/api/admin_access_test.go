package api

// Admin-access and profile tests: profile naam/email jaanch (unit),
// bina session profile band (unit), aur admin key/session
// control + settings switch + profile + admin naam/email ka
// poora contract asal PostgreSQL par (WAPIX_TEST_DATABASE_URL
// set ho tabhi). Handler seedha bulaye jaate hain — route
// bandhna coordinator ka kaam hai, contract yahi hai.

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

func TestValidProfileNameAndEmail(t *testing.T) {
	names := []struct {
		in   string
		want string
		ok   bool
	}{
		{"  Lokesh  ", "Lokesh", true},
		{"", "", false},
		{"   ", "", false},
		{strings.Repeat("अ", 80), strings.Repeat("अ", 80), true},
		{strings.Repeat("अ", 81), "", false},
		{"bura\x01naam", "", false},
	}
	for _, c := range names {
		got, ok := validProfileName(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("validProfileName(%q) = %q,%v; chahiye %q,%v",
				c.in, got, ok, c.want, c.ok)
		}
	}
	emails := []struct {
		in   string
		want string
		ok   bool
	}{
		{"  User@Example.COM ", "user@example.com", true},
		{"bina-at.example.com", "", false},
		{"a@b", "", false},
		{"a b@example.com", "", false},
		{"", "", false},
		{strings.Repeat("a", 245) + "@example.com", "", false},
	}
	for _, c := range emails {
		got, ok := validProfileEmail(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("validProfileEmail(%q) = %q,%v; chahiye %q,%v",
				c.in, got, ok, c.want, c.ok)
		}
	}
}

// Profile sirf asal dashboard session se badlega — bina token ya
// API key (scoped samet) par 401, DB tak baat jaayegi hi nahi.
func TestUpdateProfileNeedsSession(t *testing.T) {
	s := &server{}
	for _, auth := range []string{"", "Bearer wapix_koi-key", "Bearer wapix_scoped-key"} {
		req := httptest.NewRequest("PATCH", "/api/v1/auth/profile",
			strings.NewReader(`{"name":"Naya Naam"}`))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		s.updateProfile(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: 401 chahiye tha, mila %d (%s)",
				auth, rec.Code, rec.Body)
		}
	}
}

func TestAdminAccessAndProfileIntegration(t *testing.T) {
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
	s := &server{deps: Deps{DB: db}}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	hash, err := store.HashPassword("test-password-1")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := db.CreateCustomerAccount(ctx, "Access API "+suffix,
		"access-api-"+suffix+"@example.com", hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, acc.ID)
	other, err := db.CreateCustomerAccount(ctx, "Doosra API "+suffix,
		"doosra-api-"+suffix+"@example.com", hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, other.ID)

	// Handler seedha bulane ka sahayak: admin pehchan context me,
	// path value haath se (route coordinator bandhega).
	call := func(handler http.HandlerFunc, method, body string,
		pathValues map[string]string, admin bool, bearer string) (int, map[string]any, string) {
		t.Helper()
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, "/api/v1/test", reader)
		for k, v := range pathValues {
			req.SetPathValue(k, v)
		}
		if admin {
			req = req.WithContext(context.WithValue(req.Context(),
				ctxKey{}, authInfo{admin: true, actor: "test-admin"}))
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	mustStatus := func(what string, got, want int, raw string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, chahiye %d — %s", what, got, want, raw)
		}
	}

	// --- API key: suchi, band, idempotent, doosre ki 404, saari ---
	_, key1, err := db.CreateAPIKey(ctx, acc.ID, nil, "pehli")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.CreateAPIKey(ctx, acc.ID, nil, "doosri"); err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := db.CreateAPIKey(ctx, other.ID, nil, "doosre ki")
	if err != nil {
		t.Fatal(err)
	}

	code, out, raw := call(s.adminListCustomerAPIKeys, "GET", "",
		map[string]string{"id": acc.ID}, true, "")
	mustStatus("admin key suchi", code, 200, raw)
	keys, _ := out["keys"].([]any)
	if len(keys) != 2 {
		t.Fatalf("keys me 2 hone chahiye the: %s", raw)
	}
	if strings.Contains(raw, "hash") || strings.Contains(raw, "prefix") {
		t.Fatalf("key suchi me hash/prefix nahi aana chahiye tha: %s", raw)
	}
	first, _ := keys[0].(map[string]any)
	for _, field := range []string{"id", "name", "instance_id",
		"created_at", "last_used_at", "revoked_at"} {
		if _, ok := first[field]; !ok {
			t.Fatalf("key me %q field nahi hai: %s", field, raw)
		}
	}
	code, _, raw = call(s.adminListCustomerAPIKeys, "GET", "",
		map[string]string{"id": "00000000-0000-0000-0000-000000000000"}, true, "")
	mustStatus("anjaan customer key suchi", code, 404, raw)
	code, _, raw = call(s.adminListCustomerAPIKeys, "GET", "",
		map[string]string{"id": acc.ID}, false, "")
	mustStatus("bina admin key suchi", code, 403, raw)

	code, _, raw = call(s.adminRevokeCustomerAPIKey, "DELETE", "",
		map[string]string{"id": acc.ID, "keyId": otherKey.ID}, true, "")
	mustStatus("doosre ki key band", code, 404, raw)
	code, _, raw = call(s.adminRevokeCustomerAPIKey, "DELETE", "",
		map[string]string{"id": acc.ID, "keyId": key1.ID}, true, "")
	mustStatus("key band", code, 200, raw)
	code, _, raw = call(s.adminRevokeCustomerAPIKey, "DELETE", "",
		map[string]string{"id": acc.ID, "keyId": key1.ID}, true, "")
	mustStatus("key dobara band (idempotent)", code, 200, raw)
	code, out, raw = call(s.adminRevokeAllCustomerAPIKeys, "POST", "",
		map[string]string{"id": acc.ID}, true, "")
	mustStatus("saari key band", code, 200, raw)
	if out["revoked"] != float64(1) {
		t.Fatalf("revoke-all keys ginati galat: %s", raw)
	}

	// --- Session: suchi, band, saare ---
	expires := time.Now().Add(time.Hour)
	token := sessionTokenPref + "profile-" + suffix
	if err := db.CreateAuthSession(ctx, "customer", acc.ID, "",
		hashSessionToken(token), expires); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateViewAsSession(ctx, acc.ID,
		hashSessionToken(sessionTokenPref+"viewas-"+suffix), expires); err != nil {
		t.Fatal(err)
	}
	code, out, raw = call(s.adminListCustomerSessions, "GET", "",
		map[string]string{"id": acc.ID}, true, "")
	mustStatus("admin session suchi", code, 200, raw)
	sessions, _ := out["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("sessions me 2 hone chahiye the: %s", raw)
	}
	if strings.Contains(raw, "hash") {
		t.Fatalf("session suchi me hash nahi aana chahiye tha: %s", raw)
	}
	var custSessionID string
	for _, rawSession := range sessions {
		row, _ := rawSession.(map[string]any)
		if row["read_only"] == false {
			custSessionID, _ = row["id"].(string)
		}
	}
	if custSessionID == "" {
		t.Fatalf("customer session suchi me nahi mila: %s", raw)
	}
	code, _, raw = call(s.adminRevokeCustomerSession, "DELETE", "",
		map[string]string{"id": other.ID, "sessionId": custSessionID}, true, "")
	mustStatus("doosre ka session band", code, 404, raw)

	// --- Profile: session se naam badlo, galat naam 400 code ---
	code, out, raw = call(s.updateProfile, "PATCH",
		`{"name":"  Naya Naam `+suffix+`  "}`, nil, false, token)
	mustStatus("profile naam badlaav", code, 200, raw)
	if out["name"] != "Naya Naam "+suffix {
		t.Fatalf("profile jawab me taaza naam nahi: %s", raw)
	}
	if customer, _ := out["customer"].(map[string]any); customer["name"] != "Naya Naam "+suffix {
		t.Fatalf("customer roop me taaza naam nahi: %s", raw)
	}
	code, out, raw = call(s.updateProfile, "PATCH",
		`{"name":"   "}`, nil, false, token)
	mustStatus("khaali naam", code, 400, raw)
	if out["code"] != "name_invalid" {
		t.Fatalf("khaali naam ka code name_invalid hona chahiye tha: %s", raw)
	}

	// --- Admin naam/email: takraav 409 code, email badle to
	// session band ---
	code, out, raw = call(s.adminUpdateCustomer, "PATCH",
		`{"email":"DOOSRA-API-`+suffix+`@example.com"}`,
		map[string]string{"id": acc.ID}, true, "")
	mustStatus("email takraav", code, 409, raw)
	if out["code"] != "email_taken" {
		t.Fatalf("takraav ka code email_taken hona chahiye tha: %s", raw)
	}
	code, out, raw = call(s.adminUpdateCustomer, "PATCH",
		`{"name":"Admin Naam `+suffix+`","email":"Taza-`+suffix+`@Example.com"}`,
		map[string]string{"id": acc.ID}, true, "")
	mustStatus("admin naam/email badlaav", code, 200, raw)
	if out["name"] != "Admin Naam "+suffix ||
		out["email"] != "taza-"+suffix+"@example.com" {
		t.Fatalf("admin badlaav jawab galat: %s", raw)
	}
	// Email badla to purana customer session band; profile ab
	// usi token se nahi chalega.
	code, _, raw = call(s.updateProfile, "PATCH",
		`{"name":"Phir Naam"}`, nil, false, token)
	mustStatus("email badalne ke baad purana session", code, 401, raw)
	// View-as session bhi band hua hoga — revoke-all par 0.
	code, out, raw = call(s.adminRevokeAllCustomerSessions, "POST", "",
		map[string]string{"id": acc.ID}, true, "")
	mustStatus("saare session band", code, 200, raw)
	if out["revoked"] != float64(0) {
		t.Fatalf("email badalne ke baad chalu session nahi bacha hona chahiye tha: %s", raw)
	}

	// --- Settings switch (purani setting bacha kar) ---
	for _, key := range []string{store.SettingSignupEnabled,
		store.SettingMaintenanceMode, store.SettingSendIntervalMs} {
		value, ok, err := db.GetSetting(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		// Cleanup defer db.Close() ke BAAD chalta hai, isliye
		// band pool par restore chup-chaap fail ho jaata tha aur
		// maintenance chalu rehkar baaki test gira deta tha —
		// taaza connection kholo.
		t.Cleanup(func() {
			db2, err := store.Open(ctx, url)
			if err != nil {
				return
			}
			defer db2.Close()
			if ok {
				_ = db2.SetSetting(ctx, key, value)
			} else {
				_ = db2.DeleteSetting(ctx, key)
			}
		})
		if err := db.DeleteSetting(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	code, out, raw = call(s.adminGetSettings, "GET", "", nil, true, "")
	mustStatus("settings default", code, 200, raw)
	if out["signup_enabled"] != true || out["maintenance_mode"] != false {
		t.Fatalf("settings default galat: %s", raw)
	}
	// Sirf switch bhejo — send interval purana bana rahe.
	code, out, raw = call(s.adminSetSettings, "PUT",
		`{"signup_enabled":false,"maintenance_mode":true}`, nil, true, "")
	mustStatus("switch lagana", code, 200, raw)
	if out["signup_enabled"] != false || out["maintenance_mode"] != true {
		t.Fatalf("switch jawab galat: %s", raw)
	}
	// Sirf interval bhejo — switch purane bane rahein.
	code, out, raw = call(s.adminSetSettings, "PUT",
		`{"send_interval_ms":1500}`, nil, true, "")
	mustStatus("interval lagana", code, 200, raw)
	if out["send_interval_ms"] != float64(1500) ||
		out["signup_enabled"] != false || out["maintenance_mode"] != true {
		t.Fatalf("interval ke baad switch badal gaya: %s", raw)
	}
	code, _, raw = call(s.adminSetSettings, "PUT", `{}`, nil, true, "")
	mustStatus("khaali settings", code, 400, raw)
	code, _, raw = call(s.adminSetSettings, "PUT",
		`{"send_interval_ms":999999}`, nil, true, "")
	mustStatus("galat interval", code, 400, raw)
}
