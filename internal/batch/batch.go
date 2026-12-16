// Package batch bulk (batch) bhejne ka engine hai.
//
// Siddhant wahi hai jo poore WapiX ka hai: message engine ko
// seedha kabhi nahi, hamesha maujooda messages kataar se
// (store.Enqueue). Worker ek-ek recipient uthata hai, delay /
// typing / aaram ka samay rakhta hai, message kataar me daalta
// hai aur uski asal sthiti (sent/failed) ka intezaar karke
// recipient report darj karta hai — isiliye live ginati sachhi
// hai, "kataar me gaya = bheja gaya" wala jhooth nahi.
//
// Pause/cancel asal me kaam karte hain: pause par agla recipient
// nahi uthta (kataar me gaya hua ek message ja sakta hai — use
// beech me rokna surakshit nahi, ye seema imaandaari se yahin
// likhi hai); cancel par pending saare skipped (cancelled) ho
// jaate hain aur kataar wala message cancel karne ki koshish
// hoti hai (claim ho chuka ho to uska nateeja darj hokar batch
// band hota hai).
//
// Schedule (samay se pehle nahi, status scheduled),
// quiet hours, ghanta/din seema (instance-wise, messages kataar
// ki asal sent ginati se), preset, number rotation (recipient
// baari-baari instance se; ek instance par ek samay me ek hi
// batch wala niyam rotation ke saare instance par lagta hai),
// media/media_urls + links rotation, sequence (gap ke saath
// kai message ek recipient ko), auto-delete (revoke record DB
// me, restart ke baad bhi), fail par retry, aur fail percent
// badhne par auto-stop (status stopped + karan; pending bache
// rehte hain, resume ho sakta hai).
//
// Restart par running/scheduled batch DB se aage badhta hai;
// 'sending' recipient kataar wale message se juda ho to wahi
// nateeja darj hoga, duplicate nahi jayega. Sequence ka kadam
// (seq_step), retry ginati aur chuna instance/media bhi DB me
// hai — restart wahin se aage badhta hai.
package batch

import (
	"context"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// Store batch worker ko DB se jo chahiye uska anubandh hai —
// asal implementation store.DB hai, test me nakli chal sakta hai.
type Store interface {
	ListRunnableBatches(ctx context.Context) ([]store.Batch, error)
	GetBatch(ctx context.Context, id string) (*store.Batch, error)
	GetInstance(ctx context.Context, id string) (*store.Instance, error)
	NextBatchRecipient(ctx context.Context, batchID string) (*store.BatchRecipient, int, error)
	ClaimBatchRecipient(ctx context.Context, id, renderedText, instanceID, mediaURL, mediaType string) (bool, error)
	SetRecipientQueueMessage(ctx context.Context, id, messageID string) error
	FinishBatchRecipient(ctx context.Context, id, status, errText string, sentAt *time.Time) error
	ResetBatchRecipient(ctx context.Context, id string) (bool, error)
	SkipPendingBatchRecipients(ctx context.Context, batchID, errText string) (int64, error)
	SetBatchStatus(ctx context.Context, id string, from []string, to string) (bool, error)
	CompleteBatchIfDone(ctx context.Context, id string) (bool, error)
	IsOptedOut(ctx context.Context, customerID, phone string) (bool, error)
	// EnqueueIdempotent: batch message ki chaabi recipient+kadam+
	// koshish se banti hai — enqueue ke baad aur kataar-jod se
	// pehle server band ho jaye to restart par wahi message
	// wapas milega, doosra nahi jayega.
	EnqueueIdempotent(ctx context.Context, msg *store.Message) (*store.Message, bool, error)
	GetMessage(ctx context.Context, id string) (*store.Message, error)
	CancelQueuedMessage(ctx context.Context, id string) (bool, error)
	// Delivery settings.
	StopBatch(ctx context.Context, id, reason string) (bool, error)
	SetBatchWaitReason(ctx context.Context, id, reason string) error
	RequeueBatchRecipient(ctx context.Context, id string, nextAttemptAt time.Time) (bool, error)
	AdvanceRecipientSequence(ctx context.Context, id string, nextStep int) error
	InstanceSentSince(ctx context.Context, instanceID string, since time.Time) (int, *time.Time, error)
	ScheduleBatchAutoDelete(ctx context.Context, ad *store.BatchAutoDelete) error
	DueBatchAutoDeletes(ctx context.Context, limit int) ([]store.BatchAutoDelete, error)
	FinishBatchAutoDelete(ctx context.Context, id, status, errText string) error
	RetryBatchAutoDelete(ctx context.Context, id string, nextAt time.Time, errText string) error
	// Message settings.
	CreateBatch(ctx context.Context, bt *store.Batch, recipients []store.BatchRecipient) (*store.Batch, error)
	ListBatchRecipients(ctx context.Context, batchID string) ([]store.BatchRecipient, error)
	SetRecipientVariant(ctx context.Context, id, variant string) error
	CountBatchSendsToPhone(ctx context.Context, customerID, phone string, since time.Time, excludeRecipientID string) (int, error)
	HasRepeatChild(ctx context.Context, parentID string) (bool, error)
	ListRepeatCandidateBatches(ctx context.Context, limit int) ([]store.Batch, error)
	AddBatchAudit(ctx context.Context, batchID, customerID, action string, detail map[string]any) error
	CreateBatchLink(ctx context.Context, token, batchID, recipientID, targetURL string) error
	ScheduleBatchFollowup(ctx context.Context, f *store.BatchFollowupRow) error
	DueBatchFollowups(ctx context.Context, limit int) ([]store.BatchFollowupRow, error)
	MarkFollowupQueued(ctx context.Context, id, messageID string) error
	FinishBatchFollowup(ctx context.Context, id, status, errText string, sentAt *time.Time) error
	RecipientReplied(ctx context.Context, recipientID string) (bool, error)
}

// Checker number WhatsApp par hai ya nahi jaanchta hai (session
// Manager ise pura karta hai).
type Checker interface {
	CheckNumbers(ctx context.Context, instanceID string, phones []string) ([]engine.NumberCheck, error)
}

// Typer typing (composing) presence bhejta hai (session Manager
// engine ke SendChatPresence se pura karta hai). Nil ho to typing
// sirf intezaar rahega, presence nahi jayegi.
type Typer interface {
	SendTyping(ctx context.Context, instanceID, to string, composing bool) error
}

// Revoker bheja message sabke liye delete karta hai (session
// Manager engine ke RevokeMessage se pura karta hai). Nil ho to
// auto-delete record failed darj hoga, chup-chaap nahi ghumega.
type Revoker interface {
	RevokeMessage(ctx context.Context, instanceID, to, waMessageID string) error
}

// Worker batch chalane wala hai. Run ek baar chalao; Wake se
// turant chakkar lagwa sakte ho (naya batch / resume par).
type Worker struct {
	db        Store
	checker   Checker
	typer     Typer
	revoker   Revoker
	wakeQueue func()

	wake chan struct{}

	mu              sync.Mutex
	runningBatches  map[string]bool // batchID -> chal raha hai
	runningInstance map[string]bool // instanceID -> uspar batch chal raha hai
	deferredUntil   map[string]time.Time
	deleting        bool
	following       bool
	// publicBaseURL link click redirect ka mool pata hai
	// (WAPIX_PUBLIC_URL). Khali ho to {{link}} asal link hi
	// jayega aur click nahi gina jayega.
	publicBaseURL string

	// Test ke liye ghadi chhoti karne ke raaste — asal me second
	// hi second hai.
	unit         time.Duration // settings ke 1 second ka asal samay
	pollInterval time.Duration
	randDelay    func(min, max int) int
	now          func() time.Time
}

// NewWorker worker banata hai. checker/typer/revoker/wakeQueue
// nil ho sakte hain (check_numbers wala batch checker ke bina
// jaanch chhodkar aage badhega, log me karan ke saath).
func NewWorker(db Store, checker Checker, typer Typer, revoker Revoker, wakeQueue func()) *Worker {
	return &Worker{
		db:              db,
		checker:         checker,
		typer:           typer,
		revoker:         revoker,
		wakeQueue:       wakeQueue,
		wake:            make(chan struct{}, 1),
		runningBatches:  make(map[string]bool),
		runningInstance: make(map[string]bool),
		deferredUntil:   make(map[string]time.Time),
		unit:            time.Second,
		pollInterval:    500 * time.Millisecond,
		randDelay:       randomBetween,
		now:             time.Now,
	}
}

// SetPublicBaseURL link click redirect ka mool pata lagata hai
// (jaise https://wapix.example.com). Server shuru hote samay
// env WAPIX_PUBLIC_URL se aata hai.
func (w *Worker) SetPublicBaseURL(base string) {
	w.publicBaseURL = strings.TrimRight(strings.TrimSpace(base), "/")
}

// Wake worker ko turant ek chakkar lagane ko kehta hai.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run batch chalata hai jab tak ctx band na ho.
func (w *Worker) Run(ctx context.Context) {
	w.cycle(ctx)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.cycle(ctx)
		case <-w.wake:
			w.cycle(ctx)
		}
	}
}

