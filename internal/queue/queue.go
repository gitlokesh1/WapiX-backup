// Package queue message ki kataar hai — API aur engine ke beech ki deewaar.
//
// API se aaya har message pehle DB ki kataar me jayega (store.EnqueueMessage),
// engine ko seedha kabhi nahi. Worker har instance ki kataar alag chalata
// hai: ek instance ruke to doosre ka kaam nahi rukta. Raftaar par niyantran
// yahin hai — ek instance se minInterval se tez message kabhi nahi jayega,
// taaki achanak baadh jaisa vyavhaar na bane.
// (docs/architecture.md, Section 3.5)
package queue

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gitlokesh1/WapiX/internal/billing"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// Sender asal bhejne wala hai — session parat ise pura karegi (kind ke
// hisaab se text/media/group/status). Safal ho to WhatsApp wali message
// ID lautaye.
type Sender interface {
	SendQueued(ctx context.Context, msg *store.Message) (string, error)
}

// Notifier webhook event bhejne wala hai (webhook.Dispatcher ise pura
// karta hai). Dispatch rukna nahi chahiye — wo apna kaam peeche chalata hai.
type Notifier interface {
	Dispatch(instanceID, event string, payload any)
}

// UploadCleaner message ki upload file saaf karne wala hai (session
// Manager ise pura karta hai). Sender ye bhi pura kare to pakke fail
// par file saaf ho jaati hai; retry baki ho to file bachi rehti hai.
type UploadCleaner interface {
	CleanupUpload(msg *store.Message)
}

// sendTimeout ek message bhejne ki upari seema hai — atka hua sender
// instance ki kataar hamesha ke liye band na kar de.
const sendTimeout = 2 * time.Minute

const (
	// maxAttempts ek message ki kul koshishon ki seema hai. Transient
	// karan (disconnect/network/timeout) par message kataar me wapas
	// jaata hai; seema khatm ho tabhi pakka fail hota hai.
	maxAttempts = 10
	// retryBackoffBase/Cap: agli koshish ka antar 30s, 1m, 2m, 4m,
	// 8m, phir 15m cap — kul lagbhag 75 minute ki khidki, taaki
	// instance ke dobara judne ka pura mauka mile.
	retryBackoffBase = 30 * time.Second
	retryBackoffCap  = 15 * time.Minute
	// sendingLease atke hue 'sending' message ki lease hai — bhejne
	// ke timeout se lambi, taaki chalti koshish sweep me na aaye.
	sendingLease = sendTimeout + time.Minute
	// sweepInterval atke message ki jaanch ka antar hai.
	sweepInterval = time.Minute
	// markTimeout sthiti darj karne ka chhota alag timeout hai —
	// server band hote samay bhi mark pura ho jaye.
	markTimeout = 10 * time.Second
)

// Store kataar ko DB se jo chahiye uska anubandh hai — asal
// implementation store.DB hai, test me nakli chal sakta hai.
type Store interface {
	ListQueuedInstanceIDs(ctx context.Context) ([]string, error)
	ClaimNextMessage(ctx context.Context, instanceID string) (*store.Message, error)
	MarkMessageSent(ctx context.Context, id, waMessageID string) error
	MarkMessageFailed(ctx context.Context, id, reason string) error
	// RequeueMessage transient fail par message kataar me wapas
	// daalta hai, agli koshish ke samay ke saath.
	RequeueMessage(ctx context.Context, id, reason string, nextAttemptAt time.Time) error
	// SweepStuckSending lease se purane atke 'sending' message
	// kataar me wapas daalta hai.
	SweepStuckSending(ctx context.Context, lease time.Duration) (int64, error)
	// Bhejne se pehle subscription jaanch ke liye: instance ka
	// malik aur uski subscription sthiti.
	GetInstance(ctx context.Context, id string) (*store.Instance, error)
	GetCustomer(ctx context.Context, id string) (*store.Customer, error)
}

// Worker kataar chalane wala hai. Run ek baar chalao; Wake se turant
// chakkar lagwa sakte ho (naya message aate hi, 1 second ka intezaar nahi).
// Admin kataar rok (pause) sakta hai aur send interval badal sakta
// hai — dono DB setting me rehte hain, boot par wahan se lagte hain
// (SetPaused/SetInterval), isliye restart ke baad bhi yaad rehte hain.
type Worker struct {
	db       Store
	sender   Sender
	notifier Notifier
	// intervalNs ek instance se do message ke beech ka kam-se-kam
	// antar (nanosecond) hai; admin setting se badal sakta hai.
	intervalNs atomic.Int64
	// paused true ho to worker koi message nahi uthata; kataar
	// DB me waisi hi rehti hai, resume par aage badhti hai.
	paused atomic.Bool

	wake chan struct{}

	mu       sync.Mutex
	running  map[string]bool      // instanceID -> kataar chal rahi hai (single-flight)
	lastSent map[string]time.Time // instanceID -> aakhri bhejne ka samay (raftaar antar)
	// blocked instanceID -> aakhri ruka hua karan, taaki har
	// 1-second chakkar me wahi log line dobara na chhape.
	blocked map[string]string
}

