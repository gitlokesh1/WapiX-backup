package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Bina DB ke bhi galat signup wahi rukna chahiye — validation
// pehle hai, DB baad me.
func TestSignupValidation(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1"})
	cases := []struct {
		body string
		want int
	}{
		{`{"name":"","email":"a@b.com","password":"lamba-password"}`, http.StatusBadRequest},
		{`{"name":"Dukaan","email":"galat-email","password":"lamba-password"}`, http.StatusBadRequest},
		{`{"name":"Dukaan","email":"a@b.com","password":"chhota"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/auth/signup", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("body %s: %d chahiye tha, mila %d (%s)", tc.body, tc.want, rec.Code, rec.Body)
		}
	}
}

// Session token Bearer aur cookie dono se milna chahiye; API key
// session nahi maani jayegi.
func TestSessionTokenFrom(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer wxs_abc123")
	if got := sessionTokenFrom(req); got != "wxs_abc123" {
		t.Fatalf("Bearer se token nahi mila: %q", got)
	}

	req2 := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req2.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "wxs_cookie"})
	if got := sessionTokenFrom(req2); got != "wxs_cookie" {
		t.Fatalf("cookie se token nahi mila: %q", got)
	}

	req3 := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req3.Header.Set("Authorization", "Bearer wapix_apikey")
	if got := sessionTokenFrom(req3); got != "" {
		t.Fatalf("API key session nahi honi chahiye, mila %q", got)
	}
}

func TestClientIP(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	if got := clientIP(req); got != "10.0.0.1" {
		t.Fatalf("seedha IP galat: %q", got)
	}
	// Bharosemand proxy ghoshit na ho to X-Forwarded-For jhootha ho
	// sakta hai — maana nahi jaayega (rate limit spoof band).
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")
	if got := clientIP(req); got != "10.0.0.1" {
		t.Fatalf("bina WAPIX_TRUST_PROXY XFF nahi maanna chahiye tha, mila %q", got)
	}
	// Proxy ghoshit ho to AAKHRI pata asal grahak hai (proxy khud
	// jodta hai); pehle wale grahak ke banaye ho sakte hain — unhe
	// maan-ne se rate limit har request par jhootha pata ghumakar
	// bypass ho jata.
	t.Setenv("WAPIX_TRUST_PROXY", "1")
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7")
	if got := clientIP(req); got != "203.0.113.7" {
		t.Fatalf("proxy ke peeche asal IP galat: %q", got)
	}
	// Galat roop wala XFF bhi nahi chalega.
	req.Header.Set("X-Forwarded-For", "ye-ip-nahi-hai")
	if got := clientIP(req); got != "10.0.0.1" {
		t.Fatalf("galat XFF par RemoteAddr chahiye tha, mila %q", got)
	}
}

// 72 byte se bada password signup par 500 nahi, saaf 400 milna
// chahiye (bcrypt ki seema byte me hai, akshar me nahi).
func TestSignupPasswordTooLong(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1"})
	for _, password := range []string{
		strings.Repeat("a", 73),
		strings.Repeat("क", 25), // 25 akshar, 75 byte
	} {
		body := `{"name":"Dukaan","email":"a@b.com","password":"` + password + `"}`
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/auth/signup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%d byte password par 400 chahiye tha, mila %d (%s)",
				len(password), rec.Code, rec.Body)
		}
	}
}

// Galat gupt raasta anumaan per-IP rate limit se rukna chahiye, par
// sahi raasta usi IP se phir bhi khulna chahiye.
func TestWrongAdminPathRateLimit(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1", AdminPath: "gupt-shabd-123456"})
	guess := func(path string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader("{galat-json"))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.23:1234" // doosre test se alag IP
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := guess("/api/v1/anumaan-1/auth/login"); code != http.StatusNotFound {
		t.Fatalf("pehle galat anumaan par 404 chahiye tha, mila %d", code)
	}
	last := 0
	for i := 0; i < 30; i++ {
		last = guess("/api/v1/anumaan-x/auth/login")
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("baar-baar anumaan par 429 chahiye tha, mila %d", last)
	}
	// Sahi shabd limit se nahi rukta (galat JSON par 400 = raasta khula).
	if code := guess("/api/v1/gupt-shabd-123456/auth/login"); code != http.StatusBadRequest {
		t.Fatalf("sahi raaste par 400 chahiye tha, mila %d", code)
	}
}

// Login raaste bina key ke khule hain, par baaki API band hai.
func TestAuthRoutesOpenOthersClosed(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/auth/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bina session /auth/me par 401 chahiye tha, mila %d", rec.Code)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest("GET", "/api/v1/instances", nil))
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("bina key instances par 401 chahiye tha, mila %d", rec2.Code)
	}
}

// Admin login aam raaste par hai hi nahi: purana raasta 404,
// galat gupt shabd 404, sahi gupt shabd par raasta khulta hai
// (galat JSON par 400 — DB tak jaane se pehle ki jaanch).
func TestAdminLoginOnlyOnSecretPath(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1", AdminPath: "gupt-shabd-123456"})
	cases := []struct {
		path string
		want int
	}{
		{"/api/v1/auth/admin/login", http.StatusNotFound},
		{"/api/v1/admin/auth/login", http.StatusNotFound},
		{"/api/v1/galat-shabd-1234/auth/login", http.StatusNotFound},
		{"/api/v1/gupt-shabd-123456/auth/login", http.StatusBadRequest},
		{"/api/v1/galat-shabd-1234/auth/key", http.StatusNotFound},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", tc.path, strings.NewReader("{galat-json"))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: %d chahiye tha, mila %d (%s)", tc.path, tc.want, rec.Code, rec.Body)
		}
	}
}

// Aam login page par admin key nahi chalegi; gupt raaste par chalegi.
func TestAdminKeyOnlyOnSecretPath(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1", AdminPath: "gupt-shabd-123456"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/auth/key", strings.NewReader(`{"key":"admin-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("aam page par admin key par 401 chahiye tha, mila %d", rec.Code)
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/api/v1/gupt-shabd-123456/auth/key", strings.NewReader(`{"key":"admin-secret"}`))
	req2.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("gupt raaste par admin key par 200 chahiye tha, mila %d (%s)", rec2.Code, rec2.Body)
	}

	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("POST", "/api/v1/gupt-shabd-123456/auth/key", strings.NewReader(`{"key":"galat-key"}`))
	req3.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("gupt raaste par galat key par 401 chahiye tha, mila %d", rec3.Code)
	}
}

// Admin endpoint admin key se tabhi khulenge jab gupt raaste ka
// header saath ho; bina uske 401 (admin key aam raaste par pehchani
// hi nahi jaati — jaan-bujhkar 403 nahi, 401 hai).
func TestAdminEndpointsNeedSecretHeaderWithAdminKey(t *testing.T) {
	h := Handler(Deps{AdminKey: "admin-secret", DefaultCustomerID: "c1", AdminPath: "gupt-shabd-123456"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer admin-secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bina gupt header admin endpoint par 401 chahiye tha, mila %d", rec.Code)
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/api/v1/admin/overview", nil)
	req2.Header.Set("Authorization", "Bearer admin-secret")
	req2.Header.Set("X-Wapix-Admin-Path", "galat-shabd-1234")
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("galat gupt header par 401 chahiye tha, mila %d", rec2.Code)
	}
}
