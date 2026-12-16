package api

// Proper login system — alag-alag raaste:
//
//   - POST /api/v1/auth/signup        customer account (email+password)
//   - POST /api/v1/auth/login         customer login
//   - POST /api/v1/auth/key           customer API key se dashboard
//   - POST /api/v1/auth/logout        session band
//   - GET  /api/v1/auth/me            session se pehchan
//   - POST /api/v1/auth/change-password  customer khud password badle
//
// Admin login aam raaste par hai hi nahi — wo sirf gupt URL
// (env WAPIX_ADMIN_PATH) ke neeche hai:
//   - POST /api/v1/<gupt>/auth/login  admin email+password login
//   - POST /api/v1/<gupt>/auth/key    admin key se login
// Gupt shabd galat ho to 404 milta hai. Aam login page par admin
// key bhi nahi chalti (keyLogin use saaf mana karta hai).
//
// Login par session token milta hai ("wxs_..." — DB me sirf hash),
// jo HttpOnly cookie me bhi lagta hai aur jawab me bhi milta hai
// taaki dashboard use Bearer ki tarah bhej sake. API key wala
// raasta jaisa tha waisa hi hai — customer ka software key se
// chalega, aur purani admin key gupt raaste par chalti rahegi.
//
// Suraksha: password kam se kam 8 akshar, bcrypt hash; galat
// koshish par rate limit (ek email+IP par 15 minute me 10); email
// hai ya nahi, jawab se pata nahi chalta; session 7 din ka.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

const (
	sessionCookieName = "wapix_session"
	sessionTokenPref  = "wxs_"
	sessionLifetime   = 7 * 24 * time.Hour
	minPasswordLen    = 8
	// maxPasswordBytes bcrypt ki seema hai — isse bada password
	// hash hi nahi hota, isliye signup par 500 ki jagah saaf 400.
	// Seema byte me hai, akshar me nahi (Hindi akshar 3 byte ke).
	maxPasswordBytes = 72
)

var emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// dummyHash email na milne par bhi bcrypt jaanch chalane ke liye hai,
// taaki jawab ke samay se email ke hone ka pata na chale.
var dummyHash, _ = store.HashPassword("wapix-dummy-password-for-timing")

// signup: POST /api/v1/auth/signup {name, email, password}
// Naya customer starter plan par banta hai aur seedha login ho jata hai.
func (s *server) signup(w http.ResponseWriter, r *http.Request) {
	// Admin ne signup band kiya ho ya maintenance chal raha ho
	// to naya account nahi banega (access_settings.go).
	if s.maintenanceBlocked(w, r) {
		return
	}
	if signup, _ := s.accessSettings(r.Context()); !signup {
		writeErrorCode(w, http.StatusForbidden, "signup_disabled",
			"naye account banana abhi band hai")
		return
	}
	if !s.signupRL.allow(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada koshish ho gayi hai, thodi der baad aayein")
		return
	}
	var body struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	email := store.NormalizeEmail(body.Email)
	if name == "" {
		writeError(w, http.StatusBadRequest, "naam zaroori hai")
		return
	}
	if !emailPattern.MatchString(email) {
		writeError(w, http.StatusBadRequest, "email sahi nahi lag raha")
		return
	}
	if len(body.Password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, "password kam se kam 8 akshar ka rakhein")
		return
	}
	if len(body.Password) > maxPasswordBytes {
		writeError(w, http.StatusBadRequest, "password bahut bada hai — zyada se zyada 72 byte (lagbhag 72 English akshar) rakhein")
		return
	}
	hash, err := store.HashPassword(body.Password)
	if err != nil {
		log.Printf("api: signup password hash fail: %v", err)
		writeError(w, http.StatusInternalServerError, "account nahi ban paya")
		return
	}
	acc, err := s.deps.DB.CreateCustomerAccount(r.Context(), name, email, hash)
	if errors.Is(err, store.ErrEmailTaken) {
		writeError(w, http.StatusConflict, "ye email pehle se darj hai — login karke dekhein")
		return
	}
	if err != nil {
		log.Printf("api: signup fail: %v", err)
		writeError(w, http.StatusInternalServerError, "account nahi ban paya")
		return
	}
	s.startSession(w, r, http.StatusCreated, "customer", acc.ID, "", map[string]any{
		"role":     "customer",
		"name":     acc.Name,
		"email":    acc.Email,
		"plan":     acc.Plan,
		"customer": customerJSON(&acc.Customer, 0, 0),
	})
}

