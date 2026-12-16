package api

// Session checkpoint ke handler — malik apni WhatsApp pehchan ko
// passphrase-band file me nikaal sakta hai aur khali/band instance me
// wapas daal sakta hai (server badalne par dobara QR nahi).
//
// Ye malik ka kaam hai: instance-scoped key se dono band hain (403),
// kyunki checkpoint haath me hone ka matlab poori pehchan haath me hona hai.
// Passphrase aur file ka data kabhi log nahi hota.
//
// Roop (dashboard ke liye):
//   - export: POST {passphrase} -> 200 {filename, data, instance_id, phone}
//     jahan data band envelope JSON ka base64 hai; dashboard use filename
//     se file download kara de.
//   - import: POST {passphrase, data} (data wahi base64) -> 200 instanceJSON.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// checkpointMaxBody import body ki seema hai — checkpoint file base64 me
// aati hai, isliye aam 1 MiB wali decodeJSON seema yahan chhoti padegi.
const checkpointMaxBody = 96 << 20 // 96 MiB (64 MiB file ka base64 + passphrase)

// concurrencySlot bhaari kaam (badi file RAM me, PBKDF2 CPU) ki ek
// saath chalti ginti ki pakki seema hai. Seema bhari ho to intezaar
// nahi karaya jaata — 429 milta hai, taaki hamlaawar/naadaan grahak
// kataar me khade hokar bhi server ki memory/CPU na baandh sake.
// Rate limit (per-minute ginti) isse alag hai; ye ek-pal ki seema hai.
type concurrencySlot struct {
	ch chan struct{}
}

func newConcurrencySlot(n int) *concurrencySlot {
	return &concurrencySlot{ch: make(chan struct{}, n)}
}

// tryAcquire jagah ho to leta hai aur chhodne wala kaam deta hai;
// jagah na ho to ok=false (caller 429 dega). Chhodna ek hi baar
// asar karta hai, galti se do baar bulane par bhi seema nahi tootti.
func (c *concurrencySlot) tryAcquire() (release func(), ok bool) {
	select {
	case c.ch <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-c.ch }) }, true
	default:
		return nil, false
	}
}

// checkpointSlots: ek checkpoint import/export ek saath 96 MiB tak
// body + base64 khula roop + band/khula payload RAM me rakhta hai
// aur PBKDF2 (600k chakkar) CPU khaata hai. 2 ek saath kaafi hain —
// ye kabhi-kabhi ka malik-kaam hai, roz ka raasta nahi.
var checkpointSlots = newConcurrencySlot(2)

// tooManyHeavy bhaari-kaam ki seema bhari hone par 429 deta hai.
// Sandesh wahi hai jo rate limit par jaata hai — uska teen-bhasha
// anuvaad errors_i18n.go me pehle se hai.
func tooManyHeavy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusTooManyRequests, "rate limit poori ho gayi hai, thodi der baad koshish karein")
}

// checkpointGuard instance-scoped key ko rokta hai aur malik jaanchta hai.
func (s *server) checkpointGuard(w http.ResponseWriter, r *http.Request) (*store.Instance, bool) {
	if authFrom(r.Context()).instanceID != "" {
		writeError(w, http.StatusForbidden,
			"instance-scoped key se checkpoint nahi ho sakta — ye malik ka kaam hai, customer key use karein")
		return nil, false
	}
	return s.ownedInstance(w, r)
}

// checkpointError store ke checkpoint error ko sahi HTTP code me badalta hai.
func checkpointError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrCheckpointPassphraseShort),
		errors.Is(err, store.ErrCheckpointBadFile),
		errors.Is(err, store.ErrCheckpointBadPassphrase):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrCheckpointNoLink),
		errors.Is(err, store.ErrCheckpointNoSession),
		errors.Is(err, store.ErrCheckpointInstanceBusy),
		errors.Is(err, store.ErrCheckpointADJIDBound):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "instance nahi mila")
	default:
		writeError(w, http.StatusInternalServerError, "checkpoint ka kaam nahi ho paya")
	}
}

// exportCheckpoint POST /api/v1/instances/{id}/checkpoint/export
// Body: {passphrase}. Jawab: {filename, data (base64 envelope), instance_id, phone}.
func (s *server) exportCheckpoint(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.checkpointGuard(w, r)
	if !ok {
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	// Bhaari hissa (PBKDF2 + poora payload RAM me + base64 jawab)
	// seema ke andar hi chalega.
	release, ok := checkpointSlots.tryAcquire()
	if !ok {
		tooManyHeavy(w)
		return
	}
	defer release()
	data, err := s.deps.DB.ExportCheckpoint(r.Context(), inst.ID, body.Passphrase)
	if err != nil {
		// Passphrase kabhi log nahi — sirf instance aur wajah.
		log.Printf("api: checkpoint export fail (instance %s): %v", inst.ID, err)
		checkpointError(w, err)
		return
	}
	// File naam me number (ho to) aur samay — customer apni file pehchan sake.
	label := inst.Phone
	if label == "" && len(inst.ID) >= 8 {
		label = inst.ID[:8]
	}
	filename := "wapix-checkpoint-" + label + "-" +
		time.Now().UTC().Format("20060102-150405") + ".json"
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": inst.ID,
		"phone":       inst.Phone,
		"filename":    filename,
		"data":        base64.StdEncoding.EncodeToString(data),
	})
}

// importCheckpoint POST /api/v1/instances/{id}/checkpoint/import
// Body: {passphrase, data (base64 envelope)}. Jawab: instanceJSON
// (sthiti disconnected — health/restart connect karega).
func (s *server) importCheckpoint(w http.ResponseWriter, r *http.Request) {
	// Seema body padhne se pehle: 96 MiB tak ki body RAM me aati
	// hai, isliye jagah na ho to body chhue bina 429. (Auth isse
	// pehle middleware me ho chuka hai; malik-jaanch iske baad hai
	// aur halki hai.)
	release, ok := checkpointSlots.tryAcquire()
	if !ok {
		tooManyHeavy(w)
		return
	}
	defer release()
	inst, ok := s.checkpointGuard(w, r)
	if !ok {
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
		Data       string `json:"data"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, checkpointMaxBody)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "JSON body sahi nahi hai ya file bahut badi hai")
		return
	}
	raw, err := decodeCheckpointData(body.Data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "checkpoint data base64 me sahi nahi hai")
		return
	}
	if err := s.deps.DB.ImportCheckpoint(r.Context(), inst.ID, body.Passphrase, raw); err != nil {
		log.Printf("api: checkpoint import fail (instance %s): %v", inst.ID, err)
		checkpointError(w, err)
		return
	}
	// Purana client engine ki yaad se hatao, taaki agli Connect
	// import hui nayi pehchan load kare (purani pehchan na chale).
	if s.deps.Manager != nil {
		s.deps.Manager.CheckpointImported(r.Context(), inst.ID)
	}
	fresh, err := s.deps.DB.GetInstance(r.Context(), inst.ID)
	if err != nil || fresh == nil {
		log.Printf("api: checkpoint import ke baad instance padhna fail (instance %s): %v", inst.ID, err)
		writeError(w, http.StatusInternalServerError, "import ho gaya, par instance ki sthiti nahi mil payi")
		return
	}
	writeJSON(w, http.StatusOK, instanceJSON(fresh))
}

// decodeCheckpointData base64 data kholta hai — aam roop ke saath bina
// padding wala roop bhi chal jaata hai (dashboard jaisa bheje).
func decodeCheckpointData(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("data khali hai")
	}
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil {
		return raw, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}
