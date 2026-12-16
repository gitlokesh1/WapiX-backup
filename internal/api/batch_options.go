package api

// Batch message options and actions: kind (poll/voice/location/contact/sticker/
// status), group mention, bhasha template, naam photo, link
// preview/click, segment, repeat, followup, A/B test, preset,
// recipient seema, approval — aur naye endpoint:
//
//   POST   /api/v1/batches/{id}/copy      batch ki copy
//   PATCH  /api/v1/batches/{id}           chalte batch me badlav
//   POST   /api/v1/batches/{id}/approve   approval wala batch chalao
//   GET    /api/v1/batches/{id}/report.csv
//   GET    /api/v1/batches/{id}/clicks    link click ginati
//   GET    /api/v1/batches/{id}/audit     batch audit
//   GET/POST/DELETE /api/v1/batch-presets
//   GET    /r/{token}                    link redirect (public)
//
// Poll vote report GET /batches/{id} ke poll_results me aata hai.

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/batch"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// hasLanguageMessage batata hai language_messages me koi bhara
// message hai ya nahi — khali chaabi ({en:"",hi:"",zh:""}, jo
// dashboard hamesha bhejta hai) bhara nahi maana jayega.
func hasLanguageMessage(s store.BatchSettings) bool {
	for _, text := range s.LanguageMessages {
		if strings.TrimSpace(text) != "" {
			return true
		}
	}
	return false
}

