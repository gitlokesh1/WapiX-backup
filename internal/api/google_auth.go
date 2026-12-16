package api

// Google login — "Continue with
// Google" wala raasta, email+password ke saath-saath:
//
//   - GET /api/v1/auth/google/start    Google ki taraf bhejta hai
//   - GET /api/v1/auth/google/callback Google wapas yahin laata hai
//
// Env me GOOGLE_CLIENT_ID aur GOOGLE_CLIENT_SECRET hon tabhi ye
// raasta khulta hai; na hon to start 404 deta hai aur login page
// par button dikhta hi nahi (public status google_enabled).
// Client secret sirf server env me rehta hai — jawab, log ya
// browser me kabhi nahi jaata.
//
// Suraksha: state + PKCE (S256) dono, HttpOnly cookie me 10 minute;
// Google ka email verified ho tabhi account khulta/banta hai; wahi
// email wala purana account ho to Google pehchan usi se judti hai
// (do account nahi bante). Session aam login jaisa hi hai.
// Dashboard ko token URL ke fragment (#) me milta hai — fragment
// server tak jaata hi nahi, page use padhkar turant mita deta hai.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

const googleStateCookie = "wapix_google_state"

// Google ke pate — test me nakli server se badle ja sakte hain.
var (
	googleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL    = "https://oauth2.googleapis.com/token"
	googleUserinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
)

func googleClientID() string     { return strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")) }
func googleClientSecret() string { return strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")) }

// googleEnabled batata hai Google login laga hai ya nahi.
func googleEnabled() bool { return googleClientID() != "" && googleClientSecret() != "" }

// googleRedirectURI Google Console me darj karne wala callback
// pata hai. WAPIX_PUBLIC_URL set ho to wahi aadhar hai (Render par
// set hai), warna request ke host se banta hai.
func googleRedirectURI(r *http.Request) string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv("WAPIX_PUBLIC_URL")), "/"); base != "" {
		return base + "/api/v1/auth/google/callback"
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/api/v1/auth/google/callback"
}

func randomURLToken(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// googleStart: GET /api/v1/auth/google/start — state+PKCE cookie
// lagakar Google ke login page par bhejta hai.
func (s *server) googleStart(w http.ResponseWriter, r *http.Request) {
	if !googleEnabled() {
		notFound(w, r)
		return
	}
	if s.maintenanceBlocked(w, r) {
		return
	}
	if !s.loginRL.allow("google|" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "bahut zyada koshish ho gayi hai, thodi der baad aayein")
		return
	}
	state, err := randomURLToken(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "login nahi ho paya")
		return
	}
	verifier, err := randomURLToken(48)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "login nahi ho paya")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     googleStateCookie,
		Value:    state + "." + verifier,
		Path:     "/api/v1/auth/google",
		MaxAge:   600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
	challenge := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id":             {googleClientID()},
		"redirect_uri":          {googleRedirectURI(r)},
		"response_type":         {"code"},
		"scope":                 {"openid email profile"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
		"prompt":                {"select_account"},
	}
	http.Redirect(w, r, googleAuthURL+"?"+q.Encode(), http.StatusFound)
}

