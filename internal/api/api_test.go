package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestRateLimiter(t *testing.T) {
	rl := newRateLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !rl.allow("c1") {
			t.Fatalf("request %d ruk gayi, seema 3 thi", i+1)
		}
	}
	if rl.allow("c1") {
		t.Fatal("seema ke baad bhi anumati mil gayi")
	}
	if !rl.allow("c2") {
		t.Fatal("doosre customer ki apni seema honi chahiye")
	}
}

func TestRequireAdmin(t *testing.T) {
	s := &server{}
	// Customer key wala context — 403 milna chahiye.
	req := httptest.NewRequest("GET", "/api/v1/admin/customers", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxKey{},
		authInfo{customerID: "c1"}))
	rec := httptest.NewRecorder()
	if s.requireAdmin(rec, req) {
		t.Fatal("customer ko admin anumati mil gayi")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("403 chahiye tha, mila %d", rec.Code)
	}
	// Admin key wala context — aage badhna chahiye.
	req2 := httptest.NewRequest("GET", "/api/v1/admin/customers", nil)
	req2 = req2.WithContext(context.WithValue(req2.Context(), ctxKey{},
		authInfo{customerID: "c1", admin: true}))
	if !s.requireAdmin(httptest.NewRecorder(), req2) {
		t.Fatal("admin ko anumati nahi mili")
	}
}

func TestAuthNoKey(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/instances", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bina key 401 chahiye tha, mila %d", rec.Code)
	}
}

func TestParseTime(t *testing.T) {
	if _, err := parseTime("2027-01-31"); err != nil {
		t.Fatalf("sirf taarikh samajhni chahiye thi: %v", err)
	}
	if _, err := parseTime("2027-01-31T10:00:00Z"); err != nil {
		t.Fatalf("RFC3339 samajhna chahiye tha: %v", err)
	}
	if _, err := parseTime("kal"); err == nil {
		t.Fatal("galat taarikh par error chahiye tha")
	}
}

func TestCustomerJSONGrace(t *testing.T) {
	past := time.Now().AddDate(0, 0, -2)
	c := &store.Customer{
		ID: "c1", Name: "Dukaan", Plan: "growth", InstanceLimit: 5,
		SubscriptionStatus: "active", SubscriptionEndsAt: &past,
	}
	out := customerJSON(c, 3, 2)
	if out["subscription_status"] != "grace" {
		t.Fatalf("sthiti grace chahiye thi, mili %v", out["subscription_status"])
	}
	if out["grace_ends_at"] == nil || !strings.Contains(out["grace_ends_at"].(string), "T") {
		t.Fatalf("grace khatm hone ka samay dikhna chahiye tha: %v", out["grace_ends_at"])
	}
	if out["instances_used"] != 3 || out["instance_limit"] != 5 {
		t.Fatalf("usage/seema galat: %v", out)
	}
}
