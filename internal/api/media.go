package api

// Media / group / status / check-number endpoints
// (docs/architecture.md, Section 4.1; poora varnan docs/api.md me).
//
// Message wale saare endpoint queue se jate hain — jawab me message ID
// aur status "queued" milta hai, asal bhejna worker karta hai. Media do
// raaste se aa sakta hai: JSON me url, ya multipart upload (file field).
// Group/check ke seedhe kaam instance connected na ho to 409 dete
// hain; asal engine fail par 502 (detail sirf log me).

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/session"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// mediaRequest JSON aur multipart dono roop ka saajha aakar hai.
type mediaRequest struct {
	To       string `json:"to"`
	GroupID  string `json:"group_id"`
	Text     string `json:"text"`
	Caption  string `json:"caption"`
	Type     string `json:"type"` // image/video/document/audio
	URL      string `json:"url"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`

	// upload se aayi file (multipart) — disk par rakhi hui.
	uploadPath string
	uploadName string
	uploadMime string
}

func (mr *mediaRequest) caption() string {
	if mr.Caption != "" {
		return mr.Caption
	}
	return mr.Text
}

func (mr *mediaRequest) hasMedia() bool {
	return mr.URL != "" || mr.uploadPath != ""
}

// parseMediaRequest body padhta hai — multipart ho to file disk par
// rakhta hai, warna JSON. Galti par jawab likhkar false lautata hai.
func (s *server) parseMediaRequest(w http.ResponseWriter, r *http.Request) (*mediaRequest, bool) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		return s.parseMultipart(w, r)
	}
	var body mediaRequest
	if r.ContentLength > 0 && !decodeJSON(w, r, &body) {
		return nil, false
	}
	return &body, true
}

// mediaUploadSlots ek saath chalti multipart upload ki seema hai.
// Ek upload 64 MiB tak ki file disk par utaarta hai (aur chat copy
// me dobara padhta hai); bina seema ke ek saath kai bade upload
// disk/RAM/IO baandh dete. 4 ek saath aam grahak ke liye kaafi
// hain, usse zyada par 429 (thodi der baad dobara).
var mediaUploadSlots = newConcurrencySlot(4)

func (s *server) parseMultipart(w http.ResponseWriter, r *http.Request) (*mediaRequest, bool) {
	// Seema body padhne se pehle — jagah na ho to 64 MiB tak ki
	// body chhue bina 429.
	release, ok := mediaUploadSlots.tryAcquire()
	if !ok {
		tooManyHeavy(w)
		return nil, false
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, session.MaxMediaBytes+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "multipart body sahi nahi hai ya file bahut badi hai")
		return nil, false
	}
	// ParseMultipartForm badi file ko disk par asthayi file me
	// rakhta hai — kaam khatm hote hi saaf karo, warna har upload
	// ke saath temp file latki reh jayegi. (Asal upload ki copy
	// neeche media folder me alag se rakhi jaati hai.)
	defer r.MultipartForm.RemoveAll()
	body := &mediaRequest{
		To:       r.FormValue("to"),
		GroupID:  r.FormValue("group_id"),
		Text:     r.FormValue("text"),
		Caption:  r.FormValue("caption"),
		Type:     r.FormValue("type"),
		URL:      r.FormValue("url"),
		FileName: r.FormValue("file_name"),
		MimeType: r.FormValue("mime_type"),
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		// File nahi hai to URL wala raasta chalega (form fields se).
		return body, true
	}
	defer file.Close()

	dir := s.deps.Manager.MediaDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		log.Printf("api: media folder banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "upload rakhna fail")
		return nil, false
	}
	// File RAM me poori nahi utarti — seedha disk par behti hai
	// (64 MiB ki file ka RAM bojh nahi). Pehle 512 byte mime
	// pehchan ke liye alag rakhe jaate hain, phir wahi aage judte
	// hain. Seema se badi/khaali/adhoori file disk par nahi bachegi.
	head := make([]byte, 512)
	headLen, err := io.ReadFull(file, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		writeError(w, http.StatusBadRequest, "upload file padhna fail")
		return nil, false
	}
	head = head[:headLen]
	if headLen == 0 {
		writeError(w, http.StatusBadRequest, "upload file khali hai")
		return nil, false
	}
	name := randomName() + filepath.Ext(header.Filename)
	fullPath := filepath.Join(dir, name)
	dst, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		log.Printf("api: upload file banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "upload rakhna fail")
		return nil, false
	}
	written, copyErr := io.Copy(dst, io.MultiReader(
		bytes.NewReader(head),
		io.LimitReader(file, session.MaxMediaBytes+1-int64(headLen))))
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(fullPath)
		log.Printf("api: upload file likhna fail: %v %v", copyErr, closeErr)
		writeError(w, http.StatusInternalServerError, "upload rakhna fail")
		return nil, false
	}
	if written > session.MaxMediaBytes {
		_ = os.Remove(fullPath)
		writeError(w, http.StatusRequestEntityTooLarge, "media 64 MB se bada hai")
		return nil, false
	}
	body.uploadPath = name
	body.uploadName = header.Filename
	body.uploadMime = header.Header.Get("Content-Type")
	if body.uploadMime == "" || body.uploadMime == "application/octet-stream" {
		body.uploadMime = http.DetectContentType(head)
	}
	return body, true
}

