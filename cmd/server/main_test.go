package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestResolveAdminPath(t *testing.T) {
	if got := resolveAdminPath("mera-gupt-shabd-99"); got != "mera-gupt-shabd-99" {
		t.Fatalf("sahi env wahi rehna chahiye, mila %q", got)
	}
	if got := resolveAdminPath("/mera-gupt-shabd-99/"); got != "mera-gupt-shabd-99" {
		t.Fatalf("aage-peeche slash hatna chahiye, mila %q", got)
	}
	// Malik ka chuna chhota shabd (6+ akshar) chalega.
	if got := resolveAdminPath("internal"); got != "internal" {
		t.Fatalf("internal chal jana chahiye, mila %q", got)
	}
	if got := resolveAdminPath("/internal/"); got != "internal" {
		t.Fatalf("/internal/ se internal banna chahiye, mila %q", got)
	}
	// Sabse aam shabd, 6 se chhota, bade akshar/underscore/space mana hai —
	// uski jagah lamba gupt raasta banta hai.
	for _, bad := range []string{"admin", "login", "dashboard", "api", "wapix", "abc12", "Internal", "galat_shabd", "galat shabd hai ye", "a/b/cdefghijkl", "landing"} {
		got := resolveAdminPath(bad)
		if got == bad || len(got) < 20 {
			t.Fatalf("%q mana hona chahiye tha, mila %q", bad, got)
		}
	}
	// Env na ho to har baar alag anumaan-na-lag-sakne wala raasta.
	a, b := resolveAdminPath(""), resolveAdminPath("")
	if a == b || len(a) < 20 {
		t.Fatalf("khud bane raaste alag aur lambe hone chahiye: %q %q", a, b)
	}
}

