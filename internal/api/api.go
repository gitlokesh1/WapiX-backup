// Package api REST API wali parat hai — customer ka software yahin se
// baat karega. (docs/architecture.md, Section 4)
//
// Auth teen raaston se hai:
//   - Login session (dashboard): Bearer wxs_... token ya cookie;
//     customer session sirf apne customer ko, admin session admin
//     kaam ko kholta hai (auth.go).
//   - API key (customer ka software): Authorization: Bearer <key>,
//     DB me LookupAPIKey se jaanch (DB me sirf hash rehta hai).
//     Instance-scoped key sirf apne instance ko chhu sakti hai.
//   - AdminKey (purana raasta): DefaultCustomerID ka malik + admin,
//     par sirf tab jab request gupt admin raaste se aayi ho
//     (X-Wapix-Admin-Path header, Deps.AdminPath). Bina gupt header
//     ke admin key kisi bhi raaste par nahi chalti (401) — aam
//     raaste par use aam customer key ki tarah bhi nahi maana jata.
//
// Har instance endpoint par malik ki jaanch hoti hai — doosre ka
// instance 404 dikhta hai.
//
// Rate limit do star par: per customer 120 request/min, aur message
// bhejne par per instance 30/min (token bucket).
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gitlokesh1/WapiX/internal/batch"
	"github.com/gitlokesh1/WapiX/internal/billing"
	"github.com/gitlokesh1/WapiX/internal/queue"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

// Deps API handler ki zarooratein hain.
type Deps struct {
	DB      *store.DB
	Manager *session.Manager
	Queue   *queue.Worker
	// Batches batch (bulk) worker hai — naya batch/resume par
	// jagane ke liye. Nil ho to batch DB me running rahega aur
	// worker ke agle chakkar me uthega.
	Batches           *batch.Worker
	Webhook           *webhook.Dispatcher
	AdminKey          string
	DefaultCustomerID string
	// AdminPath admin login ka gupt URL hissa hai (env
	// WAPIX_ADMIN_PATH). Admin login API isi ke neeche hai —
	// aam raaste par admin ka koi nishan nahi milta.
	AdminPath string
}

type server struct {
	deps       Deps
	customerRL *rateLimiter // per customer 120/min
	messageRL  *rateLimiter // per instance 30/min
	loginRL    *rateLimiter // galat login koshish: email+IP par 10/15min
	signupRL   *rateLimiter // signup: IP par 10/ghana
	changePwRL *rateLimiter // password badlaav: customer+IP par 10/15min

	// Signup/maintenance switch ka chhota cache
	// (access_settings.go).
	accessMu          sync.Mutex
	accessSignup      bool
	accessMaintenance bool
	accessAt          time.Time
	accessCached      bool
}