func randomName() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// mediaTypeOf prakar tay karta hai: customer ne type diya ho to wahi
// (jaanch ke saath), warna mime se, warna file ke extension se.
func mediaTypeOf(req *mediaRequest) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(req.Type))
	switch t {
	case "image", "video", "document", "audio":
		return t, true
	case "":
		// neeche anumaan lagega
	default:
		return "", false
	}
	mimeType := firstNonEmpty(req.MimeType, req.uploadMime)
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image", true
	case strings.HasPrefix(mimeType, "video/"):
		return "video", true
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio", true
	}
	name := firstNonEmpty(req.FileName, req.uploadName, req.URL)
	if ext := strings.ToLower(filepath.Ext(strings.Split(name, "?")[0])); ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			switch {
			case strings.HasPrefix(mt, "image/"):
				return "image", true
			case strings.HasPrefix(mt, "video/"):
				return "video", true
			case strings.HasPrefix(mt, "audio/"):
				return "audio", true
			}
		}
	}
	return "document", true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ownChatJID instance ka apna chat JID deta hai (chat mirror ke
// from ke liye); phone pata na ho to khaali.
func ownChatJID(inst *store.Instance) string {
	if inst.Phone == "" {
		return ""
	}
	return store.ChatJIDFor(inst.Phone)
}

// enqueueQueued message kataar me daalkar 202 jawab deta hai.
func (s *server) enqueueQueued(w http.ResponseWriter, r *http.Request, inst *store.Instance, msg *store.Message) {
	if !s.checkCanSend(w, r, inst) {
		s.discardUpload(msg)
		return
	}
	if !s.messageRateAllow(r, inst, msg.IdempotencyKey != nil) {
		s.discardUpload(msg)
		writeError(w, http.StatusTooManyRequests, "is instance se message ki raftaar seema poori ho gayi hai")
		return
	}
	msg.FromJID = ownChatJID(inst)
	// Upload file ki chat copy: asal upload safal bhejne par
	// delete ho jaati hai, par chat me media dikhna chahiye —
	// isliye alag copy mediaDir/chat/ me banti hai jo cleanup
	// se bachi rehti hai. Status (story) chat me nahi aata,
	// uski copy bhi nahi banti. Copy fail ho to bhejna nahi
	// rukta, chat me sirf has_media false rahega.
	if msg.Kind != "status" && msg.MediaPath != "" {
		// Copy bhi bhaari IO hai — upload seema bhari ho to copy
		// chhod do (bhejna nahi rukta, chat me has_media false
		// rahega), server par bojh nahi badhega.
		if release, ok := mediaUploadSlots.tryAcquire(); ok {
			rel, err := s.copyUploadForChat(msg)
			release()
			if err != nil {
				log.Printf("api: upload ki chat copy fail (instance %s): %v", inst.ID, err)
			} else {
				msg.ChatMediaPath = rel
			}
		} else {
			log.Printf("api: upload seema bhari hai, chat copy chhodi gayi (instance %s)", inst.ID)
		}
	}
	// Idempotency-Key sirf sendMedia/sendGroup lagate hain —
	// status par key kabhi nahi aati, uska vyavhaar purana hi
	// rehta hai. Replay par purana message lautega, naya row
	// nahi banega.
	newMediaPath, newChatPath := msg.MediaPath, msg.ChatMediaPath
	var saved *store.Message
	var replay bool
	var err error
	if msg.IdempotencyKey != nil {
		saved, replay, err = s.deps.DB.EnqueueIdempotent(r.Context(), msg)
	} else {
		saved, err = s.deps.DB.Enqueue(r.Context(), msg)
	}
	if err != nil {
		s.discardUpload(msg)
		if msg.IdempotencyKey != nil {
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
		// Is baar ki upload file aur uski chat copy anath ho
		// gayi hain — purana message apni purani file se hi
		// jayega/gaya hai, isliye nayi dono saaf karo. Raaste
		// enqueue se pehle pakde the aur purane message ke
		// raaston se alag hon tabhi hat-te hain, taaki galti
		// se asal file kabhi na ude.
		discard := &store.Message{}
		if newMediaPath != saved.MediaPath {
			discard.MediaPath = newMediaPath
		}
		if newChatPath != saved.ChatMediaPath {
			discard.ChatMediaPath = newChatPath
		}
		s.discardUpload(discard)
		// Naya message bana hi nahi — rate-limit ki ginati
		// wapas, worker ko jagana bhi bekaar hai. Jawab
		// bilkul pehle jaisa, sirf replay header judta hai.
		s.messageRateRefund(inst)
		w.Header().Set("Idempotent-Replay", "true")
	} else if s.deps.Queue != nil {
		s.deps.Queue.Wake()
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"message_id":  saved.ID,
		"instance_id": inst.ID,
		"kind":        saved.Kind,
		"media_type":  saved.MediaType,
		"status":      "queued",
	})
}

// discardUpload kataar me na ja payi upload file hata deta hai —
// chat copy bani ho to wo bhi, warna anath file latki rahegi.
func (s *server) discardUpload(msg *store.Message) {
	if msg.MediaPath != "" {
		_ = os.Remove(filepath.Join(s.deps.Manager.MediaDir(), filepath.Base(msg.MediaPath)))
	}
	if msg.ChatMediaPath != "" {
		if full, ok := chatMediaFilePath(s.deps.Manager.MediaDir(), msg.ChatMediaPath); ok {
			_ = os.Remove(full)
		}
	}
}

// copyUploadForChat upload file ki copy mediaDir/chat/ me banata
// hai aur mediaDir ke saapeksh raasta (chat/<file>) lautata hai.
// Copy behti hui (stream) hoti hai — poori file RAM me nahi aati.
func (s *server) copyUploadForChat(msg *store.Message) (string, error) {
	dir := s.deps.Manager.MediaDir()
	src, err := os.Open(filepath.Join(dir, filepath.Base(msg.MediaPath)))
	if err != nil {
		return "", err
	}
	defer src.Close()
	chatDir := filepath.Join(dir, "chat")
	if err := os.MkdirAll(chatDir, 0o750); err != nil {
		return "", err
	}
	ext := strings.ToLower(filepath.Ext(filepath.Base(msg.MediaPath)))
	if len(ext) < 2 || len(ext) > 10 {
		ext = ""
	} else {
		for _, c := range ext[1:] {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				ext = ""
				break
			}
		}
	}
	name := randomName() + ext
	fullPath := filepath.Join(chatDir, name)
	dst, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return "", err
	}
	written, copyErr := io.Copy(dst, io.LimitReader(src, session.MaxMediaBytes+1))
	closeErr := dst.Close()
	if copyErr == nil && written > session.MaxMediaBytes {
		copyErr = io.ErrUnexpectedEOF // seema se badi copy aadhi nahi rakhi jaayegi
	}
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(fullPath)
		if copyErr != nil {
			return "", copyErr
		}
		return "", closeErr
	}
	return "chat/" + name, nil
}