// batchInstanceIDs rotation wale instance deta hai (khali ho to
// pehla instance hi).
func batchInstanceIDs(bt *store.Batch) []string {
	if len(bt.InstanceIDs) > 0 {
		return bt.InstanceIDs
	}
	if len(bt.Settings.InstanceIDs) > 0 {
		return bt.Settings.InstanceIDs
	}
	return []string{bt.InstanceID}
}

// cycle chal sakne wale batch dhoondhkar unhe chalata hai jo
// pehle se nahi chal rahe, deferred nahi hain, aur jinke kisi
// instance par doosra batch nahi chal raha (rotation ke saare
// instance ek saath bandhe jaate hain — aadha bandhkar doosre
// batch se takraav nahi hoga). Saath me due auto-delete bhi
// hote hain.
func (w *Worker) cycle(ctx context.Context) {
	w.processAutoDeletes(ctx)
	w.processFollowups(ctx)
	w.processRepeatCandidates(ctx)
	batches, err := w.db.ListRunnableBatches(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("batch: running batch suchi nahi mili: %v", err)
		}
		return
	}
	now := w.now()
	for i := range batches {
		bt := &batches[i]
		instances := batchInstanceIDs(bt)
		w.mu.Lock()
		if until, ok := w.deferredUntil[bt.ID]; ok && now.Before(until) {
			w.mu.Unlock()
			continue
		}
		busy := w.runningBatches[bt.ID]
		for _, inst := range instances {
			if w.runningInstance[inst] {
				busy = true
			}
		}
		if busy {
			w.mu.Unlock()
			continue
		}
		delete(w.deferredUntil, bt.ID)
		w.runningBatches[bt.ID] = true
		for _, inst := range instances {
			w.runningInstance[inst] = true
		}
		w.mu.Unlock()
		go w.runBatch(ctx, bt.ID, instances)
	}
}

// deferBatch batch ko diye samay tak dobara uthne se rokta hai
// (quiet hours / seema / retry delay) — instance tab tak doosre
// batch ke liye khali rehta hai.
func (w *Worker) deferBatch(batchID string, until time.Time) {
	w.mu.Lock()
	w.deferredUntil[batchID] = until
	w.mu.Unlock()
}

func (w *Worker) runBatch(ctx context.Context, batchID string, instances []string) {
	defer func() {
		w.mu.Lock()
		delete(w.runningBatches, batchID)
		for _, inst := range instances {
			delete(w.runningInstance, inst)
		}
		w.mu.Unlock()
		w.Wake() // instance khali hua — agla batch turant uthe
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		bt, err := w.db.GetBatch(ctx, batchID)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("batch: batch %s padhna fail: %v", batchID, err)
			}
			return
		}
		switch bt.Status {
		case "paused", "completed", "stopped", "awaiting_approval":
			return
		case "cancelled":
			_, _ = w.db.SkipPendingBatchRecipients(ctx, batchID, "cancelled")
			return
		case "scheduled":
			if bt.ScheduledAt != nil && w.now().Before(*bt.ScheduledAt) {
				return // samay nahi aaya — cycle samay par uthayega
			}
			changed, err := w.db.SetBatchStatus(ctx, batchID,
				[]string{"scheduled"}, "running")
			if err != nil || !changed {
				return
			}
			bt.Status = "running"
		}
		// Resume par schedule bhavishya me ho to wapas scheduled.
		if bt.ScheduledAt != nil && bt.Pending > 0 && bt.Sent == 0 &&
			bt.Failed == 0 && w.now().Before(*bt.ScheduledAt) {
			_, _ = w.db.SetBatchStatus(ctx, batchID,
				[]string{"running"}, "scheduled")
			return
		}
		done, err := w.step(ctx, bt)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("batch: batch %s kadam fail: %v", batchID, err)
			}
			if !sleepCtx(ctx, time.Second) {
				return
			}
			continue
		}
		if done {
			return
		}
	}
}

// sendPlan ek message bhejne ka pakka faisla hai.
type sendPlan struct {
	instanceID string
	rendered   string
	mediaURL   string
	mediaType  string
	// Message settings.
	kind       string // kataar wala kind (text/media/poll/...)
	payload    store.MessagePayload
	variant    string // A/B variant, khali = A/B nahi
	linkTarget string // {{link}} ka asal pata (click redirect ke liye)
}

