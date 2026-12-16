// Command server WapiX gateway ka pravesh bindu hai.
//
// Ek hi Go program me sab hai: REST API, Session Manager, message Queue,
// Webhook dispatcher aur dashboard (web/dist). (docs/architecture.md)
//
// Env:
//   - DATABASE_URL          (zaroori) PostgreSQL ka pata
//   - PORT                  hosting (Render) ka diya port; mile to server
//     usi par sunta hai, WAPIX_ADDR se upar
//   - WAPIX_ADDR            sunne ka pata, default :8080
//   - WAPIX_ADMIN_KEY       admin key; isse default customer ke roop me API chalti hai
//   - WAPIX_ADMIN_EMAIL     admin login ka email; password ke
//     saath mile to pehla admin banta/taaza hota hai
//   - WAPIX_ADMIN_PASSWORD  admin login ka password (kam se kam 8 akshar)
//   - WAPIX_ADMIN_PATH      admin login ka gupt URL hissa (sirf
//     malik jaane; kam se kam 6 akshar, sirf a-z 0-9 -). Na dein to har boot par
//     anumaan-na-lag-sakne wala raasta khud banta hai aur log me
//     dikhta hai — pakka raasta chahiye to env me apna gupt shabd
//     rakhein. Aam login page par admin ka koi nishan nahi hai.
//   - WAPIX_SEND_INTERVAL_MS ek instance se do message ke beech ka antar, default 3000
//   - WAPIX_HEALTH_INTERVAL_SEC health monitor (zombie pakad + reconnect)
//     ka antar second me, default 60; 0 = band
//   - WAPIX_DEFAULT_CUSTOMER_ID  default customer ki ID (bootstrap ke baad ke
//     restart me admin key aur restart-connect ke liye)
//   - WAPIX_WEB_DIR         dashboard build ka folder, default web/dist
//   - WAPIX_MEDIA_DIR       upload media ka folder, default data/media
//   - WAPIX_LANDING_DIR     landing page ka folder, default landing
//     (root "/" par; purana /landing/ raasta bhi chalta hai,
//     dashboard /dashboard par hai)
//   - WAPIX_PUBLIC_URL      server ka public pata (jaise
//     https://wapix.example.com) — batch {{link}} click redirect
//     (/r/{token}) ke liye. Na dein to link asal roop me jayega
//     aur click nahi gina jayega.
//   - GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET
//     Google login ke liye; dono hon tabhi login page par
//     "Continue with Google" button dikhta hai. Google Console
//     me redirect URI <public pata>/api/v1/auth/google/callback
//     darj karein.
//   - WAPIX_TRUST_PROXY     1 ho to X-Forwarded-For/X-Forwarded-Proto
//     maane jaate hain — sirf tab rakhein jab server bharosemand proxy
//     (jaise Render) ke peeche ho, warna grahak jhootha header bhejkar
//     rate limit se bach sakta hai
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gitlokesh1/WapiX/internal/api"
	"github.com/gitlokesh1/WapiX/internal/batch"
	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/queue"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

// defaultInstanceLimit bootstrap customer (plan business) ki seema hai.
const defaultInstanceLimit = 20

func main() {
	if err := run(); err != nil {
		log.Fatalf("WapiX band ho gaya: %v", err)
	}
}