// NewWorker worker banata hai. minInterval ek instance se do message ke
// beech ka kam-se-kam antar hai; 0 do to antar nahi lagega. notifier nil
// ho sakta hai (tab webhook event nahi jayenge).
func NewWorker(db Store, sender Sender, notifier Notifier, minInterval time.Duration) *Worker {
	w := &Worker{
		db:       db,
		sender:   sender,
		notifier: notifier,
		wake:     make(chan struct{}, 1),
		running:  make(map[string]bool),
		lastSent: make(map[string]time.Time),
		blocked:  make(map[string]string),
	}
	w.intervalNs.Store(int64(minInterval))
	return w
}

// SetPaused kataar rokta ya chalu karta hai. Resume par turant
// chakkar lagta hai, 1 second ka intezaar nahi.
func (w *Worker) SetPaused(paused bool) {
	w.paused.Store(paused)
	if !paused {
		w.Wake()
	}
}

// Paused batata hai ki kataar admin ne roki hai ya nahi.
func (w *Worker) Paused() bool { return w.paused.Load() }

// SetInterval do message ke beech ka antar badalta hai.
func (w *Worker) SetInterval(d time.Duration) {
	if d < 0 {
		d = 0
	}
	w.intervalNs.Store(int64(d))
}

// Interval maujooda send antar deta hai.
func (w *Worker) Interval() time.Duration {
	return time.Duration(w.intervalNs.Load())
}

// Wake worker ko turant ek chakkar lagane ko kehta hai. Rukta nahi hai —
// chakkar pehle se pending ho to kuch nahi karta.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run kataar chalata hai jab tak ctx band na ho. Har 1 second me (aur Wake
// par turant) kataar wale instance dekhta hai; har instance ki kataar apni
// goroutine me chalti hai, ek instance par ek samay me ek hi.
func (w *Worker) Run(ctx context.Context) {
	// Boot par atke hue 'sending' message pehle kataar me wapas —
	// pichhla server beech me band hua ho to message atka na rahe.
	w.sweep(ctx)
	w.cycle(ctx)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	sweepTicker := time.NewTicker(sweepInterval)
	defer sweepTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.cycle(ctx)
		case <-sweepTicker.C:
			w.sweep(ctx)
			w.cycle(ctx)
		case <-w.wake:
			w.cycle(ctx)
		}
	}
}

// sweep lease se purane atke 'sending' message kataar me wapas
// daalta hai.
func (w *Worker) sweep(ctx context.Context) {
	n, err := w.db.SweepStuckSending(ctx, sendingLease)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("queue: atke message sweep fail: %v", err)
		}
		return
	}
	if n > 0 {
		log.Printf("queue: %d atke hue 'sending' message kataar me wapas aaye", n)
	}
}

// markCtx sthiti darj karne ke liye alag chhota ctx deta hai —
// bhejne wala ctx band ho chuka ho (shutdown/timeout) tab bhi mark
// pura ho, warna message 'sending' me atka rahega.
func markCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
}

// cycle kataar wale instance dhoondhkar unki kataar chalata hai jo pehle
// se nahi chal rahi.
func (w *Worker) cycle(ctx context.Context) {
	if w.paused.Load() {
		return // admin ne kataar roki hai — message DB me ruke rahenge
	}
	ids, err := w.db.ListQueuedInstanceIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("queue: kataar wale instance nahi mile: %v", err)
		}
		return
	}
	for _, id := range ids {
		w.mu.Lock()
		if w.running[id] {
			w.mu.Unlock()
			continue
		}
		w.running[id] = true
		w.mu.Unlock()
		go w.drain(ctx, id)
	}
}

