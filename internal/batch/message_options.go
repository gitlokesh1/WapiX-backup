package batch

// Message options: bhasha template, A/B variant, segment,
// repeat samay, link click token, followup chalana, repeat
// batch banana.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// IsGroupRecipient batata hai recipient group JID hai ya nahi.
func IsGroupRecipient(phone string) bool {
	return strings.HasSuffix(strings.TrimSpace(phone), "@g.us")
}

// NormalizeGroupJID group pate ko jaanchta hai (ank@g.us).
func NormalizeGroupJID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	user, server, ok := strings.Cut(s, "@")
	if !ok || server != "g.us" || user == "" {
		return "", false
	}
	for _, c := range user {
		if (c < '0' || c > '9') && c != '-' {
			return "", false
		}
	}
	return user + "@g.us", true
}

// LanguageTemplate recipient ke vars.lang se bhasha template
// chunta hai. lang en/hi/zh (poora naam bhi chalega); na mile to
// en, wo bhi na ho to khali (caller aam template lega).
func LanguageTemplate(s store.BatchSettings, rec *store.BatchRecipient) string {
	if len(s.LanguageMessages) == 0 {
		return ""
	}
	lang := ""
	if rec.Vars != nil {
		lang = strings.ToLower(strings.TrimSpace(varText(rec.Vars["lang"])))
	}
	switch {
	case strings.HasPrefix(lang, "hi") || lang == "hindi":
		lang = "hi"
	case strings.HasPrefix(lang, "zh") || lang == "chinese" || lang == "cn":
		lang = "zh"
	case strings.HasPrefix(lang, "en") || lang == "english":
		lang = "en"
	default:
		lang = ""
	}
	if lang != "" {
		if t := s.LanguageMessages[lang]; strings.TrimSpace(t) != "" {
			return t
		}
	}
	return s.LanguageMessages["en"]
}

// SegmentMatches batata hai recipient segment_label se milta hai
// ya nahi (vars.label). Label khali ho to sab milte hain.
func SegmentMatches(s store.BatchSettings, rec *store.BatchRecipient) bool {
	label := strings.TrimSpace(s.SegmentLabel)
	if label == "" {
		return true
	}
	if rec.Vars == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(varText(rec.Vars["label"])), label)
}

// ABVariant A/B test ka hissa deta hai: aadhe pehla template
// (A), aadhe dusra (B) — koshish ginati ke hisaab se baari-baari.
func ABVariant(attempted int) string {
	if attempted%2 == 0 {
		return "A"
	}
	return "B"
}

// NextRepeatTime repeat ka agla samay deta hai: base (batch ka
// schedule/creation) se daily/weekly/monthly kadam badhakar,
// repeat.time (HH:MM, timezone me) par, now se aage ka pehla
// samay. Monthly me anchor din (rep.Day, na ho to base ka din)
// har mahine wahi rehta hai; chhote mahine me aakhri din lagega
// (Jan 31 -> Feb 28 -> Mar 31).
func NextRepeatTime(rep store.BatchRepeat, base, now time.Time) (time.Time, error) {
	if rep.Every != "daily" && rep.Every != "weekly" && rep.Every != "monthly" {
		return time.Time{}, fmt.Errorf("batch: repeat every %q sahi nahi hai", rep.Every)
	}
	hour, minute, err := ParseRepeatTime(rep.Time)
	if err != nil {
		return time.Time{}, err
	}
	tz := rep.Timezone
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Time{}, fmt.Errorf("batch: repeat timezone sahi nahi hai: %w", err)
	}
	b := base.In(loc)
	if rep.Every == "monthly" {
		anchor := rep.Day
		if anchor < 1 || anchor > 31 {
			anchor = b.Day()
		}
		year, month := b.Year(), b.Month()
		for {
			month++
			if month > 12 {
				month = 1
				year++
			}
			day := anchor
			if last := daysInMonth(year, month, loc); day > last {
				day = last
			}
			candidate := time.Date(year, month, day, hour, minute, 0, 0, loc)
			if candidate.After(now) {
				return candidate, nil
			}
		}
	}
	stepDays := 1
	if rep.Every == "weekly" {
		stepDays = 7
	}
	candidate := time.Date(b.Year(), b.Month(), b.Day(), hour, minute, 0, 0, loc)
	// Base wala din hi repeat nahi hai — kam se kam ek kadam aage.
	candidate = candidate.AddDate(0, 0, stepDays)
	for !candidate.After(now) {
		candidate = candidate.AddDate(0, 0, stepDays)
	}
	return candidate, nil
}

// daysInMonth mahine ke din deta hai.
func daysInMonth(year int, month time.Month, loc *time.Location) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, loc).Day()
}