func run() error {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatalf("DATABASE_URL set nahi hai — PostgreSQL ka pata env me dein, jaise DATABASE_URL=postgres://user:pass@host:5432/wapix")
	}
	addr := listenAddr()
	adminPath := resolveAdminPath(os.Getenv("WAPIX_ADMIN_PATH"))
	adminKey := os.Getenv("WAPIX_ADMIN_KEY")
	if adminKey == "" {
		log.Printf("chetaavni: WAPIX_ADMIN_KEY set nahi hai, admin key se API nahi chalegi")
	} else if warn := weakAdminKeyWarning(adminKey); warn != "" {
		// Kamzor key par server band nahi hota (test key chhoti ho
		// sakti hai) — par chetaavni saaf dikhegi.
		log.Printf("chetaavni: %s", warn)
	}
	sendInterval := time.Duration(envIntOr("WAPIX_SEND_INTERVAL_MS", 3000)) * time.Millisecond

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return err
	}

	// db engine ke liye DeviceMap bhi hai — slot aur WhatsApp device
	// ki pehchan ka milan yahi se hota hai.
	eng, err := engine.NewWhatsmeow(databaseURL, db)
	if err != nil {
		return err
	}
	wh := webhook.NewDispatcher(db)
	manager := session.New(db, eng, wh, envOr("WAPIX_MEDIA_DIR", "data/media"))
	worker := queue.NewWorker(db, manager, wh, sendInterval)
	// Admin setting DB se: queue pause aur send interval restart
	// ke baad bhi wahi rahenge jo admin ne lagaye the. Send
	// interval me DB setting env default se jeet-ti hai.
	if paused, err := db.QueuePaused(ctx); err != nil {
		log.Printf("chetaavni: queue pause setting nahi mili: %v", err)
	} else if paused {
		worker.SetPaused(true)
		log.Printf("message kataar admin ne roki hui hai (paused) — resume admin panel se hoga")
	}
	if intervalMs, ok, err := db.SendIntervalMs(ctx); err != nil {
		log.Printf("chetaavni: send interval setting nahi mili: %v", err)
	} else if ok {
		worker.SetInterval(time.Duration(intervalMs) * time.Millisecond)
		log.Printf("send interval DB setting se: %d ms", intervalMs)
	}

	defaultCustomerID := bootstrap(ctx, db)
	bootstrapAdmin(ctx, db)

	// Batch (bulk) worker maujooda kataar se hi bhejta hai —
	// manager number-jaanch, typing presence aur auto-delete
	// (revoke) deta hai,
	// worker.Wake kataar ko turant jagata hai.
	batchWorker := batch.NewWorker(db, manager, manager, manager, worker.Wake)
	if publicURL := strings.TrimSpace(os.Getenv("WAPIX_PUBLIC_URL")); publicURL != "" {
		batchWorker.SetPublicBaseURL(publicURL)
	} else {
		log.Printf("chetaavni: WAPIX_PUBLIC_URL set nahi hai — batch link click nahi gina jayega")
	}
	go manager.Run(ctx)
	go worker.Run(ctx)
	go batchWorker.Run(ctx)
	// Health monitor: zombie session pakad + kate hue ka backoff
	// reconnect. 0 diya ho to band rahega.
	healthInterval := time.Duration(envIntOrAllowZero("WAPIX_HEALTH_INTERVAL_SEC", 60)) * time.Second
	if healthInterval > 0 {
		go manager.RunHealth(ctx, healthInterval)
	} else {
		log.Printf("health monitor band hai (WAPIX_HEALTH_INTERVAL_SEC=0)")
	}
	// Restart orchestration: saare customer ke session collect ->
	// shuffle -> spaced -> retry se uthenge.
	if ids, err := db.ListAllCustomerIDs(ctx); err == nil && len(ids) > 0 {
		go manager.RestartAll(ctx, ids)
	} else if defaultCustomerID != "" {
		go manager.RestartAll(ctx, []string{defaultCustomerID})
	} else {
		log.Printf("chetaavni: restart par uthane ke liye koi customer nahi mila")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// DB mare to "ok" jhooth hoga — platform restart hi nahi
		// karega. Halki ping jaanch, fail par 503.
		pctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(pctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "degraded",
				"service": "wapix",
				"time":    time.Now().UTC().Format(time.RFC3339),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "wapix",
			"time":    time.Now().UTC().Format(time.RFC3339),
		})
	})
	apiHandler := api.Handler(api.Deps{
		DB:                db,
		Manager:           manager,
		Queue:             worker,
		Batches:           batchWorker,
		Webhook:           wh,
		AdminKey:          adminKey,
		DefaultCustomerID: defaultCustomerID,
		AdminPath:         adminPath,
	})
	mux.Handle("/api/", apiHandler)
	// Batch link click redirect (public, token wala).
	mux.Handle("/r/", apiHandler)
	landingDir := envOr("WAPIX_LANDING_DIR", "landing")
	mux.Handle("/landing/", http.StripPrefix("/landing",
		http.FileServer(http.Dir(landingDir))))
	mux.Handle("/", staticHandler(envOr("WAPIX_WEB_DIR", "web/dist"), landingDir, adminPath))

	srv := &http.Server{
		Addr:    addr,
		Handler: securityHeaders(api.ErrorLanguage(mux)),
		// Header jaldi aana chahiye (slowloris band), par body ke
		// liye samay lamba hai: media upload 64 MB tak aur checkpoint
		// import 96 MB tak ja sakta hai, dheeme connection par bhi
		// wo pura hona chahiye. Idle keep-alive 2 minute me band.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("WapiX server sun raha hai: %s", addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case <-ctx.Done():
		log.Printf("band hone ka signal mila, shaant shutdown shuru")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP shutdown me gadbad: %v", err)
	}
	if err := manager.Close(); err != nil {
		log.Printf("engine band karne me gadbad: %v", err)
	}
	// Webhook kataar khaali karo: HTTP aur engine band ho chuke hain,
	// isliye naye event nahi aayenge; rakhe hue event 10s ke andar
	// bhejne ki koshish ho. DB abhi khula hai (defer se band hoga),
	// isliye delivery record bhi darj hote rahenge.
	whCtx, whCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := wh.Close(whCtx); err != nil {
		log.Printf("webhook kataar samay par khaali nahi hui: %v", err)
	}
	whCancel()
	log.Printf("WapiX band ho gaya")
	return nil
}

