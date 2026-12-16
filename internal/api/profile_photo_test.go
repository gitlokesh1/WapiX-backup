package api

// Profile photo tests. Photo taiyaar karna
// (kataav/naap/prakar) bina DB chalta hai; poora raasta asal
// PostgreSQL maangta hai (WAPIX_TEST_DATABASE_URL set ho tabhi).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/queue"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

func testPhotoPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProcessProfilePhoto(t *testing.T) {
	out, err := processProfilePhoto(testPhotoPNG(t, 900, 500))
	if err != nil {
		t.Fatalf("sahi PNG ruk gayi: %v", err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "jpeg" || cfg.Width != 512 || cfg.Height != 512 {
		t.Fatalf("taiyaar photo galat: format=%s %dx%d err=%v", format, cfg.Width, cfg.Height, err)
	}
	// JPEG bhi chale.
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 100, 200)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := processProfilePhoto(jpg.Bytes()); err != nil {
		t.Fatalf("sahi JPEG ruk gayi: %v", err)
	}
	// GIF aur kachra dono rukein.
	var g bytes.Buffer
	_ = gif.Encode(&g, image.NewRGBA(image.Rect(0, 0, 10, 10)), nil)
	if _, err := processProfilePhoto(g.Bytes()); err == nil {
		t.Fatal("GIF chal gayi — sirf JPEG/PNG hona chahiye")
	}
	if _, err := processProfilePhoto([]byte("ye photo nahi hai")); err == nil {
		t.Fatal("kachra file chal gayi")
	}
}

// Photo ke jawab par lambi cache kabhi na lage — grahak ki photo
// ka pata har account ke liye ek hi hai, max-age se dusre account
// me pehle ki photo dikh jaati thi.
func TestWriteProfilePhotoCacheHeaders(t *testing.T) {
	photo := &store.ProfilePhoto{
		Data: []byte("jpeg-bytes"), Mime: "image/jpeg",
		UpdatedAt: time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC),
	}
	req := httptest.NewRequest("GET", "/api/v1/auth/profile/photo", nil)
	rec := httptest.NewRecorder()
	writeProfilePhoto(rec, req, photo)
	if rec.Code != 200 {
		t.Fatalf("status %d, chahiye 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("Cache-Control galat: %q — max-age se dusre account ki photo dikhegi", cc)
	}
	if v := rec.Header().Get("Vary"); v != "Authorization" {
		t.Fatalf("Vary galat: %q", v)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("ETag gayab hai")
	}
	// Wahi ETag dobara aaye to 304 — photo dobara nahi utarti.
	req2 := httptest.NewRequest("GET", "/api/v1/auth/profile/photo", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	writeProfilePhoto(rec2, req2, photo)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("ETag jaanch par status %d, chahiye 304", rec2.Code)
	}
}

func TestProfilePhotoAPIIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("DB khula nahi: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migration fail: %v", err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	customer, err := db.CreateCustomer(ctx, "Photo "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, customer.ID)
	inst, err := db.CreateInstance(ctx, customer.ID, "Dukaan")
	if err != nil {
		t.Fatal(err)
	}
	customerKey, _, err := db.CreateAPIKey(ctx, customer.ID, nil, "customer")
	if err != nil {
		t.Fatal(err)
	}
	scopedKey, _, err := db.CreateAPIKey(ctx, customer.ID, &inst.ID, "scoped")
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := db.CreateCustomer(ctx, "Stranger "+suffix, "starter", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, stranger.ID)
	strangerKey, _, err := db.CreateAPIKey(ctx, stranger.ID, nil, "stranger")
	if err != nil {
		t.Fatal(err)
	}

	wh := webhook.NewDispatcher(db)
	manager := session.New(db, &nakliEngine{}, wh, t.TempDir())
	handler := Handler(Deps{
		DB: db, Manager: manager, Queue: queue.NewWorker(db, manager, wh, 0),
		Webhook: wh, AdminKey: "test-admin-" + suffix,
		DefaultCustomerID: customer.ID, AdminPath: "test-path-" + suffix,
	})

	upload := func(path, token string, data []byte, name, mime string) (int, map[string]any, string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, name))
		hdr.Set("Content-Type", mime)
		part, _ := mw.CreatePart(hdr)
		_, _ = part.Write(data)
		_ = mw.Close()
		req := httptest.NewRequest("POST", path, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	do := func(method, path, token string) (int, map[string]any, string, http.Header) {
		req := httptest.NewRequest(method, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String(), rec.Header()
	}
	must := func(name string, got, want int, raw string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, chahiye %d — %s", name, got, want, raw)
		}
	}
	photoPath := "/api/v1/instances/" + inst.ID + "/profile-photo"

	// Photo na ho to GET 404; suchi me has_profile_photo=false.
	code, _, raw, _ := do("GET", photoPath, customerKey)
	must("photo bina GET", code, 404, raw)
	code, out, raw, _ := do("GET", "/api/v1/instances/"+inst.ID, customerKey)
	must("instance GET", code, 200, raw)
	if out["has_profile_photo"] != false {
		t.Fatalf("has_profile_photo false chahiye tha: %s", raw)
	}

	// Doosre ka instance: upload/GET/DELETE sab 404.
	code, _, raw = upload(photoPath, strangerKey, testPhotoPNG(t, 200, 200), "p.png", "image/png")
	must("doosre ka upload", code, 404, raw)
	// Scoped key se badlav nahi.
	code, _, raw = upload(photoPath, scopedKey, testPhotoPNG(t, 200, 200), "p.png", "image/png")
	must("scoped upload", code, 403, raw)
	// Galat prakar 400.
	code, _, raw = upload(photoPath, customerKey, []byte("kachra"), "p.txt", "text/plain")
	must("kachra upload", code, 400, raw)

	// Sahi upload, phir GET par JPEG + nosniff, suchi me flag.
	code, out, raw = upload(photoPath, customerKey, testPhotoPNG(t, 800, 600), "p.png", "image/png")
	must("upload", code, 200, raw)
	if out["has_profile_photo"] != true || out["profile_photo_updated_at"] == nil {
		t.Fatalf("upload jawab galat: %s", raw)
	}
	code, _, raw, hdr := do("GET", photoPath, customerKey)
	must("photo GET", code, 200, raw)
	if hdr.Get("Content-Type") != "image/jpeg" ||
		hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("photo header galat: %v", hdr)
	}
	code, _, raw, _ = do("GET", photoPath, strangerKey)
	must("doosre ka photo GET", code, 404, raw)
	code, out, raw, _ = do("GET", "/api/v1/instances", customerKey)
	must("suchi", code, 200, raw)
	list, _ := out["instances"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["has_profile_photo"] != true {
		t.Fatalf("suchi me photo flag galat: %s", raw)
	}

	// Hatana, phir GET 404; dobara hatana bhi safal.
	code, out, raw, _ = do("DELETE", photoPath, customerKey)
	must("photo hatana", code, 200, raw)
	if out["has_profile_photo"] != false {
		t.Fatalf("hatane ka jawab galat: %s", raw)
	}
	code, _, raw, _ = do("GET", photoPath, customerKey)
	must("hatane ke baad GET", code, 404, raw)
	code, _, raw, _ = do("DELETE", photoPath, customerKey)
	must("dobara hatana", code, 200, raw)

	// Do alag account, ek hi pata (/api/v1/auth/profile/photo):
	// har account ko apni photo mile, aur jawab par lambi cache
	// na ho — warna browser dusre account me pehle ki photo
	// dikha deta hai.
	mkSession := func(customerID, tag string) string {
		tok := sessionTokenPref + "photo-" + tag + "-" + suffix
		if err := db.CreateAuthSession(ctx, "customer", customerID, "",
			hashSessionToken(tok), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		return tok
	}
	tokA := mkSession(customer.ID, "a")
	tokB := mkSession(stranger.ID, "b")
	code, _, raw = upload("/api/v1/auth/profile/photo", tokA, testPhotoPNG(t, 300, 300), "a.png", "image/png")
	must("account A photo upload", code, 200, raw)
	code, _, raw = upload("/api/v1/auth/profile/photo", tokB, testPhotoPNG(t, 640, 200), "b.png", "image/png")
	must("account B photo upload", code, 200, raw)
	code, _, photoA, hdrA := do("GET", "/api/v1/auth/profile/photo", tokA)
	must("account A photo GET", code, 200, photoA)
	code, _, photoB, hdrB := do("GET", "/api/v1/auth/profile/photo", tokB)
	must("account B photo GET", code, 200, photoB)
	if photoA == photoB {
		t.Fatal("dono account ko ek hi photo mili — apni-apni honi chahiye")
	}
	for tag, hdr := range map[string]http.Header{"A": hdrA, "B": hdrB} {
		if cc := hdr.Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("account %s Cache-Control galat: %q", tag, cc)
		}
	}
}