// buildMediaMessage mediaRequest ko kataar wale Message me badalta hai.
func (s *server) buildMediaMessage(w http.ResponseWriter, inst *store.Instance, req *mediaRequest, kind, to string) (*store.Message, bool) {
	mediaType, ok := mediaTypeOf(req)
	if !ok {
		s.discardUpload(&store.Message{MediaPath: req.uploadPath})
		writeError(w, http.StatusBadRequest, "type image/video/document/audio me se ek hona chahiye")
		return nil, false
	}
	// Status sirf text/image/video hota hai — document/audio status
	// kataar me jaakar fail hone ke bajaye yahin 400 dega.
	if kind == "status" && mediaType != "image" && mediaType != "video" {
		s.discardUpload(&store.Message{MediaPath: req.uploadPath})
		writeError(w, http.StatusBadRequest, "status ka type sirf text, image ya video ho sakta hai")
		return nil, false
	}
	// Media URL enqueue se pehle jaancho — galat/private pata kataar
	// me jaakar der se fail na ho.
	if strings.TrimSpace(req.URL) != "" && !validPublicURL(req.URL) {
		s.discardUpload(&store.Message{MediaPath: req.uploadPath})
		writeError(w, http.StatusBadRequest, "media url sahi http/https public pata hona chahiye")
		return nil, false
	}
	return &store.Message{
		InstanceID: inst.ID,
		ToPhone:    to,
		Text:       req.caption(),
		Kind:       kind,
		MediaType:  mediaType,
		MediaURL:   strings.TrimSpace(req.URL),
		MediaPath:  req.uploadPath,
		FileName:   firstNonEmpty(req.FileName, req.uploadName),
		MimeType:   firstNonEmpty(req.MimeType, req.uploadMime),
	}, true
}