// step ek recipient ka ek kadam hai (sequence me ek message).
// done=true matlab goroutine rukegi (batch khatm/paused/
// cancelled/stopped, ya quiet/seema par deferred).
func (w *Worker) step(ctx context.Context, bt *store.Batch) (bool, error) {
	rec, attempted, err := w.db.NextBatchRecipient(ctx, bt.ID)
	if err != nil {
		return false, err
	}
	if rec == nil {
		completed, err := w.db.CompleteBatchIfDone(ctx, bt.ID)
		if err != nil {
			return true, err
		}
		if completed {
			_ = w.db.AddBatchAudit(ctx, bt.ID, bt.CustomerID,
				"completed", map[string]any{
					"sent": bt.Sent, "failed": bt.Failed,
					"skipped": bt.Skipped,
				})
			if !w.spawnRepeat(ctx, bt) {
				// Repeat nahi bana (DB galti) — recovery chakkar
				// thodi der baad phir koshish karega.
				w.deferBatch(bt.ID+":repeat",
					w.now().Add(30*w.unit))
			}
			return true, nil
		}
		// Pending bacha hai par abhi due nahi (retry delay) —
		// thodi der baad cycle phir uthayega.
		w.deferBatch(bt.ID, w.now().Add(2*w.unit))
		return true, nil
	}

	// Restart ke baad atka 'sending': kataar se juda ho to usi
	// message ka nateeja darj karo, dobara mat bhejo.
	if rec.Status == "sending" && rec.QueueMessageID != nil && *rec.QueueMessageID != "" {
		return w.waitAndFinish(ctx, bt, rec, *rec.QueueMessageID)
	}
	// 'sending' bina kataar jod ke: sequence beech me ho
	// (seq_step > 0) to wahi kadam aage badhega; warna enqueue
	// se pehle server band hua tha — pending karke aam raasta.
	resuming := rec.Status == "sending" && rec.SeqStep > 0
	if rec.Status == "sending" && !resuming {
		if _, err := w.db.ResetBatchRecipient(ctx, rec.ID); err != nil {
			return false, err
		}
		rec.Status = "pending"
	}

	seq := bt.Settings.Sequence
	if rec.SeqStep >= len(seq) && len(seq) > 0 {
		// Saare kadam ho gaye par finish darj nahi hua (restart
		// ki khidki) — sent darj karo, dobara mat bhejo.
		if rec.Status == "pending" {
			claimed, err := w.db.ClaimBatchRecipient(ctx, rec.ID,
				rec.RenderedText, rec.InstanceID, rec.MediaURL, rec.MediaType)
			if err != nil || !claimed {
				return false, err
			}
		}
		now := w.now()
		if err := w.db.FinishBatchRecipient(ctx, rec.ID, "sent", "", &now); err != nil {
			return false, err
		}
		return w.afterRecipient(ctx, bt)
	}

	// Opt-out har kadam se pehle phir jaancho — batch chalte hue
	// STOP aaya ho to ye number (aur sequence ke baaki kadam)
	// skip honge.
	optedOut, err := w.db.IsOptedOut(ctx, bt.CustomerID, rec.Phone)
	if err != nil {
		return false, err
	}
	if optedOut {
		if resuming {
			return false, w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "opted_out", nil)
		}
		return false, w.finishSkipped(ctx, rec, "opted_out")
	}

	// Segment: vars.label na mile to skipped (delay se pehle,
	// taaki skip par intezaar na ho).
	if !SegmentMatches(bt.Settings, rec) {
		if resuming {
			return false, w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "segment_mismatch", nil)
		}
		return false, w.finishSkipped(ctx, rec, "segment_mismatch")
	}
	// Status ek hi baar lagta hai — pehla gaya ho to baaki
	// recipient skipped (status_posted_once).
	if bt.Settings.Kind == "status" && bt.Sent > 0 {
		if resuming {
			return false, w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "status_posted_once", nil)
		}
		return false, w.finishSkipped(ctx, rec, "status_posted_once")
	}
	// Ek aadmi seema: pichhle dinon me is number ko customer ke
	// batch se seema jitne message ja chuke hon to skipped.
	if bt.Settings.RecipientLimitDays > 0 && bt.Settings.RecipientLimitCount > 0 &&
		!IsGroupRecipient(rec.Phone) && rec.SeqStep == 0 {
		since := w.now().Add(-time.Duration(bt.Settings.RecipientLimitDays) * 24 * time.Hour)
		count, err := w.db.CountBatchSendsToPhone(ctx, bt.CustomerID, rec.Phone, since, rec.ID)
		if err != nil {
			return false, err
		}
		if count >= bt.Settings.RecipientLimitCount {
			if resuming {
				return false, w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "recipient_limit", nil)
			}
			return false, w.finishSkipped(ctx, rec, "recipient_limit")
		}
	}

	plan := w.makePlan(bt, rec, attempted)
	if plan.rendered == "" && plan.mediaURL == "" && len(seq) == 0 &&
		plan.kind == "text" && !bt.Settings.NameImage {
		if len(bt.Messages) == 0 && bt.Settings.Media.URL == "" &&
			len(bt.Settings.MediaURLs) == 0 &&
			len(bt.Settings.LanguageMessages) == 0 {
			log.Printf("batch: batch %s me message template hi nahi hai — cancel kar rahe hain", bt.ID)
			_, _ = w.db.SkipPendingBatchRecipients(ctx, bt.ID, "cancelled")
			_, _ = w.db.SetBatchStatus(ctx, bt.ID,
				[]string{"running", "paused", "scheduled"}, "cancelled")
			return true, nil
		}
		// Template sirf anjaan {{var}} tha — khali message
		// bhejna bekaar hai, skipped darj karo.
		return false, w.finishSkipped(ctx, rec, "empty_message")
	}
	if len(seq) > 0 && seq[rec.SeqStep].Type == "text" &&
		strings.TrimSpace(plan.rendered) == "" {
		if resuming {
			return false, w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "empty_message", nil)
		}
		return false, w.finishSkipped(ctx, rec, "empty_message")
	}

	// Quiet hours: band samay me batch rukega (deferred),
	// instance doosre kaam ke liye khali rahega.
	if inQuiet, until := QuietUntil(bt.Settings.QuietHours, w.now()); inQuiet {
		_ = w.db.SetBatchWaitReason(ctx, bt.ID, "quiet_hours")
		w.deferBatch(bt.ID, until)
		return true, nil
	}

	// Number rotation + ghanta/din seema: baari wala instance
	// pehle, uski seema poori ho to rotation ka agla number;
	// sabki seema poori ho to sabse jaldi khulne tak deferred.
	instanceID, waitReason, waitUntil, err := w.pickInstance(ctx, bt, rec, attempted)
	if err != nil {
		return false, err
	}
	if instanceID == "" {
		_ = w.db.SetBatchWaitReason(ctx, bt.ID, waitReason)
		w.deferBatch(bt.ID, waitUntil)
		return true, nil
	}
	plan.instanceID = instanceID
	if bt.WaitReason != "" && bt.WaitReason != "check_failed" {
		// check_failed jaanch safal hone par hi saaf hoga (neeche),
		// warna har chakkar me karan jhalakta rahega.
		_ = w.db.SetBatchWaitReason(ctx, bt.ID, "")
	}

	// check_numbers sirf recipient ki pehli koshish par.
	if bt.Settings.CheckNumbers && rec.SeqStep == 0 && rec.Attempts == 0 &&
		!IsGroupRecipient(rec.Phone) {
		if w.checker == nil {
			log.Printf("batch: batch %s me check_numbers hai par checker nahi hai — jaanch chhodkar aage badh rahe hain", bt.ID)
		} else {
			onWA, err := w.checkNumber(ctx, plan.instanceID, rec.Phone)
			if err != nil {
				// Instance band ho to jaanch har baar fail hogi —
				// batch chup-chaap atka na dikhe, karan report me
				// wait_reason bankar dikhega. Jaanch safal hote
				// hi neeche saaf ho jayega.
				_ = w.db.SetBatchWaitReason(ctx, bt.ID, "check_failed")
				log.Printf("batch: batch %s number jaanch fail, rukkar dobara koshish hogi: %v", bt.ID, err)
				if !sleepCtx(ctx, 5*w.unit) {
					return true, nil
				}
				return false, nil
			}
			if bt.WaitReason == "check_failed" {
				_ = w.db.SetBatchWaitReason(ctx, bt.ID, "")
			}
			if !onWA {
				return false, w.finishSkipped(ctx, rec, "not_on_whatsapp")
			}
		}
	}

	// Delay + aaram pehle recipient se pehle nahi lagta; retry
	// par retry_delay lag chuka hai, sequence kadam par gap.
	if attempted > 0 && rec.SeqStep == 0 && rec.Attempts == 0 {
		if bt.Settings.BatchSize > 0 && bt.Settings.RestSeconds > 0 &&
			attempted%bt.Settings.BatchSize == 0 {
			if stopped := w.waitWhileRunning(ctx, bt.ID,
				time.Duration(bt.Settings.RestSeconds)*w.unit); stopped {
				return true, nil
			}
		}
		delay := w.randDelay(bt.Settings.DelayMinSeconds, bt.Settings.DelayMaxSeconds)
		if delay > 0 {
			if stopped := w.waitWhileRunning(ctx, bt.ID,
				time.Duration(delay)*w.unit); stopped {
				return true, nil
			}
		}
	}

	// Delay/aaram ke beech quiet hours shuru ho gaya ho to
	// message band samay me nahi jayega — pehli jaanch delay se
	// pehle thi, lamba aaram use paar kar sakta hai.
	if inQuiet, until := QuietUntil(bt.Settings.QuietHours, w.now()); inQuiet {
		_ = w.db.SetBatchWaitReason(ctx, bt.ID, "quiet_hours")
		w.deferBatch(bt.ID, until)
		return true, nil
	}

	// Claim typing se pehle: rendered/instance/media pakka ho
	// jaye, do worker ek recipient na uthayein.
	if !resuming {
		claimed, err := w.db.ClaimBatchRecipient(ctx, rec.ID, plan.rendered,
			plan.instanceID, plan.mediaURL, plan.mediaType)
		if err != nil {
			return false, err
		}
		if !claimed {
			return false, nil
		}
		rec.Status = "sending"
		rec.RenderedText = plan.rendered
		rec.InstanceID = plan.instanceID
		rec.MediaURL, rec.MediaType = plan.mediaURL, plan.mediaType
	}
	if plan.variant != "" && rec.Variant != plan.variant {
		if err := w.db.SetRecipientVariant(ctx, rec.ID, plan.variant); err != nil {
			log.Printf("batch: variant darj nahi hua (recipient %s): %v", rec.ID, err)
		} else {
			rec.Variant = plan.variant
		}
	}
	// {{link}} ko apne redirect se ghumao — click yahin se
	// gina jayega. Retry par rendered pehle se ghuma hua hai.
	if plan.linkTarget != "" {
		plan.rendered = w.wrapLink(ctx, bt.ID, rec.ID, plan.rendered, plan.linkTarget)
		rec.RenderedText = plan.rendered
	}

	// Typing simulation.
	if bt.Settings.TypingSeconds > 0 {
		w.sendTyping(ctx, plan.instanceID, rec.Phone, true)
		stopped := w.waitWhileRunning(ctx, bt.ID,
			time.Duration(bt.Settings.TypingSeconds)*w.unit)
		w.sendTyping(ctx, plan.instanceID, rec.Phone, false)
		if stopped {
			if ctx.Err() != nil {
				_, _ = w.db.ResetBatchRecipient(context.WithoutCancel(ctx), rec.ID)
				return true, nil
			}
			fresh, err := w.db.GetBatch(ctx, bt.ID)
			if err == nil && fresh.Status == "cancelled" {
				_ = w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "cancelled", nil)
				_, _ = w.db.SkipPendingBatchRecipients(ctx, bt.ID, "cancelled")
			} else {
				_, _ = w.db.ResetBatchRecipient(ctx, rec.ID)
			}
			return true, nil
		}
	}

	// Asal bhejna maujooda kataar se.
	fromJID := ""
	if inst, err := w.db.GetInstance(ctx, plan.instanceID); err == nil && inst.Phone != "" {
		fromJID = store.ChatJIDFor(inst.Phone)
	}
	toPhone := rec.Phone
	if plan.kind == "status" {
		toPhone = "status@broadcast"
	}
	// Idempotency chaabi recipient+sequence kadam+koshish se:
	// enqueue ke baad kataar-jod se pehle server band ho to
	// restart par yahi chaabi wahi purana message laayegi —
	// doosra message nahi jayega. Retry par attempts badh chuka
	// hota hai, isliye retry ka message naya banta hai.
	idemKey := fmt.Sprintf("batch:%s:%d:%d", rec.ID, rec.SeqStep, rec.Attempts)
	msg, _, err := w.db.EnqueueIdempotent(ctx, &store.Message{
		InstanceID:     plan.instanceID,
		ToPhone:        toPhone,
		Text:           plan.rendered,
		Kind:           plan.kind,
		MediaType:      plan.mediaType,
		MediaURL:       plan.mediaURL,
		FromJID:        fromJID,
		Payload:        store.MarshalPayload(plan.payload),
		IdempotencyKey: &idemKey,
	})
	if err != nil {
		_, _ = w.db.ResetBatchRecipient(ctx, rec.ID)
		return false, fmt.Errorf("batch message kataar me nahi gaya: %w", err)
	}
	if err := w.db.SetRecipientQueueMessage(ctx, rec.ID, msg.ID); err != nil {
		log.Printf("batch: recipient %s kataar message %s se nahi juda: %v", rec.ID, msg.ID, err)
	}
	if w.wakeQueue != nil {
		w.wakeQueue()
	}
	return w.waitAndFinish(ctx, bt, rec, msg.ID)
}