// drain ek instance ki kataar khali hone tak chalata hai: raftaar antar
// rakho, sabse purana message uthao, bhejo, sthiti darj karo, webhook do.
func (w *Worker) drain(ctx context.Context, instanceID string) {
	emptied := false
	defer func() {
		w.mu.Lock()
		delete(w.running, instanceID)
		w.mu.Unlock()
		// Kataar khali karke khatm hue aur beech me naya message aa gaya
		// ho to agla chakkar turant lage. Galti par khatm hue hon to Wake
		// nahi — warna galti wala chakkar DB ko thokta rahega; 1 second
		// wala ticker khud dobara koshish karega.
		if emptied {
			w.Wake()
		}
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		if w.paused.Load() {
			// Beech me pause laga — chal raha message pura ho
			// chuka hai, agla nahi uthega. Resume par Wake se
			// naya chakkar lagega.
			return
		}
		if !w.waitInterval(ctx, instanceID) {
			return
		}

		// Bhejne se pehle subscription jaanch: suspended/cancelled
		// (ya grace khatm hokar suspended) ho to kataar wala
		// message NAHI jayega. Message kataar me hi rukta hai —
		// fail nahi hota — taaki subscription chaalu hone par
		// aage badh sake. Jaanch claim se pehle hai, isliye
		// message 'sending' me bhi nahi atakta. Agla 1-second
		// chakkar phir jaanchega.
		if !w.sendAllowed(ctx, instanceID) {
			return
		}

		msg, err := w.db.ClaimNextMessage(ctx, instanceID)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("queue: instance %s ka agla message nahi utha: %v", instanceID, err)
			}
			return
		}
		if msg == nil {
			emptied = true
			return // kataar khali
		}

		w.mu.Lock()
		w.lastSent[instanceID] = time.Now()
		w.mu.Unlock()

		sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
		waID, sendErr := w.sender.SendQueued(sendCtx, msg)
		cancel()

		if sendErr != nil {
			if w.handleSendError(ctx, instanceID, msg, sendErr) {
				// Transient karan par message kataar me wapas gaya
				// hai — is instance ki kataar yahin roko. Peeche
				// wale message bhi wahi karan khayenge aur kram
				// bhi bigdega; backoff ke baad chakkar phir chalega.
				return
			}
			continue
		}

		if err := w.markWithRetry(ctx, func(mctx context.Context) error {
			return w.db.MarkMessageSent(mctx, msg.ID, waID)
		}); err != nil {
			// Sent darj na ho to khabar bhi mat bhejo — sweep
			// message ko kataar me wapas layega; "sent" khabar
			// ke baad dobara bhejna grahak ko uljhayega.
			log.Printf("queue: message %s sent darj nahi hua: %v", msg.ID, err)
			return
		}
		w.notify(instanceID, "message.sent", map[string]any{
			"message_id":    msg.ID,
			"instance_id":   instanceID,
			"to":            msg.ToPhone,
			"kind":          msg.Kind,
			"media_type":    msg.MediaType,
			"wa_message_id": waID,
		})
	}
}

// markWithRetry sthiti-darj (sent/failed/requeue) ko teen baar
// aazmata hai — pal-bhar ki DB gadbad par darj chhoot jaye to
// duplicate/kram-bhang/file-gum jaise nateeje hote hain.
func (w *Worker) markWithRetry(ctx context.Context, mark func(context.Context) error) error {
	var err error
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(time.Duration(i) * 300 * time.Millisecond):
			}
		}
		mctx, cancel := markCtx(ctx)
		err = mark(mctx)
		cancel()
		if err == nil {
			return nil
		}
	}
	return err
}

// handleSendError bhejne ki nakami sambhalta hai. Transient karan
// (instance taiyaar nahi, disconnect, network, timeout) par message
// kataar me wapas jaata hai, attempts aur backoff ke saath — pakka
// fail sirf pakke karan par ya koshishon ki seema khatm hone par
// hota hai. Wapas gaya ho to true lautata hai.
func (w *Worker) handleSendError(ctx context.Context, instanceID string, msg *store.Message, sendErr error) bool {
	attempts := msg.Attempts
	if attempts < 1 {
		attempts = 1
	}
	if isTransientError(sendErr) && attempts < maxAttempts {
		next := time.Now().Add(retryBackoff(attempts))
		err := w.markWithRetry(ctx, func(mctx context.Context) error {
			return w.db.RequeueMessage(mctx, msg.ID, sendErr.Error(), next)
		})
		if err != nil {
			// Wapas darj na ho to kataar yahin roko — aage
			// badhne se kram bigdega (ye message sweep se
			// baad me aayega, peeche wale pehle chale jayenge).
			log.Printf("queue: message %s kataar me wapas nahi gaya: %v", msg.ID, err)
			return true
		}
		log.Printf("queue: message %s transient karan se kataar me wapas (koshish %d/%d, agli %s): %v",
			msg.ID, attempts, maxAttempts, next.UTC().Format(time.RFC3339), sendErr)
		return true
	}

	reason := sendErr.Error()
	if attempts >= maxAttempts && isTransientError(sendErr) {
		reason = reason + " (koshishon ki seema khatm)"
	}
	if err := w.markWithRetry(ctx, func(mctx context.Context) error {
		return w.db.MarkMessageFailed(mctx, msg.ID, reason)
	}); err != nil {
		// Failed darj na ho to file bhi mat saaf karo aur
		// khabar bhi mat bhejo — sweep ise wapas layega,
		// media file tab chahiye hogi. Kataar yahin roko.
		log.Printf("queue: message %s failed darj nahi hua: %v", msg.ID, err)
		return true
	}
	// Pakka fail — upload file ab saaf ho sakti hai, retry nahi bachi.
	if cleaner, ok := w.sender.(UploadCleaner); ok {
		cleaner.CleanupUpload(msg)
	}
	w.notify(instanceID, "message.failed", map[string]any{
		"message_id":  msg.ID,
		"instance_id": instanceID,
		"to":          msg.ToPhone,
		"kind":        msg.Kind,
		"media_type":  msg.MediaType,
		"reason":      reason,
		"attempts":    attempts,
	})
	return false
}

