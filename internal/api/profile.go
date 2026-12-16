package api

// Customer profile — customer
// dashboard se apna naam badal sakta hai.
//
// Raasta auth middleware ke bahar hai (change-password ki tarah)
// aur session khud jaanchta hai: sirf asal customer dashboard
// session chalega. API key (poori ya instance-scoped), admin
// session aur view-as (read-only) session yahan nahi chalte —
// naam badalna account ka kaam hai, integration ka nahi.
// Suspended customer bhi badal sakta hai — ye pehchan hai,
// service nahi.

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// validProfileName naam saaf karke jaanchta hai: aas-paas ki
// khaali jagah hati, 1–80 akshar (rune), koi control akshar nahi.
// Instance naam wali hi jaanch hai, isliye wahi helper.
func validProfileName(name string) (string, bool) {
	return validInstanceName(name)
}

// validProfileEmail email normalize karke (chhote akshar, khaali
// jagah hati) roop jaanchta hai. Sahi ho to normalize roop aur
// true milta hai. Lambai ki seema 254 akshar hai (email ka aam
// adhiktam roop).
func validProfileEmail(email string) (string, bool) {
	normalized := store.NormalizeEmail(email)
	if len(normalized) > 254 || !emailPattern.MatchString(normalized) {
		return "", false
	}
	return normalized, true
}

// updateProfile: PATCH /api/v1/auth/profile {"name": "..."}
// Jawab me handler jaisa taaza roop hai (role/name/plan/customer/
// expires_at/read_only).
func (s *server) updateProfile(w http.ResponseWriter, r *http.Request) {
	token := sessionTokenFrom(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "login zaroori hai")
		return
	}
	sess, err := s.deps.DB.LookupAuthSession(r.Context(), hashSessionToken(token))
	if err != nil || sess.Kind != "customer" || sess.ReadOnly {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return
	}
	if s.maintenanceBlocked(w, r) {
		return
	}
	var body struct {
		Name *string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == nil {
		writeErrorCode(w, http.StatusBadRequest, "name_invalid",
			"naam 1 se 80 akshar ke beech rakhein")
		return
	}
	name, valid := validProfileName(*body.Name)
	if !valid {
		writeErrorCode(w, http.StatusBadRequest, "name_invalid",
			"naam 1 se 80 akshar ke beech rakhein")
		return
	}
	customer, _, _, err := s.deps.DB.UpdateCustomerProfile(
		r.Context(), sess.CustomerID, &name, nil)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return
	}
	if err != nil {
		log.Printf("api: profile naam badalna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "profile nahi badal paya")
		return
	}
	actor := sess.CustomerID
	if customer.Email != "" {
		actor = customer.Email
	}
	if err := s.deps.DB.InsertAudit(r.Context(), actor,
		"customer.profile_update", sess.CustomerID, "name="+customer.Name); err != nil {
		log.Printf("api: audit darj fail (customer.profile_update): %v", err)
	}
	used, _ := s.deps.DB.CountInstances(r.Context(), customer.ID)
	connected, _ := s.deps.DB.CountConnectedInstances(r.Context(), customer.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"role":       "customer",
		"name":       customer.Name,
		"plan":       customer.Plan,
		"customer":   customerJSON(customer, used, connected),
		"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
		"read_only":  sess.ReadOnly,
	})
}
