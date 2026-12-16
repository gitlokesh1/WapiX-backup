package api

// Batch (bulk) bhejna + opt-out suchi: schedule, quiet hours,
// seema, preset, number rotation, media/link rotation, sequence,
// auto-delete, retry, auto-stop. Delivery-settings field settings
// ke andar aate hain aur jawab ki settings me wapas jaate hain.
//
// Contract (dashboard isi par bana hai):
//   POST /api/v1/batches            batch banao (201)
//   GET  /api/v1/batches            apne batch ki suchi
//   GET  /api/v1/batches/{id}       batch + recipient report
//   POST /api/v1/batches/{id}/pause | /resume | /cancel
//   POST /api/v1/batches/estimate   {count, settings} -> anumaan
//   POST /api/v1/batches/test       ek test message kataar me
//   GET/POST/DELETE /api/v1/optouts opt-out suchi
//
// Asal bhejna internal/batch worker maujooda messages kataar se
// karta hai; yahan sirf jaanch, malik ki pehchan aur jawab hai.
// Customer sirf apne instance/batch dekhega — doosre ka 404.
// Instance-scoped key sirf apne instance ke batch chhu sakti hai;
// opt-out suchi customer-wide hai, isliye scoped key se band hai.

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/batch"
	"github.com/gitlokesh1/WapiX/internal/store"
)

const (
	maxBatchRecipients = 10000
	maxBatchTemplates  = 50
	// Batch body aam 1 MB se bada ho sakta hai (10000 recipient
	// + vars) — seema 16 MB hai, usse bada JSON 400 dega.
	maxBatchBodyBytes = 16 << 20
)

// batchJSON batch ka contract wala aakar hai (extra field
// dashboard ke kaam ke hain, contract wale saare maujood hain).
func batchJSON(bt *store.Batch) map[string]any {
	settings := bt.Settings
	store.NormalizeBatchSettings(&settings, bt.InstanceID)
	return map[string]any{
		"id":               bt.ID,
		"instance_id":      bt.InstanceID,
		"instance_ids":     settings.InstanceIDs,
		"name":             bt.Name,
		"status":           bt.Status,
		"total":            bt.Total,
		"sent":             bt.Sent,
		"failed":           bt.Failed,
		"skipped":          bt.Skipped,
		"pending":          bt.Pending,
		"messages":         bt.Messages,
		"settings":         settings,
		"scheduled_at":     bt.ScheduledAt,
		"stop_reason":      bt.StopReason,
		"wait_reason":      bt.WaitReason,
		"parent_batch_id":  bt.ParentBatchID,
		"estimate_seconds": bt.EstimateSeconds,
		"created_at":       bt.CreatedAt,
		"updated_at":       bt.UpdatedAt,
		"completed_at":     bt.CompletedAt,
	}
}

// validBatchSettings settings ki seema jaanchta hai.
func validBatchSettings(s store.BatchSettings) bool {
	return s.TypingSeconds >= 0 && s.TypingSeconds <= 60 &&
		s.DelayMinSeconds >= 0 && s.DelayMinSeconds <= 3600 &&
		s.DelayMaxSeconds >= 0 && s.DelayMaxSeconds <= 3600 &&
		s.DelayMinSeconds <= s.DelayMaxSeconds &&
		s.BatchSize >= 0 && s.BatchSize <= maxBatchRecipients &&
		s.RestSeconds >= 0 && s.RestSeconds <= 86400
}