// ParseRepeatTime "HH:MM" padhta hai.
func ParseRepeatTime(s string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("batch: repeat time HH:MM hona chahiye")
	}
	hour, err1 := strconv.Atoi(parts[0])
	minute, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hour < 0 || hour > 23 ||
		minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("batch: repeat time HH:MM hona chahiye")
	}
	return hour, minute, nil
}

// newLinkToken click redirect ka anumaan-na-lag-sakne wala token
// banata hai.
func newLinkToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// wrapLink rendered text me asal link ko apne redirect
// ({publicBase}/r/{token}) se badalta hai aur token record
// banata hai. Public base na ho ya record na bane to asal link
// hi jayega (click nahi gina jayega — log me karan rahega).
func (w *Worker) wrapLink(ctx context.Context, batchID, recipientID, rendered, target string) string {
	if target == "" || w.publicBaseURL == "" ||
		!strings.Contains(rendered, target) {
		return rendered
	}
	token, err := newLinkToken()
	if err != nil {
		log.Printf("batch: link token nahi bana: %v", err)
		return rendered
	}
	if err := w.db.CreateBatchLink(ctx, token, batchID, recipientID, target); err != nil {
		log.Printf("batch: link token record nahi bana (batch %s): %v — asal link jayega, click nahi gina jayega", batchID, err)
		return rendered
	}
	redirect := strings.TrimRight(w.publicBaseURL, "/") + "/r/" + token
	return strings.Replace(rendered, target, redirect, 1)
}

// scheduleFollowups bheje hue recipient ke followup record
// banata hai (jawab aaye to ingest unhe cancelled karega).
// Group/status par followup nahi banta.
func (w *Worker) scheduleFollowups(ctx context.Context, bt *store.Batch, rec *store.BatchRecipient, sentAt time.Time) {
	s := bt.Settings
	if len(s.Followup.AfterDays) == 0 || len(s.Followup.Messages) == 0 {
		return
	}
	if IsGroupRecipient(rec.Phone) || s.Kind == "status" {
		return
	}
	instanceID := rec.InstanceID
	if instanceID == "" {
		instanceID = bt.InstanceID
	}
	for i, days := range s.Followup.AfterDays {
		template := s.Followup.Messages[len(s.Followup.Messages)-1]
		if i < len(s.Followup.Messages) {
			template = s.Followup.Messages[i]
		}
		err := w.db.ScheduleBatchFollowup(ctx, &store.BatchFollowupRow{
			BatchID:     bt.ID,
			RecipientID: rec.ID,
			CustomerID:  bt.CustomerID,
			InstanceID:  instanceID,
			Phone:       rec.Phone,
			Step:        i,
			Template:    template,
			DueAt:       sentAt.Add(time.Duration(days) * 24 * time.Hour),
		})
		if err != nil {
			log.Printf("batch: followup record nahi bana (batch %s, kadam %d): %v", bt.ID, i, err)
		}
	}
}

// processFollowups due followup bhejta hai aur kataar me gaye
// followup ki asal sthiti darj karta hai. Jawab/opt-out wala
// followup skipped hoga, jayega nahi. Ek samay me ek chakkar.
func (w *Worker) processFollowups(ctx context.Context) {
	w.mu.Lock()
	if w.following {
		w.mu.Unlock()
		return
	}
	w.following = true
	w.mu.Unlock()
	go func() {
		defer func() {
			w.mu.Lock()
			w.following = false
			w.mu.Unlock()
		}()
		due, err := w.db.DueBatchFollowups(ctx, 50)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("batch: due followup nahi mile: %v", err)
			}
			return
		}
		for i := range due {
			if ctx.Err() != nil {
				return
			}
			w.stepFollowup(ctx, &due[i])
		}
	}()
}