// validateBatchMessageSettings message settings jaanchta hai; galat ho to
// grahak ko dikhne wala karan lautata hai (teenon bhasha
// errors_i18n me hain).
func validateBatchMessageSettings(s store.BatchSettings, messages []string) (string, bool) {
	kind := s.Kind
	if kind == "" {
		kind = "text"
	}
	switch kind {
	case "text", "poll", "voice", "location", "contact", "sticker", "status":
	default:
		return "kind text, poll, voice, location, contact, sticker ya status hona chahiye", false
	}
	if len(s.Sequence) > 0 && kind != "text" {
		return "sequence ke saath kind text hi ho sakta hai", false
	}
	switch kind {
	case "poll":
		if strings.TrimSpace(s.Poll.Question) == "" {
			return "poll ka sawal zaroori hai", false
		}
		if len(s.Poll.Options) < 2 || len(s.Poll.Options) > 12 {
			return "poll me 2 se 12 option hone chahiye", false
		}
		seen := map[string]bool{}
		for _, o := range s.Poll.Options {
			o = strings.TrimSpace(o)
			if o == "" || seen[strings.ToLower(o)] {
				return "poll ke option khali ya dohre nahi hone chahiye", false
			}
			// Option me {{var}} bharne par har recipient ka option
			// alag hoga aur vote ginati settings ke option se
			// nahi milegi — chup-chaap vote ghumne se achha hai
			// saaf mana karna. Sawal me {{name}} chalega.
			if strings.Contains(o, "{{") {
				return "poll ke option me {{var}} nahi chalega", false
			}
			seen[strings.ToLower(o)] = true
		}
	case "voice":
		if !validPublicURL(s.VoiceURL) {
			return "voice_url sahi http/https public pata hona chahiye", false
		}
	case "location":
		if s.Location.Lat < -90 || s.Location.Lat > 90 ||
			s.Location.Lng < -180 || s.Location.Lng > 180 {
			return "location ke lat -90 se 90 aur lng -180 se 180 ke beech hone chahiye", false
		}
		// 0,0 matlab location diya hi nahi (dashboard bhi yahi
		// rokta hai) — samundar ke beech ka pin bhejna galti hai.
		if s.Location.Lat == 0 && s.Location.Lng == 0 {
			return "location ke lat aur lng dono zaroori hain", false
		}
	case "contact":
		if strings.TrimSpace(s.Contact.Name) == "" {
			return "contact ka naam zaroori hai", false
		}
		if _, ok := store.NormalizePhone(s.Contact.Phone); !ok {
			return "contact ka phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)", false
		}
	case "sticker":
		if !validPublicURL(s.StickerURL) {
			return "sticker_url sahi http/https public pata hona chahiye", false
		}
	case "status":
		switch s.Status.Type {
		case "", "text":
			if strings.TrimSpace(s.Status.Text) == "" && len(messages) == 0 &&
				!hasLanguageMessage(s) {
				return "status ka text zaroori hai", false
			}
		case "image", "video":
			if !validPublicURL(s.Status.MediaURL) {
				return "status ka media_url sahi http/https public pata hona chahiye", false
			}
		default:
			return "status type text, image ya video hona chahiye", false
		}
		if s.Status.MediaURL != "" && !validPublicURL(s.Status.MediaURL) {
			return "status ka media_url sahi http/https public pata hona chahiye", false
		}
	}
	if kind != "text" && (s.Media.URL != "" || len(s.MediaURLs) > 0) {
		return "media sirf kind text ke saath chalega", false
	}
	if s.NameImage && kind != "text" {
		return "name_image sirf kind text ke saath chalega", false
	}
	// Jo setting is combination me chup-chaap ignore ho jaati
	// thi, wo ab saaf error degi — grahak ko lage nahi ki
	// setting lag gayi jabki message me uska asar hi nahi tha.
	if len(s.Sequence) > 0 {
		if s.NameImage {
			return "name_image sequence ke saath nahi chalega", false
		}
		if s.Media.URL != "" || len(s.MediaURLs) > 0 {
			return "media sequence ke saath nahi chalega — media kadam sequence me hi jodein", false
		}
		if hasLanguageMessage(s) {
			return "language_messages sequence ke saath nahi chalega", false
		}
	}
	if hasLanguageMessage(s) && kind != "text" && kind != "status" {
		return "language_messages sirf kind text ya status ke saath chalega", false
	}
	if s.GroupMentions && kind != "text" && kind != "voice" {
		return "group_mentions sirf kind text ya voice ke saath chalega", false
	}
	for lang := range s.LanguageMessages {
		switch lang {
		case "en", "hi", "zh":
		default:
			return "language_messages me sirf en, hi, zh bhasha ho sakti hai", false
		}
		// Khali message galti nahi hai — dashboard teeno chaabi
		// bhejta hai, bhari hui hi chalti hai (normalize khali
		// hata deta hai).
	}
	if len([]rune(s.SegmentLabel)) > 64 {
		return "segment_label 64 akshar se bada nahi ho sakta", false
	}
	switch s.Repeat.Every {
	case "":
	case "daily", "weekly", "monthly":
		if _, _, err := batch.ParseRepeatTime(s.Repeat.Time); err != nil {
			return "repeat ka time HH:MM roop me hona chahiye", false
		}
		if s.Repeat.Timezone != "" {
			if _, err := time.LoadLocation(s.Repeat.Timezone); err != nil {
				return "repeat ka timezone sahi nahi hai", false
			}
		}
		if s.Repeat.Day < 0 || s.Repeat.Day > 31 {
			return "repeat ka day 1 se 31 ke beech hona chahiye", false
		}
	default:
		return "repeat every daily, weekly ya monthly hona chahiye", false
	}
	if len(s.Followup.AfterDays) > 10 {
		return "followup me zyada se zyada 10 kadam ho sakte hain", false
	}
	if len(s.Followup.AfterDays) > 0 {
		if len(s.Followup.Messages) == 0 ||
			len(s.Followup.Messages) > len(s.Followup.AfterDays) {
			return "followup ke messages after_days ke barabar ya kam hone chahiye", false
		}
		prev := 0
		for _, d := range s.Followup.AfterDays {
			if d < 1 || d > 365 || d <= prev {
				return "followup ke after_days 1 se 365 ke beech badhte kram me hone chahiye", false
			}
			prev = d
		}
		for _, m := range s.Followup.Messages {
			if strings.TrimSpace(m) == "" {
				return "followup ka har message khali nahi hona chahiye", false
			}
		}
	} else if len(s.Followup.Messages) > 0 {
		return "followup ke liye after_days zaroori hai", false
	}
	if s.ABTest {
		if len(messages) < 2 {
			return "ab_test ke liye kam se kam 2 message template chahiye", false
		}
		if hasLanguageMessage(s) || len(s.Sequence) > 0 {
			return "ab_test language_messages ya sequence ke saath nahi chalega", false
		}
		if kind != "text" {
			return "ab_test sirf kind text ke saath chalega", false
		}
	}
	if len([]rune(s.PresetName)) > 80 {
		return "preset ka naam 80 akshar se bada nahi ho sakta", false
	}
	if (s.RecipientLimitDays == 0) != (s.RecipientLimitCount == 0) {
		return "recipient_limit_days aur recipient_limit_count dono saath dene honge", false
	}
	if s.RecipientLimitDays < 0 || s.RecipientLimitDays > 365 ||
		s.RecipientLimitCount < 0 || s.RecipientLimitCount > 10000 {
		return "recipient_limit_days 1 se 365 aur recipient_limit_count 1 se 10000 ke beech hona chahiye", false
	}
	return "", true
}