// makePlan template/media/link rotation se is kadam ka message
// tay karta hai. Retry par purana rendered/media hi rahega.
// Kind (poll/voice/location/contact/sticker/status),
// bhasha template, A/B variant, naam-photo, mention/link-preview
// payload yahin banta hai.
func (w *Worker) makePlan(bt *store.Batch, rec *store.BatchRecipient, attempted int) sendPlan {
	s := bt.Settings
	if len(s.Sequence) > 0 {
		step := s.Sequence[rec.SeqStep]
		rendered, target := renderWithLinkTarget(step.Text, rec, s.Links, attempted)
		plan := sendPlan{rendered: rendered, kind: "text", linkTarget: target,
			payload: store.MessagePayload{
				GroupMentions: s.GroupMentions, LinkPreview: s.LinkPreview,
			}}
		if step.Type == "media" {
			plan.kind = "media"
			plan.mediaURL = step.MediaURL
			plan.mediaType = MediaTypeForURL(step.MediaURL)
		}
		return plan
	}

	kind := s.Kind
	if kind == "" {
		kind = "text"
	}
	plan := sendPlan{kind: kind}

	// Template chunaav: bhasha > A/B > rotation.
	template, variant := "", ""
	if langTemplate := LanguageTemplate(s, rec); langTemplate != "" {
		template = langTemplate
	} else if len(bt.Messages) > 0 {
		idx := attempted % len(bt.Messages)
		if s.ABTest && len(bt.Messages) >= 2 {
			variant = rec.Variant
			if variant != "A" && variant != "B" {
				variant = ABVariant(attempted)
			}
			if variant == "B" {
				idx = 1
			} else {
				idx = 0
			}
		} else if (s.Media.URL != "" || s.NameImage) &&
			len(s.MediaURLs) == 0 && !s.Media.CaptionRotation && !s.ABTest {
			// Ek media + caption_rotation band: caption pehla
			// template hi har baar.
			idx = 0
		}
		template = bt.Messages[idx]
	}
	plan.variant = variant
	rendered, target := renderWithLinkTarget(template, rec, s.Links, attempted)
	plan.rendered, plan.linkTarget = rendered, target

	// Retry: purana rendered/media hi jayega (link pehle se
	// ghuma hua hai), payload settings se dobara banega.
	retry := rec.Attempts > 0 && rec.RenderedText != ""
	if retry {
		plan.rendered = rec.RenderedText
		plan.linkTarget = ""
		plan.mediaURL, plan.mediaType = rec.MediaURL, rec.MediaType
		if plan.variant == "" {
			plan.variant = rec.Variant
		}
	}

	switch kind {
	case "poll":
		question, qTarget := renderWithLinkTarget(s.Poll.Question, rec, s.Links, attempted)
		options := make([]string, 0, len(s.Poll.Options))
		for _, o := range s.Poll.Options {
			options = append(options,
				strings.TrimSpace(RenderTemplate(o, rec)))
		}
		plan.rendered, plan.linkTarget = question, qTarget
		if retry {
			plan.rendered, plan.linkTarget = rec.RenderedText, ""
		}
		plan.payload = store.MessagePayload{
			PollQuestion: question, PollOptions: options,
		}
		plan.mediaURL, plan.mediaType = "", ""
	case "voice":
		plan.mediaURL, plan.mediaType = s.VoiceURL, "audio"
		plan.payload = store.MessagePayload{
			VoiceNote: true, GroupMentions: s.GroupMentions,
		}
		if !retry {
			plan.rendered = "" // voice note par caption nahi lagta
			plan.linkTarget = ""
		}
	case "location":
		name := RenderTemplate(s.Location.Name, rec)
		address := RenderTemplate(s.Location.Address, rec)
		plan.payload = store.MessagePayload{
			Lat: s.Location.Lat, Lng: s.Location.Lng,
			LocationName: name, LocationAddress: address,
		}
		plan.mediaURL, plan.mediaType = "", ""
		if !retry {
			plan.rendered = strings.TrimSpace(strings.Join(
				[]string{name, address}, " — "))
			if plan.rendered == "—" {
				plan.rendered = ""
			}
			plan.linkTarget = ""
		}
	case "contact":
		phone, _ := store.NormalizePhone(s.Contact.Phone)
		if phone == "" {
			phone = s.Contact.Phone
		}
		name := RenderTemplate(s.Contact.Name, rec)
		plan.payload = store.MessagePayload{
			ContactName: name, ContactPhone: phone,
		}
		plan.mediaURL, plan.mediaType = "", ""
		if !retry {
			plan.rendered = name
			plan.linkTarget = ""
		}
	case "sticker":
		plan.mediaURL, plan.mediaType = s.StickerURL, "image"
		if !retry {
			plan.rendered, plan.linkTarget = "", ""
		}
	case "status":
		plan.payload = store.MessagePayload{}
		if s.Status.MediaURL != "" {
			plan.mediaURL = s.Status.MediaURL
			plan.mediaType = s.Status.Type
			if plan.mediaType == "text" || plan.mediaType == "" {
				plan.mediaType = MediaTypeForURL(s.Status.MediaURL)
			}
		} else {
			plan.mediaURL, plan.mediaType = "", ""
		}
		if !retry && strings.TrimSpace(s.Status.Text) != "" {
			text, tTarget := renderWithLinkTarget(s.Status.Text, rec, s.Links, attempted)
			plan.rendered, plan.linkTarget = text, tTarget
		}
	default: // text (media caption ke saath bhi yahi)
		plan.payload = store.MessagePayload{
			GroupMentions: s.GroupMentions, LinkPreview: s.LinkPreview,
		}
		if !retry {
			if len(s.MediaURLs) > 0 {
				plan.mediaURL = s.MediaURLs[attempted%len(s.MediaURLs)]
				plan.mediaType = s.Media.Type
				if plan.mediaType == "" {
					plan.mediaType = MediaTypeForURL(plan.mediaURL)
				}
			} else if s.Media.URL != "" {
				plan.mediaURL = s.Media.URL
				plan.mediaType = s.Media.Type
				if plan.mediaType == "" {
					plan.mediaType = MediaTypeForURL(plan.mediaURL)
				}
			}
		}
		if plan.mediaURL != "" {
			plan.kind = "media"
		}
		if s.NameImage {
			// Naam-wali photo server par banti hai; caption
			// rendered text hai. Photo na bane to text hi
			// jayega, log me karan rahega.
			if payload, err := nameImagePayload(rec); err == nil {
				plan.kind = "media"
				plan.mediaType = "image"
				plan.mediaURL = ""
				payload.GroupMentions = s.GroupMentions
				payload.LinkPreview = s.LinkPreview
				plan.payload = payload
			} else {
				log.Printf("batch: naam photo nahi bani (recipient %s): %v — text jayega", rec.ID, err)
			}
		}
	}
	return plan
}