// Handler API ke saare route bandhta hai. Login wale raaste bina
// key ke khule hain (wahi to pehchan banate hain); baaki sab auth
// ke peeche hai.
func Handler(d Deps) http.Handler {
	s := &server{
		deps:       d,
		customerRL: newRateLimiter(120, time.Minute),
		messageRL:  newRateLimiter(30, time.Minute),
		loginRL:    newRateLimiter(10, 15*time.Minute),
		signupRL:   newRateLimiter(10, time.Hour),
		changePwRL: newRateLimiter(10, 15*time.Minute),
	}
	outer := http.NewServeMux()
	outer.HandleFunc("GET /api/v1/openapi.json", openAPI)
	// Link click redirect public hai — WhatsApp se khulta hai,
	// token anumaan se nahi milta.
	outer.HandleFunc("GET /r/{token}", s.linkRedirect)
	outer.HandleFunc("GET /api/v1/public/status", s.publicStatus)
	outer.HandleFunc("POST /api/v1/auth/signup", s.signup)
	// Google login — env me GOOGLE_CLIENT_ID/SECRET hon tabhi
	// khulta hai, warna start 404 deta hai (google_auth.go).
	outer.HandleFunc("GET /api/v1/auth/google/start", s.googleStart)
	outer.HandleFunc("GET /api/v1/auth/google/callback", s.googleCallback)
	outer.HandleFunc("POST /api/v1/auth/login", s.login)
	outer.HandleFunc("POST /api/v1/auth/key", s.keyLogin)
	// Purana khula admin raasta band hai — anumaan lagane wale ko
	// yahan kuch nahi milega.
	outer.HandleFunc("POST /api/v1/auth/admin/login", notFound)
	// Admin login sirf gupt raaste ke neeche hai. Gupt shabd galat
	// ho to jawab 404 hai, jaise raasta hai hi nahi.
	outer.HandleFunc("POST /api/v1/{seg}/auth/login", s.secretAdminLogin)
	outer.HandleFunc("POST /api/v1/{seg}/auth/key", s.secretAdminKeyLogin)
	outer.HandleFunc("POST /api/v1/auth/logout", s.logout)
	outer.HandleFunc("GET /api/v1/auth/me", s.me)
	outer.HandleFunc("POST /api/v1/auth/change-password", s.changePassword)
	outer.HandleFunc("PATCH /api/v1/auth/profile", s.updateProfile)
	outer.HandleFunc("GET /api/v1/auth/profile/photo", s.getMyProfilePhoto)
	outer.HandleFunc("POST /api/v1/auth/profile/photo", s.uploadMyProfilePhoto)
	outer.HandleFunc("DELETE /api/v1/auth/profile/photo", s.deleteMyProfilePhoto)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instances", s.createInstance)
	mux.HandleFunc("GET /api/v1/instances", s.listInstances)
	mux.HandleFunc("GET /api/v1/instances/{id}", s.getInstance)
	mux.HandleFunc("POST /api/v1/instances/{id}/link", s.linkInstance)
	mux.HandleFunc("POST /api/v1/instances/{id}/logout", s.logoutInstance)
	mux.HandleFunc("DELETE /api/v1/instances/{id}", s.deleteInstance)
	mux.HandleFunc("PATCH /api/v1/instances/{id}", s.renameInstance)
	mux.HandleFunc("GET /api/v1/instances/{id}/profile-photo", s.getInstanceProfilePhoto)
	mux.HandleFunc("POST /api/v1/instances/{id}/profile-photo", s.uploadInstanceProfilePhoto)
	mux.HandleFunc("DELETE /api/v1/instances/{id}/profile-photo", s.deleteInstanceProfilePhoto)
	mux.HandleFunc("POST /api/v1/instances/{id}/disconnect", s.disconnectInstance)
	mux.HandleFunc("POST /api/v1/instances/{id}/restart", s.restartInstance)
	mux.HandleFunc("GET /api/v1/instances/{id}/chats", s.listChats)
	mux.HandleFunc("GET /api/v1/instances/{id}/chats/messages", s.chatMessages)
	mux.HandleFunc("POST /api/v1/instances/{id}/chats/read", s.markChatRead)
	mux.HandleFunc("GET /api/v1/instances/{id}/chats/media/{messageId}", s.chatMedia)
	mux.HandleFunc("POST /api/v1/instances/{id}/messages/text", s.sendText)
	mux.HandleFunc("POST /api/v1/instances/{id}/messages/media", s.sendMedia)
	mux.HandleFunc("POST /api/v1/instances/{id}/messages/group", s.sendGroup)
	mux.HandleFunc("POST /api/v1/instances/{id}/status", s.sendStatus)
	mux.HandleFunc("GET /api/v1/instances/{id}/check-number", s.checkNumber)
	mux.HandleFunc("POST /api/v1/instances/{id}/check-number", s.checkNumbers)
	mux.HandleFunc("GET /api/v1/instances/{id}/groups", s.listGroups)
	mux.HandleFunc("POST /api/v1/instances/{id}/groups", s.createGroup)
	mux.HandleFunc("GET /api/v1/instances/{id}/groups/{groupId}/members", s.groupMembers)
	mux.HandleFunc("POST /api/v1/instances/{id}/groups/{groupId}/participants", s.updateGroupParticipants)
	mux.HandleFunc("GET /api/v1/instances/{id}/groups/{groupId}/invite-link", s.groupInviteLink)
	mux.HandleFunc("POST /api/v1/instances/{id}/groups/{groupId}/invite-link/reset", s.groupInviteLinkReset)
	mux.HandleFunc("GET /api/v1/messages", s.listCustomerMessages)
	mux.HandleFunc("GET /api/v1/messages/{id}", s.getMessage)
	mux.HandleFunc("POST /api/v1/messages/{id}/cancel", s.cancelCustomerMessage)
	mux.HandleFunc("POST /api/v1/messages/{id}/retry", s.retryCustomerMessage)
	mux.HandleFunc("GET /api/v1/usage", s.customerUsage)
	mux.HandleFunc("POST /api/v1/batches", s.createBatch)
	mux.HandleFunc("GET /api/v1/batches", s.listBatches)
	mux.HandleFunc("POST /api/v1/batches/estimate", s.estimateBatch)
	mux.HandleFunc("POST /api/v1/batches/test", s.testBatchMessage)
	mux.HandleFunc("GET /api/v1/batches/{id}", s.getBatch)
	mux.HandleFunc("POST /api/v1/batches/{id}/pause", s.pauseBatch)
	mux.HandleFunc("POST /api/v1/batches/{id}/resume", s.resumeBatch)
	mux.HandleFunc("POST /api/v1/batches/{id}/cancel", s.cancelBatch)
	mux.HandleFunc("POST /api/v1/batches/{id}/copy", s.copyBatch)
	mux.HandleFunc("PATCH /api/v1/batches/{id}", s.patchBatch)
	mux.HandleFunc("POST /api/v1/batches/{id}/approve", s.approveBatch)
	mux.HandleFunc("GET /api/v1/batches/{id}/report.csv", s.batchReportCSV)
	mux.HandleFunc("GET /api/v1/batches/{id}/clicks", s.batchClicks)
	mux.HandleFunc("GET /api/v1/batches/{id}/audit", s.batchAudit)
	mux.HandleFunc("GET /api/v1/batch-presets", s.listBatchPresets)
	mux.HandleFunc("POST /api/v1/batch-presets", s.saveBatchPreset)
	mux.HandleFunc("DELETE /api/v1/batch-presets", s.deleteBatchPreset)
	mux.HandleFunc("GET /api/v1/optouts", s.listOptouts)
	mux.HandleFunc("POST /api/v1/optouts", s.addOptout)
	mux.HandleFunc("DELETE /api/v1/optouts", s.deleteOptout)
	mux.HandleFunc("GET /api/v1/instances/{id}/webhook", s.getWebhook)
	mux.HandleFunc("PUT /api/v1/instances/{id}/webhook", s.setWebhook)
	mux.HandleFunc("DELETE /api/v1/instances/{id}/webhook", s.deleteWebhook)
	mux.HandleFunc("POST /api/v1/instances/{id}/webhook/test", s.testWebhook)
	mux.HandleFunc("GET /api/v1/instances/{id}/webhook/deliveries", s.customerWebhookDeliveries)
	mux.HandleFunc("POST /api/v1/instances/{id}/webhook/deliveries/{delivery_id}/replay", s.replayCustomerWebhookDelivery)
	mux.HandleFunc("POST /api/v1/instances/{id}/checkpoint/export", s.exportCheckpoint)
	mux.HandleFunc("POST /api/v1/instances/{id}/checkpoint/import", s.importCheckpoint)
	mux.HandleFunc("POST /api/v1/api-keys", s.createAPIKey)
	mux.HandleFunc("GET /api/v1/api-keys", s.listAPIKeys)
	mux.HandleFunc("DELETE /api/v1/api-keys/{id}", s.revokeAPIKey)
	mux.HandleFunc("GET /api/v1/billing/me", s.billingMe)
	mux.HandleFunc("GET /api/v1/announcement", s.customerAnnouncement)
	mux.HandleFunc("GET /api/v1/admin/overview", s.adminOverview)
	mux.HandleFunc("GET /api/v1/admin/customers", s.adminListCustomers)
	mux.HandleFunc("GET /api/v1/admin/customers/export.csv", s.adminExportCustomersCSV)
	mux.HandleFunc("POST /api/v1/admin/customers", s.adminCreateCustomer)
	mux.HandleFunc("PATCH /api/v1/admin/customers/{id}", s.adminUpdateCustomer)
	mux.HandleFunc("POST /api/v1/admin/customers/{id}/suspend", s.adminSuspendCustomer)
	mux.HandleFunc("POST /api/v1/admin/customers/{id}/activate", s.adminActivateCustomer)
	mux.HandleFunc("DELETE /api/v1/admin/customers/{id}", s.adminDeleteCustomer)
	mux.HandleFunc("POST /api/v1/admin/customers/{id}/reset-password", s.adminResetPassword)
	mux.HandleFunc("POST /api/v1/admin/customers/{id}/view-as", s.adminViewAs)
	mux.HandleFunc("GET /api/v1/admin/customers/{id}/api-keys", s.adminListCustomerAPIKeys)
	mux.HandleFunc("DELETE /api/v1/admin/customers/{id}/api-keys/{keyId}", s.adminRevokeCustomerAPIKey)
	mux.HandleFunc("POST /api/v1/admin/customers/{id}/api-keys/revoke-all", s.adminRevokeAllCustomerAPIKeys)
	mux.HandleFunc("GET /api/v1/admin/customers/{id}/sessions", s.adminListCustomerSessions)
	mux.HandleFunc("DELETE /api/v1/admin/customers/{id}/sessions/{sessionId}", s.adminRevokeCustomerSession)
	mux.HandleFunc("POST /api/v1/admin/customers/{id}/sessions/revoke-all", s.adminRevokeAllCustomerSessions)
	mux.HandleFunc("PATCH /api/v1/admin/customers/{id}/rate-limit", s.adminRateLimit)
	mux.HandleFunc("PATCH /api/v1/admin/customers/{id}/instance-limit", s.adminInstanceLimit)
	mux.HandleFunc("GET /api/v1/admin/instances", s.adminListInstances)
	mux.HandleFunc("POST /api/v1/admin/instances/{id}/disconnect", s.adminDisconnectInstance)
	mux.HandleFunc("POST /api/v1/admin/instances/{id}/logout", s.adminLogoutInstance)
	mux.HandleFunc("POST /api/v1/admin/instances/{id}/restart", s.adminRestartInstance)
	mux.HandleFunc("DELETE /api/v1/admin/instances/{id}", s.adminDeleteInstance)
	mux.HandleFunc("GET /api/v1/admin/messages", s.adminListMessages)
	mux.HandleFunc("GET /api/v1/admin/queue", s.adminQueueStatus)
	mux.HandleFunc("POST /api/v1/admin/queue", s.adminQueueUpdate)
	mux.HandleFunc("GET /api/v1/admin/webhook-deliveries", s.adminWebhookDeliveries)
	mux.HandleFunc("GET /api/v1/admin/announcement", s.adminGetAnnouncement)
	mux.HandleFunc("PUT /api/v1/admin/announcement", s.adminSetAnnouncement)
	mux.HandleFunc("DELETE /api/v1/admin/announcement", s.adminDeleteAnnouncement)
	mux.HandleFunc("GET /api/v1/admin/settings", s.adminGetSettings)
	mux.HandleFunc("PUT /api/v1/admin/settings", s.adminSetSettings)
	mux.HandleFunc("GET /api/v1/admin/plan-prices", s.adminGetPlanPrices)
	mux.HandleFunc("PUT /api/v1/admin/plan-prices", s.adminSetPlanPrices)
	mux.HandleFunc("GET /api/v1/admin/audit-log", s.adminAuditLog)
	mux.HandleFunc("GET /api/v1/admin/backup", s.adminBackup)
	// Anjaan raasta / galat method par bhi JSON jawab milega —
	// Go mux ka plain-text 404/405 customer ko kabhi nahi dikhega.
	// Pehchana raasta auth ke peeche hai; anjaan raaste par auth
	// maangna bekaar hai, seedha 404/405 JSON jata hai.
	authed := s.auth(mux)
	outer.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		if knownRoute(r.Method, r.URL.Path) {
			authed.ServeHTTP(w, r)
			return
		}
		if knownPath(r.URL.Path) {
			w.Header().Set("Allow", strings.Join(allowedMethods(r.URL.Path), ", "))
			writeError(w, http.StatusMethodNotAllowed, "is raaste par ye method nahi chalta")
			return
		}
		writeError(w, http.StatusNotFound, "raasta nahi mila")
	})
	outer.HandleFunc("/api/", notFound)
	outer.HandleFunc("/api", notFound)
	return ErrorLanguage(outer)
}