// bootstrap pehli baar chalne par default customer banata hai aur uski
// API key log me EK BAAR dikhata hai. Baad ke restart me customer pehle
// se hota hai; tab ID WAPIX_DEFAULT_CUSTOMER_ID se aati hai (store me
// customer suchi wala method nahi hai).
func bootstrap(ctx context.Context, db *store.DB) string {
	count, err := db.CountCustomers(ctx)
	if err != nil {
		log.Printf("chetaavni: customer ginna fail: %v", err)
		return os.Getenv("WAPIX_DEFAULT_CUSTOMER_ID")
	}
	if count > 0 {
		return os.Getenv("WAPIX_DEFAULT_CUSTOMER_ID")
	}

	customer, err := db.CreateCustomer(ctx, "Default", "business", defaultInstanceLimit)
	if err != nil {
		log.Printf("chetaavni: default customer banana fail: %v", err)
		return ""
	}
	plain, _, err := db.CreateAPIKey(ctx, customer.ID, nil, "bootstrap")
	if err != nil {
		log.Printf("chetaavni: bootstrap API key banana fail: %v", err)
		return customer.ID
	}
	log.Printf("============================================================")
	log.Printf("Pehli baar setup: default customer ban gaya (plan business, seema %d)", defaultInstanceLimit)
	log.Printf("Customer ID: %s", customer.ID)
	log.Printf("API key (sirf ek baar dikh rahi hai, sambhal kar rakhein): %s", plain)
	log.Printf("Restart ke liye env me rakhein: WAPIX_DEFAULT_CUSTOMER_ID=%s", customer.ID)
	log.Printf("============================================================")
	return customer.ID
}