// settingsOnlyPresetName batata hai settings me preset_name ke
// alawa kuch nahi diya gaya — tab preset load hoga (save nahi).
func settingsOnlyPresetName(s store.BatchSettings) bool {
	if strings.TrimSpace(s.PresetName) == "" {
		return false
	}
	cp := s
	cp.PresetName = ""
	cp.InstanceIDs = nil
	empty := store.BatchSettings{}
	store.NormalizeBatchSettings(&cp, "")
	store.NormalizeBatchSettings(&empty, "")
	cp.Kind = "" // normalize kind=text bhar deta hai
	empty.Kind = ""
	a, _ := json.Marshal(cp)
	b, _ := json.Marshal(empty)
	return string(a) == string(b)
}

// batchHasContent batata hai batch me bhejne layak kuch hai ya
// nahi (kind/language samet).
func batchHasContent(messages []string, s store.BatchSettings) bool {
	if len(messages) > 0 || s.Media.URL != "" || len(s.MediaURLs) > 0 ||
		len(s.Sequence) > 0 || hasLanguageMessage(s) || s.NameImage {
		return true
	}
	switch s.Kind {
	case "poll", "voice", "location", "contact", "sticker", "status":
		return true
	}
	return false
}

// auditBatch audit entry jodta hai; fail par sirf log — asal
// kaam ho chuka hai, audit ke liye use ulta nahi karenge.
func (s *server) auditBatch(r *http.Request, bt *store.Batch, action string, detail map[string]any) {
	if err := s.deps.DB.AddBatchAudit(r.Context(), bt.ID, bt.CustomerID, action, detail); err != nil {
		log.Printf("api: batch audit nahi bana (%s %s): %v", bt.ID, action, err)
	}
}

// copyBatch: POST /api/v1/batches/{id}/copy {name?, scheduled_at?}
func (s *server) copyBatch(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	var body struct {
		Name        string `json:"name"`
		ScheduledAt string `json:"scheduled_at"`
	}
	if r.ContentLength > 0 && !decodeJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = bt.Name
	}
	if len([]rune(name)) > 120 {
		writeError(w, http.StatusBadRequest, "batch ka naam 120 akshar se bada nahi ho sakta")
		return
	}
	settings := bt.Settings
	var scheduledAt *time.Time
	if strings.TrimSpace(body.ScheduledAt) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(body.ScheduledAt))
		if err != nil {
			writeError(w, http.StatusBadRequest, "scheduled_at sahi samay (RFC3339) hona chahiye")
			return
		}
		scheduledAt = &t
		settings.ScheduledAt = t.Format(time.RFC3339)
	} else {
		settings.ScheduledAt = ""
	}
	// Copy par approval dobara nahi lagega — mool batch pehle se
	// grahak ke haath me hai, copy usi ka faisla hai. Repeat
	// bhi copy me nahi jayega (warna do repeat chain chalengi).
	settings.RequireApproval = false
	settings.Repeat = store.BatchRepeat{}
	recipients, err := s.deps.DB.ListBatchRecipients(r.Context(), bt.ID)
	if err != nil {
		log.Printf("api: copy recipient nahi mile: %v", err)
		writeError(w, http.StatusInternalServerError, "batch copy nahi ban payi")
		return
	}
	reset := batch.ResetRecipientsForCopy(recipients)
	// Taaza opt-out jaanch: ab opt-out wala copy me skipped hoga.
	phones := make([]string, 0, len(reset))
	for _, rec := range reset {
		if rec.Status == "pending" && !batch.IsGroupRecipient(rec.Phone) {
			phones = append(phones, rec.Phone)
		}
	}
	optouts, err := s.deps.DB.OptedOutPhones(r.Context(), auth.customerID, phones)
	if err != nil {
		log.Printf("api: copy opt-out jaanch fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch copy nahi ban payi")
		return
	}
	pending := 0
	for i := range reset {
		if reset[i].Status == "pending" && optouts[reset[i].Phone] {
			reset[i].Status = "skipped"
			reset[i].Error = "opted_out"
		}
		if reset[i].Status == "pending" {
			pending++
		}
	}
	inst, ok := s.ownedInstanceByID(w, r, bt.InstanceID)
	if !ok {
		return
	}
	if !s.checkCanSend(w, r, inst) {
		return
	}
	child, err := s.deps.DB.CreateBatch(r.Context(), &store.Batch{
		CustomerID:      auth.customerID,
		InstanceID:      bt.InstanceID,
		InstanceIDs:     bt.InstanceIDs,
		Name:            name,
		Messages:        bt.Messages,
		Settings:        settings,
		ScheduledAt:     scheduledAt,
		ParentBatchID:   bt.ID,
		EstimateSeconds: batch.EstimateSeconds(pending, settings),
	}, reset)
	if err != nil {
		log.Printf("api: batch copy banana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch copy nahi ban payi")
		return
	}
	s.auditBatch(r, bt, "copied", map[string]any{"copy_batch_id": child.ID})
	s.wakeBatchWorker()
	writeJSON(w, http.StatusCreated, batchJSON(child))
}

