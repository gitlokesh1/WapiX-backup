package api

// Admin controls — customer suspend/activate/delete,
// password reset, view-as (sirf dekhne wala session), rate limit,
// instance disconnect/logout/restart/delete, message suchi, queue
// pause, webhook delivery suchi, announcement, settings, plan
// prices, audit log aur backup.
//
// Saare raaste requireAdmin ke peeche hain — wahi purana guard:
// admin session, ya gupt raaste se aayi admin key. Customer ki
// key/session par 403, view-as token par bhi 403 (wo customer
// session hai, admin nahi) aur usse koi badlav waise bhi nahi
// hota (auth middleware GET ke alawa sab rokta hai).
//
// Har badlav audit log me jaata hai (actor = admin email ya
// "admin-key"); secret (password/key/token) audit me kabhi nahi.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/billing"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// audit admin badlav darj karta hai. Audit fail ho jaye to badlav
// wapas nahi hota — sirf log me chetaavni jaati hai.
func (s *server) audit(r *http.Request, action, target, detail string) {
	if s.deps.DB == nil {
		return
	}
	actor := authFrom(r.Context()).actor
	if actor == "" {
		actor = "admin"
	}
	if err := s.deps.DB.InsertAudit(r.Context(), actor, action, target, detail); err != nil {
		log.Printf("api: audit darj fail (%s %s): %v", action, target, err)
	}
}

// customerObject admin jawab ke liye customer ka poora roop deta
// hai (usage ke saath). Customer na mile to 404 likhkar ok=false.
func (s *server) customerObject(w http.ResponseWriter, r *http.Request, id string) (map[string]any, bool) {
	usage, err := s.deps.DB.GetCustomerUsage(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return nil, false
	}
	if err != nil {
		log.Printf("api: admin customer padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer nahi mil paya")
		return nil, false
	}
	return customerJSON(&usage.Customer, usage.InstanceCount, usage.ConnectedCount), true
}

// --- Customer suspend / activate / delete ---

func (s *server) adminSuspendCustomer(w http.ResponseWriter, r *http.Request) {
	s.adminSetCustomerStatus(w, r, billing.StatusSuspended, "customer.suspend")
}

func (s *server) adminActivateCustomer(w http.ResponseWriter, r *http.Request) {
	s.adminSetCustomerStatus(w, r, billing.StatusActive, "customer.activate")
}

func (s *server) adminSetCustomerStatus(w http.ResponseWriter, r *http.Request, status, action string) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	customer, err := s.deps.DB.UpdateCustomerPlan(r.Context(), id,
		store.PlanUpdate{Status: &status})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin customer sthiti badalna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan nahi badal paya")
		return
	}
	s.audit(r, action, customer.ID, "name="+customer.Name+" subscription_status="+status)
	out, ok := s.customerObject(w, r, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// adminDeleteCustomer: DELETE /api/v1/admin/customers/{id}
// Instance engine se band/logout hote hain, phir customer ke saath
// session/key/webhook/message sab saaf. Default (bootstrap)
// customer delete nahi hoga — admin ka workspace wahi hai.
func (s *server) adminDeleteCustomer(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if s.deps.DefaultCustomerID != "" && id == s.deps.DefaultCustomerID {
		writeError(w, http.StatusConflict, "default customer delete nahi ho sakta")
		return
	}
	customer, err := s.deps.DB.GetCustomer(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin delete ke liye customer padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer delete nahi ho paya")
		return
	}
	// Pehle har instance engine se band karo (session saaf), taaki
	// WhatsApp pehchan anath na bache. Ek instance fail ho to bhi
	// baaki aur customer delete aage badhega — galti log me rahegi.
	if s.deps.Manager != nil {
		instances, err := s.deps.DB.ListInstances(r.Context(), id)
		if err != nil {
			log.Printf("api: admin delete ke liye instance suchi fail: %v", err)
		}
		for i := range instances {
			if err := s.deps.Manager.Delete(r.Context(), instances[i].ID); err != nil {
				log.Printf("api: customer delete par instance %s band fail: %v",
					instances[i].ID, err)
			}
		}
	}
	if err := s.deps.DB.DeleteCustomer(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "customer nahi mila")
			return
		}
		log.Printf("api: admin customer delete fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer delete nahi ho paya")
		return
	}
	s.audit(r, "customer.delete", id, "name="+customer.Name+" email="+customer.Email)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Password reset ---