// bootstrapAdmin env (WAPIX_ADMIN_EMAIL + WAPIX_ADMIN_PASSWORD) se
// pehla admin banata hai; har boot par password env wala hi lagta
// hai, taaki env badalkar password badla ja sake. Env na ho to
// kuch nahi hota — purani admin key wala raasta chalta rehta hai,
// koi band nahi hota.
//
// Password asal me badla ho to purane admin session saare band ho
// jaate hain — warna chori hua session password badalne ke baad bhi
// 7 din chalta rehta. Password wahi ho (aam restart) to session
// chalte rehte hain, har boot par logout nahi hota.
func bootstrapAdmin(ctx context.Context, db *store.DB) {
	email := store.NormalizeEmail(os.Getenv("WAPIX_ADMIN_EMAIL"))
	password := os.Getenv("WAPIX_ADMIN_PASSWORD")
	if email == "" && password == "" {
		return
	}
	if email == "" || len(password) < 8 {
		log.Printf("chetaavni: WAPIX_ADMIN_EMAIL aur WAPIX_ADMIN_PASSWORD (kam se kam 8 akshar) dono chahiye — admin login nahi bana")
		return
	}
	if len(password) > 72 {
		log.Printf("chetaavni: WAPIX_ADMIN_PASSWORD 72 byte se bada hai (bcrypt ki seema) — admin login nahi bana")
		return
	}
	// Pehle purana hash dekho — password badla hai ya nahi, yahi
	// tay karega ki session band karne hain ya nahi.
	existing, lookupErr := db.GetAdminByEmail(ctx, email)
	passwordChanged := false
	switch {
	case lookupErr == nil:
		passwordChanged = adminPasswordChanged(existing.PasswordHash, password)
	case errors.Is(lookupErr, store.ErrNotFound):
		// Pehla admin ban raha hai — band karne ko session hai hi nahi.
	default:
		// Jaanch hi nahi ho payi to suraksha ke liye badla maano.
		log.Printf("chetaavni: admin jaanch fail, session suraksha ke liye band honge: %v", lookupErr)
		passwordChanged = true
	}
	hash, err := store.HashPassword(password)
	if err != nil {
		log.Printf("chetaavni: admin password hash fail: %v", err)
		return
	}
	admin, err := db.UpsertAdmin(ctx, email, hash)
	if err != nil {
		log.Printf("chetaavni: admin banana fail: %v", err)
		return
	}
	if passwordChanged {
		revokeAdminSessions(ctx, db, admin.ID)
	}
	log.Printf("admin login tayyar hai: %s", email)
}

// adminPasswordChanged batata hai ki env wala password purane hash
// se alag hai ya nahi.
func adminPasswordChanged(existingHash, password string) bool {
	return !store.CheckPassword(existingHash, password)
}

// revokeAdminSessions is admin ke saare chalu session band karta hai.
func revokeAdminSessions(ctx context.Context, db *store.DB, adminID string) {
	tag, err := db.Pool().Exec(ctx, `
		UPDATE auth_sessions SET revoked_at = now()
		WHERE admin_id = $1 AND revoked_at IS NULL`, adminID)
	if err != nil {
		log.Printf("chetaavni: purane admin session band nahi hue: %v", err)
		return
	}
	if tag.RowsAffected() > 0 {
		log.Printf("admin password badla hai — %d purane admin session band kar diye", tag.RowsAffected())
	}
}

// placeholderAdminKey .env.example wali namuna key hai — asal
// deployment me ye reh jaaye to admin raasta sabke liye khula hai.
const placeholderAdminKey = "badal-kar-lambi-admin-key-rakhein"

// weakAdminKeyWarning kamzor admin key par chetaavni ka sandesh deta
// hai; key theek ho to khali string. Server is par band nahi hota.
func weakAdminKeyWarning(key string) string {
	switch {
	case key == placeholderAdminKey:
		return "WAPIX_ADMIN_KEY abhi .env.example wali namuna key hai — turant lambi, anumaan-na-lag-sakne wali key rakhein (openssl rand -hex 32), warna admin raasta sabke liye khula hai"
	case len(key) < 8:
		return "WAPIX_ADMIN_KEY bahut chhoti hai (8 akshar se kam) — lambi, anumaan-na-lag-sakne wali key rakhein (openssl rand -hex 32)"
	default:
		return ""
	}
}

// --- Security headers ---

// adminMarkerScript gupt raaste wale page me lagne wala chhota
// inline script hai. CSP me iska hash jaata hai, taaki inline script
// aam taur par band rahe par ye ek chale.
const adminMarkerScript = "window.__WAPIX_ADMIN_PORTAL__=true;"