// --- Raaston ki suchi (catch-all ke liye) ---
//
// Handler me bandhe mux raaston ka aaina hai — naya raasta jodo to
// yahan bhi jodo, warna wo anjaan raasta maankar 404 dega.
var routeTable = []struct {
	method string
	path   *regexp.Regexp
}{
	{"POST", regexp.MustCompile(`^/api/v1/instances$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/link$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/logout$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/instances/[^/]+$`)},
	{"PATCH", regexp.MustCompile(`^/api/v1/instances/[^/]+$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/profile-photo$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/profile-photo$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/instances/[^/]+/profile-photo$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/disconnect$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/restart$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/chats$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/chats/messages$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/chats/read$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/chats/media/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/messages/text$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/messages/media$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/messages/group$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/status$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/check-number$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/check-number$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/groups$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/groups$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/groups/[^/]+/members$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/groups/[^/]+/participants$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/groups/[^/]+/invite-link$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/groups/[^/]+/invite-link/reset$`)},
	{"GET", regexp.MustCompile(`^/api/v1/messages$`)},
	{"GET", regexp.MustCompile(`^/api/v1/messages/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/messages/[^/]+/cancel$`)},
	{"POST", regexp.MustCompile(`^/api/v1/messages/[^/]+/retry$`)},
	{"GET", regexp.MustCompile(`^/api/v1/usage$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches$`)},
	{"GET", regexp.MustCompile(`^/api/v1/batches$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/estimate$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/test$`)},
	{"GET", regexp.MustCompile(`^/api/v1/batches/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/[^/]+/pause$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/[^/]+/resume$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/[^/]+/cancel$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/[^/]+/copy$`)},
	{"PATCH", regexp.MustCompile(`^/api/v1/batches/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batches/[^/]+/approve$`)},
	{"GET", regexp.MustCompile(`^/api/v1/batches/[^/]+/report\.csv$`)},
	{"GET", regexp.MustCompile(`^/api/v1/batches/[^/]+/clicks$`)},
	{"GET", regexp.MustCompile(`^/api/v1/batches/[^/]+/audit$`)},
	{"GET", regexp.MustCompile(`^/api/v1/batch-presets$`)},
	{"POST", regexp.MustCompile(`^/api/v1/batch-presets$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/batch-presets$`)},
	{"GET", regexp.MustCompile(`^/api/v1/optouts$`)},
	{"POST", regexp.MustCompile(`^/api/v1/optouts$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/optouts$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/webhook$`)},
	{"PUT", regexp.MustCompile(`^/api/v1/instances/[^/]+/webhook$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/instances/[^/]+/webhook$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/webhook/test$`)},
	{"GET", regexp.MustCompile(`^/api/v1/instances/[^/]+/webhook/deliveries$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/webhook/deliveries/[^/]+/replay$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/checkpoint/export$`)},
	{"POST", regexp.MustCompile(`^/api/v1/instances/[^/]+/checkpoint/import$`)},
	{"POST", regexp.MustCompile(`^/api/v1/api-keys$`)},
	{"GET", regexp.MustCompile(`^/api/v1/api-keys$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/api-keys/[^/]+$`)},
	{"GET", regexp.MustCompile(`^/api/v1/billing/me$`)},
	{"GET", regexp.MustCompile(`^/api/v1/announcement$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/overview$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/customers$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/customers/export\.csv$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers$`)},
	{"PATCH", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/suspend$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/activate$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/reset-password$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/view-as$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/api-keys$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/api-keys/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/api-keys/revoke-all$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/sessions$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/sessions/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/sessions/revoke-all$`)},
	{"PATCH", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/rate-limit$`)},
	{"PATCH", regexp.MustCompile(`^/api/v1/admin/customers/[^/]+/instance-limit$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/instances$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/instances/[^/]+/disconnect$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/instances/[^/]+/logout$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/instances/[^/]+/restart$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/admin/instances/[^/]+$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/messages$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/queue$`)},
	{"POST", regexp.MustCompile(`^/api/v1/admin/queue$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/webhook-deliveries$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/announcement$`)},
	{"PUT", regexp.MustCompile(`^/api/v1/admin/announcement$`)},
	{"DELETE", regexp.MustCompile(`^/api/v1/admin/announcement$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/settings$`)},
	{"PUT", regexp.MustCompile(`^/api/v1/admin/settings$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/plan-prices$`)},
	{"PUT", regexp.MustCompile(`^/api/v1/admin/plan-prices$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/audit-log$`)},
	{"GET", regexp.MustCompile(`^/api/v1/admin/backup$`)},
}

// knownRoute batata hai method+path koi asal raasta hai ya nahi.
func knownRoute(method, path string) bool {
	for _, rt := range routeTable {
		if rt.method == method && rt.path.MatchString(path) {
			return true
		}
	}
	return false
}

// knownPath batata hai path kisi raaste ka hai (method jo bhi ho).
func knownPath(path string) bool {
	return len(allowedMethods(path)) > 0
}

// allowedMethods us path par chalne wale method deta hai.
func allowedMethods(path string) []string {
	var out []string
	for _, rt := range routeTable {
		if rt.path.MatchString(path) {
			out = append(out, rt.method)
		}
	}
	return out
}

// --- Galti ke status ---
//
// Pehle se linked hona session.ErrAlreadyLinked sentinel se
// pehchana jata hai; baaki jagah sandesh ke pakke hisso se pehchan
// hoti hai: pehle se linked /
// connected-na-hona 409 hai (customer ki sthiti ka takraav), grahak
// ke diye pate/number ki galti 400, baaki asal engine fail 502.
// Andar ki poori detail sirf log me jaati hai (caller log karta hai),
// jawab me kabhi nahi.
func engineError(w http.ResponseWriter, err error, fallback string) {
	msg := err.Error()
	switch {
	case errors.Is(err, session.ErrAlreadyLinked),
		strings.Contains(msg, "pehle se link hai"):
		writeError(w, http.StatusConflict, "instance pehle se link hai — dobara link karna ho to pehle logout karein")
	case strings.Contains(msg, "taiyaar nahi hai"),
		strings.Contains(msg, "connected nahi hai"),
		strings.Contains(msg, "logged-in nahi hai"),
		strings.Contains(msg, "ka client nahi hai"),
		strings.Contains(msg, "ka client nahi mila"),
		strings.Contains(msg, "link nahi hai"):
		writeError(w, http.StatusConflict, "instance connected nahi hai — pehle link/connect karein")
	case strings.Contains(msg, "pairing code fail"):
		// WhatsApp ne pairing code dene se mana kiya — number galat
		// ho sakta hai ya us samay code-link band ho. QR wala raasta
		// hamesha khula hai, wahi agla kadam batao.
		writeErrorCode(w, http.StatusBadGateway, "pairing_code_failed",
			"pairing code nahi ban paya — number desh-code ke saath sahi hai jaanch lein, ya number khali chhodkar QR code se link karein")
	case strings.Contains(msg, "link ke liye connect fail"),
		strings.Contains(msg, "QR code nahi aaya"),
		strings.Contains(msg, "QR channel"),
		strings.Contains(msg, "link fail"):
		writeErrorCode(w, http.StatusBadGateway, "link_connect_failed",
			"WhatsApp se jud nahi paya — kuch der baad dobara koshish karein, ya number khali chhodkar QR code se link karein")
	case strings.Contains(msg, "link pehle se chal raha hai"):
		writeErrorCode(w, http.StatusConflict, "link_in_progress",
			"is instance par link pehle se chal raha hai — QR/code ka samay khatm hone dein ya logout karke dobara link karein")
	case strings.Contains(msg, "group ka pata nahi hai"),
		strings.Contains(msg, "pata \""),
		strings.Contains(msg, "number \""),
		strings.Contains(msg, "action \""),
		strings.Contains(msg, "paane wala khali hai"),
		strings.Contains(msg, "paane wale ka number khali hai"):
		writeError(w, http.StatusBadRequest, "diya gaya pata/number sahi nahi hai")
	default:
		writeError(w, http.StatusBadGateway, fallback)
	}
}