// approveBatch: POST /api/v1/batches/{id}/approve
func (s *server) approveBatch(w http.ResponseWriter, r *http.Request) {
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	to := "running"
	if bt.ScheduledAt != nil && time.Now().Before(*bt.ScheduledAt) {
		to = "scheduled"
	}
	changed, err := s.deps.DB.SetBatchStatus(r.Context(), bt.ID,
		[]string{"awaiting_approval"}, to)
	if err != nil {
		log.Printf("api: batch approve fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch ki sthiti nahi badal payi")
		return
	}
	if !changed {
		writeError(w, http.StatusConflict, "batch is sthiti me approve nahi ho sakta")
		return
	}
	s.auditBatch(r, bt, "approved", map[string]any{"status": to})
	s.wakeBatchWorker()
	fresh, err := s.deps.DB.GetBatch(r.Context(), bt.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	writeJSON(w, http.StatusOK, batchJSON(fresh))
}

// sameStringList do suchiyon ka kram-samet milan hai.
func sameStringList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// patchBatch: PATCH /api/v1/batches/{id}
// {name?, messages?, settings? (partial), add_recipients?,
// remove_recipients? [phone...]} — sirf pending par asar;
// bheja hua/'sending' nahi badlega.
func (s *server) patchBatch(w http.ResponseWriter, r *http.Request) {
	auth := authFrom(r.Context())
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	switch bt.Status {
	case "running", "paused", "scheduled", "stopped", "awaiting_approval":
	default:
		writeError(w, http.StatusConflict, "batch is sthiti me badla nahi ja sakta")
		return
	}
	var body struct {
		Name     *string         `json:"name"`
		Messages *[]string       `json:"messages"`
		Settings json.RawMessage `json:"settings"`
		Add      []struct {
			Phone string         `json:"phone"`
			Name  string         `json:"name"`
			Vars  map[string]any `json:"vars"`
		} `json:"add_recipients"`
		Remove []string `json:"remove_recipients"`
	}
	if !decodeBatchJSON(w, r, &body) {
		return
	}
	name := bt.Name
	if body.Name != nil {
		name = strings.TrimSpace(*body.Name)
		if len([]rune(name)) > 120 {
			writeError(w, http.StatusBadRequest, "batch ka naam 120 akshar se bada nahi ho sakta")
			return
		}
	}
	messages := bt.Messages
	if body.Messages != nil {
		messages = *body.Messages
		if len(messages) > maxBatchTemplates {
			writeError(w, http.StatusBadRequest, "ek batch me zyada se zyada 50 message template ho sakte hain")
			return
		}
		for _, m := range messages {
			if strings.TrimSpace(m) == "" {
				writeError(w, http.StatusBadRequest, "har message template khali nahi hona chahiye")
				return
			}
		}
	}
	settings := bt.Settings
	setSchedule := false
	presetForce := false
	var scheduledAt *time.Time
	if len(body.Settings) > 0 && string(body.Settings) != "null" {
		// Partial merge: purani settings par naye field.
		base, _ := json.Marshal(settings)
		var merged map[string]json.RawMessage
		_ = json.Unmarshal(base, &merged)
		var patch map[string]json.RawMessage
		if err := json.Unmarshal(body.Settings, &patch); err != nil {
			writeError(w, http.StatusBadRequest, "JSON body sahi nahi hai ya file bahut badi hai")
			return
		}
		for k, v := range patch {
			merged[k] = v
		}
		mergedJSON, _ := json.Marshal(merged)
		if err := json.Unmarshal(mergedJSON, &settings); err != nil {
			writeError(w, http.StatusBadRequest, "JSON body sahi nahi hai ya file bahut badi hai")
			return
		}
		if _, has := patch["scheduled_at"]; has {
			setSchedule = true
			if strings.TrimSpace(settings.ScheduledAt) != "" {
				t, err := time.Parse(time.RFC3339, strings.TrimSpace(settings.ScheduledAt))
				if err != nil {
					writeError(w, http.StatusBadRequest, "scheduled_at sahi samay (RFC3339) hona chahiye")
					return
				}
				scheduledAt = &t
				settings.ScheduledAt = t.Format(time.RFC3339)
			}
		}
		// Instance rotation PATCH se nahi badlega — naya batch
		// banao uske liye (malik jaanch ka raasta wahi hai).
		// Alag suchi bheji ho to chup-chaap ignore karne ke
		// bajaye saaf error; khali suchi "badlav nahi" hai.
		if len(settings.InstanceIDs) > 0 &&
			!sameStringList(settings.InstanceIDs, bt.InstanceIDs) {
			writeError(w, http.StatusBadRequest, "instance_ids PATCH se nahi badlega — rotation badalne ke liye naya batch banayein")
			return
		}
		settings.InstanceIDs = bt.InstanceIDs
		// Preset badla ho aur raftaar ke field saath na aaye hon
		// to preset ki raftaar pakki lagegi — warna purana delay
		// bhara rehne se preset badalna dikhawa ban jaata tha.
		if _, has := patch["preset"]; has &&
			settings.Preset != bt.Settings.Preset {
			presetForce = true
			for _, k := range []string{
				"delay_min_seconds", "delay_max_seconds",
				"batch_size", "rest_seconds",
			} {
				if _, has := patch[k]; has {
					presetForce = false
				}
			}
		}
	}
	if !validBatchSettings(settings) {
		writeError(w, http.StatusBadRequest, "settings sahi nahi hain — typing 0–60, delay 0–3600 (min max se bada nahi), batch_size 0–10000, rest 0–86400 second rakhein")
		return
	}
	if reason, valid := validateBatchDeliverySettings(settings); !valid {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	if reason, valid := validateBatchMessageSettings(settings, messages); !valid {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	if !batchHasContent(messages, settings) {
		writeError(w, http.StatusBadRequest, "messages suchi khali hai")
		return
	}
	if presetForce {
		batch.ApplyPresetForce(&settings)
	} else {
		batch.ApplyPreset(&settings)
	}
	store.NormalizeBatchSettings(&settings, bt.InstanceID)
	if err := s.deps.DB.UpdateBatch(r.Context(), bt.ID, name, messages,
		settings, scheduledAt, setSchedule); err != nil {
		log.Printf("api: batch PATCH fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch badlav nahi ho paya")
		return
	}
	// Schedule badla ho aur batch abhi shuru na hua ho to sthiti
	// bhi usi hisaab se: bhavishya = scheduled, beet gaya = running.
	if setSchedule && bt.Sent == 0 && bt.Failed == 0 {
		if scheduledAt != nil && time.Now().Before(*scheduledAt) &&
			bt.Status == "running" {
			_, _ = s.deps.DB.SetBatchStatus(r.Context(), bt.ID,
				[]string{"running"}, "scheduled")
		} else if (scheduledAt == nil || !time.Now().Before(*scheduledAt)) &&
			bt.Status == "scheduled" {
			_, _ = s.deps.DB.SetBatchStatus(r.Context(), bt.ID,
				[]string{"scheduled"}, "running")
		}
	}
	added, removed := 0, int64(0)
	if len(body.Add) > 0 {
		if bt.Total+len(body.Add) > maxBatchRecipients {
			writeError(w, http.StatusBadRequest, "ek batch me zyada se zyada 10000 recipient ho sakte hain")
			return
		}
		phones := make([]string, 0, len(body.Add))
		for _, rec := range body.Add {
			if phone, valid := store.NormalizePhone(rec.Phone); valid {
				phones = append(phones, phone)
			}
		}
		optouts, err := s.deps.DB.OptedOutPhones(r.Context(), auth.customerID, phones)
		if err != nil {
			log.Printf("api: PATCH opt-out jaanch fail: %v", err)
			writeError(w, http.StatusInternalServerError, "batch badlav nahi ho paya")
			return
		}
		in := make([]store.BatchRecipient, 0, len(body.Add))
		for _, rec := range body.Add {
			in = append(in, store.BatchRecipient{
				Phone: rec.Phone, Name: rec.Name, Vars: rec.Vars,
			})
		}
		prepared := batch.PrepareRecipients(in, settings.Dedupe, optouts)
		if settings.Dedupe {
			// Dedupe sirf nayi suchi ke andar nahi, batch ke
			// maujooda recipient se bhi lagega — warna chalte
			// batch me wahi number jodkar dohra message jaata tha.
			existing, err := s.deps.DB.ListBatchRecipients(r.Context(), bt.ID)
			if err != nil {
				log.Printf("api: PATCH dedupe jaanch fail: %v", err)
				writeError(w, http.StatusInternalServerError, "batch badlav nahi ho paya")
				return
			}
			seen := map[string]bool{}
			for _, rec := range existing {
				// Jo gaya/ja raha hai/jayega wahi dohra hai;
				// hataya/opt-out/segment wala dobara jud sakta hai.
				if rec.Status == "pending" || rec.Status == "sending" ||
					rec.Status == "sent" || rec.Status == "failed" {
					seen[rec.Phone] = true
				}
			}
			for i := range prepared {
				if prepared[i].Status == "pending" && seen[prepared[i].Phone] {
					prepared[i].Status = "skipped"
					prepared[i].Error = "duplicate"
				}
			}
		}
		for i := range prepared {
			if prepared[i].Status == "pending" &&
				!batch.SegmentMatches(settings, &prepared[i]) {
				prepared[i].Status = "skipped"
				prepared[i].Error = "segment_mismatch"
			}
		}
		if err := s.deps.DB.AddBatchRecipients(r.Context(), bt.ID, prepared); err != nil {
			log.Printf("api: PATCH recipient jodna fail: %v", err)
			writeError(w, http.StatusInternalServerError, "batch badlav nahi ho paya")
			return
		}
		added = len(prepared)
	}
	if len(body.Remove) > 0 {
		phones := make([]string, 0, len(body.Remove))
		for _, raw := range body.Remove {
			if phone, valid := store.NormalizePhone(raw); valid {
				phones = append(phones, phone)
			} else if groupJID, valid := batch.NormalizeGroupJID(raw); valid {
				phones = append(phones, groupJID)
			}
		}
		var err error
		removed, err = s.deps.DB.RemovePendingBatchRecipients(r.Context(), bt.ID, phones)
		if err != nil {
			log.Printf("api: PATCH recipient hatana fail: %v", err)
			writeError(w, http.StatusInternalServerError, "batch badlav nahi ho paya")
			return
		}
	}
	s.auditBatch(r, bt, "patched", map[string]any{
		"added_recipients": added, "removed_recipients": removed,
	})
	s.wakeBatchWorker()
	fresh, err := s.deps.DB.GetBatch(r.Context(), bt.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	out := batchJSON(fresh)
	out["added_recipients"] = added
	out["removed_recipients"] = removed
	writeJSON(w, http.StatusOK, out)
}

// batchReportCSV: GET /api/v1/batches/{id}/report.csv
// (csvCell admin.go me hai — formula injection rokne ke liye.)
func (s *server) batchReportCSV(w http.ResponseWriter, r *http.Request) {
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	recipients, err := s.deps.DB.ListBatchRecipients(r.Context(), bt.ID)
	if err != nil {
		log.Printf("api: report CSV fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	clicksByRecipient := map[string]int{}
	if links, err := s.deps.DB.ListBatchLinks(r.Context(), bt.ID); err == nil {
		for _, l := range links {
			clicksByRecipient[l.RecipientID] += l.Clicks
		}
	}
	voteByRecipient := map[string][]string{}
	if votes, err := s.deps.DB.ListBatchPollVotes(r.Context(), bt.ID); err == nil {
		for _, v := range votes {
			voteByRecipient[v.RecipientID] = v.Options
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=\"batch-%s-report.csv\"", bt.ID))
	// UTF-8 BOM: Excel bina iske Hindi/Chinese naam bigaad deta hai.
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"phone", "name", "status", "error", "sent_at",
		"instance_id", "attempts", "variant", "clicks", "replied_at",
		"poll_vote"})
	for _, rec := range recipients {
		sentAt, repliedAt := "", ""
		if rec.SentAt != nil {
			sentAt = rec.SentAt.Format(time.RFC3339)
		}
		if rec.RepliedAt != nil {
			repliedAt = rec.RepliedAt.Format(time.RFC3339)
		}
		_ = cw.Write([]string{
			csvCell(rec.Phone), csvCell(rec.Name), rec.Status,
			csvCell(rec.Error), sentAt,
			rec.InstanceID, strconv.Itoa(rec.Attempts), rec.Variant,
			strconv.Itoa(clicksByRecipient[rec.ID]), repliedAt,
			csvCell(strings.Join(voteByRecipient[rec.ID], "; ")),
		})
	}
	cw.Flush()
}

// batchClicks: GET /api/v1/batches/{id}/clicks
func (s *server) batchClicks(w http.ResponseWriter, r *http.Request) {
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	links, err := s.deps.DB.ListBatchLinks(r.Context(), bt.ID)
	if err != nil {
		log.Printf("api: batch clicks fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	writeJSON(w, http.StatusOK, clicksJSON(bt.ID, links))
}

// clicksJSON click ginati ka jawab banata hai.
func clicksJSON(batchID string, links []store.BatchLink) map[string]any {
	total := 0
	byTarget := map[string]int{}
	clickedRecipients := map[string]bool{}
	type recipClick struct {
		phone string
		n     int
		last  *time.Time
	}
	byRecipient := map[string]*recipClick{}
	for _, l := range links {
		total += l.Clicks
		byTarget[l.TargetURL] += l.Clicks
		if l.Clicks > 0 && l.RecipientID != "" {
			clickedRecipients[l.RecipientID] = true
		}
		if l.RecipientID != "" {
			rc := byRecipient[l.RecipientID]
			if rc == nil {
				rc = &recipClick{phone: l.Phone}
				byRecipient[l.RecipientID] = rc
			}
			rc.n += l.Clicks
			if l.LastClickAt != nil &&
				(rc.last == nil || l.LastClickAt.After(*rc.last)) {
				rc.last = l.LastClickAt
			}
		}
	}
	linkList := []map[string]any{}
	for target, n := range byTarget {
		linkList = append(linkList, map[string]any{"url": target, "clicks": n})
	}
	sort.Slice(linkList, func(i, j int) bool {
		return linkList[i]["url"].(string) < linkList[j]["url"].(string)
	})
	recipList := []map[string]any{}
	for _, rc := range byRecipient {
		recipList = append(recipList, map[string]any{
			"phone": rc.phone, "clicks": rc.n, "last_click_at": rc.last,
		})
	}
	sort.Slice(recipList, func(i, j int) bool {
		return recipList[i]["phone"].(string) < recipList[j]["phone"].(string)
	})
	return map[string]any{
		"batch_id":          batchID,
		"total_clicks":      total,
		"unique_recipients": len(clickedRecipients),
		"links":             linkList,
		"recipients":        recipList,
	}
}

// batchAudit: GET /api/v1/batches/{id}/audit
func (s *server) batchAudit(w http.ResponseWriter, r *http.Request) {
	bt, ok := s.ownedBatch(w, r)
	if !ok {
		return
	}
	entries, err := s.deps.DB.ListBatchAudit(r.Context(), bt.ID)
	if err != nil {
		log.Printf("api: batch audit fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch nahi mil paya")
		return
	}
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"id": e.ID, "action": e.Action, "detail": e.Detail,
			"created_at": e.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"batch_id": bt.ID, "audit": out,
	})
}

// pollResultsJSON poll vote ginati banata hai: har option par
// kitne vote, kul voter kitne.
func pollResultsJSON(bt *store.Batch, votes []store.BatchPollVote) map[string]any {
	counts := map[string]int{}
	for _, opt := range bt.Settings.Poll.Options {
		counts[strings.TrimSpace(opt)] = 0
	}
	for _, v := range votes {
		for _, opt := range v.Options {
			counts[strings.TrimSpace(opt)]++
		}
	}
	options := make([]map[string]any, 0, len(bt.Settings.Poll.Options))
	for _, opt := range bt.Settings.Poll.Options {
		opt = strings.TrimSpace(opt)
		options = append(options, map[string]any{
			"option": opt, "votes": counts[opt],
		})
	}
	voters := make([]map[string]any, 0, len(votes))
	for _, v := range votes {
		voters = append(voters, map[string]any{
			"phone": v.VoterPhone, "options": v.Options,
			"updated_at": v.UpdatedAt,
		})
	}
	return map[string]any{
		"question":     bt.Settings.Poll.Question,
		"options":      options,
		"total_voters": len(votes),
		"voters":       voters,
	}
}

// abResultsJSON A/B variant ki ginati banata hai.
func abResultsJSON(recipients []store.BatchRecipient, links []store.BatchLink) map[string]any {
	clicksByRecipient := map[string]int{}
	for _, l := range links {
		clicksByRecipient[l.RecipientID] += l.Clicks
	}
	out := map[string]any{}
	for _, variant := range []string{"A", "B"} {
		sent, failed, skipped, pending, clicks, replies := 0, 0, 0, 0, 0, 0
		for _, rec := range recipients {
			if rec.Variant != variant {
				continue
			}
			switch rec.Status {
			case "sent":
				sent++
			case "failed":
				failed++
			case "skipped":
				skipped++
			default:
				pending++
			}
			clicks += clicksByRecipient[rec.ID]
			if rec.RepliedAt != nil {
				replies++
			}
		}
		out[variant] = map[string]any{
			"sent": sent, "failed": failed, "skipped": skipped,
			"pending": pending, "clicks": clicks, "replies": replies,
		}
	}
	return out
}

// --- Preset ---

func batchPresetJSON(p *store.BatchPreset) map[string]any {
	settings := p.Settings
	store.NormalizeBatchSettings(&settings, "")
	return map[string]any{
		"id": p.ID, "name": p.Name, "settings": settings,
		"messages": p.Messages, "created_at": p.CreatedAt,
		"updated_at": p.UpdatedAt,
	}
}

// listBatchPresets: GET /api/v1/batch-presets
func (s *server) listBatchPresets(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "batch preset dekhna") {
		return
	}
	auth := authFrom(r.Context())
	presets, err := s.deps.DB.ListBatchPresets(r.Context(), auth.customerID)
	if err != nil {
		log.Printf("api: preset suchi fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch preset suchi nahi mil payi")
		return
	}
	out := make([]map[string]any, 0, len(presets))
	for i := range presets {
		out = append(out, batchPresetJSON(&presets[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"presets": out})
}

// saveBatchPreset: POST /api/v1/batch-presets {name, settings, messages}
func (s *server) saveBatchPreset(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "batch preset badalna") {
		return
	}
	auth := authFrom(r.Context())
	var body struct {
		Name     string              `json:"name"`
		Settings store.BatchSettings `json:"settings"`
		Messages []string            `json:"messages"`
	}
	if !decodeBatchJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = strings.TrimSpace(body.Settings.PresetName)
	}
	if name == "" || len([]rune(name)) > 80 {
		writeError(w, http.StatusBadRequest, "preset ka naam zaroori hai aur 80 akshar se bada nahi ho sakta")
		return
	}
	if !validBatchSettings(body.Settings) {
		writeError(w, http.StatusBadRequest, "settings sahi nahi hain — typing 0–60, delay 0–3600 (min max se bada nahi), batch_size 0–10000, rest 0–86400 second rakhein")
		return
	}
	if reason, valid := validateBatchDeliverySettings(body.Settings); !valid {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	if reason, valid := validateBatchMessageSettings(body.Settings, body.Messages); !valid {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	body.Settings.PresetName = name
	preset, created, err := s.deps.DB.SaveBatchPreset(r.Context(),
		auth.customerID, name, body.Settings, body.Messages)
	if err != nil {
		log.Printf("api: preset save fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch preset save nahi ho paya")
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, batchPresetJSON(preset))
}

// deleteBatchPreset: DELETE /api/v1/batch-presets?name=... (body
// {name} bhi chalega)
func (s *server) deleteBatchPreset(w http.ResponseWriter, r *http.Request) {
	if scopedForbidden(w, r, "batch preset badalna") {
		return
	}
	auth := authFrom(r.Context())
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" && r.ContentLength > 0 {
		var body struct {
			Name string `json:"name"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		name = strings.TrimSpace(body.Name)
	}
	if name == "" {
		writeError(w, http.StatusBadRequest, "preset ka naam zaroori hai aur 80 akshar se bada nahi ho sakta")
		return
	}
	deleted, err := s.deps.DB.DeleteBatchPreset(r.Context(), auth.customerID, name)
	if err != nil {
		log.Printf("api: preset hatana fail: %v", err)
		writeError(w, http.StatusInternalServerError, "batch preset nahi hat paya")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "deleted": deleted,
	})
}

// linkRedirect: GET /r/{token} — click gin kar asal link par
// bhejta hai. Public hai (WhatsApp se khulta hai); token anumaan
// se nahi milta. Anjaan token par 404.
//
// Apna link-preview fetch (X-WapiX-Preview header, session parat
// bhejti hai) click nahi gina jayega — warna link_preview wala
// har message bhejne se pehle hi ek jhootha click gin leta tha.
func (s *server) linkRedirect(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	var target string
	var err error
	if r.Header.Get("X-WapiX-Preview") == "1" {
		target, err = s.deps.DB.GetBatchLinkTarget(r.Context(), token)
	} else {
		target, err = s.deps.DB.RecordLinkClick(r.Context(), token)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "raasta nahi mila")
		return
	}
	if err != nil {
		log.Printf("api: link click darj fail: %v", err)
		writeError(w, http.StatusInternalServerError, "link nahi khul paya")
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}