// pickInstance rotation se instance chunta hai jiski ghanta/din
// seema me jagah ho. Retry/resume par wahi purana instance —
// uski seema poori ho to intezaar, number nahi badlega.
// Jagah na ho to ("", karan, kab khulega, nil).
func (w *Worker) pickInstance(ctx context.Context, bt *store.Batch,
	rec *store.BatchRecipient, attempted int) (string, string, time.Time, error) {
	s := bt.Settings
	candidates := batchInstanceIDs(bt)
	if rec.InstanceID != "" {
		candidates = []string{rec.InstanceID}
	} else if len(candidates) > 1 {
		start := attempted % len(candidates)
		rotated := make([]string, 0, len(candidates))
		rotated = append(rotated, candidates[start:]...)
		rotated = append(rotated, candidates[:start]...)
		candidates = rotated
	}
	if s.HourlyLimit <= 0 && s.DailyLimit <= 0 {
		return candidates[0], "", time.Time{}, nil
	}
	now := w.now()
	var earliest time.Time
	reason := ""
	for _, inst := range candidates {
		blockedUntil, blockedReason, err := w.instanceBlockedUntil(ctx, inst, s, now)
		if err != nil {
			return "", "", time.Time{}, err
		}
		if blockedUntil.IsZero() {
			return inst, "", time.Time{}, nil
		}
		if earliest.IsZero() || blockedUntil.Before(earliest) {
			earliest, reason = blockedUntil, blockedReason
		}
	}
	// Thoda sa aage taaki khidki pakki khul jaye.
	return "", reason, earliest.Add(time.Second), nil
}