// writeIdempotentReplay media/group replay ka wahi 202 jawab
// deta hai jo enqueueQueued pehli baar deta hai (kind/media_type
// purane message se), sirf Idempotent-Replay header judta hai.
func writeIdempotentReplay(w http.ResponseWriter, inst *store.Instance, old *store.Message) {
	w.Header().Set("Idempotent-Replay", "true")
	writeJSON(w, http.StatusAccepted, map[string]any{
		"message_id":  old.ID,
		"instance_id": inst.ID,
		"kind":        old.Kind,
		"media_type":  old.MediaType,
		"status":      "queued",
	})
}

// sendMedia: POST /instances/{id}/messages/media
// JSON: {to, type, url, caption, file_name?, mime_type?}
// Multipart: file + to, type?, caption?
func (s *server) sendMedia(w http.ResponseWriter, r *http.Request) {
	// Key ki jaanch body/file padhne se pehle — galat key par
	// upload file disk par bache hi na.
	idemKey, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	// Replay body/upload padhne se pehle: purana message mile
	// to na upload file disk par utregi, na checkCanSend ka
	// 403 lagega (suspended customer par bhi), na rate-limit
	// ka token katega — wahi purana 202 lautega.
	if old, ok := s.idempotentReplay(w, r, inst, idemKey); !ok {
		return
	} else if old != nil {
		writeIdempotentReplay(w, inst, old)
		return
	}
	req, ok := s.parseMediaRequest(w, r)
	if !ok {
		return
	}
	to := strings.TrimSpace(req.To)
	if to == "" {
		s.discardUpload(&store.Message{MediaPath: req.uploadPath})
		writeError(w, http.StatusBadRequest, "to zaroori hai (number ya group JID)")
		return
	}
	if !validPhone(to) && !validGroupID(to) {
		s.discardUpload(&store.Message{MediaPath: req.uploadPath})
		writeError(w, http.StatusBadRequest, "to me number (desh-code ke saath, 7–15 ank) ya group JID (…@g.us) hona chahiye")
		return
	}
	if !req.hasMedia() {
		writeError(w, http.StatusBadRequest, "media ke liye url ya file upload zaroori hai")
		return
	}
	msg, ok := s.buildMediaMessage(w, inst, req, "media", to)
	if !ok {
		return
	}
	msg.IdempotencyKey = idemKey
	s.enqueueQueued(w, r, inst, msg)
}

// sendGroup: POST /instances/{id}/messages/group
// {group_id, text} ya media ke saath {group_id, type, url/file, caption}
func (s *server) sendGroup(w http.ResponseWriter, r *http.Request) {
	// Key ki jaanch body/file padhne se pehle — galat key par
	// upload file disk par bache hi na.
	idemKey, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	// Replay body/upload padhne se pehle, sendMedia ki tarah:
	// suspended par bhi purana 202, token nahi katega, upload
	// file disk par nahi utregi.
	if old, ok := s.idempotentReplay(w, r, inst, idemKey); !ok {
		return
	} else if old != nil {
		writeIdempotentReplay(w, inst, old)
		return
	}
	req, ok := s.parseMediaRequest(w, r)
	if !ok {
		return
	}
	groupID := strings.TrimSpace(firstNonEmpty(req.GroupID, req.To))
	if !validGroupID(groupID) {
		s.discardUpload(&store.Message{MediaPath: req.uploadPath})
		writeError(w, http.StatusBadRequest, "group_id …@g.us roop me zaroori hai (groups suchi se milega)")
		return
	}
	if req.hasMedia() {
		msg, ok := s.buildMediaMessage(w, inst, req, "group", groupID)
		if !ok {
			return
		}
		msg.IdempotencyKey = idemKey
		s.enqueueQueued(w, r, inst, msg)
		return
	}
	if strings.TrimSpace(req.caption()) == "" {
		writeError(w, http.StatusBadRequest, "group message ke liye text ya media zaroori hai")
		return
	}
	s.enqueueQueued(w, r, inst, &store.Message{
		InstanceID:     inst.ID,
		ToPhone:        groupID,
		Text:           req.caption(),
		Kind:           "group",
		IdempotencyKey: idemKey,
	})
}