func adminMarkerCSPHash() string {
	sum := sha256.Sum256([]byte(adminMarkerScript))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// dashboardCSP dashboard/API ke liye hai: sab kuch apne hi origin se.
// style me 'unsafe-inline' zaroori hai (Ant Design runtime par style
// lagata hai); script me sirf apni file aur admin nishan wala hash.
func dashboardCSP() string {
	return "default-src 'self'; " +
		"script-src 'self' " + adminMarkerCSPHash() + "; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; " +
		"media-src 'self' blob:; " +
		"font-src 'self' data:; " +
		"connect-src 'self'; " +
		"object-src 'none'; base-uri 'self'; form-action 'self'; " +
		"frame-ancestors 'none'"
}

// landingCSP landing page ke liye hai — wahan inline style/script
// page ke andar hi hai, isliye wahan 'unsafe-inline' chahiye.
// Landing par koi login/session nahi hota.
const landingCSP = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self' data:; " +
	"connect-src 'self'; object-src 'none'; base-uri 'self'; " +
	"form-action 'self'; frame-ancestors 'none'"

// securityHeaders har jawab par suraksha header lagata hai: page
// kisi aur site ke frame me nahi khulega (clickjacking band),
// browser content-type ka anumaan nahi lagayega, aur referrer me
// gupt raasta bahar nahi jayega.
func securityHeaders(next http.Handler) http.Handler {
	csp := dashboardCSP()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/landing/") || r.URL.Path == "/landing" {
			h.Set("Content-Security-Policy", landingCSP)
		} else {
			h.Set("Content-Security-Policy", csp)
		}
		next.ServeHTTP(w, r)
	})
}

// --- Gupt raasta anumaan: rate limit + log (static page taraf) ---

// guessLimiter per-IP galat-raasta koshish gin-ta hai: 15 minute me
// 20. Sahi gupt raasta isse kabhi nahi rukta — limit sirf 404 wale
// anumaan par lagti hai.
type guessLimiter struct {
	mu      sync.Mutex
	buckets map[string]*guessBucket
}

type guessBucket struct {
	tokens float64
	last   time.Time
}

var staticGuessRL = &guessLimiter{buckets: map[string]*guessBucket{}}

