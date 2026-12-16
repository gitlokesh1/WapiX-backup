package api

// Customer ke khud password badalne ke test. Unit hissa hamesha
// chalta hai; poora contract asal PostgreSQL maangta hai
// (WAPIX_TEST_DATABASE_URL set ho tabhi).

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

// API key session nahi hai — bina asal dashboard session ke
// password nahi badlega, chahe key sahi hi kyun na ho.
func TestChangePasswordNeedsSession(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1"})
	for _, auth := range []string{"", "Bearer wapix_kuchbhi"} {
		req := httptest.NewRequest("POST", "/api/v1/auth/change-password",
			strings.NewReader(`{"current_password":"purana-password","new_password":"naya-password-1"}`))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: 401 chahiye tha, mila %d (%s)", auth, rec.Code, rec.Body)
		}
	}
}

func TestChangePasswordIntegration(t *testing.T) {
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
	hash, err := store.HashPassword("purana-password-1")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := db.CreateCustomerAccount(ctx, "Badlaav "+suffix,
		"badlaav-"+suffix+"@example.com", hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, acc.ID)

	// Do session: ek chal raha (badlaav wala), ek doosra device.
	keepToken := "wxs_keep-" + suffix
	otherToken := "wxs_other-" + suffix
	for _, tok := range []string{keepToken, otherToken} {
		if err := db.CreateAuthSession(ctx, "customer", acc.ID, "",
			hashSessionToken(tok), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	plainKey, _, err := db.CreateAPIKey(ctx, acc.ID, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	// View-as session bhi bana lo — use bhi mana hona chahiye.
	viewToken := "wxs_view-" + suffix
	if err := db.CreateViewAsSession(ctx, acc.ID,
		hashSessionToken(viewToken), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	h := Handler(Deps{DB: db, AdminKey: "admin-secret-" + suffix, DefaultCustomerID: acc.ID})
	do := func(token, body string) (int, map[string]any) {
		req := httptest.NewRequest("POST", "/api/v1/auth/change-password",
			strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// View-as se mana.
	if code, _ := do(viewToken, `{"current_password":"purana-password-1","new_password":"naya-password-1"}`); code != http.StatusUnauthorized {
		t.Fatalf("view-as par 401 chahiye tha, mila %d", code)
	}
	// Galat purana password: 401, kuch nahi badla.
	if code, _ := do(keepToken, `{"current_password":"galat-password","new_password":"naya-password-1"}`); code != http.StatusUnauthorized {
		t.Fatalf("galat purane par 401 chahiye tha, mila %d", code)
	}
	// Naya = purana: 400.
	if code, _ := do(keepToken, `{"current_password":"purana-password-1","new_password":"purana-password-1"}`); code != http.StatusBadRequest {
		t.Fatalf("naya=purana par 400 chahiye tha, mila %d", code)
	}
	// Sahi badlaav, API key band karne ko nahi kaha.
	code, out := do(keepToken, `{"current_password":"purana-password-1","new_password":"naya-password-1"}`)
	if code != http.StatusOK {
		t.Fatalf("badlaav par 200 chahiye tha, mila %d (%v)", code, out)
	}
	if out["sessions_revoked"] != float64(2) { // doosra + view-as
		t.Fatalf("sessions_revoked 2 chahiye tha, mila %v", out["sessions_revoked"])
	}
	if out["api_keys_revoked"] != float64(0) {
		t.Fatalf("api_keys_revoked 0 chahiye tha, mila %v", out["api_keys_revoked"])
	}
	// Chal raha session zinda, doosra band, key zinda.
	if _, err := db.LookupAuthSession(ctx, hashSessionToken(keepToken)); err != nil {
		t.Fatalf("chal raha session band ho gaya: %v", err)
	}
	if _, err := db.LookupAuthSession(ctx, hashSessionToken(otherToken)); err == nil {
		t.Fatal("doosra session zinda reh gaya")
	}
	if _, err := db.LookupAPIKey(ctx, plainKey); err != nil {
		t.Fatalf("API key bina kahe band ho gayi: %v", err)
	}
	// Naya password chalta hai, purana nahi.
	newHash, err := db.GetCustomerPasswordHash(ctx, acc.ID)
	if err != nil || !store.CheckPassword(newHash, "naya-password-1") ||
		store.CheckPassword(newHash, "purana-password-1") {
		t.Fatalf("naya password darj nahi hua (err=%v)", err)
	}
	// Dobara badlaav revoke_api_keys ke saath: key band.
	code, out = do(keepToken, `{"current_password":"naya-password-1","new_password":"teesra-password-1","revoke_api_keys":true}`)
	if code != http.StatusOK || out["api_keys_revoked"] != float64(1) {
		t.Fatalf("key-band badlaav galat: %d %v", code, out)
	}
	if _, err := db.LookupAPIKey(ctx, plainKey); err == nil {
		t.Fatal("revoke_api_keys par bhi key zinda reh gayi")
	}
}
