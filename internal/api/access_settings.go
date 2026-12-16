package api

// Signup/maintenance switches. Admin settings se
// do switch chalte hain: naye signup band karna, aur maintenance
// mode (customer login/API band, admin chalta rahe). Setting
// app_settings me hai (store.SettingSignupEnabled /
// store.SettingMaintenanceMode); yahan 5 second ka cache hai taaki
// har request par DB na padhna pade — switch badalne ke 5 second
// ke andar asar aa jata hai.
//
// DB se setting na padh payein to fail-open hai (signup chalu,
// maintenance band): DB hi gira ho to baaki raaste waise bhi fail
// honge, aur galti se sab customer band karna zyada bura hai.

import (
	"context"
	"log"
	"net/http"
	"time"
)

const accessSettingsCacheTTL = 5 * time.Second

// accessSettings taaza (cache samet) signup/maintenance sthiti
// deta hai.
func (s *server) accessSettings(ctx context.Context) (signupEnabled, maintenance bool) {
	s.accessMu.Lock()
	if s.accessCached && time.Since(s.accessAt) < accessSettingsCacheTTL {
		signup, maint := s.accessSignup, s.accessMaintenance
		s.accessMu.Unlock()
		return signup, maint
	}
	s.accessMu.Unlock()

	signupEnabled, maintenance = true, false
	if s.deps.DB != nil {
		if v, err := s.deps.DB.SignupEnabled(ctx); err == nil {
			signupEnabled = v
		} else {
			log.Printf("api: signup setting padhna fail: %v", err)
		}
		if v, err := s.deps.DB.MaintenanceMode(ctx); err == nil {
			maintenance = v
		} else {
			log.Printf("api: maintenance setting padhna fail: %v", err)
		}
	}

	s.accessMu.Lock()
	s.accessSignup, s.accessMaintenance = signupEnabled, maintenance
	s.accessAt, s.accessCached = time.Now(), true
	s.accessMu.Unlock()
	return signupEnabled, maintenance
}

// maintenanceBlocked maintenance chalu ho to 503 (code
// maintenance_mode) likhkar true deta hai. Customer wale raaston
// par lagta hai; admin raaston par kabhi nahi.
func (s *server) maintenanceBlocked(w http.ResponseWriter, r *http.Request) bool {
	if _, maintenance := s.accessSettings(r.Context()); maintenance {
		writeErrorCode(w, http.StatusServiceUnavailable, "maintenance_mode",
			"maintenance chal raha hai — thodi der baad aayein")
		return true
	}
	return false
}

// publicStatus: GET /api/v1/public/status — bina login. Login/
// signup page isse jaanta hai ki signup khula hai ya nahi aur
// maintenance chal raha hai ya nahi. Isse zyada kuch nahi batata.
func (s *server) publicStatus(w http.ResponseWriter, r *http.Request) {
	signup, maintenance := s.accessSettings(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"signup_enabled":   signup,
		"maintenance_mode": maintenance,
		// Google button tabhi dikhe jab server par laga ho.
		"google_enabled": googleEnabled(),
	})
}