func (w *Worker) stepFollowup(ctx context.Context, f *store.BatchFollowupRow) {
	if f.Status == "queued" && f.QueueMessageID != nil {
		msg, err := w.db.GetMessage(ctx, *f.QueueMessageID)
		if err != nil {
			log.Printf("batch: followup message sthiti nahi mili: %v", err)
			return
		}
		switch msg.Status {
		case "sent":
			_ = w.db.FinishBatchFollowup(ctx, f.ID, "sent", "", msg.SentAt)
		case "failed":
			_ = w.db.FinishBatchFollowup(ctx, f.ID, "failed", msg.FailReason, nil)
		case "cancelled":
			_ = w.db.FinishBatchFollowup(ctx, f.ID, "cancelled", "cancelled", nil)
		}
		return
	}
	if f.Status != "pending" {
		return
	}
	// Batch cancel ho chuka ho to followup nahi jayega — cancel
	// ke samay pending followup band ho jaate hain, par kataar
	// wala message cancel ke baad sent ho to uska followup cancel
	// ke baad banta hai; ye jaanch wahi pakadti hai. Quiet hours
	// aur ghanta/din seema bhi followup par waisi hi lagti hai
	// jaisi batch par — due hua followup band samay me nahi
	// jayega, pending rahega aur samay khulte hi jayega.
	bt, err := w.db.GetBatch(ctx, f.BatchID)
	if err != nil {
		log.Printf("batch: followup ka batch nahi mila (batch %s): %v", f.BatchID, err)
		return
	}
	if bt.Status == "cancelled" {
		_ = w.db.FinishBatchFollowup(ctx, f.ID, "cancelled", "cancelled", nil)
		return
	}
	if inQuiet, _ := QuietUntil(bt.Settings.QuietHours, w.now()); inQuiet {
		return
	}
	if blockedUntil, _, err := w.instanceBlockedUntil(ctx, f.InstanceID,
		bt.Settings, w.now()); err != nil {
		log.Printf("batch: followup seema jaanch fail (batch %s): %v", f.BatchID, err)
		return
	} else if !blockedUntil.IsZero() {
		return
	}
	// Jawab aa gaya ho to followup nahi jayega (ingest pending ko
	// cancelled karta hai, ye doosri jaanch hai).
	if replied, err := w.db.RecipientReplied(ctx, f.RecipientID); err == nil && replied {
		_ = w.db.FinishBatchFollowup(ctx, f.ID, "cancelled", "replied", nil)
		return
	}
	if optedOut, err := w.db.IsOptedOut(ctx, f.CustomerID, f.Phone); err == nil && optedOut {
		_ = w.db.FinishBatchFollowup(ctx, f.ID, "skipped", "opted_out", nil)
		return
	}
	rec := &store.BatchRecipient{
		ID: f.RecipientID, BatchID: f.BatchID, Phone: f.Phone,
		Name: f.RecipientName, Vars: f.Vars,
	}
	// Link rotation recipient ke hisaab se ghumega (kadam se
	// nahi — kadam se saare recipient ko ek hi link milta tha).
	linkIdx := f.Step
	if len(f.Links) > 0 {
		h := fnv.New32a()
		_, _ = h.Write([]byte(f.RecipientID))
		linkIdx = int(h.Sum32() % uint32(len(f.Links)))
	}
	rendered, target := renderWithLinkTarget(f.Template, rec, f.Links, linkIdx)
	if strings.TrimSpace(rendered) == "" {
		_ = w.db.FinishBatchFollowup(ctx, f.ID, "skipped", "empty_message", nil)
		return
	}
	rendered = w.wrapLink(ctx, f.BatchID, f.RecipientID, rendered, target)
	fromJID := ""
	if inst, err := w.db.GetInstance(ctx, f.InstanceID); err == nil && inst.Phone != "" {
		fromJID = store.ChatJIDFor(inst.Phone)
	}
	// Idempotency chaabi followup se bandhi hai — enqueue ke
	// baad kataar-jod se pehle server band ho to restart par
	// wahi message milega, doosra followup nahi jayega.
	idemKey := "batch-followup:" + f.ID
	msg, _, err := w.db.EnqueueIdempotent(ctx, &store.Message{
		InstanceID:     f.InstanceID,
		ToPhone:        f.Phone,
		Text:           rendered,
		Kind:           "text",
		FromJID:        fromJID,
		IdempotencyKey: &idemKey,
	})
	if err != nil {
		log.Printf("batch: followup kataar me nahi gaya (batch %s): %v", f.BatchID, err)
		return // pending rahega, agle chakkar me dobara koshish
	}
	if err := w.db.MarkFollowupQueued(ctx, f.ID, msg.ID); err != nil {
		log.Printf("batch: followup kataar se nahi juda: %v", err)
	}
	if w.wakeQueue != nil {
		w.wakeQueue()
	}
}

// processRepeatCandidates complete hue batchon ka repeat agla
// run banata hai jinka abhi nahi bana (server beech me band ho
// gaya ho, ya batch bina pending ke seedha completed bana ho).
// Fail hue batch thodi der ke liye deferred rahte hain taaki DB
// galti par har second koshish na ho.
func (w *Worker) processRepeatCandidates(ctx context.Context) {
	candidates, err := w.db.ListRepeatCandidateBatches(ctx, 50)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("batch: repeat ummeedvaar suchi nahi mili: %v", err)
		}
		return
	}
	now := w.now()
	for i := range candidates {
		bt := &candidates[i]
		w.mu.Lock()
		until, deferred := w.deferredUntil[bt.ID+":repeat"]
		w.mu.Unlock()
		if deferred && now.Before(until) {
			continue
		}
		if !w.spawnRepeat(ctx, bt) {
			w.deferBatch(bt.ID+":repeat", now.Add(30*w.unit))
		}
	}
}

