package api

// Customer's own views: apni message
// suchi, usage ankde, ek instance ki webhook delivery suchi,
// instance ka naam badalna, aur customer khud disconnect/restart
// kare. Har raasta malik tak bandha hai; instance-scoped key sirf
// apna instance dekhti hai aur malik wale kaam (naam/disconnect/
// restart) usse nahi hote.

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// validMessageStatus message suchi ka status filter jaanchta hai.
func validMessageStatus(status string) bool {
	switch status {
	case "", "queued", "sending", "sent", "failed", "cancelled":
		return true
	}
	return false
}

// validDeliveryStatus webhook delivery suchi ka status filter
// jaanchta hai ('dropped' kataar bhari hone par gire event hain).
func validDeliveryStatus(status string) bool {
	switch status {
	case "", "pending", "delivered", "failed", "dropped":
		return true
	}
	return false
}

// validInstanceName naam saaf karke jaanchta hai: aas-paas ki
// khali jagah hati, 1–80 akshar (rune), koi control akshar nahi.
// Sahi ho to saaf naam aur true milta hai.
func validInstanceName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 80 {
		return "", false
	}
	for _, c := range name {
		if unicode.IsControl(c) {
			return "", false
		}
	}
	return name, true
}

// scopedInstanceFilter instance filter tay karta hai.
// Instance-scoped key (scopedID bhara) sirf apna instance dekhegi:
// query me doosra instance maanga ho to mismatch=true (caller 404
// dega, jaise instance hai hi nahi). Aam key par query wala
// filter jaisa hai waisa chalta hai (malik ki shart store me hai).
func scopedInstanceFilter(scopedID, queryID string) (filter string, mismatch bool) {
	if scopedID == "" {
		return queryID, false
	}
	if queryID != "" && queryID != scopedID {
		return "", true
	}
	return scopedID, false
}