// sendStatus: POST /instances/{id}/status
// {text} ya media ke saath {type, url/file, caption}
func (s *server) sendStatus(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	req, ok := s.parseMediaRequest(w, r)
	if !ok {
		return
	}
	if req.hasMedia() {
		msg, ok := s.buildMediaMessage(w, inst, req, "status", "status@broadcast")
		if !ok {
			return
		}
		s.enqueueQueued(w, r, inst, msg)
		return
	}
	if t := strings.ToLower(strings.TrimSpace(req.Type)); t != "" && t != "text" {
		writeError(w, http.StatusBadRequest, "status ka type sirf text, image ya video ho sakta hai")
		return
	}
	if strings.TrimSpace(req.caption()) == "" {
		writeError(w, http.StatusBadRequest, "status ke liye text ya media zaroori hai")
		return
	}
	s.enqueueQueued(w, r, inst, &store.Message{
		InstanceID: inst.ID,
		ToPhone:    "status@broadcast",
		Text:       req.caption(),
		Kind:       "status",
	})
}

// --- Check number ---

// checkNumber: GET /instances/{id}/check-number?phone=919876543210
func (s *server) checkNumber(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	phone := strings.TrimSpace(r.URL.Query().Get("phone"))
	if phone == "" {
		writeError(w, http.StatusBadRequest, "phone query zaroori hai, jaise ?phone=919876543210")
		return
	}
	if !validPhone(phone) {
		writeError(w, http.StatusBadRequest, "phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
		return
	}
	s.doCheckNumbers(w, r, inst, []string{phone})
}

// checkNumbers: POST /instances/{id}/check-number {phones: [...]}
func (s *server) checkNumbers(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	var body struct {
		Phones []string `json:"phones"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.Phones) == 0 {
		writeError(w, http.StatusBadRequest, "phones suchi khali hai")
		return
	}
	if len(body.Phones) > 100 {
		writeError(w, http.StatusBadRequest, "ek baar me zyada se zyada 100 number jaanch sakte hain")
		return
	}
	for _, phone := range body.Phones {
		if !validPhone(phone) {
			writeError(w, http.StatusBadRequest, "har number desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
			return
		}
	}
	s.doCheckNumbers(w, r, inst, body.Phones)
}

func (s *server) doCheckNumbers(w http.ResponseWriter, r *http.Request, inst *store.Instance, phones []string) {
	if !requireConnected(w, inst) {
		return
	}
	results, err := s.deps.Manager.CheckNumbers(r.Context(), inst.ID, phones)
	if err != nil {
		log.Printf("api: number jaanch fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "number jaanch nahi ho payi")
		return
	}
	out := make([]map[string]any, 0, len(results))
	for _, res := range results {
		out = append(out, map[string]any{
			"phone":       res.Phone,
			"is_whatsapp": res.IsIn,
			"jid":         res.JID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

// --- Group endpoints ---

func groupJSON(g engine.Group) map[string]any {
	return map[string]any{
		"id":                g.JID,
		"name":              g.Name,
		"topic":             g.Topic,
		"participant_count": g.ParticipantCount,
		"created_at":        g.CreatedAt,
	}
}

func memberJSON(m engine.GroupMember) map[string]any {
	return map[string]any{
		"jid":            m.JID,
		"phone":          m.Phone,
		"is_admin":       m.IsAdmin,
		"is_super_admin": m.IsSuperAdmin,
		"error_code":     m.ErrorCode,
	}
}

// validParticipants har sadasya number jaanchta hai; galat ho to 400.
func validParticipants(w http.ResponseWriter, participants []string) bool {
	for _, phone := range participants {
		if !validPhone(phone) {
			writeError(w, http.StatusBadRequest,
				"har participant number desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
			return false
		}
	}
	return true
}

// listGroups: GET /instances/{id}/groups
func (s *server) listGroups(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if !requireConnected(w, inst) {
		return
	}
	groups, err := s.deps.Manager.ListGroups(r.Context(), inst.ID)
	if err != nil {
		log.Printf("api: group suchi fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "group suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		out = append(out, groupJSON(g))
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out})
}

// createGroup: POST /instances/{id}/groups {name, participants: [number...]}
func (s *server) createGroup(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "group banana") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	var body struct {
		Name         string   `json:"name"`
		Participants []string `json:"participants"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "group ka name zaroori hai")
		return
	}
	if len([]rune(name)) > 25 {
		writeError(w, http.StatusBadRequest, "group ka name 25 akshar se bada nahi ho sakta")
		return
	}
	if !validParticipants(w, body.Participants) {
		return
	}
	if !requireConnected(w, inst) {
		return
	}
	group, err := s.deps.Manager.CreateGroup(r.Context(), inst.ID, name, body.Participants)
	if err != nil {
		log.Printf("api: group banana fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "group nahi ban paya")
		return
	}
	writeJSON(w, http.StatusCreated, groupJSON(*group))
}

// groupMembers: GET /instances/{id}/groups/{groupId}/members
func (s *server) groupMembers(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if !validGroupID(r.PathValue("groupId")) {
		writeError(w, http.StatusBadRequest, "groupId …@g.us roop me hona chahiye")
		return
	}
	if !requireConnected(w, inst) {
		return
	}
	members, err := s.deps.Manager.GroupMembers(r.Context(), inst.ID, r.PathValue("groupId"))
	if err != nil {
		log.Printf("api: group sadasya fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "group sadasya nahi mil paye")
		return
	}
	out := make([]map[string]any, 0, len(members))
	for _, m := range members {
		out = append(out, memberJSON(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": out})
}

// updateGroupParticipants: POST /instances/{id}/groups/{groupId}/participants
// {action: "add"|"remove", participants: [number...]}
func (s *server) updateGroupParticipants(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "group sadasya badalna") {
		return
	}
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	var body struct {
		Action       string   `json:"action"`
		Participants []string `json:"participants"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Action != "add" && body.Action != "remove" {
		writeError(w, http.StatusBadRequest, "action add ya remove hona chahiye")
		return
	}
	if len(body.Participants) == 0 {
		writeError(w, http.StatusBadRequest, "participants suchi khali hai")
		return
	}
	if !validGroupID(r.PathValue("groupId")) {
		writeError(w, http.StatusBadRequest, "groupId …@g.us roop me hona chahiye")
		return
	}
	if !validParticipants(w, body.Participants) {
		return
	}
	if !requireConnected(w, inst) {
		return
	}
	updated, err := s.deps.Manager.UpdateGroupParticipants(
		r.Context(), inst.ID, r.PathValue("groupId"), body.Participants, body.Action)
	if err != nil {
		log.Printf("api: sadasya badalna fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "sadasya nahi badal paye")
		return
	}
	out := make([]map[string]any, 0, len(updated))
	for _, m := range updated {
		out = append(out, memberJSON(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": out})
}

// groupInviteLink: GET /instances/{id}/groups/{groupId}/invite-link
// Sirf maujooda link deta hai — GET se kuch badalta nahi. Purana
// link band karke naya banana POST .../invite-link/reset se hota hai.
func (s *server) groupInviteLink(w http.ResponseWriter, r *http.Request) {
	if reset, _ := strconv.ParseBool(r.URL.Query().Get("reset")); reset {
		writeError(w, http.StatusBadRequest,
			"invite link reset GET se nahi hota — POST /invite-link/reset use karein")
		return
	}
	s.doGroupInviteLink(w, r, false)
}

// groupInviteLinkReset: POST /instances/{id}/groups/{groupId}/invite-link/reset
// Purana invite link band karke naya banata hai.
func (s *server) groupInviteLinkReset(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "group invite link badalna") {
		return
	}
	s.doGroupInviteLink(w, r, true)
}

func (s *server) doGroupInviteLink(w http.ResponseWriter, r *http.Request, reset bool) {
	inst, ok := s.ownedInstance(w, r)
	if !ok {
		return
	}
	if !validGroupID(r.PathValue("groupId")) {
		writeError(w, http.StatusBadRequest, "groupId …@g.us roop me hona chahiye")
		return
	}
	if !requireConnected(w, inst) {
		return
	}
	link, err := s.deps.Manager.GroupInviteLink(r.Context(), inst.ID, r.PathValue("groupId"), reset)
	if err != nil {
		log.Printf("api: invite link fail (instance %s): %v", inst.ID, err)
		engineError(w, err, "invite link nahi mil paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"group_id":    r.PathValue("groupId"),
		"invite_link": link,
	})
}