// spawnRepeat complete hue batch ka agla repeat run scheduled
// banata hai. Baccha pehle se ho (restart) to dobara nahi
// banega. Recipient taaza pending honge; galat number/dohra/
// hataya hua skipped hi rahega. true matlab kaam ho gaya (ya
// karna hi nahi tha); false par caller thodi der baad phir
// koshish karega.
func (w *Worker) spawnRepeat(ctx context.Context, bt *store.Batch) bool {
	rep := bt.Settings.Repeat
	if rep.Every == "" {
		return true
	}
	if has, err := w.db.HasRepeatChild(ctx, bt.ID); err != nil || has {
		if err != nil {
			log.Printf("batch: repeat jaanch fail (batch %s): %v", bt.ID, err)
			return false
		}
		return true
	}
	base := bt.CreatedAt
	if bt.ScheduledAt != nil {
		base = *bt.ScheduledAt
	}
	next, err := NextRepeatTime(rep, base, w.now())
	if err != nil {
		log.Printf("batch: repeat samay nahi bana (batch %s): %v", bt.ID, err)
		return false
	}
	recipients, err := w.db.ListBatchRecipients(ctx, bt.ID)
	if err != nil {
		log.Printf("batch: repeat recipient nahi mile (batch %s): %v", bt.ID, err)
		return false
	}
	settings := bt.Settings
	settings.ScheduledAt = next.Format(time.RFC3339)
	// Monthly anchor din bacche me pakka kar do — Feb 28 wala
	// run agla Mar 28 na bana de, Mar 31 hi bane.
	if rep.Every == "monthly" && settings.Repeat.Day == 0 {
		tz := rep.Timezone
		if tz == "" {
			tz = "UTC"
		}
		if loc, err := time.LoadLocation(tz); err == nil {
			settings.Repeat.Day = base.In(loc).Day()
		}
	}
	// Repeat run ko approval dobara nahi chahiye — pehla batch
	// approve ho chuka hai, repeat usi ka hissa hai.
	settings.RequireApproval = false
	child, err := w.db.CreateBatch(ctx, &store.Batch{
		CustomerID:      bt.CustomerID,
		InstanceID:      bt.InstanceID,
		InstanceIDs:     bt.InstanceIDs,
		Name:            bt.Name,
		Messages:        bt.Messages,
		Settings:        settings,
		ScheduledAt:     &next,
		ParentBatchID:   bt.ID,
		EstimateSeconds: EstimateSeconds(countPending(recipients), settings),
	}, ResetRecipientsForCopy(recipients))
	if err != nil {
		log.Printf("batch: repeat batch nahi bana (batch %s): %v", bt.ID, err)
		return false
	}
	_ = w.db.AddBatchAudit(ctx, bt.ID, bt.CustomerID, "repeat_scheduled",
		map[string]any{"child_batch_id": child.ID, "scheduled_at": next.Format(time.RFC3339)})
	log.Printf("batch: batch %s ka repeat %s par scheduled hai (naya batch %s)",
		bt.ID, next.Format(time.RFC3339), child.ID)
	return true
}

func countPending(recipients []store.BatchRecipient) int {
	n := 0
	for _, r := range ResetRecipientsForCopy(recipients) {
		if r.Status == "pending" {
			n++
		}
	}
	return n
}

// ResetRecipientsForCopy copy/repeat ke liye recipient taaza
// karta hai: bheja/fail/opt-out wala dobara pending (opt-out
// worker phir jaanchega), galat number/dohra/hataya/segment se
// bahar wala skipped hi rahega.
func ResetRecipientsForCopy(in []store.BatchRecipient) []store.BatchRecipient {
	out := make([]store.BatchRecipient, 0, len(in))
	for _, r := range in {
		r.ID = ""
		r.QueueMessageID = nil
		r.RenderedText = ""
		r.SentAt = nil
		r.InstanceID = ""
		r.Attempts = 0
		r.NextAttemptAt = nil
		r.SeqStep = 0
		r.MediaURL, r.MediaType = "", ""
		r.Variant = ""
		r.RepliedAt = nil
		switch r.Error {
		case "invalid_phone", "duplicate", "removed", "segment_mismatch":
			r.Status = "skipped"
		default:
			r.Status = "pending"
			r.Error = ""
		}
		out = append(out, r)
	}
	return out
}

// nameImagePayload naam-wali photo ka payload banata hai.
func nameImagePayload(rec *store.BatchRecipient) (store.MessagePayload, error) {
	png, err := NameImagePNG(rec.Name, rec.Phone)
	if err != nil {
		return store.MessagePayload{}, err
	}
	return store.MessagePayload{
		ImageB64: base64.StdEncoding.EncodeToString(png),
	}, nil
}