// validateBatchDeliverySettings delivery settings jaanchta hai; galat ho to
// grahak ko dikhne wala karan lautata hai (teenon bhasha
// errors_i18n me hain).
func validateBatchDeliverySettings(s store.BatchSettings) (string, bool) {
	switch s.Preset {
	case "", "safe", "normal", "fast":
	default:
		return "preset safe, normal ya fast hona chahiye", false
	}
	if strings.TrimSpace(s.ScheduledAt) != "" {
		if _, err := time.Parse(time.RFC3339, strings.TrimSpace(s.ScheduledAt)); err != nil {
			return "scheduled_at sahi samay (RFC3339) hona chahiye", false
		}
	}
	q := s.QuietHours
	if q.StartHour < 0 || q.StartHour > 23 || q.EndHour < 0 || q.EndHour > 23 {
		return "quiet_hours ke ghante 0 se 23 ke beech hone chahiye", false
	}
	if q.Enabled {
		if q.StartHour == q.EndHour {
			return "quiet_hours ka start_hour aur end_hour alag hone chahiye", false
		}
		tz := q.Timezone
		if tz == "" {
			tz = "UTC"
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return "quiet_hours ka timezone sahi nahi hai", false
		}
	}
	if s.HourlyLimit < 0 || s.HourlyLimit > 100000 ||
		s.DailyLimit < 0 || s.DailyLimit > 100000 {
		return "hourly_limit aur daily_limit 0 se 100000 ke beech hone chahiye", false
	}
	if len(s.InstanceIDs) > 50 {
		return "ek batch me zyada se zyada 50 instance ho sakte hain", false
	}
	switch s.Media.Type {
	case "", "image", "video", "document":
	default:
		return "media type image, video ya document hona chahiye", false
	}
	if s.Media.URL != "" && !validPublicURL(s.Media.URL) {
		return "media url sahi http/https public pata hona chahiye", false
	}
	if len(s.MediaURLs) > 50 {
		return "media_urls me zyada se zyada 50 url ho sakte hain", false
	}
	for _, u := range s.MediaURLs {
		if !validPublicURL(u) {
			return "media url sahi http/https public pata hona chahiye", false
		}
	}
	if len(s.Links) > 50 {
		return "links me zyada se zyada 50 link ho sakte hain", false
	}
	for _, u := range s.Links {
		if !validPublicURL(u) {
			return "links me har link sahi http/https public pata hona chahiye", false
		}
	}
	if len(s.Sequence) > 20 {
		return "sequence me zyada se zyada 20 kadam ho sakte hain", false
	}
	for _, step := range s.Sequence {
		if step.GapSeconds < 0 || step.GapSeconds > 3600 {
			return "sequence ke gap_seconds 0 se 3600 ke beech hone chahiye", false
		}
		switch step.Type {
		case "text":
			if strings.TrimSpace(step.Text) == "" {
				return "sequence ke text kadam me text zaroori hai", false
			}
		case "media":
			if !validPublicURL(step.MediaURL) {
				return "media url sahi http/https public pata hona chahiye", false
			}
		default:
			return "sequence kadam ka type text ya media hona chahiye", false
		}
	}
	if s.AutoDeleteSeconds < 0 || s.AutoDeleteSeconds > 604800 {
		return "auto_delete_seconds 0 se 604800 ke beech hona chahiye", false
	}
	if s.RetryCount < 0 || s.RetryCount > 10 ||
		s.RetryDelaySeconds < 0 || s.RetryDelaySeconds > 86400 {
		return "retry_count 0 se 10 aur retry_delay_seconds 0 se 86400 ke beech hone chahiye", false
	}
	if s.AutoStopFailPercent < 0 || s.AutoStopFailPercent > 100 ||
		s.AutoStopMinSent < 0 || s.AutoStopMinSent > 10000 {
		return "auto_stop_fail_percent 0 se 100 aur auto_stop_min_sent 0 se 10000 ke beech hone chahiye", false
	}
	return "", true
}

func decodeBatchJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBatchBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "JSON body sahi nahi hai ya file bahut badi hai")
		return false
	}
	return true
}