// Aam page par admin ka nishan nahi, gupt URL par hai, galat URL 404.
func TestStaticHandlerAdminPortal(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"),
		[]byte("<html><head><title>WapiX</title></head><body>dashboard</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("js"), 0o644); err != nil {
		t.Fatal(err)
	}
	landingDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(landingDir, "index.html"),
		[]byte("<html><head><title>WapiX</title></head><body>landing</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := staticHandler(dir, landingDir, "gupt-shabd-123456")

	cases := []struct {
		path       string
		want       int
		wantMarker bool
		wantBody   string
	}{
		{"/", http.StatusOK, false, "landing"},
		{"/dashboard", http.StatusOK, false, "dashboard"},
		{"/dashboard/", http.StatusOK, false, "dashboard"},
		{"/docs", http.StatusOK, false, "dashboard"},
		{"/gupt-shabd-123456", http.StatusOK, true, "dashboard"},
		{"/gupt-shabd-123456/", http.StatusOK, true, "dashboard"},
		{"/admin", http.StatusNotFound, false, ""},
		{"/galat-shabd-1234", http.StatusNotFound, false, ""},
		{"/index.html", http.StatusNotFound, false, ""},
		{"/assets/app.js", http.StatusOK, false, "js"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.want {
			t.Fatalf("%s: %d chahiye tha, mila %d", tc.path, tc.want, rec.Code)
		}
		if marker := strings.Contains(rec.Body.String(), "__WAPIX_ADMIN_PORTAL__"); marker != tc.wantMarker {
			t.Fatalf("%s: admin nishan %v chahiye tha, mila %v", tc.path, tc.wantMarker, marker)
		}
		if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
			t.Fatalf("%s: body me %q chahiye tha, mila %q", tc.path, tc.wantBody, rec.Body.String())
		}
	}
}

// Admin chunk file bina gupt raaste wali cookie ke nahi milni
// chahiye — customer main bundle se naam padh bhi le to admin ka
// roop public nahi hoga. Gupt raaste se aane ke baad milegi.
func TestAdminChunkNeedsSecretCookie(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"),
		[]byte("<html><head></head><body>dashboard</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Admin-AbCd1234.js", "AdminLogin-XyZ98765.js", "index-AbCd1234.js"} {
		if err := os.WriteFile(filepath.Join(dir, "assets", name), []byte("js"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := staticHandler(dir, t.TempDir(), "gupt-shabd-123456")
	get := func(path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		h.ServeHTTP(rec, req)
		return rec
	}
	// Bina cookie admin chunk band, aam chunk khula.
	for _, path := range []string{"/assets/Admin-AbCd1234.js", "/assets/AdminLogin-XyZ98765.js"} {
		if rec := get(path, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("%s bina cookie %d mila, 404 chahiye tha", path, rec.Code)
		}
	}
	if rec := get("/assets/index-AbCd1234.js", nil); rec.Code != http.StatusOK {
		t.Fatalf("aam chunk bina cookie %d mila, 200 chahiye tha", rec.Code)
	}
	// Galat cookie bhi band.
	bad := &http.Cookie{Name: adminChunkCookieName, Value: "anumaan-wala-mulya"}
	if rec := get("/assets/Admin-AbCd1234.js", bad); rec.Code != http.StatusNotFound {
		t.Fatalf("galat cookie par %d mila, 404 chahiye tha", rec.Code)
	}
	// Gupt raaste se cookie mile, phir chunk khule.
	rec := get("/gupt-shabd-123456", nil)
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == adminChunkCookieName {
			cookie = c
		}
	}
	if cookie == nil || cookie.Value == "" {
		t.Fatal("gupt raaste par admin chunk cookie nahi mili")
	}
	if rec := get("/assets/Admin-AbCd1234.js", cookie); rec.Code != http.StatusOK {
		t.Fatalf("sahi cookie par admin chunk %d mila, 200 chahiye tha", rec.Code)
	}
}

// Kamzor/placeholder admin key par chetaavni, sahi key par nahi.
func TestWeakAdminKeyWarning(t *testing.T) {
	if warn := weakAdminKeyWarning(placeholderAdminKey); warn == "" {
		t.Fatal("placeholder key par chetaavni chahiye thi")
	}
	if warn := weakAdminKeyWarning("chhoti"); warn == "" {
		t.Fatal("8 se chhoti key par chetaavni chahiye thi")
	}
	if warn := weakAdminKeyWarning("lambi-anumaan-na-lag-sakne-wali-key-123456"); warn != "" {
		t.Fatalf("sahi key par chetaavni nahi chahiye thi: %q", warn)
	}
}

// Security header har jawab par, CSP me admin nishan ka hash, landing
// par alag (inline-wali) CSP.
func TestSecurityHeaders(t *testing.T) {
	h := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/dashboard", nil))
	for header, want := range map[string]string{
		"X-Frame-Options":        "DENY",
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, chahiye %q", header, got, want)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "media-src 'self' blob:") ||
		!strings.Contains(csp, adminMarkerCSPHash()) ||
		!strings.Contains(csp, "frame-ancestors 'none'") ||
		strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("dashboard CSP galat: %q", csp)
	}
	// Nishan script ka hash CSP se mel khana chahiye, warna admin
	// page ka nishan browser rok dega.
	sum := sha256.Sum256([]byte(adminMarkerScript))
	wantHash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(csp, wantHash) {
		t.Fatalf("CSP me nishan hash %q nahi hai: %q", wantHash, csp)
	}

	for _, path := range []string{"/", "/landing/"} {
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, httptest.NewRequest("GET", path, nil))
		if got := rec2.Header().Get("Content-Security-Policy"); got != landingCSP {
			t.Fatalf("%s par landing CSP galat: %q", path, got)
		}
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest("GET", "/landing/", nil))
	if got := rec2.Header().Get("Content-Security-Policy"); got != landingCSP {
		t.Fatalf("landing CSP galat: %q", got)
	}
}

// Galat raasta anumaan static page par bhi rate limit se rukna
// chahiye, sahi gupt raasta phir bhi khulna chahiye.
func TestStaticGuessRateLimit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"),
		[]byte("<html><head></head><body>dashboard</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := staticHandler(dir, t.TempDir(), "gupt-shabd-123456")
	guess := func(path string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "198.51.100.24:1234" // doosre test se alag IP
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := guess("/anumaan-1"); code != http.StatusNotFound {
		t.Fatalf("pehle anumaan par 404 chahiye tha, mila %d", code)
	}
	last := 0
	for i := 0; i < 30; i++ {
		last = guess("/anumaan-x")
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("baar-baar anumaan par 429 chahiye tha, mila %d", last)
	}
	if code := guess("/gupt-shabd-123456"); code != http.StatusOK {
		t.Fatalf("sahi gupt raaste par 200 chahiye tha, mila %d", code)
	}
	// Assets/favicon anumaan nahi gine jaate.
	if looksLikePathGuess("/assets/app.js") || looksLikePathGuess("/favicon.ico") ||
		!looksLikePathGuess("/galat-shabd") {
		t.Fatal("looksLikePathGuess galat hai")
	}
}

// Admin password badla hai ya nahi — session band karne ka faisla.
func TestAdminPasswordChanged(t *testing.T) {
	hash, err := store.HashPassword("purana-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if adminPasswordChanged(hash, "purana-password-123") {
		t.Fatal("wahi password badla nahi maana jaana chahiye")
	}
	if !adminPasswordChanged(hash, "naya-password-456") {
		t.Fatal("naya password badla maana jaana chahiye")
	}
}

// clientIPForLog bhi XFF sirf bharosemand proxy par maanta hai.
func TestClientIPForLog(t *testing.T) {
	req := httptest.NewRequest("GET", "/galat", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := clientIPForLog(req); got != "10.0.0.1" {
		t.Fatalf("bina trust-proxy XFF nahi maanna chahiye tha, mila %q", got)
	}
	t.Setenv("WAPIX_TRUST_PROXY", "1")
	if got := clientIPForLog(req); got != "203.0.113.7" {
		t.Fatalf("trust-proxy par XFF maanna chahiye tha, mila %q", got)
	}
}