// instanceBlockedUntil batata hai instance seema se kab tak
// band hai; band na ho to zero time.
func (w *Worker) instanceBlockedUntil(ctx context.Context, instanceID string,
	s store.BatchSettings, now time.Time) (time.Time, string, error) {
	var until time.Time
	reason := ""
	if s.HourlyLimit > 0 {
		count, oldest, err := w.db.InstanceSentSince(ctx, instanceID, now.Add(-time.Hour))
		if err != nil {
			return time.Time{}, "", err
		}
		if count >= s.HourlyLimit && oldest != nil {
			until, reason = oldest.Add(time.Hour), "hourly_limit"
		}
	}
	if s.DailyLimit > 0 {
		count, oldest, err := w.db.InstanceSentSince(ctx, instanceID, now.Add(-24*time.Hour))
		if err != nil {
			return time.Time{}, "", err
		}
		if count >= s.DailyLimit && oldest != nil {
			if d := oldest.Add(24 * time.Hour); d.After(until) {
				until, reason = d, "daily_limit"
			}
		}
	}
	return until, reason, nil
}

// finishSkipped pending recipient ko skipped darj karta hai.
func (w *Worker) finishSkipped(ctx context.Context, rec *store.BatchRecipient, reason string) error {
	claimed, err := w.db.ClaimBatchRecipient(ctx, rec.ID, rec.RenderedText,
		rec.InstanceID, rec.MediaURL, rec.MediaType)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	return w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", reason, nil)
}

// waitAndFinish kataar wale message ki asal sthiti ka intezaar
// karke recipient ka nateeja darj karta hai: sent par sequence
// ka agla kadam / auto-delete record / finish; failed par retry
// ya finish; phir auto-stop jaanch aur batch sthiti.
func (w *Worker) waitAndFinish(ctx context.Context, bt *store.Batch,
	rec *store.BatchRecipient, messageID string) (bool, error) {
	msg, done, err := w.waitQueued(ctx, bt, rec, messageID)
	if err != nil || done {
		return done, err
	}
	switch msg.Status {
	case "sent":
		w.scheduleAutoDelete(ctx, bt, rec, msg)
		seq := bt.Settings.Sequence
		if len(seq) > 0 && rec.SeqStep+1 < len(seq) {
			next := rec.SeqStep + 1
			if err := w.db.AdvanceRecipientSequence(ctx, rec.ID, next); err != nil {
				return false, err
			}
			rec.SeqStep = next
			rec.QueueMessageID = nil
			if gap := seq[next].GapSeconds; gap > 0 {
				if stopped := w.waitWhileRunning(ctx, bt.ID,
					time.Duration(gap)*w.unit); stopped {
					if ctx.Err() != nil {
						return true, nil
					}
					fresh, err := w.db.GetBatch(ctx, bt.ID)
					if err == nil && fresh.Status == "cancelled" {
						_ = w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "cancelled", nil)
						_, _ = w.db.SkipPendingBatchRecipients(ctx, bt.ID, "cancelled")
					}
					// Pause par recipient 'sending' seq_step ke
					// saath bacha hai — resume wahin se.
					return true, nil
				}
			}
			return false, nil // agla kadam step() me
		}
		if err := w.db.FinishBatchRecipient(ctx, rec.ID, "sent", "", msg.SentAt); err != nil {
			return false, err
		}
		sentAt := w.now()
		if msg.SentAt != nil {
			sentAt = *msg.SentAt
		}
		w.scheduleFollowups(ctx, bt, rec, sentAt)
		return w.afterRecipient(ctx, bt)
	case "failed":
		if rec.Attempts < bt.Settings.RetryCount {
			nextAt := w.now().Add(time.Duration(bt.Settings.RetryDelaySeconds) * w.unit)
			requeued, err := w.db.RequeueBatchRecipient(ctx, rec.ID, nextAt)
			if err != nil {
				return false, err
			}
			if requeued {
				// Retry due hone tak doosre recipient aage
				// badhenge; sirf yahi bacha ho to step()
				// deferred karega.
				return w.afterRecipientNoStop(ctx, bt.ID)
			}
		}
		if err := w.db.FinishBatchRecipient(ctx, rec.ID, "failed", msg.FailReason, nil); err != nil {
			return false, err
		}
		return w.afterRecipient(ctx, bt)
	case "cancelled":
		if err := w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "cancelled", nil); err != nil {
			return false, err
		}
		return w.afterRecipient(ctx, bt)
	}
	return false, nil
}