func (g *guessLimiter) allow(ip string) bool {
	const capacity = 20.0
	refill := capacity / (15 * time.Minute).Seconds()
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.buckets) > 10000 {
		for k, b := range g.buckets {
			if now.Sub(b.last) > 15*time.Minute {
				delete(g.buckets, k)
			}
		}
	}
	b, ok := g.buckets[ip]
	if !ok && len(g.buckets) >= 10000 {
		// Map ki pakki seema: naya IP tab tak roko jab tak
		// purane bucket na hatein (memory bandhi rahe).
		return false
	}
	if !ok {
		g.buckets[ip] = &guessBucket{tokens: capacity - 1, last: now}
		return true
	}
	b.tokens += now.Sub(b.last).Seconds() * refill
	if b.tokens > capacity {
		b.tokens = capacity
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// clientIPForLog anumaan-log/rate-limit ke liye grahak IP deta hai.
// X-Forwarded-For sirf WAPIX_TRUST_PROXY=1 par maana jaata hai
// (api/auth.go wala hi niyam).
func clientIPForLog(r *http.Request) string {
	if os.Getenv("WAPIX_TRUST_PROXY") == "1" {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			// AAKHRI pata hi bharosemand proxy ka joda hua hai;
			// pehla grahak khud jhootha bhej sakta hai (api
			// package wala hi niyam).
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

// looksLikePathGuess batata hai ki 404 wala raasta gupt-shabd anumaan
// jaisa hai ya nahi: ek hi hissa, bina file-extension ke (assets/
// favicon jaise raaste anumaan nahi gine jaate).
func looksLikePathGuess(path string) bool {
	seg := strings.Trim(path, "/")
	return seg != "" && !strings.Contains(seg, "/") && !strings.Contains(seg, ".")
}

// staticHandler landing aur dashboard (web/dist) serve karta hai.
//
//   - "/" par landing page — naya grahak pehle product dekhta hai.
//   - "/dashboard" par aam dashboard (customer login — admin ka
//     koi nishan nahi). "/docs" par bhi wahi dashboard API docs
//     dikhata hai.
//   - "/<gupt>" (WAPIX_ADMIN_PATH) par wahi dashboard admin
//     nishan ke saath, jisse admin login page khulta hai.
//   - Purana "/landing/" raasta mux me alag se chalta rehta hai,
//     isliye purane legal/landing link nahi tootte.
//   - Baaki har anjaan raaste par 404 — anumaan lagane wale ko
//     kuch nahi milta. (Dashboard ek hi page hai, isliye SPA
//     fallback ki zaroorat nahi hai.)
//
// Build na ho to saaf JSON jawab milta hai; API raaste yahan kabhi
// nahi aate.
func staticHandler(dir, landingDir, adminPath string) http.Handler {
	index := filepath.Join(dir, "index.html")
	indexHTML, err := os.ReadFile(index)
	if err != nil {
		log.Printf("dashboard build nahi mila (%s), sirf API chalegi", dir)
		indexHTML = nil
	}
	landingHTML, err := os.ReadFile(filepath.Join(landingDir, "index.html"))
	if err != nil {
		log.Printf("landing page nahi mili (%s), root par dashboard chalega", landingDir)
		landingHTML = nil
	}
	if indexHTML == nil && landingHTML == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": "dashboard build nahi hai, API /api/v1 par hai",
			})
		})
	}
	// Admin nishan sirf gupt raaste wale jawab me jaata hai —
	// aam page ke HTML me admin ka koi sanket nahi hota.
	var adminHTML []byte
	if indexHTML != nil {
		adminHTML = injectAdminMarker(indexHTML)
	}
	files := http.FileServer(http.Dir(dir))
	// Admin chunk (Admin-*.js / AdminLogin-*.js) sirf usi browser ko
	// milega jo gupt raaste se aaya ho — wahan ek cookie lagti hai
	// jiska mulya gupt shabd se banta hai, anumaan nahi lag sakta.
	// Customer main bundle se chunk ka naam padh bhi le to file
	// nahi milegi; admin ka roop public nahi hoga.
	chunkCookie := ""
	if adminPath != "" {
		sum := sha256.Sum256([]byte("wapix-admin-chunk:" + adminPath))
		chunkCookie = hex.EncodeToString(sum[:])
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			if landingHTML != nil {
				serveHTML(w, landingHTML)
			} else {
				serveHTML(w, indexHTML)
			}
		case r.URL.Path == "/dashboard" || r.URL.Path == "/dashboard/" ||
			r.URL.Path == "/docs" || r.URL.Path == "/docs/":
			// /docs customer ke API docs hain — bina login khule
			// hain, dashboard wahi page dikhata hai.
			if indexHTML == nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": "dashboard build nahi hai, API /api/v1 par hai",
				})
				return
			}
			serveHTML(w, indexHTML)
		case adminPath != "" && indexHTML != nil &&
			(r.URL.Path == "/"+adminPath || r.URL.Path == "/"+adminPath+"/"):
			http.SetCookie(w, &http.Cookie{
				Name:     adminChunkCookieName,
				Value:    chunkCookie,
				Path:     "/assets",
				MaxAge:   12 * 60 * 60,
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
			})
			serveHTML(w, adminHTML)
		default:
			// Asal file (assets aadi) ho to wahi do; na ho to 404.
			path := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
			if info, err := os.Stat(path); err == nil && !info.IsDir() &&
				r.URL.Path != "/index.html" {
				if isAdminChunk(filepath.Base(path)) {
					cookie, err := r.Cookie(adminChunkCookieName)
					if chunkCookie == "" || err != nil || cookie.Value != chunkCookie {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusNotFound)
						_ = json.NewEncoder(w).Encode(map[string]any{"error": "raasta nahi mila"})
						return
					}
				}
				files.ServeHTTP(w, r)
				return
			}
			if looksLikePathGuess(r.URL.Path) {
				ip := clientIPForLog(r)
				guess := r.URL.Path
				if len(guess) > 65 {
					guess = guess[:65]
				}
				if !staticGuessRL.allow(ip) {
					// Seema paar par log nahi (log-flood band);
					// pehli 20 koshish log ho chuki hain.
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "bahut zyada koshish ho gayi hai, thodi der baad aayein"})
					return
				}
				log.Printf("suraksha: galat raasta koshish (IP %s, raasta %q)", ip, guess)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "raasta nahi mila"})
		}
	})
}

