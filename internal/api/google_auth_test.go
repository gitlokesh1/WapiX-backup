package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Env na ho to Google raasta hai hi nahi — start 404, aur public
// status google_enabled=false batata hai (button nahi dikhega).
func TestGoogleDisabledWithoutEnv(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "")
	t.Setenv("GOOGLE_CLIENT_SECRET", "")
	s := &server{loginRL: newRateLimiter(10, 15*60*1e9)}
	rec := httptest.NewRecorder()
	s.googleStart(rec, httptest.NewRequest("GET", "/api/v1/auth/google/start", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("env bina start par %d, 404 chahiye", rec.Code)
	}
	if googleEnabled() {
		t.Fatal("env bina googleEnabled true hai")
	}
}

// Env ho to start Google par bhejta hai — sahi client, callback,
// scope, state aur PKCE ke saath; state cookie HttpOnly hai.
func TestGoogleStartRedirect(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "test-client-id")
	t.Setenv("GOOGLE_CLIENT_SECRET", "test-secret")
	t.Setenv("WAPIX_PUBLIC_URL", "https://wapix.onrender.com")
	s := &server{loginRL: newRateLimiter(10, 15*60*1e9)}
	presetAccess(s, true, false)
	rec := httptest.NewRecorder()
	s.googleStart(rec, httptest.NewRequest("GET", "/api/v1/auth/google/start", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("start par %d, 302 chahiye", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Host != "accounts.google.com" {
		t.Fatalf("redirect Google par nahi: %s", rec.Header().Get("Location"))
	}
	q := loc.Query()
	if q.Get("client_id") != "test-client-id" ||
		q.Get("redirect_uri") != "https://wapix.onrender.com/api/v1/auth/google/callback" ||
		q.Get("response_type") != "code" ||
		!strings.Contains(q.Get("scope"), "email") ||
		q.Get("state") == "" || q.Get("code_challenge") == "" ||
		q.Get("code_challenge_method") != "S256" {
		t.Fatalf("redirect ke hisse galat: %s", loc.RawQuery)
	}
	if strings.Contains(rec.Header().Get("Location"), "test-secret") {
		t.Fatal("client secret redirect me gaya")
	}
	cookie := rec.Header().Get("Set-Cookie")
	if !strings.Contains(cookie, googleStateCookie+"="+q.Get("state")+".") ||
		!strings.Contains(cookie, "HttpOnly") {
		t.Fatalf("state cookie galat: %s", cookie)
	}
}

// Galat state ya Google par cancel — dashboard par galti code ke
// saath wapas, session bilkul nahi banta.
func TestGoogleCallbackRejects(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "test-client-id")
	t.Setenv("GOOGLE_CLIENT_SECRET", "test-secret")
	s := &server{loginRL: newRateLimiter(10, 15*60*1e9)}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/auth/google/callback?error=access_denied", nil)
	s.googleCallback(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/dashboard#google_error=google_cancelled" {
		t.Fatalf("cancel par redirect %q", loc)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/v1/auth/google/callback?code=abc&state=galat", nil)
	req.AddCookie(&http.Cookie{Name: googleStateCookie, Value: "sahi.verifier"})
	s.googleCallback(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/dashboard#google_error=google_failed" {
		t.Fatalf("galat state par redirect %q", loc)
	}
	if strings.Contains(rec.Header().Get("Set-Cookie"), sessionCookieName+"=wxs_") {
		t.Fatal("galat state par session ban gaya")
	}
}