// retryBackoff koshish sankhya ke hisaab se agli koshish ka antar
// deta hai (30s, 1m, 2m, 4m, 8m, cap 15m).
func retryBackoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	delay := retryBackoffBase << (attempts - 1)
	if delay > retryBackoffCap || delay <= 0 {
		delay = retryBackoffCap
	}
	return delay
}

// pakkeKaran woh shabd hain jinpar dobara koshish bekaar hai — galat
// number/pata, khali ya bahut bada media, galat kind, private URL.
var pakkeKaran = []string{
	"galat hai", "khali hai", "sahi nahi hai", "mana hai",
	"se bada hai", "dono nahi hain", "group ka pata nahi",
	"upload file padhna fail", "media URL se khali file",
	"server ne 400", "server ne 401", "server ne 403",
	"server ne 404", "server ne 410",
}

// isTransientError batata hai ki nakami asthayi hai ya nahi. Pakka
// karan dikhe to false; baaki sab (disconnect, taiyaar nahi, network,
// timeout, server ki pal-bhar ki gadbad, anjaan karan) transient
// maana jaata hai — koshishon ki seema hi use pakka fail karegi,
// pehli nakami par message nahi marega.
func isTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, karan := range pakkeKaran {
		if strings.Contains(msg, strings.ToLower(karan)) {
			return false
		}
	}
	return true
}

// sendAllowed instance ki sthiti (connected hona zaroori) aur
// malik ki asal subscription
// sthiti dekhkar batata hai ki bhejna chaalu hai ya nahi. Grace me
// bhejna chalta hai; suspended/cancelled me rukta hai. Jaanch hi
// na ho paye (DB gadbad) to bhi nahi bhejte — galti se band
// subscription par message jaane se rukna behtar hai, agla chakkar
// dobara koshish karega.
func (w *Worker) sendAllowed(ctx context.Context, instanceID string) bool {
	inst, err := w.db.GetInstance(ctx, instanceID)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("queue: bhejne ki jaanch ke liye instance %s nahi mila: %v", instanceID, err)
		}
		return false
	}
	// Instance connected na ho (band/rok/logout/link-baki) to
	// message uthao hi mat — warna har koshish "taiyaar nahi"
	// par jalti hai aur ~75 minute me bina asal koshish ke
	// message pakka fail ho jata hai. Kataar me rukega, judte
	// hi aage badhega (subscription wale niyam jaisa).
	if inst.State != "connected" {
		reason := "instance connected nahi hai (sthiti: " + inst.State + ")"
		w.mu.Lock()
		already := w.blocked[instanceID] == reason
		w.blocked[instanceID] = reason
		w.mu.Unlock()
		if !already {
			log.Printf("queue: instance %s ka message ruka — %s", instanceID, reason)
		}
		return false
	}
	customer, err := w.db.GetCustomer(ctx, inst.CustomerID)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("queue: subscription jaanch ke liye customer %s nahi mila: %v", inst.CustomerID, err)
		}
		return false
	}
	status := billing.Subscription{
		StoredStatus: customer.SubscriptionStatus,
		EndsAt:       customer.SubscriptionEndsAt,
		GraceEndsAt:  customer.GraceEndsAt,
	}.EffectiveStatus(time.Now())
	if ok, reason := billing.CanSendMessage(status); !ok {
		w.mu.Lock()
		already := w.blocked[instanceID] == reason
		w.blocked[instanceID] = reason
		w.mu.Unlock()
		if !already {
			log.Printf("queue: instance %s ka message ruka — %s", instanceID, reason)
		}
		return false
	}
	w.mu.Lock()
	delete(w.blocked, instanceID)
	w.mu.Unlock()
	return true
}

// waitInterval send antar pura hone tak rukta hai. ctx band ho
// jaye to false lautata hai.
func (w *Worker) waitInterval(ctx context.Context, instanceID string) bool {
	interval := w.Interval()
	if interval <= 0 {
		return true
	}
	w.mu.Lock()
	last, ok := w.lastSent[instanceID]
	w.mu.Unlock()
	if !ok {
		return true
	}
	wait := time.Until(last.Add(interval))
	if wait <= 0 {
		return true
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (w *Worker) notify(instanceID, event string, payload any) {
	if w.notifier != nil {
		w.notifier.Dispatch(instanceID, event, payload)
	}
}