// login: POST /api/v1/auth/login {email, password} — customer login.
func (s *server) login(w http.ResponseWriter, r *http.Request) {
	if s.maintenanceBlocked(w, r) {
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	email := store.NormalizeEmail(body.Email)
	if !s.loginRL.allow("customer:" + email + "|" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada galat koshish ho gayi hai, 15 minute baad aayein")
		return
	}
	acc, err := s.deps.DB.GetCustomerByEmail(r.Context(), email)
	if err != nil || acc.PasswordHash == "" {
		// Email na ho tab bhi utna hi samay lage, aur jawab wahi ho.
		store.CheckPassword(dummyHash, body.Password)
		writeError(w, http.StatusUnauthorized, "email ya password sahi nahi hai")
		return
	}
	if !store.CheckPassword(acc.PasswordHash, body.Password) {
		writeError(w, http.StatusUnauthorized, "email ya password sahi nahi hai")
		return
	}
	used, _ := s.deps.DB.CountInstances(r.Context(), acc.ID)
	connected, _ := s.deps.DB.CountConnectedInstances(r.Context(), acc.ID)
	s.startSession(w, r, http.StatusOK, "customer", acc.ID, "", map[string]any{
		"role":     "customer",
		"name":     acc.Name,
		"email":    acc.Email,
		"plan":     acc.Plan,
		"customer": customerJSON(&acc.Customer, used, connected),
	})
}

// adminPathRL galat gupt-raasta anumaan par per-IP rate limit hai:
// 15 minute me 20 galat koshish. Sahi shabd wali request isse kabhi
// nahi rukti — jaanch pehle hoti hai, limit sirf galat par lagti hai.
// (server struct api.go me hai, isliye limiter package-star par hai.)
var adminPathRL = newRateLimiter(20, 15*time.Minute)

// wrongAdminPath galat gupt shabd par log + rate limit ke saath 404
// deta hai. Seema paar ho to 429 — isse sahi shabd ka koi sanket
// nahi milta, sirf anumaan ki raftaar rukti hai.
func wrongAdminPath(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	seg := r.PathValue("seg")
	if len(seg) > 64 {
		seg = seg[:64]
	}
	if !adminPathRL.allow(ip) {
		// Seema paar par log nahi — warna anumaan lagane wala log
		// bhar sakta hai. Pehli 20 koshish log ho chuki hain.
		writeError(w, http.StatusTooManyRequests, "bahut zyada koshish ho gayi hai, thodi der baad aayein")
		return
	}
	log.Printf("suraksha: galat admin raasta koshish (IP %s, raasta %q)", ip, seg)
	notFound(w, r)
}

// secretAdminLogin gupt raaste ki jaanch karke adminLogin ko
// bulata hai. Gupt shabd galat ho to 404 — raasta hai hi nahi.
func (s *server) secretAdminLogin(w http.ResponseWriter, r *http.Request) {
	if !s.adminPathMatches(r.PathValue("seg")) {
		wrongAdminPath(w, r)
		return
	}
	s.adminLogin(w, r)
}

// secretAdminKeyLogin gupt raaste par admin key jaanchta hai.
func (s *server) secretAdminKeyLogin(w http.ResponseWriter, r *http.Request) {
	if !s.adminPathMatches(r.PathValue("seg")) {
		wrongAdminPath(w, r)
		return
	}
	s.adminKeyLogin(w, r)
}

// adminLogin: POST /api/v1/<gupt>/auth/login {email, password}
// Admin ka raasta customer se bilkul alag hai — customer ke email
// yahan nahi chalenge, admin ke email customer login par nahi.
func (s *server) adminLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	email := store.NormalizeEmail(body.Email)
	if !s.loginRL.allow("admin:" + email + "|" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada galat koshish ho gayi hai, 15 minute baad aayein")
		return
	}
	admin, err := s.deps.DB.GetAdminByEmail(r.Context(), email)
	if err != nil {
		store.CheckPassword(dummyHash, body.Password)
		writeError(w, http.StatusUnauthorized, "email ya password sahi nahi hai")
		return
	}
	if !store.CheckPassword(admin.PasswordHash, body.Password) {
		writeError(w, http.StatusUnauthorized, "email ya password sahi nahi hai")
		return
	}
	s.startSession(w, r, http.StatusOK, "admin", "", admin.ID, map[string]any{
		"role":  "admin",
		"name":  "Admin",
		"email": admin.Email,
	})
}

