package api

// Profile photo: avatar par tap karke photo upload.
//
// Do jagah wahi vyavastha hai:
//   - Instance ki photo: /api/v1/instances/{id}/profile-photo
//     (GET photo, POST upload, DELETE hatana). Sirf malik ka
//     instance; doosre ka instance 404 dikhega. Instance-scoped
//     key se badlav nahi hota (naam badalne jaisa malik ka kaam).
//   - Grahak ki apni photo: /api/v1/auth/profile/photo — sirf
//     asal customer dashboard session, profile naam wale niyam.
//
// Photo suraksha: file 8 MB tak, sirf JPEG/PNG (dashboard crop
// karke JPEG bhejta hai), asal decode karke jaanch, beech se
// chaukor kataav, 512x512 tak chhoti karke dobara JPEG — isse
// EXIF/location jaisi chhupi jaankari bhi saaf ho jaati hai aur
// DB me kuch das KB hi rehte hain. Photo ke jawab par
// X-Content-Type-Options: nosniff aur private cache hai.

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

const (
	// Upload ki seema — phone ki photo aam taur par 2–5 MB hoti hai.
	profilePhotoMaxBytes = 8 << 20
	// Rakhi jaane wali photo ka aakaar (chaukor).
	profilePhotoSize = 512
	// Decode se pehle pixel seema — chhoti file me vishal tasveer
	// (decompression bomb) RAM na khaaye.
	profilePhotoMaxPixels = 40_000_000
)

// processProfilePhoto upload bytes ko jaanch-kar 512x512 JPEG
// banata hai. Galat prakar/naap par error milta hai; caller use
// teen-bhasha wale sandesh me badalta hai.
func processProfilePhoto(raw []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png") {
		return nil, errors.New("photo ka prakar sahi nahi hai")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		int64(cfg.Width)*int64(cfg.Height) > profilePhotoMaxPixels {
		return nil, errors.New("photo bahut badi hai")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("photo padh nahi paye")
	}
	// Beech se chaukor kataav — dashboard par gol kataav dikhta
	// hai, isliye kinare ka hissa waise bhi katna hai.
	b := img.Bounds()
	side := b.Dx()
	if b.Dy() < side {
		side = b.Dy()
	}
	x0 := b.Min.X + (b.Dx()-side)/2
	y0 := b.Min.Y + (b.Dy()-side)/2
	out := image.NewRGBA(image.Rect(0, 0, profilePhotoSize, profilePhotoSize))
	// Bilinear naap-badal — seedha aur saaf; 512x512 par kharcha
	// na ke barabar hai.
	for y := 0; y < profilePhotoSize; y++ {
		sy := float64(y0) + (float64(y)+0.5)*float64(side)/profilePhotoSize - 0.5
		for x := 0; x < profilePhotoSize; x++ {
			sx := float64(x0) + (float64(x)+0.5)*float64(side)/profilePhotoSize - 0.5
			out.Set(x, y, bilinearAt(img, sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func bilinearAt(img image.Image, sx, sy float64) color.Color {
	b := img.Bounds()
	x1 := int(sx)
	y1 := int(sy)
	if sx < float64(x1) {
		x1--
	}
	if sy < float64(y1) {
		y1--
	}
	fx := sx - float64(x1)
	fy := sy - float64(y1)
	clamp := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	px := func(x, y int) (float64, float64, float64) {
		r, g, bl, _ := img.At(
			clamp(x, b.Min.X, b.Max.X-1),
			clamp(y, b.Min.Y, b.Max.Y-1),
		).RGBA()
		return float64(r >> 8), float64(g >> 8), float64(bl >> 8)
	}
	r00, g00, b00 := px(x1, y1)
	r10, g10, b10 := px(x1+1, y1)
	r01, g01, b01 := px(x1, y1+1)
	r11, g11, b11 := px(x1+1, y1+1)
	mix := func(a, c, d, e float64) uint8 {
		v := a*(1-fx)*(1-fy) + c*fx*(1-fy) + d*(1-fx)*fy + e*fx*fy
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		return uint8(v + 0.5)
	}
	return color.RGBA{
		R: mix(r00, r10, r01, r11),
		G: mix(g00, g10, g01, g11),
		B: mix(b00, b10, b01, b11),
		A: 255,
	}
}

// readProfilePhotoUpload multipart "file" padhkar taiyaar JPEG
// deta hai. Galti par jawab likhkar (nil, false) lautata hai.
func readProfilePhotoUpload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, profilePhotoMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "photo file sahi nahi hai ya bahut badi hai")
		return nil, false
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "photo file zaroori hai")
		return nil, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, profilePhotoMaxBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "photo file padh nahi paye")
		return nil, false
	}
	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "photo file khali hai")
		return nil, false
	}
	if len(raw) > profilePhotoMaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "photo 8 MB se badi hai")
		return nil, false
	}
	photo, err := processProfilePhoto(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "photo JPEG ya PNG honi chahiye")
		return nil, false
	}
	return photo, true
}

