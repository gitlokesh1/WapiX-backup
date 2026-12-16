package api

// Error-mapping and customer-view tests: ErrAlreadyLinked par 409,
// customerJSON me grace ends-date + 7 din se, memberJSON me
// error_code, aur admin PATCH me grace-window jaanch.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestEngineErrorAlreadyLinkedConflict(t *testing.T) {
	rec := httptest.NewRecorder()
	engineError(rec, fmt.Errorf("link shuru karna: %w (sthiti: connected)",
		session.ErrAlreadyLinked), "link shuru nahi ho paya")
	if rec.Code != http.StatusConflict {
		t.Fatalf("ErrAlreadyLinked par 409 chahiye tha, mila %d (%s)", rec.Code, rec.Body)
	}
}

// Link fail ka asal karan customer ko saaf mile — aam "link shuru
// nahi ho paya" ki jagah wajah + agla kadam (QR wala raasta).
func TestEngineErrorLinkReasons(t *testing.T) {
	cases := []struct {
		err  error
		code int
		want string
	}{
		{fmt.Errorf("link shuru karna: engine: pairing code fail: iq timeout"), http.StatusBadGateway, "pairing_code_failed"},
		{fmt.Errorf("link shuru karna: engine: link ke liye connect fail: dial timeout"), http.StatusBadGateway, "link_connect_failed"},
		{fmt.Errorf("link shuru karna: engine: 30 second me QR code nahi aaya"), http.StatusBadGateway, "link_connect_failed"},
		{fmt.Errorf("instance par link pehle se chal raha hai — QR/code ka samay khatm hone dein ya logout karein"), http.StatusConflict, "link_in_progress"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		engineError(rec, c.err, "link shuru nahi ho paya")
		if rec.Code != c.code {
			t.Fatalf("%v: status %d chahiye tha, mila %d (%s)", c.err, c.code, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `"code":"`+c.want+`"`) {
			t.Fatalf("%v: code %q chahiye tha, mila %s", c.err, c.want, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "link shuru nahi ho paya") {
			t.Fatalf("%v: aam sandesh nahi, asal karan chahiye tha: %s", c.err, rec.Body)
		}
	}
}

func TestCustomerJSONGraceFromEndsDate(t *testing.T) {
	ends := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	stale := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) // purani stored grace-date
	c := &store.Customer{
		SubscriptionStatus: "active",
		SubscriptionEndsAt: &ends,
		GraceEndsAt:        &stale,
	}
	out := customerJSON(c, 0, 0)
	if got, want := out["grace_ends_at"], "2027-02-07T00:00:00Z"; got != want {
		t.Fatalf("grace_ends_at = %v, chahiye %v (ends + 7 din, stored purani nahi)", got, want)
	}
	c.SubscriptionEndsAt = nil
	if out := customerJSON(c, 0, 0); out["grace_ends_at"] != nil {
		t.Fatalf("ends-date na ho to grace_ends_at nil chahiye, mila %v", out["grace_ends_at"])
	}
}

func TestMemberJSONErrorCode(t *testing.T) {
	out := memberJSON(engine.GroupMember{JID: "919999999999@s.whatsapp.net", ErrorCode: 403})
	if out["error_code"] != 403 {
		t.Fatalf("error_code = %v, chahiye 403", out["error_code"])
	}
}

// Grace-date ends-date se 7 din se aage ho to PATCH 400 — DB chhune
// se pehle (nil DB par bhi panic nahi).
func TestAdminUpdateCustomerGraceWindow(t *testing.T) {
	s := &server{}
	req := httptest.NewRequest("PATCH", "/api/v1/admin/customers/c1",
		strings.NewReader(`{"subscription_ends_at":"2027-01-31","grace_ends_at":"2027-03-01"}`))
	req.SetPathValue("id", "c1")
	req = req.WithContext(context.WithValue(req.Context(), ctxKey{},
		authInfo{customerID: "admin", admin: true}))
	rec := httptest.NewRecorder()
	s.adminUpdateCustomer(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("seema se bahar grace-date par 400 chahiye tha, mila %d (%s)", rec.Code, rec.Body)
	}
}
