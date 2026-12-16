package api

// Replay guard ke test: sirf failed/dropped, payload rakha ho,
// webhook set ho — teeno shart, pakke machine code ke saath.
// Scoped key handler ke darwaze par hi 403 khaati hai.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestReplayGuard(t *testing.T) {
	cases := []struct {
		name       string
		delivery   store.WebhookDelivery
		configured bool
		wantStatus int
		wantCode   string
	}{
		{"failed sahi", store.WebhookDelivery{Status: "failed", Payload: "{}"}, true, 0, ""},
		{"dropped sahi", store.WebhookDelivery{Status: "dropped", Payload: "{}"}, true, 0, ""},
		{"delivered mana", store.WebhookDelivery{Status: "delivered", Payload: "{}"}, true, 409, "delivery_not_replayable"},
		{"pending mana", store.WebhookDelivery{Status: "pending", Payload: "{}"}, true, 409, "delivery_not_replayable"},
		{"payload nahi", store.WebhookDelivery{Status: "failed"}, true, 409, "payload_unavailable"},
		{"dropped payload nahi", store.WebhookDelivery{Status: "dropped"}, true, 409, "payload_unavailable"},
		{"webhook set nahi", store.WebhookDelivery{Status: "failed", Payload: "{}"}, false, 409, "webhook_not_configured"},
		// Kram: status pehle, phir payload, phir webhook.
		{"delivered+payload nahi", store.WebhookDelivery{Status: "delivered"}, false, 409, "delivery_not_replayable"},
		{"payload nahi+webhook nahi", store.WebhookDelivery{Status: "failed"}, false, 409, "payload_unavailable"},
	}
	for _, c := range cases {
		status, code := replayGuard(&c.delivery, c.configured)
		if status != c.wantStatus || code != c.wantCode {
			t.Errorf("%s: (%d, %q), chahiye (%d, %q)",
				c.name, status, code, c.wantStatus, c.wantCode)
		}
	}
}

// Instance-scoped key se replay nahi hoga — 403, DB tak baat
// jaati hi nahi (webhook test wala pattern).
func TestReplayScopedKeyForbidden(t *testing.T) {
	s := &server{}
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/inst-1/webhook/deliveries/del-1/replay", nil)
	req.SetPathValue("id", "inst-1")
	req.SetPathValue("delivery_id", "del-1")
	req = req.WithContext(context.WithValue(req.Context(), ctxKey{},
		authInfo{customerID: "cust-1", instanceID: "inst-1"}))
	rec := httptest.NewRecorder()
	s.replayCustomerWebhookDelivery(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("scoped key par status %d, chahiye 403 — %s",
			rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil ||
		out["error"] == nil {
		t.Fatalf("jawab me error nahi hai: %s", rec.Body.String())
	}
}