// googleCallback: GET /api/v1/auth/google/callback — Google ka
// code lekar pehchan jaanchta hai, account kholta/banata hai aur
// dashboard par wapas bhejta hai. Galti par bhi dashboard hi
// khulta hai, fragment me galti ka code (page apni bhasha me
// sandesh dikhata hai).
func (s *server) googleCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) {
		http.Redirect(w, r, "/dashboard#google_error="+url.QueryEscape(code), http.StatusFound)
	}
	if !googleEnabled() {
		notFound(w, r)
		return
	}
	// State cookie ek baar ka hai — jo bhi ho, yahin saaf.
	cookie, cookieErr := r.Cookie(googleStateCookie)
	http.SetCookie(w, &http.Cookie{
		Name: googleStateCookie, Value: "", Path: "/api/v1/auth/google",
		MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: isHTTPS(r),
	})
	if r.URL.Query().Get("error") != "" {
		fail("google_cancelled")
		return
	}
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if cookieErr != nil || code == "" || state == "" {
		fail("google_failed")
		return
	}
	wantState, verifier, ok := strings.Cut(cookie.Value, ".")
	if !ok || subtle.ConstantTimeCompare([]byte(state), []byte(wantState)) != 1 {
		fail("google_failed")
		return
	}
	if _, maintenance := s.accessSettings(r.Context()); maintenance {
		fail("maintenance_mode")
		return
	}
	profile, err := s.googleProfile(r.Context(), code, verifier, googleRedirectURI(r))
	if err != nil {
		log.Printf("api: google pehchan nahi mili: %v", err)
		fail("google_failed")
		return
	}
	email := store.NormalizeEmail(profile.Email)
	if profile.Sub == "" || !emailPattern.MatchString(email) {
		fail("google_failed")
		return
	}
	if !profile.EmailVerified {
		fail("google_email_unverified")
		return
	}
	signup, _ := s.accessSettings(r.Context())
	acc, created, err := s.deps.DB.GoogleCustomer(r.Context(),
		strings.TrimSpace(profile.Name), email, profile.Sub, signup)
	if errors.Is(err, store.ErrNotFound) {
		// Naya account banta, par signup band hai.
		fail("google_signup_closed")
		return
	}
	if errors.Is(err, store.ErrEmailTaken) {
		fail("google_email_taken")
		return
	}
	if err != nil {
		log.Printf("api: google account nahi khula: %v", err)
		fail("google_failed")
		return
	}
	// Google wali photo, agar apni photo pehle se na ho. Nakami
	// par login nahi rukta — photo sirf sajawat hai.
	if created || !acc.HasProfilePhoto {
		s.saveGooglePhoto(r.Context(), acc.ID, profile.Picture)
	}
	token, err := s.createSessionToken(w, r, "customer", acc.ID, "")
	if err != nil {
		log.Printf("api: google session nahi bana: %v", err)
		fail("google_failed")
		return
	}
	frag := url.Values{
		"google_token": {token},
		"name":         {acc.Name},
		"email":        {acc.Email},
	}
	http.Redirect(w, r, "/dashboard#"+frag.Encode(), http.StatusFound)
}

type googleProfile struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

// googleProfile code ko token se badalkar Google se pehchan
// (naam/email/photo) laata hai. Token kahin darj nahi hota.
func (s *server) googleProfile(ctx context.Context, code, verifier, redirectURI string) (*googleProfile, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	form := url.Values{
		"code":          {code},
		"client_id":     {googleClientID()},
		"client_secret": {googleClientSecret()},
		"redirect_uri":  {redirectURI},
		"grant_type":    {"authorization_code"},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL,
		strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if res.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&tok) != nil ||
		tok.AccessToken == "" {
		return nil, errors.New("google token nahi mila")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, googleUserinfoURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var profile googleProfile
	if res.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&profile) != nil {
		return nil, errors.New("google pehchan nahi mili")
	}
	return &profile, nil
}

// saveGooglePhoto Google profile photo ko customer ki photo bana
// deta hai — sirf Google ke photo pate se, chhoti seema ke andar,
// asal JPEG/PNG ho tabhi. Har nakami chup-chaap hai.
func (s *server) saveGooglePhoto(ctx context.Context, customerID, picture string) {
	if picture == "" {
		return
	}
	u, err := url.Parse(picture)
	if err != nil || u.Scheme != "https" ||
		!(u.Host == "googleusercontent.com" || strings.HasSuffix(u.Host, ".googleusercontent.com")) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, picture, nil)
	if err != nil {
		return
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(data) == 0 || len(data) > 1<<20 {
		return
	}
	mime := http.DetectContentType(data)
	if mime != "image/jpeg" && mime != "image/png" {
		return
	}
	if _, err := s.deps.DB.SetCustomerProfilePhoto(ctx, customerID, data, mime); err != nil {
		log.Printf("api: google photo nahi rakhi gayi: %v", err)
	}
}

// createSessionToken naya session banakar cookie lagata hai aur
// token deta hai (startSession ka jawab-bina wala roop, Google
// callback ke redirect ke liye).
func (s *server) createSessionToken(w http.ResponseWriter, r *http.Request, kind, customerID, adminID string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := sessionTokenPref + hex.EncodeToString(raw)
	if err := s.deps.DB.CreateAuthSession(r.Context(), kind, customerID, adminID,
		hashSessionToken(token), time.Now().Add(sessionLifetime)); err != nil {
		return "", err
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
	return token, nil
}