// touchAPIKeyLastUsed safal API-key auth par last_used_at darj
// karta hai (store me 5 minute ki throttle hai). Ye sirf
// jaankari hai — nakami par sirf log, request kabhi nahi rukti.
// Chhota timeout isliye ki DB atke to auth bhi na atke. Har
// LookupAPIKey safalta wale raaste par yahi bulana hai.
func (s *server) touchAPIKeyLastUsed(r *http.Request, keyID string) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.deps.DB.TouchAPIKeyLastUsed(ctx, keyID); err != nil {
		log.Printf("api: API key last_used_at darj nahi hua: %v", err)
	}
}

// keyLogin: POST /api/v1/auth/key {key} — aam login page par
// customer apni API key se dashboard khol sakta hai. Admin key
// yahan saaf mana hai — wo sirf gupt raaste par chalegi, aur
// jawab se ye bhi pata nahi chalta ki key admin ki thi.
func (s *server) keyLogin(w http.ResponseWriter, r *http.Request) {
	if s.maintenanceBlocked(w, r) {
		return
	}
	var body struct {
		Key string `json:"key"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	key := strings.TrimSpace(body.Key)
	if !s.loginRL.allow("key|" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada galat koshish ho gayi hai, 15 minute baad aayein")
		return
	}
	if key == "" || (s.deps.AdminKey != "" &&
		subtle.ConstantTimeCompare([]byte(key), []byte(s.deps.AdminKey)) == 1) {
		writeError(w, http.StatusUnauthorized, "key sahi nahi hai")
		return
	}
	rec, err := s.deps.DB.LookupAPIKey(r.Context(), key)
	if err != nil || rec == nil {
		writeError(w, http.StatusUnauthorized, "key sahi nahi hai")
		return
	}
	customer, err := s.deps.DB.GetCustomer(r.Context(), rec.CustomerID)
	if err != nil || customer == nil {
		writeError(w, http.StatusUnauthorized, "key sahi nahi hai")
		return
	}
	s.touchAPIKeyLastUsed(r, rec.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"role": "customer",
		"name": customer.Name,
		"plan": customer.Plan,
	})
}

// adminKeyLogin: POST /api/v1/<gupt>/auth/key {key} — gupt raaste
// par admin key jaanchta hai. Session nahi banta; dashboard key ko
// hi Bearer ki tarah bhejta hai, saath me gupt raaste ka header.
func (s *server) adminKeyLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	key := strings.TrimSpace(body.Key)
	if !s.loginRL.allow("adminkey|" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada galat koshish ho gayi hai, 15 minute baad aayein")
		return
	}
	if s.deps.AdminKey == "" || key == "" ||
		subtle.ConstantTimeCompare([]byte(key), []byte(s.deps.AdminKey)) != 1 {
		writeError(w, http.StatusUnauthorized, "key sahi nahi hai")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"role": "admin",
		"name": "Admin",
	})
}

// logout: POST /api/v1/auth/logout — session band, cookie saaf.
// Session na bhi ho to jawab safal hi hai.
func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if token := sessionTokenFrom(r); token != "" {
		if err := s.deps.DB.RevokeAuthSession(r.Context(), hashSessionToken(token)); err != nil {
			log.Printf("api: logout session band fail: %v", err)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/",
		MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "logged-out"})
}

// me: GET /api/v1/auth/me — session token (Bearer ya cookie) se pehchan.
func (s *server) me(w http.ResponseWriter, r *http.Request) {
	token := sessionTokenFrom(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "login zaroori hai")
		return
	}
	sess, err := s.deps.DB.LookupAuthSession(r.Context(), hashSessionToken(token))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return
	}
	if sess.Kind != "admin" && s.maintenanceBlocked(w, r) {
		// Maintenance me customer session pehchan bhi nahi
		// degi — dashboard 503 code dekhkar maintenance
		// screen dikhayega, logout nahi karega.
		return
	}
	if sess.Kind == "admin" {
		writeJSON(w, http.StatusOK, map[string]any{
			"role": "admin", "name": "Admin",
			"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
		})
		return
	}
	customer, err := s.deps.DB.GetCustomer(r.Context(), sess.CustomerID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return
	}
	used, _ := s.deps.DB.CountInstances(r.Context(), customer.ID)
	connected, _ := s.deps.DB.CountConnectedInstances(r.Context(), customer.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"role":       "customer",
		"name":       customer.Name,
		"plan":       customer.Plan,
		"customer":   customerJSON(customer, used, connected),
		"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
		// View-as session par true — dashboard badlav wale
		// button chhupa sakta hai (server waise bhi rokta hai).
		"read_only": sess.ReadOnly,
	})
}

// changePassword: POST /api/v1/auth/change-password
// Customer apna password khud badalta hai. Sirf asal dashboard
// session chalega — API key (poori ya scoped), admin session aur
// view-as (read-only) session yahan nahi chalte, kyunki ye raasta
// auth middleware ke bahar hai aur session khud jaanchta hai.
// Baaki session band ho jate hain; API key sirf tab band hoti hai
// jab customer khud revoke_api_keys bheje. Suspended customer bhi
// badal sakta hai — ye account ki suraksha hai, service nahi.
func (s *server) changePassword(w http.ResponseWriter, r *http.Request) {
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
	if !s.changePwRL.allow("changepw:" + sess.CustomerID + "|" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada galat koshish ho gayi hai, 15 minute baad aayein")
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		RevokeAPIKeys   bool   `json:"revoke_api_keys"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.NewPassword) < minPasswordLen {
		writeError(w, http.StatusBadRequest, "password kam se kam 8 akshar ka rakhein")
		return
	}
	if len(body.NewPassword) > maxPasswordBytes {
		writeError(w, http.StatusBadRequest, "password bahut bada hai — zyada se zyada 72 byte (lagbhag 72 English akshar) rakhein")
		return
	}
	if body.NewPassword == body.CurrentPassword {
		writeError(w, http.StatusBadRequest, "naya password purane se alag rakhein")
		return
	}
	hash, err := s.deps.DB.GetCustomerPasswordHash(r.Context(), sess.CustomerID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return
	}
	if hash == "" {
		writeError(w, http.StatusBadRequest, "is account par password set nahi hai — admin se sampark karein")
		return
	}
	if !store.CheckPassword(hash, body.CurrentPassword) {
		writeError(w, http.StatusUnauthorized, "email ya password sahi nahi hai")
		return
	}
	newHash, err := store.HashPassword(body.NewPassword)
	if err != nil {
		log.Printf("api: password hash fail: %v", err)
		writeError(w, http.StatusInternalServerError, "password nahi badal paya")
		return
	}
	sessionsRevoked, keysRevoked, err := s.deps.DB.ChangeCustomerPassword(
		r.Context(), sess.CustomerID, newHash, hashSessionToken(token), body.RevokeAPIKeys)
	if err != nil {
		log.Printf("api: password badlaav fail: %v", err)
		writeError(w, http.StatusInternalServerError, "password nahi badal paya")
		return
	}
	customer, _ := s.deps.DB.GetCustomer(r.Context(), sess.CustomerID)
	actor := sess.CustomerID
	if customer != nil && customer.Email != "" {
		actor = customer.Email
	}
	if err := s.deps.DB.InsertAudit(r.Context(), actor, "customer.password_change",
		sess.CustomerID, fmt.Sprintf("sessions_revoked=%d api_keys_revoked=%d", sessionsRevoked, keysRevoked)); err != nil {
		log.Printf("api: audit darj fail (customer.password_change): %v", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "password-changed",
		"sessions_revoked": sessionsRevoked,
		"api_keys_revoked": keysRevoked,
	})
}