// requireConnected seedhe engine kaam (group/check/invite) se pehle
// sthiti jaanchta hai — connected na ho to 409, engine ko chhue bina.
func requireConnected(w http.ResponseWriter, inst *store.Instance) bool {
	if inst.State != session.StateConnected {
		writeError(w, http.StatusConflict,
			"instance connected nahi hai (sthiti: "+inst.State+") — pehle link/connect karein")
		return false
	}
	return true
}

// scopedForbidden instance-scoped key ko malik wale kaam se rokta hai.
// Scoped key sirf apne instance ke message raaston ke liye hai.
func scopedForbidden(w http.ResponseWriter, r *http.Request, kaam string) bool {
	if authFrom(r.Context()).instanceID != "" {
		writeError(w, http.StatusForbidden,
			"instance-scoped key se "+kaam+" nahi ho sakta — customer key use karein")
		return true
	}
	return false
}

// --- Grahak ke diye mulya ki jaanch (enqueue se pehle) ---

// validPhone number jaanchta hai: aage '+' chalega, baaki sirf ank,
// lambai 7–15 (desh-code samet, E.164 ki seema).
func validPhone(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "+")
	if len(s) < 7 || len(s) > 15 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// validGroupID group JID jaanchta hai: <ank>@g.us.
func validGroupID(s string) bool {
	user, ok := strings.CutSuffix(strings.TrimSpace(s), "@g.us")
	if !ok || user == "" {
		return false
	}
	for _, c := range user {
		if (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// validPublicURL media/webhook URL jaanchta hai: http/https, host
// maujood, aur host private/loopback/link-local pata ya localhost
// jaisa andar ka naam na ho. Naam wale host ka DNS download ke samay
// session parat phir jaanchti hai (SSRF suraksha wahan poori hai).
func validPublicURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !(ip.IsLoopback() || ip.IsPrivate() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
			ip.IsUnspecified() || ip.IsMulticast())
	}
	return true
}

// --- Auth ---

type authInfo struct {
	customerID string
	// instanceID khali na ho to key sirf usi instance ke liye hai.
	instanceID string
	admin      bool
	// readOnly admin ke view-as session par true hai — sirf GET
	// chalega, koi badlav nahi, aur admin raaste bilkul nahi.
	readOnly bool
	// actor audit log ke liye admin pehchan hai (email ya
	// "admin-key"); secret kabhi nahi.
	actor string
}

type ctxKey struct{}

func authFrom(ctx context.Context) authInfo {
	a, _ := ctx.Value(ctxKey{}).(authInfo)
	return a
}

func (s *server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := bearerToken(r)

		var info authInfo
		switch {
		case strings.HasPrefix(key, sessionTokenPref) || (key == "" && sessionTokenFrom(r) != ""):
			// Login session (dashboard) — Bearer token ya cookie.
			token := key
			if token == "" {
				token = sessionTokenFrom(r)
			}
			sess, err := s.deps.DB.LookupAuthSession(r.Context(), hashSessionToken(token))
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				// DB ki gadbad ko "session khatm" mat kaho — 500 hai.
				log.Printf("api: session jaanch fail: %v", err)
				writeError(w, http.StatusInternalServerError, "pehchan ki jaanch nahi ho payi")
				return
			}
			if err != nil || sess == nil {
				writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
				return
			}
			if sess.Kind == "admin" {
				// Admin ka workspace default customer hai, jaise
				// purani admin key par tha; admin kaam alag se
				// requireAdmin jaanchta hai.
				actor := sess.AdminEmail
				if actor == "" {
					actor = "admin"
				}
				info = authInfo{customerID: s.deps.DefaultCustomerID, admin: true, actor: actor}
			} else {
				info = authInfo{customerID: sess.CustomerID, readOnly: sess.ReadOnly}
			}
		case key == "":
			writeError(w, http.StatusUnauthorized, "login ya Authorization: Bearer <api-key> zaroori hai")
			return
		case s.deps.AdminKey != "" &&
			subtle.ConstantTimeCompare([]byte(key), []byte(s.deps.AdminKey)) == 1:
			if s.deps.DefaultCustomerID == "" {
				writeError(w, http.StatusInternalServerError, "default customer set nahi hai")
				return
			}
			// Admin key sirf gupt raaste se chalegi: request me
			// gupt shabd ka header na ho (ya galat ho) to admin
			// key kisi bhi raaste par nahi chalti — aam raaste
			// par use default customer ki key bhi nahi maana
			// jata, seedha 401. Gupt page se aayi request me
			// header hota hai, isliye wahan key pehle ki tarah
			// chalti rehti hai. (Admin session token par ye
			// shart nahi hai — wo pehle hi gupt raaste se login
			// karke aaya hai.)
			if !s.adminPathMatches(r.Header.Get(adminPathHeader)) {
				writeError(w, http.StatusUnauthorized, "key sahi nahi hai")
				return
			}
			info = authInfo{customerID: s.deps.DefaultCustomerID, admin: true, actor: "admin-key"}
		default:
			rec, err := s.deps.DB.LookupAPIKey(r.Context(), key)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				log.Printf("api: api key jaanch fail: %v", err)
				writeError(w, http.StatusInternalServerError, "pehchan ki jaanch nahi ho payi")
				return
			}
			if err != nil || rec == nil {
				writeError(w, http.StatusUnauthorized, "api key sahi nahi hai")
				return
			}
			info = authInfo{customerID: rec.CustomerID}
			if rec.InstanceID != nil {
				info.instanceID = *rec.InstanceID
			}
			// Key ka aakhri istemal darj karo (DB me 5 minute
			// ki throttle hai). Fail ho jaye to bhi request
			// nahi rukegi — ye sirf jaankari hai.
			s.touchAPIKeyLastUsed(r, rec.ID)
		}

		// Maintenance mode: customer ke saare raaste band
		// (session ho ya API key), admin chalta rahega taaki
		// wo kaam karke maintenance band kar sake. View-as
		// session bhi customer roop hai, wo bhi rukega.
		if !info.admin && s.maintenanceBlocked(w, r) {
			return
		}

		// View-as (sirf dekhne wala) session: GET ke alawa koi
		// badlav nahi chalega. Admin raaste is par waise bhi
		// band hain (admin=false, requireAdmin 403 dega).
		if info.readOnly && r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusForbidden, "ye sirf dekhne wala session hai — badlav nahi ho sakta")
			return
		}

		rlKey := info.customerID
		if rlKey == "" {
			rlKey = "admin"
		}
		// Customer ki apni rate limit (admin ne lagayi ho to
		// wahi, warna default 120/min). Admin par default hi
		// lagta hai, taaki kam limit wala default customer
		// admin ko hi na rok de.
		limit := 120
		if !info.admin && info.customerID != "" && s.deps.DB != nil {
			customer, err := s.deps.DB.GetCustomer(r.Context(), info.customerID)
			if err == nil && customer != nil {
				if customer.RequestsPerMinute != nil &&
					*customer.RequestsPerMinute > 0 {
					limit = *customer.RequestsPerMinute
				}
				// Suspended/cancelled customer service wale kaam
				// nahi kar sakta (link, checkpoint, nayi API key,
				// webhook, group, number jaanch, message) — sirf
				// padhna aur saaf-safai (delete/revoke/logout)
				// chalegi, taaki wo apna data dekh aur hata sake.
				if isServiceOperation(r.Method, r.URL.Path) {
					status := subscriptionOf(customer).EffectiveStatus(time.Now())
					if ok, reason := billing.CanUseService(status); !ok {
						writeError(w, http.StatusForbidden, reason)
						return
					}
				}
			} else if isServiceOperation(r.Method, r.URL.Path) {
				// Subscription ki jaanch hi na ho paye to service
				// kaam aage mat badhao (fail-closed).
				log.Printf("api: subscription jaanch ke liye customer padhna fail: %v", err)
				writeError(w, http.StatusInternalServerError, "subscription ki jaanch nahi ho payi")
				return
			}
		}
		if !s.customerRL.allowWindow(rlKey, limit, time.Minute) {
			writeError(w, http.StatusTooManyRequests, "rate limit poori ho gayi hai, thodi der baad koshish karein")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, info)))
	})
}