// adminChunkCookieName gupt raaste se aane ka saboot hai — admin
// chunk file sirf isi cookie ke saath milti hai.
const adminChunkCookieName = "wapix_admin_chunk"

// isAdminChunk dashboard build ki admin wali JS file hai kya.
func isAdminChunk(name string) bool {
	return (strings.HasPrefix(name, "Admin-") || strings.HasPrefix(name, "AdminLogin-")) &&
		strings.HasSuffix(name, ".js")
}

func serveHTML(w http.ResponseWriter, html []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Login page kabhi cache na ho — gupt raaste wala roop aam
	// page ki jagah cache se na aa jaye.
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(html)
}

// injectAdminMarker index.html me admin nishan jodta hai, jisse
// dashboard ko pata chalta hai ki ye gupt raasta hai aur admin
// login page dikhana hai.
func injectAdminMarker(html []byte) []byte {
	marker := "<script>" + adminMarkerScript + "</script>"
	s := string(html)
	if i := strings.Index(s, "</head>"); i >= 0 {
		return []byte(s[:i] + marker + s[i:])
	}
	return []byte(marker + s)
}

// reservedAdminPaths sabse aam shabd hain jo gupt raasta nahi ban
// sakte. Iske alawa malik ka chuna shabd (6+ akshar) chalega.
var reservedAdminPaths = map[string]bool{
	"admin": true, "login": true, "dashboard": true,
	"api": true, "wapix": true, "landing": true,
	"docs": true, "health": true,
}

// resolveAdminPath env se gupt raasta tay karta hai. Env sahi ho
// (kam se kam 6 akshar, sirf a-z 0-9 -, sabse aam shabd nahi) to
// wahi; warna har boot par anumaan-na-lag-sakne wala raasta khud
// banta hai aur sirf server log me dikhta hai.
func resolveAdminPath(env string) string {
	seg := strings.Trim(strings.TrimSpace(env), "/")
	if seg != "" && validAdminPath(seg) {
		return seg
	}
	if seg != "" {
		log.Printf("chetaavni: WAPIX_ADMIN_PATH sahi nahi hai (kam se kam 6 akshar, sirf a-z 0-9 -, sabse aam shabd nahi) — is boot ke liye gupt raasta khud banaya ja raha hai")
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		// Randomness na mile to admin raasta band hi rakho —
		// anumaan lag sakne wala raasta kabhi mat banao.
		log.Printf("chetaavni: gupt admin raasta nahi ban paya, admin login is boot par band rahega")
		return ""
	}
	seg = "p-" + hex.EncodeToString(raw)
	log.Printf("admin login ka gupt raasta is boot ke liye: /%s (pakka raasta chahiye to WAPIX_ADMIN_PATH env me apna gupt shabd rakhein)", seg)
	return seg
}

func validAdminPath(seg string) bool {
	if len(seg) < 6 || reservedAdminPaths[seg] {
		return false
	}
	for _, c := range seg {
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// listenAddr sunne ka pata tay karta hai. Hosting (Render) PORT env
// deta hai aur server ko usi port par sunna hota hai, isliye PORT
// mile to wahi jeet-ta hai; warna WAPIX_ADDR, warna :8080.
func listenAddr() string {
	if port := os.Getenv("PORT"); port != "" {
		if n, err := strconv.Atoi(port); err == nil && n > 0 && n < 65536 {
			return ":" + port
		}
		log.Printf("chetaavni: PORT=%q sahi port nahi hai, WAPIX_ADDR chalega", port)
	}
	return envOr("WAPIX_ADDR", ":8080")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
		log.Printf("chetaavni: %s=%q sahi ank nahi hai, default %d chalega", key, v, fallback)
	}
	return fallback
}

// envIntOrAllowZero envIntOr jaisa hai, par 0 bhi sahi moolya hai
// (0 matlab band — jaise WAPIX_HEALTH_INTERVAL_SEC).
func envIntOrAllowZero(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
		log.Printf("chetaavni: %s=%q sahi ank nahi hai, default %d chalega", key, v, fallback)
	}
	return fallback
}