// startSession naya session token banakar DB me hash darj karta hai,
// cookie lagata hai aur jawab me token ke saath pehchan deta hai.
// Status caller deta hai: signup par 201 (naya account bana),
// login par 200.
func (s *server) startSession(w http.ResponseWriter, r *http.Request, status int, kind, customerID, adminID string, out map[string]any) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		log.Printf("api: session token randomness fail: %v", err)
		writeError(w, http.StatusInternalServerError, "login nahi ho paya")
		return
	}
	token := sessionTokenPref + hex.EncodeToString(raw)
	expires := time.Now().Add(sessionLifetime)
	if err := s.deps.DB.CreateAuthSession(r.Context(), kind, customerID, adminID,
		hashSessionToken(token), expires); err != nil {
		log.Printf("api: session darj fail: %v", err)
		writeError(w, http.StatusInternalServerError, "login nahi ho paya")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionLifetime.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
	out["session_token"] = token
	out["expires_at"] = expires.UTC().Format(time.RFC3339)
	writeJSON(w, status, out)
}

// sessionTokenFrom Bearer header ya cookie se session token laata hai.
func sessionTokenFrom(r *http.Request) string {
	if token := bearerToken(r); strings.HasPrefix(token, sessionTokenPref) {
		return token
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		return cookie.Value
	}
	return ""
}

func hashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// trustProxy batata hai ki server kisi bharosemand proxy (jaise
// Render) ke peeche hai ya nahi. Sirf tabhi X-Forwarded-For /
// X-Forwarded-Proto maane jaate hain; warna koi bhi grahak jhootha
// header bhejkar rate limit se bach sakta hai (har baar naya IP
// dikhakar). Proxy ke peeche hon to env me WAPIX_TRUST_PROXY=1
// zaroor rakhein, warna sab grahak proxy ke ek hi IP par gine
// jayenge.
func trustProxy() bool {
	return os.Getenv("WAPIX_TRUST_PROXY") == "1"
}

// isHTTPS asal yojana pehchanta hai, taaki cookie par Secure sahi
// samay par lage. X-Forwarded-Proto sirf bharosemand proxy par.
func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return trustProxy() &&
		strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// clientIP rate limit ke liye grahak ka pata deta hai. Bharosemand
// proxy ke peeche (WAPIX_TRUST_PROXY=1) X-Forwarded-For ka AAKHRI
// pata asal grahak hai — wo bharosemand proxy khud jodta hai; pehle
// wale pate grahak khud bana sakta hai, unpar bharosa karne se har
// request par jhootha pata ghumakar rate limit bypass ho jata.
// Proxy ghoshit na ho to seedha RemoteAddr.
func clientIP(r *http.Request) string {
	if trustProxy() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			last := strings.TrimSpace(parts[len(parts)-1])
			if net.ParseIP(last) != nil {
				return last
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