// isServiceOperation batata hai ki raasta WhatsApp/service wala
// kaam hai jo suspended/cancelled par rukna chahiye. Padhne wale
// GET aur saaf-safai (instance/webhook delete, key revoke,
// instance logout) isme nahi aate.
func isServiceOperation(method, path string) bool {
	if path == "/api/v1/instances" && method == http.MethodPost {
		return true
	}
	if path == "/api/v1/api-keys" && method == http.MethodPost {
		return true
	}
	// Message retry dobara bhejta hai — service kaam hai.
	// Cancel sirf kataar saaf karta hai, wo band nahi hota.
	if method == http.MethodPost && strings.HasPrefix(path, "/api/v1/messages/") &&
		strings.HasSuffix(path, "/retry") {
		return true
	}
	// Batch banana / test message / resume bhejna hai — service
	// kaam hai. Estimate sirf hisaab hai, pause/cancel saaf-safai
	// hai, opt-out suchi bandish hai — ye suspended par bhi
	// chalenge.
	if method == http.MethodPost &&
		(path == "/api/v1/batches" || path == "/api/v1/batches/test" ||
			(strings.HasPrefix(path, "/api/v1/batches/") &&
				(strings.HasSuffix(path, "/resume") ||
					strings.HasSuffix(path, "/copy") ||
					strings.HasSuffix(path, "/approve")))) {
		return true
	}
	if method == http.MethodPatch && strings.HasPrefix(path, "/api/v1/batches/") {
		return true
	}
	if !strings.HasPrefix(path, "/api/v1/instances/") {
		return false
	}
	rest := path[len("/api/v1/instances/"):]
	slash := strings.Index(rest, "/")
	if slash < 0 {
		return false
	}
	tail := rest[slash:] // "/link", "/messages/text", ...
	switch {
	case tail == "/link" && method == http.MethodPost:
		return true
	case tail == "/restart" && method == http.MethodPost:
		return true
	case strings.HasPrefix(tail, "/messages/") && method == http.MethodPost:
		return true
	case tail == "/status" && method == http.MethodPost:
		return true
	case tail == "/check-number":
		return true
	case tail == "/groups" && method == http.MethodPost:
		return true
	case strings.HasSuffix(tail, "/participants") && method == http.MethodPost:
		return true
	case strings.Contains(tail, "/invite-link"):
		return true
	case tail == "/webhook" && method == http.MethodPut:
		return true
	case tail == "/webhook/test" && method == http.MethodPost:
		return true
	case strings.HasPrefix(tail, "/webhook/deliveries/") &&
		strings.HasSuffix(tail, "/replay") && method == http.MethodPost:
		return true
	case strings.HasPrefix(tail, "/checkpoint/") && method == http.MethodPost:
		return true
	case tail == "/chats/read" && method == http.MethodPost:
		return true
	}
	return false
}

// adminPathHeader gupt admin raaste ka saboot hai — admin page
// (jo sirf gupt URL par khulta hai) har admin request me ye
// bhejta hai. Asli suraksha admin key/session hi hai; ye header
// sirf ye tay karta hai ki admin key aam page se na chale.
const adminPathHeader = "X-Wapix-Admin-Path"

// adminPathMatches diya gaya shabd gupt raaste se milta hai ya nahi.
func (s *server) adminPathMatches(seg string) bool {
	if s.deps.AdminPath == "" || seg == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(seg), []byte(s.deps.AdminPath)) == 1
}

// notFound band raaston ke liye hai — jaise raasta hai hi nahi.
func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "raasta nahi mila")
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// ownedInstance instance laata hai aur malik jaanchta hai. Na mile ya
// doosre ka ho — dono me 404, taaki doosre ke instance ka pata na chale.
func (s *server) ownedInstance(w http.ResponseWriter, r *http.Request) (*store.Instance, bool) {
	auth := authFrom(r.Context())
	id := r.PathValue("id")
	if auth.instanceID != "" && auth.instanceID != id {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return nil, false
	}
	inst, err := s.deps.DB.GetInstance(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: instance padhna fail (%s): %v", id, err)
		writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
		return nil, false
	}
	if err != nil || inst == nil || inst.CustomerID != auth.customerID {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return nil, false
	}
	return inst, true
}

// --- Instance endpoints ---