// ownedInstanceByID body me aaye instance_id ke liye malik
// jaanch hai (ownedInstance URL wale id ke liye hai). Na mile ya
// doosre ka ho — 404.
func (s *server) ownedInstanceByID(w http.ResponseWriter, r *http.Request, id string) (*store.Instance, bool) {
	auth := authFrom(r.Context())
	if auth.instanceID != "" && auth.instanceID != id {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return nil, false
	}
	inst, err := s.deps.DB.GetInstance(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: instance padhna fail (%s): %v", id, err)
		writeError(w, http.StatusInternalServerError, "instance nahi mil paya")
		return nil, false
	}
	if err != nil || inst == nil || inst.CustomerID != auth.customerID {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return nil, false
	}
	return inst, true
}

// ownedBatch batch laata hai aur malik jaanchta hai. Scoped key
// sirf apne instance ke batch dekhegi. Na mile/doosre ka — 404.
func (s *server) ownedBatch(w http.ResponseWriter, r *http.Request) (*store.Batch, bool) {
	auth := authFrom(r.Context())
	bt, err := s.deps.DB.GetBatchForCustomer(r.Context(), auth.customerID, r.PathValue("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("api: batch padhna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return nil, false
	}
	if err != nil || bt == nil {
		writeError(w, http.StatusNotFound, "batch nahi mila")
		return nil, false
	}
	if auth.instanceID != "" {
		owned := false
		for _, id := range bt.InstanceIDs {
			if id == auth.instanceID {
				owned = true
			}
		}
		if !owned && auth.instanceID != bt.InstanceID {
			writeError(w, http.StatusNotFound, "batch nahi mila")
			return nil, false
		}
	}
	return bt, true
}

func (s *server) wakeBatchWorker() {
	if s.deps.Batches != nil {
		s.deps.Batches.Wake()
	}
}

// createBatch: POST /api/v1/batches
func (s *server) createBatch(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	var body struct {
		InstanceID  string   `json:"instance_id"`
		InstanceIDs []string `json:"instance_ids"`
		Name        string   `json:"name"`
		Recipients  []struct {
			Phone string         `json:"phone"`
			Name  string         `json:"name"`
			Vars  map[string]any `json:"vars"`
		} `json:"recipients"`
		Messages []string            `json:"messages"`
		Settings store.BatchSettings `json:"settings"`
	}
	if !decodeBatchJSON(w, r, &body) {
		return
	}
	// Number rotation: settings.instance_ids pehle, phir upar
	// wala instance_ids, phir akela instance_id. instance_id
	// diya ho aur suchi me na ho to wo pehla number hoga.
	settings := body.Settings
	// Sirf preset_name diya ho to save kiya preset load hoga
	// (settings + messages); poori settings ke saath preset_name
	// diya ho to batch banne par preset save/taaza hoga.
	presetLoaded := false
	if settingsOnlyPresetName(settings) {
		// Sirf preset_name matlab "save kiya preset load karo".
		// Preset na mile to chup-chaap default settings par batch
		// chalana galat hai (naam me galti par grahak ko pata hi
		// nahi chalega) — saaf 404 do. Scoped key preset chhu hi
		// nahi sakti.
		if scopedForbidden(w, r, "batch preset load karna") {
			return
		}
		preset, err := s.deps.DB.GetBatchPreset(r.Context(),
			auth.customerID, strings.TrimSpace(settings.PresetName))
		if err != nil || preset == nil {
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				log.Printf("api: batch preset load fail: %v", err)
				writeError(w, http.StatusInternalServerError, "batch nahi ban paya")
				return
			}
			writeError(w, http.StatusNotFound, "batch preset nahi mila")
			return
		}
		settings = preset.Settings
		if len(body.Messages) == 0 {
			body.Messages = preset.Messages
		}
		presetLoaded = true
	}
	instanceIDs := settings.InstanceIDs
	if len(instanceIDs) == 0 {
		instanceIDs = body.InstanceIDs
	}
	firstID := strings.TrimSpace(body.InstanceID)
	seenInst := map[string]bool{}
	resolvedIDs := []string{}
	if firstID != "" {
		resolvedIDs = append(resolvedIDs, firstID)
		seenInst[firstID] = true
	}
	for _, id := range instanceIDs {
		id = strings.TrimSpace(id)
		if id == "" || seenInst[id] {
			continue
		}
		seenInst[id] = true
		resolvedIDs = append(resolvedIDs, id)
	}
	if len(resolvedIDs) == 0 {
		writeError(w, http.StatusNotFound, "instance nahi mila")
		return
	}
	if len(resolvedIDs) > 50 {
		writeError(w, http.StatusBadRequest, "ek batch me zyada se zyada 50 instance ho sakte hain")
		return
	}
	var inst *store.Instance
	for _, id := range resolvedIDs {
		owned, ok := s.ownedInstanceByID(w, r, id)
		if !ok {
			return
		}
		if inst == nil {
			inst = owned
		}
	}
	settings.InstanceIDs = resolvedIDs
	name := strings.TrimSpace(body.Name)
	if len([]rune(name)) > 120 {
		writeError(w, http.StatusBadRequest, "batch ka naam 120 akshar se bada nahi ho sakta")
		return
	}
	if len(body.Recipients) == 0 {
		writeError(w, http.StatusBadRequest, "recipients suchi khali hai")
		return
	}
	if len(body.Recipients) > maxBatchRecipients {
		writeError(w, http.StatusBadRequest, "ek batch me zyada se zyada 10000 recipient ho sakte hain")
		return
	}
	if len(body.Messages) > maxBatchTemplates {
		writeError(w, http.StatusBadRequest, "ek batch me zyada se zyada 50 message template ho sakte hain")
		return
	}
	for _, m := range body.Messages {
		if strings.TrimSpace(m) == "" {
			writeError(w, http.StatusBadRequest, "har message template khali nahi hona chahiye")
			return
		}
	}
	if !validBatchSettings(settings) {
		writeError(w, http.StatusBadRequest, "settings sahi nahi hain — typing 0–60, delay 0–3600 (min max se bada nahi), batch_size 0–10000, rest 0–86400 second rakhein")
		return
	}
	if reason, ok := validateBatchDeliverySettings(settings); !ok {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	if reason, ok := validateBatchMessageSettings(settings, body.Messages); !ok {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	if !batchHasContent(body.Messages, settings) {
		writeError(w, http.StatusBadRequest, "messages suchi khali hai")
		return
	}
	// Preset khali delay/batch/rest bharata hai; grahak ki di
	// setting nahi badalti. Jawab me bhari hui setting jayegi.
	batch.ApplyPreset(&settings)
	if settings.QuietHours.Enabled && settings.QuietHours.Timezone == "" {
		settings.QuietHours.Timezone = "UTC"
	}
	var scheduledAt *time.Time
	if strings.TrimSpace(settings.ScheduledAt) != "" {
		t, _ := time.Parse(time.RFC3339, strings.TrimSpace(settings.ScheduledAt))
		scheduledAt = &t
		settings.ScheduledAt = t.Format(time.RFC3339)
	}
	store.NormalizeBatchSettings(&settings, inst.ID)
	if !s.checkCanSend(w, r, inst) {
		return
	}

	// Opt-out jaanch ek query me; galat number / dohra / opt-out
	// recipient skipped darj hoga, poora batch nahi rukega.
	phones := make([]string, 0, len(body.Recipients))
	for _, rec := range body.Recipients {
		if phone, ok := store.NormalizePhone(rec.Phone); ok {
			phones = append(phones, phone)
		}
	}
	optouts, err := s.deps.DB.OptedOutPhones(r.Context(), auth.customerID, phones)
	if err != nil {
		log.Printf("api: batch opt-out jaanch fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi ban paya")
		return
	}
	in := make([]store.BatchRecipient, 0, len(body.Recipients))
	for _, rec := range body.Recipients {
		in = append(in, store.BatchRecipient{
			Phone: rec.Phone, Name: rec.Name, Vars: rec.Vars,
		})
	}
	recipients := batch.PrepareRecipients(in, settings.Dedupe, optouts)
	for i := range recipients {
		if recipients[i].Status == "pending" &&
			!batch.SegmentMatches(settings, &recipients[i]) {
			recipients[i].Status = "skipped"
			recipients[i].Error = "segment_mismatch"
		}
	}
	pending := 0
	for _, rec := range recipients {
		if rec.Status == "pending" {
			pending++
		}
	}
	if body.Messages == nil {
		body.Messages = []string{}
	}
	bt, err := s.deps.DB.CreateBatch(r.Context(), &store.Batch{
		CustomerID:      auth.customerID,
		InstanceID:      inst.ID,
		InstanceIDs:     resolvedIDs,
		Name:            name,
		Messages:        body.Messages,
		Settings:        settings,
		ScheduledAt:     scheduledAt,
		EstimateSeconds: batch.EstimateSeconds(pending, settings),
	}, recipients)
	if err != nil {
		log.Printf("api: batch banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi ban paya")
		return
	}
	// preset_name ke saath poori settings aayi hon to preset
	// save/taaza karo (load wale raaste par dobara nahi).
	if !presetLoaded && strings.TrimSpace(settings.PresetName) != "" &&
		!scopedKey(r) {
		if _, _, err := s.deps.DB.SaveBatchPreset(r.Context(),
			auth.customerID, strings.TrimSpace(settings.PresetName),
			settings, body.Messages); err != nil {
			log.Printf("api: batch preset save fail: %v", err)
		}
	}
	s.wakeBatchWorker()
	writeJSON(w, http.StatusCreated, batchJSON(bt))
}

// scopedKey batata hai request instance-scoped key se aayi hai.
func scopedKey(r *http.Request) bool {
	return authFrom(r.Context()).instanceID != ""
}

// listBatches: GET /api/v1/batches
func (s *server) listBatches(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	batches, err := s.deps.DB.ListBatchesForCustomer(r.Context(), auth.customerID, auth.instanceID)
	if err != nil {
		log.Printf("api: batch suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(batches))
	for i := range batches {
		out = append(out, batchJSON(&batches[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"batches": out})
}

// getBatch: GET /api/v1/batches/{id} — batch + recipient report.
func (s *server) getBatch(w http.ResponseWriter, r *http.Request) {
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	recipients, err := s.deps.DB.ListBatchRecipients(r.Context(), bt.ID)
	if err != nil {
		log.Printf("api: batch report fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	links, _ := s.deps.DB.ListBatchLinks(r.Context(), bt.ID)
	clicksByRecipient := map[string]int{}
	for _, l := range links {
		clicksByRecipient[l.RecipientID] += l.Clicks
	}
	report := make([]map[string]any, 0, len(recipients))
	for _, rec := range recipients {
		report = append(report, map[string]any{
			"phone":       rec.Phone,
			"name":        rec.Name,
			"status":      rec.Status,
			"error":       rec.Error,
			"sent_at":     rec.SentAt,
			"instance_id": rec.InstanceID,
			"attempts":    rec.Attempts,
			"variant":     rec.Variant,
			"clicks":      clicksByRecipient[rec.ID],
			"replied_at":  rec.RepliedAt,
		})
	}
	out := batchJSON(bt)
	out["recipients"] = report
	out["clicks"] = clicksJSON(bt.ID, links)
	if bt.Settings.Kind == "poll" {
		votes, _ := s.deps.DB.ListBatchPollVotes(r.Context(), bt.ID)
		out["poll_results"] = pollResultsJSON(bt, votes)
	}
	if bt.Settings.ABTest {
		out["ab_results"] = abResultsJSON(recipients, links)
	}
	writeJSON(w, http.StatusOK, out)
}

// batchAction pause/resume/cancel ka saajha raasta hai. Galat
// sthiti par 409 — jaise completed batch pause nahi hoga.
func (s *server) batchAction(w http.ResponseWriter, r *http.Request, action string) {
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	var from []string
	var to, conflict string
	switch action {
	case "pause":
		from, to = []string{"running", "scheduled"}, "paused"
		conflict = "batch is sthiti me pause nahi ho sakta"
	case "resume":
		// Paused ya auto-stopped batch resume hoga; schedule
		// bhavishya me ho to wapas scheduled.
		from, to = []string{"paused", "stopped"}, "running"
		if bt.ScheduledAt != nil && bt.Sent == 0 && bt.Failed == 0 &&
			time.Now().Before(*bt.ScheduledAt) {
			to = "scheduled"
		}
		conflict = "batch is sthiti me resume nahi ho sakta"
	case "cancel":
		from, to = []string{"running", "paused", "scheduled", "stopped", "awaiting_approval"}, "cancelled"
		conflict = "batch is sthiti me cancel nahi ho sakta"
	}
	changed, err := s.deps.DB.SetBatchStatus(r.Context(), bt.ID, from, to)
	if err != nil {
		log.Printf("api: batch %s fail: %v", action, err)
		writeError(w, http.StatusInternalServerError, "batch ki sthiti nahi badal payi")
		return
	}
	if !changed {
		writeError(w, http.StatusConflict, conflict)
		return
	}
	if action == "cancel" {
		// Pending saare skipped (cancelled). 'sending' wala
		// kataar me hai — worker uska nateeja darj karke
		// band karega; kataar wala message rokne ki koshish
		// bhi worker hi karega.
		if _, err := s.deps.DB.SkipPendingBatchRecipients(r.Context(), bt.ID, "cancelled"); err != nil {
			log.Printf("api: cancel par pending skip fail: %v", err)
		}
		if _, err := s.deps.DB.CancelBatchFollowups(r.Context(), bt.ID); err != nil {
			log.Printf("api: cancel par followup band fail: %v", err)
		}
	}
	auditAction := map[string]string{
		"pause": "paused", "resume": "resumed", "cancel": "cancelled",
	}[action]
	s.auditBatch(r, bt, auditAction, map[string]any{"status": to})
	s.wakeBatchWorker()
	fresh, err := s.deps.DB.GetBatch(r.Context(), bt.ID)
	if err != nil {
		log.Printf("api: batch taaza sthiti fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	writeJSON(w, http.StatusOK, batchJSON(fresh))
}

func (s *server) pauseBatch(w http.ResponseWriter, r *http.Request) {
	s.batchAction(w, r, "pause")
}

func (s *server) resumeBatch(w http.ResponseWriter, r *http.Request) {
	s.batchAction(w, r, "resume")
}

func (s *server) cancelBatch(w http.ResponseWriter, r *http.Request) {
	s.batchAction(w, r, "cancel")
}

// estimateBatch: POST /api/v1/batches/estimate {count, settings}
func (s *server) estimateBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Count    int                 `json:"count"`
		Settings store.BatchSettings `json:"settings"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Count < 0 || body.Count > 100000 {
		writeError(w, http.StatusBadRequest, "count 0 se 100000 ke beech hona chahiye")
		return
	}
	if !validBatchSettings(body.Settings) {
		writeError(w, http.StatusBadRequest, "settings sahi nahi hain — typing 0–60, delay 0–3600 (min max se bada nahi), batch_size 0–10000, rest 0–86400 second rakhein")
		return
	}
	if reason, ok := validateBatchDeliverySettings(body.Settings); !ok {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	if reason, ok := validateBatchMessageSettings(body.Settings, []string{"x", "y"}); !ok {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	batch.ApplyPreset(&body.Settings)
	store.NormalizeBatchSettings(&body.Settings, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"estimate_seconds": batch.EstimateSeconds(body.Count, body.Settings),
		"settings":         body.Settings,
	})
}

// testBatchMessage: POST /api/v1/batches/test — ek test message
// maujooda send raaste (kataar) se. Opt-out number par test bhi
// nahi jayega.
func (s *server) testBatchMessage(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	var body struct {
		InstanceID string `json:"instance_id"`
		Phone      string `json:"phone"`
		Message    string `json:"message"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	inst, ok := s.ownedInstanceByID(w, r, strings.TrimSpace(body.InstanceID))
	if !ok {
		return
	}
	phone, valid := store.NormalizePhone(body.Phone)
	if strings.TrimSpace(body.Message) == "" || strings.TrimSpace(body.Phone) == "" {
		writeError(w, http.StatusBadRequest, "phone aur message dono zaroori hain")
		return
	}
	if !valid {
		writeError(w, http.StatusBadRequest, "phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
		return
	}
	optedOut, err := s.deps.DB.IsOptedOut(r.Context(), auth.customerID, phone)
	if err != nil {
		log.Printf("api: test opt-out jaanch fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message queue me nahi ja paya")
		return
	}
	if optedOut {
		writeError(w, http.StatusForbidden, "ye number opt-out suchi me hai — use message nahi bheja ja sakta")
		return
	}
	if !s.checkCanSend(w, r, inst) {
		return
	}
	if !s.messageRateAllow(r, inst, false) {
		writeError(w, http.StatusTooManyRequests, "is instance se message ki raftaar seema poori ho gayi hai")
		return
	}
	msg, err := s.deps.DB.Enqueue(r.Context(), &store.Message{
		InstanceID: inst.ID,
		ToPhone:    phone,
		Text:       body.Message,
		Kind:       "text",
		FromJID:    ownChatJID(inst),
	})
	if err != nil {
		log.Printf("api: test message kataar me dalna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "message queue me nahi ja paya")
		return
	}
	if s.deps.Queue != nil {
		s.deps.Queue.Wake()
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"message_id":  msg.ID,
		"instance_id": inst.ID,
		"status":      "queued",
	})
}

// --- Opt-out suchi ---

func optoutJSON(o *store.Optout) map[string]any {
	return map[string]any{
		"phone":      o.Phone,
		"source":     o.Source,
		"created_at": o.CreatedAt,
	}
}

// listOptouts: GET /api/v1/optouts
func (s *server) listOptouts(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "opt-out suchi dekhna") {
		return
	}
	auth := authFrom(r.Context())
	optouts, err := s.deps.DB.ListOptouts(r.Context(), auth.customerID)
	if err != nil {
		log.Printf("api: opt-out suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "opt-out suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(optouts))
	for i := range optouts {
		out = append(out, optoutJSON(&optouts[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"optouts": out})
}

// addOptout: POST /api/v1/optouts {phone}
func (s *server) addOptout(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "opt-out suchi badalna") {
		return
	}
	auth := authFrom(r.Context())
	var body struct {
		Phone string `json:"phone"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	phone, valid := store.NormalizePhone(body.Phone)
	if !valid {
		writeError(w, http.StatusBadRequest, "phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
		return
	}
	o, created, err := s.deps.DB.AddOptout(r.Context(), auth.customerID, phone, "manual")
	if err != nil {
		log.Printf("api: opt-out jodna fail: %v", err)
		writeError(w, http.StatusInternalServerError, "opt-out nahi jud paya")
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, optoutJSON(o))
}

// deleteOptout: DELETE /api/v1/optouts {phone} — body na bhej
// sakein to ?phone= bhi chalega.
func (s *server) deleteOptout(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "opt-out suchi badalna") {
		return
	}
	auth := authFrom(r.Context())
	raw := strings.TrimSpace(r.URL.Query().Get("phone"))
	if raw == "" && r.ContentLength > 0 {
		var body struct {
			Phone string `json:"phone"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		raw = body.Phone
	}
	phone, valid := store.NormalizePhone(raw)
	if !valid {
		writeError(w, http.StatusBadRequest, "phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)")
		return
	}
	deleted, err := s.deps.DB.DeleteOptout(r.Context(), auth.customerID, phone)
	if err != nil {
		log.Printf("api: opt-out hatana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "opt-out nahi hat paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"phone":   phone,
		"deleted": deleted,
	})
}