// listCustomerMessages: GET /api/v1/messages
// ?instance_id=&status=&q=&limit=&offset=
// Sirf apne message (CustomerID auth se bandha hai, query se kabhi
// nahi) — jawab me customer ke khane nahi aate.
func (s *server) listCustomerMessages(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	limit, offset, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	status := strings.TrimSpace(q.Get("status"))
	if !validMessageStatus(status) {
		writeError(w, http.StatusBadRequest, "status queued, sending, sent, failed ya cancelled hona chahiye")
		return
	}
	instanceID, mismatch := scopedInstanceFilter(auth.instanceID,
		strings.TrimSpace(q.Get("instance_id")))
	if mismatch {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return
	}
	messages, total, err := s.deps.DB.ListAdminMessages(r.Context(), store.MessageFilter{
		CustomerID: auth.customerID,
		InstanceID: instanceID,
		Status:     status,
		Query:      strings.TrimSpace(q.Get("q")),
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		log.Printf("api: customer message suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(messages))
	for i := range messages {
		m := &messages[i]
		row := map[string]any{
			"id":            m.ID,
			"instance_id":   m.InstanceID,
			"instance_name": m.InstanceName,
			"to":            m.To,
			"kind":          m.Kind,
			"status":        m.Status,
			"error":         m.Error,
			"created_at":    m.CreatedAt,
			"sent_at":       nil,
		}
		if m.SentAt != nil {
			row["sent_at"] = m.SentAt.UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out, "total": total})
}

// usageWindowJSON ek khidki ke ankde jawab ke roop me deta hai.
func usageWindowJSON(u store.UsageWindow) map[string]any {
	return map[string]any{
		"total":     u.Total,
		"queued":    u.Queued,
		"sending":   u.Sending,
		"sent":      u.Sent,
		"failed":    u.Failed,
		"cancelled": u.Cancelled,
	}
}

// customerUsage: GET /api/v1/usage
// Chalti khidkiyaan (24 ghante / 7 din / 30 din / hamesha) aur
// har instance ke 30 din. Instance-scoped key sirf apna instance
// dekhti hai.
func (s *server) customerUsage(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	usage, err := s.deps.DB.CustomerUsage(r.Context(), auth.customerID, auth.instanceID)
	if err != nil {
		log.Printf("api: customer usage fail: %v", err)
		writeError(w, http.StatusInternalServerError, "usage ankde nahi mil paye")
		return
	}
	instances := make([]map[string]any, 0, len(usage.Instances))
	for i := range usage.Instances {
		in := &usage.Instances[i]
		instances = append(instances, map[string]any{
			"instance_id":   in.InstanceID,
			"instance_name": in.InstanceName,
			"last_30_days":  usageWindowJSON(in.Last30Days),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"last_24h":     usageWindowJSON(usage.Last24Hours),
		"last_7_days":  usageWindowJSON(usage.Last7Days),
		"last_30_days": usageWindowJSON(usage.Last30Days),
		"all_time":     usageWindowJSON(usage.AllTime),
		"instances":    instances,
	})
}

// customerWebhookDeliveries:
// GET /api/v1/instances/{id}/webhook/deliveries?status=&limit=&offset=
// Malik jaanch pehle; jawab ka roop admin suchi jaisa hi hai.
func (s *server) customerWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	limit, offset, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if !validDeliveryStatus(status) {
		writeError(w, http.StatusBadRequest, "status pending, delivered, failed ya dropped hona chahiye")
		return
	}
	deliveries, total, err := s.deps.DB.ListInstanceWebhookDeliveries(
		r.Context(), inst.ID, status, limit, offset)
	if err != nil {
		log.Printf("api: customer webhook delivery suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "webhook delivery suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(deliveries))
	for i := range deliveries {
		d := &deliveries[i]
		out = append(out, map[string]any{
			"id":            d.ID,
			"instance_id":   d.InstanceID,
			"instance_name": d.InstanceName,
			"event":         d.Event,
			"event_id":      d.EventID,
			"url":           d.URL,
			"status":        d.Status,
			"attempts":      d.Attempts,
			"last_error":    d.LastError,
			"created_at":    d.CreatedAt,
			"updated_at":    d.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": out, "total": total})
}

// renameInstance: PATCH /api/v1/instances/{id} {"name": "..."}
// Naam badalna malik ka kaam hai — scoped key se nahi hoga.
func (s *server) renameInstance(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "instance ka naam badalna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name, valid := validInstanceName(body.Name)
	if !valid {
		writeError(w, http.StatusBadRequest, "instance ka naam 1 se 80 akshar ka hona chahiye, bina control akshar ke")
		return
	}
	updated, err := s.deps.DB.RenameInstance(r.Context(), inst.ID,
		authFrom(r.Context()).customerID, name)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: instance ka naam badalna fail (%s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "instance ka naam nahi badal paya")
		return
	}
	last := s.lastDisconnects(r.Context(), []string{updated.ID})
	writeJSON(w, http.StatusOK, instanceJSON(updated, lastDisconnectOf(last, updated.ID)))
}

// disconnectInstance: POST /api/v1/instances/{id}/disconnect
// Session kata, pehchan bachi — dobara link/restart ho sakta hai.
func (s *server) disconnectInstance(w http.ResponseWriter, r *http.Request) {
	s.customerInstanceAction(w, r, "disconnect")
}

// restartInstance: POST /api/v1/instances/{id}/restart
// Disconnect karke dobara connect ki koshish. Link hi na ho to
// 409 — pehle link karna hoga.
func (s *server) restartInstance(w http.ResponseWriter, r *http.Request) {
	s.customerInstanceAction(w, r, "restart")
}

// customerInstanceAction disconnect/restart ka saajha raasta hai
// (admin wale ka customer roop: malik jaanch + scoped rok).
func (s *server) customerInstanceAction(w http.ResponseWriter, r *http.Request, action string) {
	kaam := "instance disconnect karna"
	if action == "restart" {
		kaam = "instance restart karna"
	}
	if scopedForbidden(w, r, kaam) {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if s.deps.Manager == nil {
		writeError(w, http.StatusInternalServerError, "instance ka kaam nahi ho paya")
		return
	}
	var err error
	if action == "restart" {
		err = s.deps.Manager.Restart(r.Context(), inst.ID)
	} else {
		err = s.deps.Manager.Disconnect(r.Context(), inst.ID)
	}
	if err != nil {
		log.Printf("api: customer instance %s fail (%s): %v", action, inst.ID, err)
		// Link hi nahi hai to restart ka koi matlab nahi — saaf
		// 409 do (admin raaste par bhi yahi sthiti 409 hai).
		if action == "restart" &&
			strings.Contains(err.Error(), "restart ke liye pehle link karein") {
			writeError(w, http.StatusConflict, "instance link nahi hai — restart ke liye pehle link karein")
			return
		}
		if action == "restart" {
			engineError(w, err, "restart nahi ho paya")
		} else {
			engineError(w, err, "disconnect nahi ho paya")
		}
		return
	}
	fresh, err := s.deps.DB.GetInstance(r.Context(), inst.ID)
	if err != nil {
		log.Printf("api: %s ke baad instance padhna fail (%s): %v", action, inst.ID, err)
		writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
		return
	}
	last := s.lastDisconnects(r.Context(), []string{fresh.ID})
	writeJSON(w, http.StatusOK, instanceJSON(fresh, lastDisconnectOf(last, fresh.ID)))
}