// adminResetPassword: POST /api/v1/admin/customers/{id}/reset-password
// Body {password?} — password diya to wahi lagega, jawab {ok:true};
// na diya to asthayi password bankar jawab me ek baar milega.
// Customer ke purane session band ho jaate hain.
func (s *server) adminResetPassword(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	var body struct {
		Password string `json:"password"`
	}
	if r.ContentLength > 0 && !decodeJSON(w, r, &body) {
		return
	}
	password := body.Password
	temporary := ""
	if password == "" {
		generated, err := temporaryPassword()
		if err != nil {
			log.Printf("api: asthayi password banana fail: %v", err)
			writeError(w, http.StatusInternalServerError, "password nahi badal paya")
			return
		}
		password, temporary = generated, generated
	} else {
		if len(password) < minPasswordLen {
			writeError(w, http.StatusBadRequest, "password kam se kam 8 akshar ka rakhein")
			return
		}
		if len(password) > maxPasswordBytes {
			writeError(w, http.StatusBadRequest, "password bahut bada hai — zyada se zyada 72 byte (lagbhag 72 English akshar) rakhein")
			return
		}
	}
	hash, err := store.HashPassword(password)
	if err != nil {
		log.Printf("api: password hash fail: %v", err)
		writeError(w, http.StatusInternalServerError, "password nahi badal paya")
		return
	}
	if err := s.deps.DB.SetCustomerPassword(r.Context(), id, hash); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "customer nahi mila")
			return
		}
		log.Printf("api: admin password reset fail: %v", err)
		writeError(w, http.StatusInternalServerError, "password nahi badal paya")
		return
	}
	s.audit(r, "customer.reset_password", id, "password reset kiya gaya")
	out := map[string]any{"ok": true}
	if temporary != "" {
		out["temporary_password"] = temporary
	}
	writeJSON(w, http.StatusOK, out)
}

// temporaryPassword 16 akshar ka asthayi password banata hai —
// milte-julte akshar (0/O, 1/l) chhodkar, taaki bolkar/sunkar
// likhne me galti na ho.
func temporaryPassword() (string, error) {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789"
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range raw {
		b.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return b.String(), nil
}

// --- View-as ---

// adminViewAs: POST /api/v1/admin/customers/{id}/view-as
// Customer ko dekhne ke liye 1 ghante ka read-only token deta hai.
// Isse sirf GET chalega; admin raaste is par bilkul nahi khulte.
func (s *server) adminViewAs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	customer, err := s.deps.DB.GetCustomer(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: view-as ke liye customer padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer ka view nahi khul paya")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		log.Printf("api: view-as token randomness fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer ka view nahi khul paya")
		return
	}
	token := sessionTokenPref + fmt.Sprintf("%x", raw)
	expires := time.Now().Add(time.Hour)
	if err := s.deps.DB.CreateViewAsSession(r.Context(), id,
		hashSessionToken(token), expires); err != nil {
		log.Printf("api: view-as session darj fail: %v", err)
		writeError(w, http.StatusInternalServerError, "customer ka view nahi khul paya")
		return
	}
	s.audit(r, "customer.view_as", id, "name="+customer.Name+" email="+customer.Email)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"customer": map[string]any{
			"id":    customer.ID,
			"name":  customer.Name,
			"email": customer.Email,
			"plan":  customer.Plan,
		},
	})
}

// --- Rate limit ---