// scheduleAutoDelete sent message ka auto-delete record banata
// hai (auto_delete_seconds > 0 ho tabhi). WA message ID na ho to
// delete mumkin nahi — log me saaf rahega.
func (w *Worker) scheduleAutoDelete(ctx context.Context, bt *store.Batch,
	rec *store.BatchRecipient, msg *store.Message) {
	if bt.Settings.AutoDeleteSeconds <= 0 {
		return
	}
	if msg.WAMessageID == "" {
		log.Printf("batch: batch %s recipient %s ka WA message ID nahi hai — auto-delete nahi ho payega", bt.ID, rec.ID)
		return
	}
	instanceID := rec.InstanceID
	if instanceID == "" {
		instanceID = bt.InstanceID
	}
	// Status broadcast par gaya tha — revoke bhi wahi pata
	// maangta hai, recipient ke number par nahi.
	phone := rec.Phone
	if bt.Settings.Kind == "status" {
		phone = "status@broadcast"
	}
	sentAt := w.now()
	if msg.SentAt != nil {
		sentAt = *msg.SentAt
	}
	err := w.db.ScheduleBatchAutoDelete(ctx, &store.BatchAutoDelete{
		BatchID:     bt.ID,
		InstanceID:  instanceID,
		Phone:       phone,
		WAMessageID: msg.WAMessageID,
		DeleteAt:    sentAt.Add(time.Duration(bt.Settings.AutoDeleteSeconds) * w.unit),
	})
	if err != nil {
		log.Printf("batch: auto-delete record nahi bana (batch %s): %v", bt.ID, err)
	}
}

// processAutoDeletes due auto-delete revoke karta hai. Fail par
// 5 koshish tak backoff se dobara, phir failed darj — record
// kabhi chup-chaap gayab nahi hota. Ek samay me ek hi chakkar.
func (w *Worker) processAutoDeletes(ctx context.Context) {
	w.mu.Lock()
	if w.deleting {
		w.mu.Unlock()
		return
	}
	w.deleting = true
	w.mu.Unlock()
	go func() {
		defer func() {
			w.mu.Lock()
			w.deleting = false
			w.mu.Unlock()
		}()
		due, err := w.db.DueBatchAutoDeletes(ctx, 50)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("batch: due auto-delete nahi mile: %v", err)
			}
			return
		}
		for _, ad := range due {
			if ctx.Err() != nil {
				return
			}
			if w.revoker == nil {
				_ = w.db.FinishBatchAutoDelete(ctx, ad.ID, "failed",
					"revoke_not_configured")
				continue
			}
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := w.revoker.RevokeMessage(rctx, ad.InstanceID, ad.Phone, ad.WAMessageID)
			cancel()
			if err == nil {
				_ = w.db.FinishBatchAutoDelete(ctx, ad.ID, "done", "")
				continue
			}
			if ad.Attempts+1 >= 5 {
				_ = w.db.FinishBatchAutoDelete(ctx, ad.ID, "failed", err.Error())
			} else {
				nextAt := w.now().Add(time.Duration(ad.Attempts+1) * 300 * w.unit)
				_ = w.db.RetryBatchAutoDelete(ctx, ad.ID, nextAt, err.Error())
			}
		}
	}()
}

// waitQueued kataar wale message ki aakhri sthiti ka intezaar
// karta hai. done=true matlab server band ho raha hai ya cancel
// par kataar wala message rok liya gaya (recipient darj ho
// chuka hai).
func (w *Worker) waitQueued(ctx context.Context, bt *store.Batch,
	rec *store.BatchRecipient, messageID string) (*store.Message, bool, error) {
	for {
		if ctx.Err() != nil {
			return nil, true, nil
		}
		msg, err := w.db.GetMessage(ctx, messageID)
		if err != nil {
			return nil, false, err
		}
		switch msg.Status {
		case "sent", "failed", "cancelled":
			return msg, false, nil
		}
		fresh, err := w.db.GetBatch(ctx, bt.ID)
		if err == nil && fresh.Status == "cancelled" && msg.Status == "queued" {
			if cancelled, err := w.db.CancelQueuedMessage(ctx, messageID); err == nil && cancelled {
				if err := w.db.FinishBatchRecipient(ctx, rec.ID, "skipped", "cancelled", nil); err != nil {
					return nil, false, err
				}
				_, _ = w.db.SkipPendingBatchRecipients(ctx, bt.ID, "cancelled")
				return nil, true, nil
			}
		}
		if !sleepCtx(ctx, w.pollInterval) {
			return nil, true, nil
		}
	}
}

// afterRecipient ek recipient ke aakhri nateeje ke baad
// auto-stop jaanchta hai aur batch sthiti dekhta hai.
func (w *Worker) afterRecipient(ctx context.Context, bt *store.Batch) (bool, error) {
	fresh, err := w.db.GetBatch(ctx, bt.ID)
	if err != nil {
		return false, err
	}
	if fresh.Status == "running" {
		if stop, percent := AutoStopTriggered(fresh.Settings, fresh.Sent, fresh.Failed); stop {
			reason := fmt.Sprintf("auto_stop_fail_percent: %d failed of %d (%.1f%% >= %.1f%%)",
				fresh.Failed, fresh.Sent+fresh.Failed, percent,
				fresh.Settings.AutoStopFailPercent)
			if stopped, err := w.db.StopBatch(ctx, bt.ID, reason); err == nil && stopped {
				log.Printf("batch: batch %s auto-stop: %s", bt.ID, reason)
				_ = w.db.AddBatchAudit(ctx, bt.ID, bt.CustomerID,
					"auto_stopped", map[string]any{"reason": reason})
				return true, nil
			} else if err != nil {
				return false, err
			}
		}
	}
	return w.afterRecipientNoStop(ctx, bt.ID)
}

func (w *Worker) afterRecipientNoStop(ctx context.Context, batchID string) (bool, error) {
	fresh, err := w.db.GetBatch(ctx, batchID)
	if err != nil {
		return false, err
	}
	switch fresh.Status {
	case "paused", "completed", "stopped", "scheduled", "awaiting_approval":
		return true, nil
	case "cancelled":
		_, _ = w.db.SkipPendingBatchRecipients(ctx, batchID, "cancelled")
		return true, nil
	}
	return false, nil
}

