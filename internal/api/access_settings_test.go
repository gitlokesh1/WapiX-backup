package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// presetAccess server ke access cache ko taaza sthiti par lagata
// hai, taaki test bina DB ke chale.
func presetAccess(s *server, signup, maintenance bool) {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	s.accessSignup, s.accessMaintenance = signup, maintenance
	s.accessAt, s.accessCached = time.Now(), true
}

func TestPublicStatusDefaults(t *testing.T) {
	s := &server{}
	rec := httptest.NewRecorder()
	s.publicStatus(rec, httptest.NewRequest(http.MethodGet, "/api/v1/public/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["signup_enabled"] != true || body["maintenance_mode"] != false {
		t.Fatalf("default sthiti galat: %v", body)
	}
}

func TestMaintenanceBlocksCustomerLogin(t *testing.T) {
	s := &server{loginRL: newRateLimiter(10, 15*time.Minute)}
	presetAccess(s, true, true)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"email":"a@b.com","password":"x"}`))
	s.login(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("maintenance me login status %d, 503 chahiye", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "maintenance_mode" {
		t.Fatalf("code galat: %v", body)
	}
}

func TestSignupDisabledBlocks(t *testing.T) {
	s := &server{signupRL: newRateLimiter(10, time.Hour)}
	presetAccess(s, false, false)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup",
		strings.NewReader(`{"name":"A","email":"a@b.com","password":"kam-se-kam-8"}`))
	s.signup(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("signup band par status %d, 403 chahiye", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "signup_disabled" {
		t.Fatalf("code galat: %v", body)
	}
}

func TestMaintenanceBlockedHelper(t *testing.T) {
	s := &server{}
	presetAccess(s, true, false)
	rec := httptest.NewRecorder()
	if s.maintenanceBlocked(rec, httptest.NewRequest(http.MethodGet, "/", nil)) {
		t.Fatal("maintenance band hai, rokna nahi chahiye")
	}
	presetAccess(s, true, true)
	rec = httptest.NewRecorder()
	if !s.maintenanceBlocked(rec, httptest.NewRequest(http.MethodGet, "/", nil)) {
		t.Fatal("maintenance chalu hai, rokna chahiye")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
}
