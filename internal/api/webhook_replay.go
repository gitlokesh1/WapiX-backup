package api

// Webhook delivery replay: failed/dropped
// delivery ka rakha payload wahi event_id lekar instance ke
// maujooda webhook URL par dobara bheja jaata hai.
//
// Raasta (coordinator api.go me jodega):
//   POST /api/v1/instances/{id}/webhook/deliveries/{delivery_id}/replay
//
// Niyam: instance customer ka apna ho (ownedInstance), scoped
// API key se nahi hoga (webhook test wala pattern), sirf
// failed/dropped replay hoga, payload rakha hona chahiye, aur
// instance ka webhook URL abhi set hona chahiye.

import (
	"errors"
	"log"
	"net/http"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// replayGuard replay ke niyam jaanchta hai. Sab sahi ho to
// (0, "") milta hai; warna HTTP status aur machine code —
// sandesh handler deta hai, code pakka rehta hai taaki
// dashboard bhasha badalne par bhi pehchane.
func replayGuard(d *store.WebhookDelivery, webhookConfigured bool) (int, string) {
	if d.Status != "failed" && d.Status != "dropped" {
		return http.StatusConflict, "delivery_not_replayable"
	}
	if d.Payload == "" {
		// Purana record (payload column se pehle ka) ya seema
		// se bada payload jo store hi nahi hua tha.
		return http.StatusConflict, "payload_unavailable"
	}
	if !webhookConfigured {
		return http.StatusConflict, "webhook_not_configured"
	}
	return 0, ""
}

// replayCustomerWebhookDelivery:
// POST /api/v1/instances/{id}/webhook/deliveries/{delivery_id}/replay
// Safal ho to 202 {"status":"queued","event_id":...} — asal
// bhejna peeche seemit pool se hota hai aur naya delivery
// record banta hai. Replay instance ke maujooda webhook URL
// par jaata hai, record wale purane URL par nahi.
func (s *server) replayCustomerWebhookDelivery(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "webhook delivery replay") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	// Galat UUID ya doosre instance ka record — dono 404
	// (store ki shart instance se bandhi hai).
	delivery, err := s.deps.DB.GetWebhookDelivery(r.Context(),
		inst.ID, r.PathValue("delivery_id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "webhook delivery nahi mili")
		return
	}
	if err != nil {
		log.Printf("api: replay ke liye delivery padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook delivery nahi mil payi")
		return
	}
	wh, err := s.deps.DB.GetWebhook(r.Context(), inst.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: replay se pehle webhook padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook nahi mil paya")
		return
	}
	configured := err == nil && wh != nil && wh.URL != ""
	// Sandesh seedhe literal hain taaki anuvaad jaanch
	// (errors_i18n_test) har ek ko pakde.
	if _, code := replayGuard(delivery, configured); code != "" {
		switch code {
		case "delivery_not_replayable":
			writeErrorCode(w, http.StatusConflict, "delivery_not_replayable",
				"sirf failed ya dropped delivery replay ho sakti hai")
		case "payload_unavailable":
			writeErrorCode(w, http.StatusConflict, "payload_unavailable",
				"is delivery ka payload rakha nahi hai — replay nahi ho sakta")
		default: // webhook_not_configured
			writeErrorCode(w, http.StatusConflict, "webhook_not_configured",
				"webhook set nahi hai — pehle PUT /webhook se URL set karein, phir replay karein")
		}
		return
	}
	if s.deps.Webhook == nil ||
		!s.deps.Webhook.Replay(inst.ID, delivery.Event,
			delivery.EventID, []byte(delivery.Payload)) {
		// Dispatcher band hai — jhootha "queued" mat do.
		writeErrorCode(w, http.StatusServiceUnavailable,
			"webhook_unavailable",
			"webhook bhejna abhi band hai — thodi der baad koshish karein")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "queued",
		"event_id": delivery.EventID,
	})
}