// writeProfilePhoto photo ke bytes surakshit header ke saath
// bhejta hai. ETag badlav-samay se banta hai.
//
// Do NOT set max-age on the cache: grahak
// ki photo ka pata har account ke liye ek hi hai
// (/api/v1/auth/profile/photo), pehchan Authorization header se
// hoti hai. max-age ke saath browser dusre account me login karne
// par bhi pehle account ki cached photo dikha deta tha. no-cache
// se browser har baar ETag se jaanchta hai — wahi photo ho to 304,
// badli ho ya dusra account ho to nayi photo turant aati hai.
func writeProfilePhoto(w http.ResponseWriter, r *http.Request, photo *store.ProfilePhoto) {
	etag := `"` + strconv.FormatInt(photo.UpdatedAt.UnixNano(), 36) + `"`
	w.Header().Set("Content-Type", photo.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Vary", "Authorization")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(photo.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(photo.Data)
}

func profilePhotoJSON(updated *time.Time) map[string]any {
	out := map[string]any{"has_profile_photo": updated != nil}
	if updated != nil {
		out["profile_photo_updated_at"] = updated.UTC().Format(time.RFC3339)
	} else {
		out["profile_photo_updated_at"] = nil
	}
	return out
}

// --- Instance ki photo ---

func (s *server) getInstanceProfilePhoto(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	photo, err := s.deps.DB.GetInstanceProfilePhoto(r.Context(), inst.ID, inst.CustomerID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "profile photo nahi hai")
		return
	}
	if err != nil {
		log.Printf("api: instance photo padhna fail (%s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "profile photo nahi mil payi")
		return
	}
	writeProfilePhoto(w, r, photo)
}

func (s *server) uploadInstanceProfilePhoto(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "profile photo badalna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	photo, ok := readProfilePhotoUpload(w, r)
	if !ok {
		return
	}
	updated, err := s.deps.DB.SetInstanceProfilePhoto(
		r.Context(), inst.ID, inst.CustomerID, photo, "image/jpeg")
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: instance photo rakhna fail (%s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "profile photo nahi lag payi")
		return
	}
	writeJSON(w, http.StatusOK, profilePhotoJSON(&updated))
}

func (s *server) deleteInstanceProfilePhoto(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "profile photo hatana") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if err := s.deps.DB.DeleteInstanceProfilePhoto(r.Context(), inst.ID, inst.CustomerID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "instance nahi mila")
			return
		}
		log.Printf("api: instance photo hatana fail (%s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "profile photo nahi hat payi")
		return
	}
	writeJSON(w, http.StatusOK, profilePhotoJSON(nil))
}

// --- Grahak ki apni photo ---
//
// Profile naam wale hi niyam: sirf asal customer dashboard
// session; API key, admin session aur view-as nahi chalte.

func (s *server) customerPhotoSession(w http.ResponseWriter, r *http.Request) (string, bool) {
	token := sessionTokenFrom(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "login zaroori hai")
		return "", false
	}
	sess, err := s.deps.DB.LookupAuthSession(r.Context(), hashSessionToken(token))
	if err != nil || sess.Kind != "customer" || sess.ReadOnly {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return "", false
	}
	if s.maintenanceBlocked(w, r) {
		return "", false
	}
	return sess.CustomerID, true
}

func (s *server) getMyProfilePhoto(w http.ResponseWriter, r *http.Request) {
	customerID, ok := s.customerPhotoSession(w, r)
	if !ok {
		return
	}
	photo, err := s.deps.DB.GetCustomerProfilePhoto(r.Context(), customerID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "profile photo nahi hai")
		return
	}
	if err != nil {
		log.Printf("api: customer photo padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "profile photo nahi mil payi")
		return
	}
	writeProfilePhoto(w, r, photo)
}

func (s *server) uploadMyProfilePhoto(w http.ResponseWriter, r *http.Request) {
	customerID, ok := s.customerPhotoSession(w, r)
	if !ok {
		return
	}
	photo, ok := readProfilePhotoUpload(w, r)
	if !ok {
		return
	}
	updated, err := s.deps.DB.SetCustomerProfilePhoto(r.Context(), customerID, photo, "image/jpeg")
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
		return
	}
	if err != nil {
		log.Printf("api: customer photo rakhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "profile photo nahi lag payi")
		return
	}
	writeJSON(w, http.StatusOK, profilePhotoJSON(&updated))
}

func (s *server) deleteMyProfilePhoto(w http.ResponseWriter, r *http.Request) {
	customerID, ok := s.customerPhotoSession(w, r)
	if !ok {
		return
	}
	if err := s.deps.DB.DeleteCustomerProfilePhoto(r.Context(), customerID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "session khatm ho gaya hai, dobara login karein")
			return
		}
		log.Printf("api: customer photo hatana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "profile photo nahi hat payi")
		return
	}
	writeJSON(w, http.StatusOK, profilePhotoJSON(nil))
}