// waitWhileRunning diye samay tak rukta hai, beech me batch
// pause/cancel ho ya server band ho to turant lautta hai.
func (w *Worker) waitWhileRunning(ctx context.Context, batchID string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return false
		}
		step := w.pollInterval
		if remain < step {
			step = remain
		}
		if !sleepCtx(ctx, step) {
			return true
		}
		if time.Until(deadline) <= 0 {
			return false
		}
		fresh, err := w.db.GetBatch(ctx, batchID)
		if err == nil && fresh.Status != "running" {
			return true
		}
	}
}

func (w *Worker) checkNumber(ctx context.Context, instanceID, phone string) (bool, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	results, err := w.checker.CheckNumbers(cctx, instanceID, []string{phone})
	if err != nil {
		return false, err
	}
	for _, r := range results {
		if r.Phone == phone {
			return r.IsIn, nil
		}
	}
	if len(results) == 1 {
		return results[0].IsIn, nil
	}
	return false, fmt.Errorf("number jaanch ka jawab adhura hai")
}

func (w *Worker) sendTyping(ctx context.Context, instanceID, phone string, composing bool) {
	if w.typer == nil {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := w.typer.SendTyping(tctx, instanceID, phone, composing); err != nil {
		log.Printf("batch: typing presence nahi gayi (instance %s): %v", instanceID, err)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// randomBetween min-max ke beech ka ank deta hai (dono sire
// samet). min>=max ho to min hi milega.
func randomBetween(min, max int) int {
	if max <= min {
		return min
	}
	return min + rand.IntN(max-min+1)
}

// EstimateSeconds count recipient bhejne ka anumaan deta hai:
// har message par typing, sequence ke gap, beech me ausat delay,
// har batch_size ke baad rest, aur ghanta/din seema ka intezaar
// (rotation ke har instance ki seema alag gin-ti hai; sequence
// ka har kadam seema me gin-ta hai). Status ek hi baar lagta
// hai, isliye uska count 1 hai. Quiet hours / retry / kataar ka
// antar isme nahi hai — ye anumaan hai, vaada nahi.
func EstimateSeconds(count int, s store.BatchSettings) int {
	if count <= 0 {
		return 0
	}
	if s.Kind == "status" {
		count = 1
	}
	perRecipient := float64(s.TypingSeconds)
	sendsPerRecipient := 1
	if len(s.Sequence) > 0 {
		sendsPerRecipient = len(s.Sequence)
		perRecipient = float64(s.TypingSeconds * len(s.Sequence))
		for _, step := range s.Sequence[1:] {
			perRecipient += float64(step.GapSeconds)
		}
	}
	total := float64(count) * perRecipient
	if count > 1 {
		avgDelay := float64(s.DelayMinSeconds+s.DelayMaxSeconds) / 2
		total += float64(count-1) * avgDelay
		if s.BatchSize > 0 && s.RestSeconds > 0 {
			rests := (count - 1) / s.BatchSize
			total += float64(rests * s.RestSeconds)
		}
	}
	// Seema: kul bheje jaane wale message instanceon me bant-te
	// hain; seema se zyada hon to khidki khulne ka intezaar
	// anumaan se chhota nahi hoga.
	instances := len(s.InstanceIDs)
	if instances < 1 {
		instances = 1
	}
	sends := count * sendsPerRecipient
	for _, limit := range []struct {
		perInstance int
		window      float64
	}{
		{s.HourlyLimit, 3600},
		{s.DailyLimit, 86400},
	} {
		capacity := limit.perInstance * instances
		if capacity > 0 && sends > capacity {
			windows := math.Ceil(float64(sends)/float64(capacity)) - 1
			if wait := windows * limit.window; wait > total {
				total = wait
			}
		}
	}
	return int(math.Ceil(total))
}

var templateVar = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// RenderTemplate template ke {{name}} / {{column}} bharata hai:
// name recipient ke naam se, phone number se, baaki vars se
// (chaabi chhote-bade akshar me alag ho tab bhi mil jayegi).
// Na mile to khaali jagah — aadha {{city}} grahak ko nahi
// dikhega.
func RenderTemplate(template string, rec *store.BatchRecipient) string {
	return templateVar.ReplaceAllStringFunc(template, func(match string) string {
		key := strings.TrimSpace(templateVar.FindStringSubmatch(match)[1])
		switch strings.ToLower(key) {
		case "name":
			if rec.Name != "" {
				return rec.Name
			}
			if v, ok := rec.Vars[key]; ok {
				return varText(v)
			}
			return ""
		case "phone":
			return rec.Phone
		}
		if v, ok := rec.Vars[key]; ok {
			return varText(v)
		}
		for k, v := range rec.Vars {
			if strings.EqualFold(k, key) {
				return varText(v)
			}
		}
		return ""
	})
}

func varText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// PrepareRecipients batch banne se pehle recipient taiyaar karta
// hai: number normalize, galat number / dedupe wala dohra /
// opt-out wala skipped karan ke saath, baaki pending. optouts
// normalize hue numberon ka set hai.
func PrepareRecipients(in []store.BatchRecipient, dedupe bool, optouts map[string]bool) []store.BatchRecipient {
	out := make([]store.BatchRecipient, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		r.Name = strings.TrimSpace(r.Name)
		if r.Vars == nil {
			r.Vars = map[string]any{}
		}
		// Group JID recipient waise hi rahega (group_mentions
		// ke liye); opt-out/dedupe number wale niyam group par
		// dedupe tak hi lagenge.
		if groupJID, ok := NormalizeGroupJID(r.Phone); ok {
			r.Phone = groupJID
			if dedupe && seen[groupJID] {
				r.Status = "skipped"
				r.Error = "duplicate"
			} else {
				r.Status = "pending"
				r.Error = ""
			}
			seen[groupJID] = true
			out = append(out, r)
			continue
		}
		phone, ok := store.NormalizePhone(r.Phone)
		if !ok {
			r.Phone = strings.TrimSpace(r.Phone)
			r.Status = "skipped"
			r.Error = "invalid_phone"
			out = append(out, r)
			continue
		}
		r.Phone = phone
		switch {
		case optouts[phone]:
			r.Status = "skipped"
			r.Error = "opted_out"
		case dedupe && seen[phone]:
			r.Status = "skipped"
			r.Error = "duplicate"
		default:
			r.Status = "pending"
			r.Error = ""
		}
		seen[phone] = true
		out = append(out, r)
	}
	return out
}