func (s *server) createInstance(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	if auth.instanceID != "" {
		writeError(w, http.StatusForbidden, "instance-scoped key se naya instance nahi ban sakta")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "Instance"
	}
	inst, err := s.deps.Manager.CreateInstance(r.Context(), auth.customerID, name)
	if errors.Is(err, session.ErrInstanceLimit) || errors.Is(err, session.ErrSubscription) {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err != nil {
		log.Printf("api: instance banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance nahi ban paya")
		return
	}
	// Naya instance hai — kataav ka koi record ho hi nahi sakta.
	writeJSON(w, http.StatusCreated, instanceJSON(inst))
}

func (s *server) listInstances(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	instances, err := s.deps.DB.ListInstances(r.Context(), auth.customerID)
	if err != nil {
		log.Printf("api: instance suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "instance suchi nahi mil payi")
		return
	}
	visible := make([]store.Instance, 0, len(instances))
	for i := range instances {
		if auth.instanceID != "" && instances[i].ID != auth.instanceID {
			continue
		}
		visible = append(visible, instances[i])
	}
	last := s.lastDisconnects(r.Context(), instanceIDs(visible))
	out := make([]map[string]any, 0, len(visible))
	for i := range visible {
		out = append(out, instanceJSON(&visible[i], lastDisconnectOf(last, visible[i].ID)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": out})
}

func (s *server) getInstance(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	last := s.lastDisconnects(r.Context(), []string{inst.ID})
	writeJSON(w, http.StatusOK, instanceJSON(inst, lastDisconnectOf(last, inst.ID)))
}

func (s *server) linkInstance(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "instance link karna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	var body struct {
		Phone string `json:"phone"`
	}
	// Body khali bhi ho sakti hai (QR link) — tab phone khali rahega.
	if r.ContentLength > 0 && !decodeJSON(w, r, &body) {
		return
	}
	phone := strings.TrimSpace(body.Phone)
	if phone != "" && !validPhone(phone) {
		writeError(w, http.StatusBadRequest, "phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
		return
	}
	if inst.State == session.StateConnected {
		writeError(w, http.StatusConflict, "instance pehle se link hai — dobara link karna ho to pehle logout karein")
		return
	}
	res, err := s.deps.Manager.StartLink(r.Context(), inst.ID, phone)
	if err != nil {
		log.Printf("api: link shuru fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "link shuru nahi ho paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id":  inst.ID,
		"qr":           res.QR,
		"pairing_code": res.PairingCode,
		"state":        session.StateLinkPending,
	})
}

func (s *server) logoutInstance(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "logout") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if err := s.deps.Manager.Logout(r.Context(), inst.ID); err != nil {
		log.Printf("api: logout fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "logout nahi ho paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": inst.ID,
		"state":       session.StateLoggedOut,
	})
}

func (s *server) deleteInstance(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "instance band karna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if err := s.deps.Manager.Delete(r.Context(), inst.ID); err != nil {
		log.Printf("api: instance band karna fail (%s): %v", inst.ID, err)
		engineError(w, err, "instance band nahi ho paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": inst.ID,
		"state":       session.StateClosed,
	})
}

// --- Message endpoints ---

// idempotencyKey Idempotency-Key header padhta aur jaanchta hai.
// Header na ho to (nil, true) — purana vyavhaar, har baar naya
// message. Header ho to 1–128 akshar, sirf printable ASCII bina
// space ke (0x21–0x7E); ek se zyada header aana bhi galat hai —
// kaunsi key maanein, ye anumaan nahi lagega. Galat ho to 400
// (code invalid_idempotency_key) likhkar (nil, false) lautata hai.
// Jaanch handler ke shuru me hoti hai (auth ke baad, DB aur
// upload file chhune se pehle), taaki galat key par na instance
// padha jaye na file disk par bache.
func idempotencyKey(w http.ResponseWriter, r *http.Request) (*string, bool) {
	vals := r.Header.Values("Idempotency-Key")
	if len(vals) == 0 {
		return nil, true
	}
	key := vals[0]
	valid := len(vals) == 1 && len(key) >= 1 && len(key) <= 128
	if valid {
		for i := 0; i < len(key); i++ {
			if key[i] < 0x21 || key[i] > 0x7e {
				valid = false
				break
			}
		}
	}
	if !valid {
		writeErrorCode(w, http.StatusBadRequest, "invalid_idempotency_key",
			"Idempotency-Key 1–128 akshar ka hona chahiye, sirf printable ASCII bina space ke")
		return nil, false
	}
	return &key, true
}

// messageRateRefund replay par message rate-limit ka token wapas
// karta hai — replay naya message nahi hai, uski ginati dobara
// nahi lagni chahiye. Token pehle kata tha (ek saath aayi kai
// request seema paar na kar jayein, isliye pehle kaatna hi sahi
// hai), replay pakka hote hi wapas mil jata hai.
func (s *server) messageRateRefund(inst *store.Instance) {
	if s.messageRL != nil {
		s.messageRL.refund(inst.ID)
	}
}

// idempotentReplay Idempotency-Key ka purana message dhoondhta
// hai. Teeno send handler ise ownedInstance ke turant baad
// bulate hain — auth aur instance-scoped key ki jaanch ho chuki
// hoti hai (doosre customer ka message kabhi nahi dikhega), par
// body/upload padhna, checkCanSend (suspended par 403) aur
// message rate-limit abhi baaki hote hain. Replay naya message
// nahi hai: suspended customer ko bhi purana 202 hi milna
// chahiye, rate-limit ka token nahi katna chahiye, aur media
// upload disk par dobara nahi utarna chahiye.
//
// Lautata hai (purana message, true) replay mile to — caller
// wahi 202 aakar Idempotent-Replay header ke saath dega;
// (nil, true) replay na mile to — naya send aam raaste se jaye
// (EnqueueIdempotent ka ON CONFLICT raasta ek-saath aayi
// requeston ki race ab bhi sambhalta hai); (nil, false) DB
// galti par, 500 jawab likha ja chuka hai.
func (s *server) idempotentReplay(w http.ResponseWriter, r *http.Request, inst *store.Instance, idemKey *string) (*store.Message, bool) {
	if idemKey == nil {
		return nil, true
	}
	msg, err := s.deps.DB.GetMessageByIdempotencyKey(r.Context(), inst.ID, *idemKey)
	if err != nil {
		log.Printf("api: idempotency replay jaanch fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "message queue me nahi ja paya")
		return nil, false
	}
	return msg, true
}

func (s *server) sendText(w http.ResponseWriter, r *http.Request) {
	idemKey, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	// Replay pehle: purana message mile to checkCanSend aur
	// rate-limit chhue bina wahi 202 (suspended customer par
	// bhi) — naya kuch kataar me gaya hi nahi.
	if old, ok := s.idempotentReplay(w, r, inst, idemKey); !ok {
		return
	} else if old != nil {
		w.Header().Set("Idempotent-Replay", "true")
		writeJSON(w, http.StatusAccepted, map[string]any{
			"message_id":  old.ID,
			"instance_id": inst.ID,
			"status":      "queued",
		})
		return
	}
	var body struct {
		To   string `json:"to"`
		Text string `json:"text"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	to := strings.TrimSpace(body.To)
	if to == "" || strings.TrimSpace(body.Text) == "" {
		writeError(w, http.StatusBadRequest, "to aur text dono zaroori hain")
		return
	}
	if !validPhone(to) {
		writeError(w, http.StatusBadRequest, "to me number desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
		return
	}
	if !s.checkCanSend(w, r, inst) {
		return
	}
	if !s.messageRateAllow(r, inst, idemKey != nil) {
		writeError(w, http.StatusTooManyRequests, "is instance se message ki raftaar seema poori ho gayi hai")
		return
	}
	// Message hamesha queue se jayega, engine ko seedha kabhi nahi.
	// FromJID chat mirror ke liye hai (bhejne wala instance).
	// Idempotency-Key ho to wahi key dobara aane par purana
	// message hi lautega (replay) — naya row nahi banega, jawab
	// bilkul pehle jaisa rahega, sirf Idempotent-Replay header
	// jud jayega. Key na ho to purana vyavhaar bilkul waisa hi.
	out := &store.Message{
		InstanceID:     inst.ID,
		ToPhone:        to,
		Text:           body.Text,
		Kind:           "text",
		FromJID:        ownChatJID(inst),
		IdempotencyKey: idemKey,
	}
	var msg *store.Message
	var replay bool
	var err error
	if idemKey != nil {
		msg, replay, err = s.deps.DB.EnqueueIdempotent(r.Context(), out)
	} else {
		msg, err = s.deps.DB.Enqueue(r.Context(), out)
	}
	if err != nil {
		if idemKey != nil {
			// Message bana hi nahi — keyed send ka token
			// (debt samet) wapas, warna server ki galti
			// customer ki seema kha jayegi.
			s.messageRateRefund(inst)
		}
		log.Printf("api: message queue me dalna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "message queue me nahi ja paya")
		return
	}
	if replay {
		// Naya kuch kataar me gaya hi nahi — rate-limit ki
		// ginati wapas, aur worker ko jagana bhi bekaar hai.
		s.messageRateRefund(inst)
		w.Header().Set("Idempotent-Replay", "true")
	} else if s.deps.Queue != nil {
		s.deps.Queue.Wake()
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"message_id":  msg.ID,
		"instance_id": inst.ID,
		"status":      "queued",
	})
}

func (s *server) getMessage(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	msg, err := s.deps.DB.GetMessage(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: message padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message nahi mil paya")
		return
	}
	if err != nil || msg == nil {
		writeError(w, http.StatusNotFound, "message nahi mila")
		return
	}
	// Malik jaanch message ke instance se hoti hai.
	if auth.instanceID != "" && auth.instanceID != msg.InstanceID {
		writeError(w, http.StatusNotFound, "message nahi mila")
		return
	}
	inst, err := s.deps.DB.GetInstance(r.Context(), msg.InstanceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: message ke instance padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message nahi mil paya")
		return
	}
	if err != nil || inst == nil || inst.CustomerID != auth.customerID {
		writeError(w, http.StatusNotFound, "message nahi mila")
		return
	}
	out := map[string]any{
		"id":            msg.ID,
		"instance_id":   msg.InstanceID,
		"to":            msg.ToPhone,
		"text":          msg.Text,
		"kind":          msg.Kind,
		"media_type":    msg.MediaType,
		"file_name":     msg.FileName,
		"status":        msg.Status,
		"wa_message_id": msg.WAMessageID,
		"created_at":    msg.CreatedAt,
		"sent_at":       msg.SentAt,
	}
	// error sirf fail hue message par aayega — safal jawab me
	// khaali error field grahak ko uljhaata hai.
	if msg.FailReason != "" {
		out["error"] = msg.FailReason
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Webhook endpoints ---

// getWebhook instance ka maujooda webhook dikhata hai — URL aur
// secret hai ya nahi; secret khud kabhi jawab me nahi jaata.
func (s *server) getWebhook(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	wh, err := s.deps.DB.GetWebhook(r.Context(), inst.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{
			"instance_id": inst.ID, "url": "", "has_secret": false, "status": "not-set",
		})
		return
	}
	if err != nil {
		log.Printf("api: webhook padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook nahi mil paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": inst.ID, "url": wh.URL,
		"has_secret": wh.Secret != "", "status": "set",
	})
}

func (s *server) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "webhook hatana") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if err := s.deps.DB.DeleteWebhook(r.Context(), inst.ID); err != nil {
		log.Printf("api: webhook hatana fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook nahi hat paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": inst.ID, "url": "", "has_secret": false, "status": "not-set",
	})
}

func (s *server) setWebhook(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "webhook badalna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	// Secret pointer hai taaki "field bheja hi nahi" aur "khaali
	// bheja" alag pehchane jayein: na bhejna = purana secret waisa
	// hi rakho; khaali ("") bhejna = secret hatao (dashboard ki
	// chetaavni ke baad wala raasta yahi hai).
	var body struct {
		URL    string  `json:"url"`
		Secret *string `json:"secret"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if !validPublicURL(body.URL) {
		writeError(w, http.StatusBadRequest, "webhook url sahi http/https public pata hona chahiye")
		return
	}
	u, _ := url.Parse(strings.TrimSpace(body.URL))
	secret := ""
	if body.Secret != nil {
		secret = *body.Secret
	} else if wh, err := s.deps.DB.GetWebhook(r.Context(), inst.ID); err == nil {
		secret = wh.Secret
	} else if !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: webhook purana secret padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook set nahi ho paya")
		return
	}
	if err := s.deps.DB.SetWebhook(r.Context(), inst.ID, u.String(), secret); err != nil {
		log.Printf("api: webhook set fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook set nahi ho paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": inst.ID,
		"url":         u.String(),
		"has_secret":  secret != "",
		"status":      "set",
	})
}

func (s *server) testWebhook(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "webhook test bhejna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	// Webhook set hi na ho to test event kahin jayega hi nahi —
	// "dispatched" ka jhootha jawab dene ke bajaye saaf 409 do.
	wh, err := s.deps.DB.GetWebhook(r.Context(), inst.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && wh.URL == "") {
		writeError(w, http.StatusConflict, "webhook set nahi hai — pehle PUT /webhook se URL set karein, phir test karein")
		return
	}
	if err != nil {
		log.Printf("api: webhook test se pehle padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "webhook nahi mil paya")
		return
	}
	if s.deps.Webhook != nil {
		s.deps.Webhook.Dispatch(inst.ID, "webhook.test", map[string]any{
			"instance_id": inst.ID,
			"state":       inst.State,
			"time":        time.Now().UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"instance_id": inst.ID,
		"status":      "dispatched",
	})
}

// --- API key endpoints ---

func (s *server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	if auth.instanceID != "" {
		writeError(w, http.StatusForbidden, "instance-scoped key se nayi key nahi ban sakti")
		return
	}
	var body struct {
		Name       string  `json:"name"`
		InstanceID *string `json:"instance_id"`
	}
	if r.ContentLength > 0 && !decodeJSON(w, r, &body) {
		return
	}
	if body.InstanceID != nil && *body.InstanceID != "" {
		inst, err := s.deps.DB.GetInstance(r.Context(), *body.InstanceID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Printf("api: api key ke liye instance padhna fail: %v", err)
			writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
			return
		}
		if err != nil || inst == nil || inst.CustomerID != auth.customerID {
			writeError(w, http.StatusNotFound, "instance nahi mila")
			return
		}
	} else {
		body.InstanceID = nil
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "API key"
	}
	plain, rec, err := s.deps.DB.CreateAPIKey(r.Context(), auth.customerID, body.InstanceID, name)
	if err != nil {
		log.Printf("api: api key banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "api key nahi ban payi")
		return
	}
	// Poori key sirf yahi ek baar dikhti hai; DB me sirf hash hai.
	out := apiKeyJSON(rec)
	out["key"] = plain
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "api key suchi dekhna") {
		return
	}
	auth := authFrom(r.Context())
	keys, err := s.deps.DB.ListAPIKeys(r.Context(), auth.customerID)
	if err != nil {
		log.Printf("api: api key suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "api key suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(keys))
	for i := range keys {
		out = append(out, apiKeyJSON(&keys[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_keys": out})
}

func (s *server) revokeAPIKey(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	if auth.instanceID != "" {
		writeError(w, http.StatusForbidden, "instance-scoped key se key band nahi ho sakti")
		return
	}
	if err := s.deps.DB.RevokeAPIKey(r.Context(), auth.customerID, r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "api key nahi mili")
			return
		}
		log.Printf("api: api key band karna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "api key band nahi ho payi")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "revoked"})
}

// --- JSON roop ---

// instanceJSON instance ka API roop hai. last sabse taaza kataav ka
// karan hai (Section 3.7) — na diya ho ya kabhi kataav darj na hua
// ho to jawab me last_disconnect: null aayega. Variadic isliye hai
// ki jahan kataav karan lagu hi nahi (naya instance, checkpoint
// import) wahan caller ko nil na ghusedna pade.
func instanceJSON(inst *store.Instance, lastOpt ...*store.DisconnectLog) map[string]any {
	var last *store.DisconnectLog
	if len(lastOpt) > 0 {
		last = lastOpt[0]
	}
	out := map[string]any{
		"id":          inst.ID,
		"customer_id": inst.CustomerID,
		"name":        inst.Name,
		"phone":       inst.Phone,
		"ad_jid":      inst.ADJID,
		"state":       inst.State,
		"detail":      inst.Detail,
		"created_at":  inst.CreatedAt,
		"updated_at":  inst.UpdatedAt,
		// Profile photo hai ya nahi — bytes alag raaste se aate
		// hain (GET .../profile-photo), suchi bhaari nahi hoti.
		"has_profile_photo": inst.HasProfilePhoto,
	}
	if inst.ProfilePhotoUpdatedAt != nil {
		out["profile_photo_updated_at"] = inst.ProfilePhotoUpdatedAt.UTC().Format(time.RFC3339)
	} else {
		out["profile_photo_updated_at"] = nil
	}
	if inst.RestrictedUntil != nil {
		out["restricted_until"] = inst.RestrictedUntil.UTC().Format(time.RFC3339)
	} else {
		out["restricted_until"] = nil
	}
	if last != nil {
		out["last_disconnect"] = map[string]any{
			"reason_code": last.ReasonCode,
			"detail":      last.Detail,
			"at":          last.CreatedAt.UTC().Format(time.RFC3339),
		}
	} else {
		out["last_disconnect"] = nil
	}
	return out
}

// instanceIDs suchi se ID nikaalta hai (batch query ke liye).
func instanceIDs(instances []store.Instance) []string {
	ids := make([]string, 0, len(instances))
	for i := range instances {
		ids = append(ids, instances[i].ID)
	}
	return ids
}

// lastDisconnects ek batch query me sabke aakhri kataav laata hai
// (N+1 nahi). Query fail ho to suchi rokne ke bajaye log karke khali
// map lautata hai — last_disconnect null dikhega, baaki jawab chalega.
func (s *server) lastDisconnects(ctx context.Context, ids []string) map[string]store.DisconnectLog {
	if len(ids) == 0 {
		return nil
	}
	last, err := s.deps.DB.LastDisconnects(ctx, ids)
	if err != nil {
		log.Printf("api: aakhri disconnect padhna fail: %v", err)
		return nil
	}
	return last
}

// lastDisconnectOf map se ek instance ka record deta hai; na ho to nil.
func lastDisconnectOf(last map[string]store.DisconnectLog, id string) *store.DisconnectLog {
	if rec, ok := last[id]; ok {
		return &rec
	}
	return nil
}

func apiKeyJSON(rec *store.APIKey) map[string]any {
	out := map[string]any{
		"id":          rec.ID,
		"customer_id": rec.CustomerID,
		"name":        rec.Name,
		"prefix":      rec.Prefix,
		"created_at":  rec.CreatedAt,
	}
	if rec.RevokedAt != nil {
		out["revoked_at"] = rec.RevokedAt.UTC().Format(time.RFC3339)
	} else {
		out["revoked_at"] = nil
	}
	if rec.LastUsedAt != nil {
		out["last_used_at"] = rec.LastUsedAt.UTC().Format(time.RFC3339)
	} else {
		out["last_used_at"] = nil
	}
	if rec.InstanceID != nil {
		out["instance_id"] = *rec.InstanceID
	} else {
		out["instance_id"] = nil
	}
	return out
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "JSON body sahi nahi hai")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

// writeErrorCode writeError jaisa hai, par saath me machine code
// bhi deta hai taaki dashboard/API customer sandesh ke shabdon
// (jo bhasha ke saath badalte hain) ki jagah pakke code se
// pehchane — jaise maintenance_mode, signup_disabled.
func writeErrorCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": msg, "code": code})
}

// --- Rate limit (token bucket, haath ka saral implementation) ---

type bucket struct {
	tokens float64
	last   time.Time
	// limit pichhli baar lagi seema hai — seema badle to token
	// usi hisaab se ghate-badhe (allowWindow dekho).
	limit  int
	window time.Duration
}

type rateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	capacity  float64
	window    time.Duration
	lastSweep time.Time
}

// rateLimiterMaxBuckets map ki pakki seema hai — kitne bhi naye
// key (IP/email) aayein, memory isse aage nahi badhegi.
const rateLimiterMaxBuckets = 10000

func newRateLimiter(perWindow int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		buckets:  make(map[string]*bucket),
		capacity: float64(perWindow),
		window:   window,
	}
}

func (rl *rateLimiter) allow(key string) bool {
	return rl.allowWindow(key, int(rl.capacity), rl.window)
}

// allowWindow diye gaye limit ke hisaab se anumati deta hai —
// customer ki apni rate limit (admin ki lagayi) yahin lagti hai.
// Limit badal jaye to bucket ke token nayi seema par kat jaate
// hain, purani bachat nayi seema se zyada nahi chalti.
func (rl *rateLimiter) allowWindow(key string, limit int, window time.Duration) bool {
	return rl.allowWindowDebt(key, limit, window, 0)
}

// allowWindowDebt allowWindow jaisa hai, bas debtCap > 0 ho to
// token shunya se neeche -debtCap tak ja sakta hai. Ye sirf
// Idempotency-Key wale send ke liye hai: bucket khaali hone par
// bhi request enqueue tak jaati hai, kyunki wo replay ho sakti
// hai (replay par token refund ho jata hai, ginati nahi lagti).
// Naya message bane to debt bana rehta hai aur refill use
// bharta hai — lambe samay ki raftaar seema wahi rehti hai,
// sirf ek baar ka burst debtCap tak badh sakta hai.
func (rl *rateLimiter) allowWindowDebt(key string, limit int, window time.Duration, debtCap float64) bool {
	if limit <= 0 {
		limit = int(rl.capacity)
	}
	if window <= 0 {
		window = rl.window
	}
	capacity := float64(limit)
	refill := capacity / window.Seconds()
	now := time.Now()
	// Key hash karke rakho: lamba email/key map me pura na rahe,
	// har entry ka aakaar bandha rahe.
	sum := sha256.Sum256([]byte(key))
	key = hex.EncodeToString(sum[:16])
	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Purane bucket kabhi-kabhi saaf karo (zyada se zyada minute
	// me ek baar, taaki har request par poora map na ghume).
	// Sirf wahi bucket hate jinki window beet chuki ho — wo waise
	// bhi poore bhare hote, isliye seema ka matlab nahi badalta.
	if len(rl.buckets) > rateLimiterMaxBuckets/2 &&
		now.Sub(rl.lastSweep) > time.Minute {
		rl.lastSweep = now
		for k, b := range rl.buckets {
			w := b.window
			if w <= 0 {
				w = rl.window
			}
			if now.Sub(b.last) >= w {
				delete(rl.buckets, k)
			}
		}
	}

	b, ok := rl.buckets[key]
	if !ok {
		if len(rl.buckets) >= rateLimiterMaxBuckets {
			// Seema par hain: sirf poore bhare (window beete)
			// bucket hatao. Ek bhi na mile to naye key ko
			// roko (fail-closed) — kisi aur ki aadhi seema
			// mita kar use taaza bucket dena galat hoga.
			freed := false
			for k, ob := range rl.buckets {
				w := ob.window
				if w <= 0 {
					w = rl.window
				}
				if now.Sub(ob.last) >= w {
					delete(rl.buckets, k)
					freed = true
				}
			}
			if !freed {
				return false
			}
		}
		rl.buckets[key] = &bucket{tokens: capacity - 1, last: now, limit: limit, window: window}
		return true
	}
	if b.limit != 0 && b.limit != limit {
		// Seema badli hai: badhi ho to badha hua hissa turant
		// mile (admin ne limit badhai hai to rahat bhi turant
		// mile), ghati ho to token usi anupaat me ghate.
		if limit > b.limit {
			b.tokens += float64(limit - b.limit)
		} else {
			b.tokens *= float64(limit) / float64(b.limit)
		}
	}
	b.limit = limit
	b.window = window
	b.tokens += now.Sub(b.last).Seconds() * refill
	if b.tokens > capacity {
		b.tokens = capacity
	}
	b.last = now
	// Debt wala raasta tabhi jab token kaatne ke baad bhi
	// -debtCap se neeche na jaye (refill ka chhota hissa
	// kinare ko paar na kar de, isliye seema kaatne se pehle
	// ke token par hai: tokens >= 1-debtCap).
	if b.tokens < 1 && (debtCap <= 0 || b.tokens < 1-debtCap) {
		return false
	}
	b.tokens--
	return true
}

// idempotentDebtCap bucket khaali hone par ek saath kitne
// Idempotency-Key wale send aage ja sakte hain. Replay ka token
// refund ho jata hai isliye asal replay isse nahi rukta; nayi
// key wala burst isse zyada nahi badh sakta, aur debt refill se
// bharta hai.
const idempotentDebtCap = 10

// messageRateAllow instance se message ki raftaar jaanchta hai —
// customer ki apni messages_per_minute limit ho to wahi, warna
// default 30/min per instance. keyed (Idempotency-Key wala send)
// ho to seemit debt ki chhoot hai (allowWindowDebt dekho), taaki
// bucket khaali hone par replay 429 par na atke.
func (s *server) messageRateAllow(r *http.Request, inst *store.Instance, keyed bool) bool {
	limit := 30
	if s.deps.DB != nil {
		if customer, err := s.deps.DB.GetCustomer(r.Context(), inst.CustomerID); err == nil &&
			customer != nil && customer.MessagesPerMinute != nil &&
			*customer.MessagesPerMinute > 0 {
			limit = *customer.MessagesPerMinute
		}
	}
	if keyed {
		return s.messageRL.allowWindowDebt(inst.ID, limit, time.Minute, idempotentDebtCap)
	}
	return s.messageRL.allowWindow(inst.ID, limit, time.Minute)
}

// refund ek token bucket me wapas rakhta hai (idempotent replay
// ke liye). Kul seema se upar kabhi nahi badhta — beech me refill
// ho chuka ho to bhi seema wahi rehti hai.
func (rl *rateLimiter) refund(key string) {
	sum := sha256.Sum256([]byte(key))
	key = hex.EncodeToString(sum[:16])
	rl.mu.Lock()
	defer rl.mu.Unlock()
	b, ok := rl.buckets[key]
	if !ok {
		return
	}
	capacity := rl.capacity
	if b.limit > 0 {
		capacity = float64(b.limit)
	}
	b.tokens++
	if b.tokens > capacity {
		b.tokens = capacity
	}
}