// adminRateLimit: PATCH /api/v1/admin/customers/{id}/rate-limit
// {requests_per_minute, messages_per_minute} — 0 ya null = default
// (120/30). Asal rate limiter inhi ko maanta hai.
func (s *server) adminRateLimit(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		RequestsPerMinute *int `json:"requests_per_minute"`
		MessagesPerMinute *int `json:"messages_per_minute"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	requests, ok := rateLimitValue(body.RequestsPerMinute)
	if !ok {
		writeError(w, http.StatusBadRequest, "rate limit 0 ya usse bada ank hona chahiye")
		return
	}
	messages, ok := rateLimitValue(body.MessagesPerMinute)
	if !ok {
		writeError(w, http.StatusBadRequest, "rate limit 0 ya usse bada ank hona chahiye")
		return
	}
	id := r.PathValue("id")
	customer, err := s.deps.DB.SetCustomerRateLimit(r.Context(), id, requests, messages)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin rate limit lagana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "rate limit nahi badal payi")
		return
	}
	s.audit(r, "customer.rate_limit", id,
		fmt.Sprintf("name=%s requests_per_minute=%s messages_per_minute=%s",
			customer.Name, rateLimitText(requests), rateLimitText(messages)))
	out, ok := s.customerObject(w, r, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// rateLimitValue 0/null ko default (nil) me badalta hai; galat
// moolya (negative ya bahut bada) par ok=false.
func rateLimitValue(v *int) (*int, bool) {
	if v == nil || *v == 0 {
		return nil, true
	}
	if *v < 0 || *v > 100000 {
		return nil, false
	}
	return v, true
}

func rateLimitText(v *int) string {
	if v == nil {
		return "default"
	}
	return strconv.Itoa(*v)
}

// --- Custom instance limit ---

// adminInstanceLimit: PATCH /api/v1/admin/customers/{id}/instance-limit
// {custom_instance_limit} — 0 ya null = plan wali seema par wapas.
// Business (20) se zyada mange wale customer ke liye admin yahin se
// usi ki seema badha deta hai; naya instance banane ki jaanch isi
// seema ko maanti hai.
func (s *server) adminInstanceLimit(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		CustomInstanceLimit *int `json:"custom_instance_limit"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	limit, ok := rateLimitValue(body.CustomInstanceLimit)
	if !ok {
		writeError(w, http.StatusBadRequest, "instance seema 0 ya usse bada ank hona chahiye")
		return
	}
	id := r.PathValue("id")
	customer, err := s.deps.DB.SetCustomerCustomInstanceLimit(r.Context(), id, limit)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "customer nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin custom instance seema lagana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance seema nahi badal payi")
		return
	}
	s.audit(r, "customer.instance_limit", id,
		fmt.Sprintf("name=%s custom_instance_limit=%s plan=%s",
			customer.Name, rateLimitText(limit), customer.Plan))
	out, ok := s.customerObject(w, r, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Instance admin kaam ---

// adminInstanceObject instance ka admin roop deta hai (malik ke
// naam/plan ke saath, jaise admin suchi me aata hai).
func (s *server) adminInstanceObject(w http.ResponseWriter, r *http.Request, id string) (map[string]any, bool) {
	inst, err := s.deps.DB.GetInstance(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return nil, false
	}
	if err != nil {
		log.Printf("api: admin instance padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
		return nil, false
	}
	last := s.lastDisconnects(r.Context(), []string{inst.ID})
	out := instanceJSON(inst, lastDisconnectOf(last, inst.ID))
	if customer, err := s.deps.DB.GetCustomer(r.Context(), inst.CustomerID); err == nil {
		out["customer_name"] = customer.Name
		out["customer_plan"] = customer.Plan
	}
	return out, true
}

// adminInstanceAction disconnect/logout/restart ka saajha raasta hai.
func (s *server) adminInstanceAction(w http.ResponseWriter, r *http.Request, action string) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	inst, err := s.deps.DB.GetInstance(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin instance padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
		return
	}
	if s.deps.Manager == nil {
		writeError(w, http.StatusInternalServerError, "instance ka kaam nahi ho paya")
		return
	}
	var actionErr error
	fallback := "instance ka kaam nahi ho paya"
	switch action {
	case "disconnect":
		actionErr = s.deps.Manager.Disconnect(r.Context(), id)
		fallback = "disconnect nahi ho paya"
	case "logout":
		actionErr = s.deps.Manager.Logout(r.Context(), id)
		fallback = "logout nahi ho paya"
	case "restart":
		actionErr = s.deps.Manager.Restart(r.Context(), id)
		fallback = "restart nahi ho paya"
	}
	if actionErr != nil {
		log.Printf("api: admin instance %s fail (%s): %v", action, id, actionErr)
		engineError(w, actionErr, fallback)
		return
	}
	s.audit(r, "instance."+action, id,
		"name="+inst.Name+" customer_id="+inst.CustomerID)
	out, ok := s.adminInstanceObject(w, r, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) adminDisconnectInstance(w http.ResponseWriter, r *http.Request) {
	s.adminInstanceAction(w, r, "disconnect")
}

func (s *server) adminLogoutInstance(w http.ResponseWriter, r *http.Request) {
	s.adminInstanceAction(w, r, "logout")
}

func (s *server) adminRestartInstance(w http.ResponseWriter, r *http.Request) {
	s.adminInstanceAction(w, r, "restart")
}

// adminDeleteInstance: DELETE /api/v1/admin/instances/{id}
func (s *server) adminDeleteInstance(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	inst, err := s.deps.DB.GetInstance(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: admin instance padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
		return
	}
	if s.deps.Manager == nil {
		writeError(w, http.StatusInternalServerError, "instance band nahi ho paya")
		return
	}
	if err := s.deps.Manager.Delete(r.Context(), id); err != nil {
		log.Printf("api: admin instance delete fail (%s): %v", id, err)
		engineError(w, err, "instance band nahi ho paya")
		return
	}
	s.audit(r, "instance.delete", id,
		"name="+inst.Name+" customer_id="+inst.CustomerID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Suchi: message / webhook delivery / audit ---

// parseLimitOffset limit/offset jaanchta hai: limit default 50,
// zyada se zyada 200; offset default 0.
func parseLimitOffset(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	limit, offset := 50, 0
	q := r.URL.Query()
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit/offset sahi ank hone chahiye")
			return 0, 0, false
		}
		limit = n
	}
	if limit > 200 {
		limit = 200
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "limit/offset sahi ank hone chahiye")
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

// adminListMessages: GET /api/v1/admin/messages
// ?customer_id=&instance_id=&status=&q=&limit=&offset=
func (s *server) adminListMessages(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	limit, offset, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	messages, total, err := s.deps.DB.ListAdminMessages(r.Context(), store.MessageFilter{
		CustomerID: strings.TrimSpace(q.Get("customer_id")),
		InstanceID: strings.TrimSpace(q.Get("instance_id")),
		Status:     strings.TrimSpace(q.Get("status")),
		Query:      strings.TrimSpace(q.Get("q")),
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		log.Printf("api: admin message suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(messages))
	for i := range messages {
		m := &messages[i]
		row := map[string]any{
			"id":            m.ID,
			"customer_id":   m.CustomerID,
			"customer_name": m.CustomerName,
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

// adminWebhookDeliveries: GET /api/v1/admin/webhook-deliveries
// ?status=&limit=&offset=
func (s *server) adminWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	limit, offset, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	deliveries, total, err := s.deps.DB.ListWebhookDeliveries(
		r.Context(), status, limit, offset)
	if err != nil {
		log.Printf("api: admin webhook delivery suchi fail: %v", err)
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

// parseAuditFilter audit suchi ke filter param padhta hai:
// q (actor/action/target/detail me khoj), action aur actor
// (pakke moolya). Bina param purana vyavhaar.
func parseAuditFilter(r *http.Request, limit, offset int) store.AuditFilter {
	q := r.URL.Query()
	return store.AuditFilter{
		Query:  capRunes(strings.TrimSpace(q.Get("q")), 200),
		Action: capRunes(strings.TrimSpace(q.Get("action")), 100),
		Actor:  capRunes(strings.TrimSpace(q.Get("actor")), 200),
		Limit:  limit,
		Offset: offset,
	}
}

// adminAuditLog: GET /api/v1/admin/audit-log
// ?q=&action=&actor=&limit=&offset= — total filter ke baad ki
// ginati hai.
func (s *server) adminAuditLog(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	limit, offset, ok := parseLimitOffset(w, r)
	if !ok {
		return
	}
	entries, total, err := s.deps.DB.ListAuditFiltered(r.Context(),
		parseAuditFilter(r, limit, offset))
	if err != nil {
		log.Printf("api: admin audit suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "audit log nahi mil paya")
		return
	}
	out := make([]map[string]any, 0, len(entries))
	for i := range entries {
		e := &entries[i]
		out = append(out, map[string]any{
			"id":         e.ID,
			"actor":      e.Actor,
			"action":     e.Action,
			"target":     e.Target,
			"detail":     e.Detail,
			"created_at": e.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out, "total": total})
}

// --- Queue pause ---

// queueStatus jawab ka roop hai: paused DB se (restart ke baad
// bhi wahi), ginati message table se.
func (s *server) queueStatus(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	paused, err := s.deps.DB.QueuePaused(r.Context())
	if err != nil {
		log.Printf("api: queue sthiti padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "queue ki sthiti nahi mil payi")
		return nil, false
	}
	queued, sending, err := s.deps.DB.QueueCounts(r.Context())
	if err != nil {
		log.Printf("api: queue ginati fail: %v", err)
		writeError(w, http.StatusInternalServerError, "queue ki sthiti nahi mil payi")
		return nil, false
	}
	return map[string]any{
		"paused":  paused,
		"queued":  queued,
		"sending": sending,
	}, true
}

// adminQueueStatus: GET /api/v1/admin/queue
func (s *server) adminQueueStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	out, ok := s.queueStatus(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// adminQueueUpdate: POST /api/v1/admin/queue {paused}
// Paused par worker message nahi uthata; setting DB me rehti hai,
// restart ke baad bhi paused yaad rehta hai.
func (s *server) adminQueueUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		Paused *bool `json:"paused"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Paused == nil {
		writeError(w, http.StatusBadRequest, "paused true ya false hona chahiye")
		return
	}
	value := "false"
	if *body.Paused {
		value = "true"
	}
	if err := s.deps.DB.SetSetting(r.Context(), store.SettingQueuePaused, value); err != nil {
		log.Printf("api: queue pause setting fail: %v", err)
		writeError(w, http.StatusInternalServerError, "queue nahi badal payi")
		return
	}
	if s.deps.Queue != nil {
		s.deps.Queue.SetPaused(*body.Paused)
	}
	action := "queue.resume"
	if *body.Paused {
		action = "queue.pause"
	}
	s.audit(r, action, "queue", "paused="+value)
	out, ok := s.queueStatus(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Announcement ---

type announcement struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	Active    bool   `json:"active"`
	UpdatedAt string `json:"updated_at"`
}

// loadAnnouncement DB se announcement laata hai; na ho to ok=false.
func (s *server) loadAnnouncement(r *http.Request) (*announcement, bool, error) {
	value, ok, err := s.deps.DB.GetSetting(r.Context(), store.SettingAnnouncement)
	if err != nil || !ok {
		return nil, false, err
	}
	var a announcement
	if err := json.Unmarshal([]byte(value), &a); err != nil {
		return nil, false, nil
	}
	return &a, true, nil
}

// adminGetAnnouncement: GET /api/v1/admin/announcement
func (s *server) adminGetAnnouncement(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	a, ok, err := s.loadAnnouncement(r)
	if err != nil {
		log.Printf("api: announcement padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "announcement nahi mil paya")
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"active": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"title":      a.Title,
		"body":       a.Body,
		"active":     a.Active,
		"updated_at": a.UpdatedAt,
	})
}

// adminSetAnnouncement: PUT /api/v1/admin/announcement
// {title, body, active}
func (s *server) adminSetAnnouncement(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Active bool   `json:"active"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	title := strings.TrimSpace(body.Title)
	text := strings.TrimSpace(body.Body)
	if body.Active && (title == "" || text == "") {
		writeError(w, http.StatusBadRequest, "announcement ka title aur body zaroori hain")
		return
	}
	if len(title) > 200 || len(text) > 2000 {
		writeError(w, http.StatusBadRequest, "announcement bahut bada hai")
		return
	}
	a := announcement{
		Title:     title,
		Body:      text,
		Active:    body.Active,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	encoded, _ := json.Marshal(a)
	if err := s.deps.DB.SetSetting(r.Context(), store.SettingAnnouncement,
		string(encoded)); err != nil {
		log.Printf("api: announcement set fail: %v", err)
		writeError(w, http.StatusInternalServerError, "announcement set nahi ho paya")
		return
	}
	s.audit(r, "announcement.set", "announcement",
		fmt.Sprintf("active=%v title=%s", a.Active, a.Title))
	writeJSON(w, http.StatusOK, map[string]any{
		"title":      a.Title,
		"body":       a.Body,
		"active":     a.Active,
		"updated_at": a.UpdatedAt,
	})
}

// adminDeleteAnnouncement: DELETE /api/v1/admin/announcement
func (s *server) adminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.deps.DB.DeleteSetting(r.Context(), store.SettingAnnouncement); err != nil {
		log.Printf("api: announcement hatana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "announcement hat nahi paya")
		return
	}
	s.audit(r, "announcement.delete", "announcement", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// customerAnnouncement: GET /api/v1/announcement — login zaroori
// (auth middleware ke peeche hai). Active ho to title/body,
// warna sirf {active:false}.
func (s *server) customerAnnouncement(w http.ResponseWriter, r *http.Request) {
	a, ok, err := s.loadAnnouncement(r)
	if err != nil {
		log.Printf("api: announcement padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "announcement nahi mil paya")
		return
	}
	if !ok || !a.Active {
		writeJSON(w, http.StatusOK, map[string]any{"active": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"title":  a.Title,
		"body":   a.Body,
		"active": true,
	})
}

// --- Settings (send interval) ---

// sendIntervalMs maujooda antar deta hai: DB setting jeet-ti hai,
// warna worker ka (env default se shuru) antar, warna 3000.
func (s *server) sendIntervalMs(r *http.Request) int {
	if value, ok, err := s.deps.DB.SendIntervalMs(r.Context()); err == nil && ok {
		return value
	}
	if s.deps.Queue != nil {
		return int(s.deps.Queue.Interval() / time.Millisecond)
	}
	return 3000
}

// settingsObject settings ka poora jawab deta hai: send interval,
// signup switch aur maintenance switch. Switch DB se na padh
// payein to 500 likhkar ok=false (galat sthiti dikhane se behtar
// hai saaf nakami).
func (s *server) settingsObject(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	signupEnabled, err := s.deps.DB.SignupEnabled(r.Context())
	if err != nil {
		log.Printf("api: signup setting padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "settings nahi mil payi")
		return nil, false
	}
	maintenanceMode, err := s.deps.DB.MaintenanceMode(r.Context())
	if err != nil {
		log.Printf("api: maintenance setting padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "settings nahi mil payi")
		return nil, false
	}
	return map[string]any{
		"send_interval_ms": s.sendIntervalMs(r),
		"signup_enabled":   signupEnabled,
		"maintenance_mode": maintenanceMode,
	}, true
}

// adminGetSettings: GET /api/v1/admin/settings
// Jawab {send_interval_ms, signup_enabled, maintenance_mode} —
// switch ki setting na ho to signup_enabled=true,
// maintenance_mode=false (default).
func (s *server) adminGetSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	out, ok := s.settingsObject(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// adminSetSettings: PUT /api/v1/admin/settings
// {send_interval_ms?, signup_enabled?, maintenance_mode?} — jo
// field bheja jaye wahi badlega, baaki purane bane rahenge; kam
// se kam ek field zaroori hai. Asal queue send interval yahi se
// maanti hai; saari setting DB me rehti hain (restart ke baad bhi
// yaad). Signup/maintenance ka asar access_settings.go ke cache
// se kuch second me aa jata hai.
func (s *server) adminSetSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		SendIntervalMs  *int  `json:"send_interval_ms"`
		SignupEnabled   *bool `json:"signup_enabled"`
		MaintenanceMode *bool `json:"maintenance_mode"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.SendIntervalMs == nil && body.SignupEnabled == nil &&
		body.MaintenanceMode == nil {
		writeError(w, http.StatusBadRequest, "badalne ke liye koi setting bhejein")
		return
	}
	if body.SendIntervalMs != nil &&
		(*body.SendIntervalMs < 0 || *body.SendIntervalMs > 60000) {
		writeError(w, http.StatusBadRequest, "send_interval_ms 0 se 60000 ke beech hona chahiye")
		return
	}
	// Pehle saari jaanch, phir lagana — aadha badlav na bache.
	changed := []string{}
	if body.SendIntervalMs != nil {
		if err := s.deps.DB.SetSetting(r.Context(), store.SettingSendIntervalMs,
			strconv.Itoa(*body.SendIntervalMs)); err != nil {
			log.Printf("api: settings set fail: %v", err)
			writeError(w, http.StatusInternalServerError, "settings set nahi ho payi")
			return
		}
		if s.deps.Queue != nil {
			s.deps.Queue.SetInterval(time.Duration(*body.SendIntervalMs) * time.Millisecond)
		}
		changed = append(changed,
			fmt.Sprintf("send_interval_ms=%d", *body.SendIntervalMs))
	}
	if body.SignupEnabled != nil {
		if err := s.deps.DB.SetSetting(r.Context(), store.SettingSignupEnabled,
			strconv.FormatBool(*body.SignupEnabled)); err != nil {
			log.Printf("api: signup setting set fail: %v", err)
			writeError(w, http.StatusInternalServerError, "settings set nahi ho payi")
			return
		}
		changed = append(changed,
			fmt.Sprintf("signup_enabled=%v", *body.SignupEnabled))
	}
	if body.MaintenanceMode != nil {
		if err := s.deps.DB.SetSetting(r.Context(), store.SettingMaintenanceMode,
			strconv.FormatBool(*body.MaintenanceMode)); err != nil {
			log.Printf("api: maintenance setting set fail: %v", err)
			writeError(w, http.StatusInternalServerError, "settings set nahi ho payi")
			return
		}
		changed = append(changed,
			fmt.Sprintf("maintenance_mode=%v", *body.MaintenanceMode))
	}
	s.audit(r, "settings.update", "settings", strings.Join(changed, " "))
	out, ok := s.settingsObject(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Plan prices ---

// planPrice ek plan ki keemat hai; Amount nil = keemat abhi tay
// nahi (admin bharega, pehle se koi ank nahi lagta).
type planPrice struct {
	Amount   *float64 `json:"amount"`
	Currency string   `json:"currency"`
}

// defaultPlanPrices khali keemat wala roop hai.
func defaultPlanPrices() map[string]planPrice {
	out := make(map[string]planPrice, len(billing.Plans))
	for _, plan := range billing.Plans {
		out[plan.ID] = planPrice{Amount: nil, Currency: "INR"}
	}
	return out
}

// loadPlanPrices DB se keemat laata hai; na ho to null wali default.
func (s *server) loadPlanPrices(r *http.Request) (map[string]planPrice, error) {
	out := defaultPlanPrices()
	value, ok, err := s.deps.DB.GetSetting(r.Context(), store.SettingPlanPrices)
	if err != nil || !ok {
		return out, err
	}
	var stored map[string]planPrice
	if err := json.Unmarshal([]byte(value), &stored); err != nil {
		return out, nil
	}
	for id, price := range stored {
		if _, known := out[id]; known {
			if price.Currency == "" {
				price.Currency = "INR"
			}
			out[id] = price
		}
	}
	return out, nil
}

// adminGetPlanPrices: GET /api/v1/admin/plan-prices
func (s *server) adminGetPlanPrices(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	prices, err := s.loadPlanPrices(r)
	if err != nil {
		log.Printf("api: plan keemat padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan keemat nahi mil payi")
		return
	}
	writeJSON(w, http.StatusOK, prices)
}

// adminSetPlanPrices: PUT /api/v1/admin/plan-prices — wahi shape.
// Amount number ya null, currency 3-akshar code.
func (s *server) adminSetPlanPrices(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body map[string]planPrice
	if !decodeJSON(w, r, &body) {
		return
	}
	prices, err := s.loadPlanPrices(r)
	if err != nil {
		log.Printf("api: plan keemat padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan keemat set nahi ho payi")
		return
	}
	for id, price := range body {
		if _, known := billing.PlanByID(id); !known {
			writeError(w, http.StatusBadRequest, "plan starter, growth ya business me se ek hona chahiye")
			return
		}
		currency := strings.ToUpper(strings.TrimSpace(price.Currency))
		if currency == "" {
			currency = "INR"
		}
		if !validCurrencyCode(currency) || (price.Amount != nil && *price.Amount < 0) {
			writeError(w, http.StatusBadRequest, "keemat 0 ya usse badi honi chahiye aur currency 3 akshar ka code hona chahiye")
			return
		}
		price.Currency = currency
		prices[id] = price
	}
	encoded, _ := json.Marshal(prices)
	if err := s.deps.DB.SetSetting(r.Context(), store.SettingPlanPrices,
		string(encoded)); err != nil {
		log.Printf("api: plan keemat set fail: %v", err)
		writeError(w, http.StatusInternalServerError, "plan keemat set nahi ho payi")
		return
	}
	s.audit(r, "plan_prices.update", "plan_prices", planPricesText(prices))
	writeJSON(w, http.StatusOK, prices)
}

func validCurrencyCode(code string) bool {
	if len(code) != 3 {
		return false
	}
	for _, c := range code {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}

func planPricesText(prices map[string]planPrice) string {
	parts := make([]string, 0, len(billing.Plans))
	for _, plan := range billing.Plans {
		price := prices[plan.ID]
		if price.Amount == nil {
			parts = append(parts, plan.ID+"=null "+price.Currency)
		} else {
			parts = append(parts,
				fmt.Sprintf("%s=%v %s", plan.ID, *price.Amount, price.Currency))
		}
	}
	return strings.Join(parts, " ")
}

// --- Backup ---

// adminBackup: GET /api/v1/admin/backup — JSON file download.
// Session token aur plaintext secret kabhi nahi jaata: API key
// sirf hash, webhook secret ke bina, password sirf hash.
//
// File streaming me jaati hai (poora backup RAM me nahi banta)
// aur ant me SHA-256 manifest aata hai — adhoori/kharab file
// store.VerifyBackup se pakdi jaati hai. Overall hash trailer
// header me bhi milta hai. Streaming shuru hone ke baad status
// badla nahi ja sakta, isliye DB pehle ping karke jaanch lete
// hain; beech me toote to manifest nahi aayega aur file khud
// apni adhoori haalat bata degi.
func (s *server) adminBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.deps.DB.Ping(r.Context()); err != nil {
		log.Printf("api: backup se pehle DB ping fail: %v", err)
		writeError(w, http.StatusInternalServerError, "backup nahi ban paya")
		return
	}
	filename := "wapix-backup-" +
		time.Now().UTC().Format("20060102-150405") + ".json"
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition",
		`attachment; filename="`+filename+`"`)
	w.Header().Add("Trailer", "X-Backup-Sha256")
	w.WriteHeader(http.StatusOK)
	manifest, err := s.deps.DB.WriteBackup(r.Context(), w)
	if err != nil {
		// Status ja chuka hai; adhoori file me manifest nahi
		// hoga, isliye wo sahi backup nahi samjhi jaayegi.
		log.Printf("api: backup streaming beech me toota: %v", err)
		return
	}
	w.Header().Set("X-Backup-Sha256", manifest.OverallSHA256)
	s.audit(r, "backup.download", "backup",
		fmt.Sprintf("rows=%d sha256=%s", manifest.TotalRows(),
			manifest.OverallSHA256))
}
