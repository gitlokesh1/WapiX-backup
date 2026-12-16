package session

// Health monitor: zombie session pakadna aur kate hue session ko
// dobara jodne ki koshish.
//
// Zombie matlab: DB me sthiti connected hai, client bhi connected
// dikhta hai, par asal me server se baat band hai (aadha mara socket,
// network badlav, aadi). Sirf IsReady dekhne se ye kabhi pakad me
// nahi aata — isliye har chakkar me engine.Probe ka asal roundtrip
// hota hai. Lagataar 2 probe fail ho to session zombie ghoshit:
// sthiti imaandaari se disconnected, karan disconnect log + webhook
// me, aur Disconnect + Connect se dobara jodne ki koshish.
//
// Kate hue (disconnected) aur samay beet chuke restricted instance
// ke liye bhi yahi monitor backoff ke saath reconnect ki koshish
// karta hai; bina-expiry restricted ke liye dheera probe (30-60
// minute) chalta hai. Customer ne khud band kiya ho, stream-replaced
// hua ho ya logout fail hua ho to use haath nahi lagta — uski marzi
// aur saaf karan sabse upar hai.
//
// Fail ginati aur backoff monitor ki memory me rehte hain (DB me
// nahi): server restart par ginati nayi shuru hogi, ye theek hai —
// restart orchestration (RestartAll) wese bhi sabko uthata hai.

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

const (
	// probeTimeout ek Probe roundtrip ki seema hai.
	probeTimeout = 10 * time.Second
	// zombieFailLimit: lagataar itne probe fail ho to zombie ghoshit.
	// Ek fail par kuch nahi — pal bhar ki network gadbad par session
	// todna galat hoga.
	zombieFailLimit = 2
	// zombieDetail zombie ghoshit hone par sthiti me darj wajah hai.
	zombieDetail = "zombie session: connected dikh raha tha par jawab nahi de raha, dobara jodne ki koshish ho rahi hai"

	// Reconnect backoff: pehli koshish turant, phir antar badhta
	// jayega (1m, 2m, 4m, 8m) aur cap par ruk jayega.
	reconnectBackoffBase = time.Minute
	reconnectBackoffCap  = 15 * time.Minute

	// Restricted bina expiry: khulne ka samay pata hi nahi,
	// isliye probe-connect bahut dheere hoga — pehli jaanch rok ke
	// 30 minute baad, phir har 60 minute. Tez koshish rok ko aur
	// lamba kar sakti hai.
	restrictedProbeBase = 30 * time.Minute
	restrictedProbeCap  = 60 * time.Minute

	// healthConcurrency ek chakkar me ek saath kitne instance
	// jaanche jayein — probe 10s tak ruk sakta hai, isliye kram se
	// jaanchne par bada chakkar bahut lamba ho jayega.
	healthConcurrency = 16
)

// healthMonitor probe fail ginati aur reconnect backoff ki yaad hai.
type healthMonitor struct {
	mu         sync.Mutex
	probeFails map[string]int
	reconnect  map[string]*reconnectState
	now        func() time.Time // test me samay aage badhane ke liye
}

// reconnectState ek instance ki reconnect koshishon ka hisaab hai.
type reconnectState struct {
	attempts int
	nextAt   time.Time // is samay se pehle agli koshish nahi
}

func newHealthMonitor() *healthMonitor {
	return &healthMonitor{
		probeFails: make(map[string]int),
		reconnect:  make(map[string]*reconnectState),
		now:        time.Now,
	}
}

// RunHealth har interval par health chakkar chalata hai; ctx band
// hone par laut aata hai. Pehla chakkar pehle interval ke baad hota
// hai — server uthte hi RestartAll session utha raha hota hai, usi
// samay probe karke aadhe jude session ko zombie ghoshit karna
// galat hoga. interval 0 ya usse kam ho to monitor band hai.
func (m *Manager) RunHealth(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		log.Printf("session: health monitor band hai (interval %s)", interval)
		return
	}
	log.Printf("session: health monitor shuru, har %s me jaanch", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.checkOnce(ctx)
		}
	}
}

// checkOnce ek health chakkar hai: saare instance padho aur sthiti
// ke hisaab se jaancho / dobara jodne ki koshish karo.
func (m *Manager) checkOnce(ctx context.Context) {
	instances, err := m.db.ListAllInstances(ctx)
	if err != nil {
		log.Printf("session: health jaanch ke liye instance padhna fail: %v", err)
		return
	}
	m.health.prune(instances)

	sem := make(chan struct{}, healthConcurrency)
	var wg sync.WaitGroup
	for i := range instances {
		inst := instances[i].Instance
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			m.checkInstance(ctx, &inst)
		}()
	}
	wg.Wait()
}

// checkInstance ek instance ki sthiti ke hisaab se kaam karta hai.
// created/link-pending/logged-out/closed ko haath nahi lagta.
func (m *Manager) checkInstance(ctx context.Context, inst *store.Instance) {
	switch inst.State {
	case StateConnected:
		m.probeConnected(ctx, inst)
	case StateDisconnected:
		// Manual band, stream-replaced aur logout-fail par
		// auto-reconnect kabhi nahi — customer ki marzi / saaf
		// karan sabse upar hai. Link hi na hua ho (ADJID nahi)
		// to jodne ko kuch hai hi nahi.
		if inst.ADJID == "" || !autoReconnectAllowed(inst) {
			return
		}
		m.tryReconnect(ctx, inst)
	case StateRestricted:
		if inst.ADJID == "" {
			return
		}
		if inst.RestrictedUntil != nil {
			// Rok ka samay beet gaya ho tabhi aam reconnect.
			if m.health.now().After(*inst.RestrictedUntil) {
				m.tryReconnect(ctx, inst)
			}
			return
		}
		// Khulne ka samay pata nahi — dheera probe, warna
		// instance restricted me hamesha atka rahega.
		m.probeRestricted(ctx, inst)
	}
}

// autoReconnectAllowed batata hai ki disconnected instance ko health
// khud dobara jod sakta hai ya nahi.
func autoReconnectAllowed(inst *store.Instance) bool {
	return inst.Detail != manualDisconnectDetail &&
		!strings.HasPrefix(inst.Detail, streamReplacedPrefix) &&
		!strings.HasPrefix(inst.Detail, logoutFailedPrefix)
}

// probeRestricted bina-expiry restricted instance ki dheeri jaanch
// hai: pehli probe rok lagne ke restrictedProbeBase baad, phir
// backoff cap tak. Connect safal ho to connected event sthiti
// badlega; phir bhi restricted ho to naya restricted event aayega
// aur agli probe aur dheere hogi.
func (m *Manager) probeRestricted(ctx context.Context, inst *store.Instance) {
	// Jeevan-chakra ka kaam chal raha ho to is chakkar me chhod
	// do — probe ka samay bhi tabhi kharch hoga jab asal me
	// koshish ho (lock pehle, due jaanch baad me).
	unlock, ok := m.tryLockInstance(inst.ID)
	if !ok {
		return
	}
	defer unlock()
	if !m.health.restrictedProbeDue(inst) {
		return
	}
	// Taaza sthiti padho — snapshot purana ho sakta hai.
	fresh, err := m.db.GetInstance(ctx, inst.ID)
	if err != nil || fresh.State != StateRestricted || fresh.ADJID == "" {
		return
	}
	if fresh.RestrictedUntil != nil && m.health.now().Before(*fresh.RestrictedUntil) {
		return
	}
	log.Printf("session: restricted probe-connect (instance %s, khulne ka samay pata nahi)", inst.ID)
	if err := m.engine.Connect(ctx, inst.ID); err != nil {
		log.Printf("session: restricted probe fail (instance %s): %v", inst.ID, err)
	}
}

// probeConnected connected instance ka asal roundtrip jaanchta hai.
// Safal ho to fail ginati saaf; lagataar zombieFailLimit fail ho to
// zombie ghoshit karke dobara jodne ki koshish.
func (m *Manager) probeConnected(ctx context.Context, inst *store.Instance) {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	err := m.engine.Probe(probeCtx, inst.ID)
	cancel()
	if err == nil {
		m.health.clear(inst.ID)
		return
	}
	fails := m.health.recordProbeFail(inst.ID)
	log.Printf("session: health probe fail (instance %s, lagataar %d): %v", inst.ID, fails, err)
	if fails < zombieFailLimit {
		return
	}
	m.health.clearProbeFails(inst.ID)
	m.declareZombie(ctx, inst)
}

// declareZombie zombie session ko imaandaari se disconnected darj
// karta hai — sthiti, disconnect log, webhook — phir Disconnect +
// Connect se dobara jodne ki koshish karta hai. Sthiti connected
// event se hi wapas badlegi (confirmConnected).
//
// Ghoshna se pehle sthiti dobara padhi jaati hai aur CAS se badli
// jaati hai: beech me customer ne band/logout kar diya ho ya
// kataav ka event aa gaya ho to zombie ghoshna nahi hogi.
func (m *Manager) declareZombie(ctx context.Context, inst *store.Instance) {
	// Customer/admin ka kaam chal raha ho to zombie ghoshna is
	// chakkar me nahi — probe fail ginati phir se bhar jayegi
	// agar session asal me mara hai.
	unlock, ok := m.tryLockInstance(inst.ID)
	if !ok {
		log.Printf("session: zombie ghoshna is chakkar me chhodi (instance %s) — jeevan-chakra ka kaam chal raha hai", inst.ID)
		return
	}
	defer unlock()
	fresh, err := m.db.GetInstance(ctx, inst.ID)
	if err != nil {
		log.Printf("session: zombie jaanch ke liye instance padhna fail (%s): %v", inst.ID, err)
		return
	}
	if fresh.State != StateConnected {
		log.Printf("session: zombie ghoshna chhodi (instance %s) — sthiti ab %s hai", inst.ID, fresh.State)
		return
	}
	applied, err := m.db.UpdateInstanceStateIf(ctx, inst.ID, StateConnected,
		StateDisconnected, fresh.Phone, fresh.ADJID, zombieDetail, nil)
	if err != nil {
		log.Printf("session: zombie sthiti darj fail (%s): %v", inst.ID, err)
		return
	}
	if !applied {
		log.Printf("session: zombie ghoshna CAS me ruki (instance %s) — sthiti beech me badal gayi", inst.ID)
		return
	}
	// Kram aage badhao taaki purana readiness probe is ghoshna ko
	// kuchal na de.
	m.claimSeq(inst.ID, m.nextSeq(inst.ID))
	log.Printf("session: zombie session pakda (instance %s), disconnected darj karke dobara jod rahe hain", inst.ID)
	if err := m.db.LogDisconnect(ctx, inst.ID, 0, zombieDetail); err != nil {
		log.Printf("session: zombie disconnect log fail (%s): %v", inst.ID, err)
	}
	m.dispatch(inst.ID, "instance.disconnected", map[string]any{
		"instance_id": inst.ID,
		"state":       StateDisconnected,
		"phone":       fresh.Phone,
		"ad_jid":      fresh.ADJID,
		"detail":      zombieDetail,
		"reason_code": 0,
	})
	if err := m.engine.Disconnect(ctx, inst.ID); err != nil {
		log.Printf("session: zombie disconnect fail (%s): %v", inst.ID, err)
	}
	// Ye koshish bhi backoff hisaab me gini jayegi, taaki agle
	// chakkar me turant dobara Connect na mare.
	m.health.recordReconnectAttempt(inst.ID)
	if err := m.engine.Connect(ctx, inst.ID); err != nil {
		log.Printf("session: zombie ke baad reconnect fail (%s): %v", inst.ID, err)
	}
}

// tryReconnect backoff ke hisaab se Connect ki koshish karta hai.
// Koshish safal ho jaye to bhi sthiti yahan nahi badalti — connected
// event aayega aur confirmConnected sthiti darj karega. Event na
// aaye to backoff ke baad agli koshish hogi.
func (m *Manager) tryReconnect(ctx context.Context, inst *store.Instance) {
	// CAS jaisa daava: ek instance par ek samay me ek hi
	// reconnect koshish. Lock na mile matlab link/logout/restart/
	// doosri reconnect koshish chal rahi hai — is chakkar me
	// chhod do, backoff hisaab bhi kharch nahi hoga.
	unlock, ok := m.tryLockInstance(inst.ID)
	if !ok {
		return
	}
	defer unlock()
	if !m.health.reconnectDue(inst.ID) {
		return
	}
	// Taaza sthiti padho: snapshot ke baad customer ne band/logout
	// kar diya ho ya rok lag gayi ho to koshish mat karo.
	fresh, err := m.db.GetInstance(ctx, inst.ID)
	if err != nil {
		return
	}
	// Engine asal me taiyaar hai par DB disconnected bol raha
	// hai (confirmConnected ki khabar kahin kho gayi) — Connect
	// no-op hoga aur koi naya event nahi aayega, sthiti hamesha
	// ke liye atki rahegi. Yahan seedha sudharo. Restricted par
	// ye nahi — rok wala number connected dikh sakta hai, use
	// yahan se kholna galat hoga.
	if fresh.State == StateDisconnected && m.engine.IsReady(inst.ID) {
		// CAS: sirf disconnected se connected — beech me logout/
		// band ho gaya ho to sudhaar use nahi kuchlega. Kram bhi
		// aage badhao taaki purana probe/event iske upar na likhe.
		m.claimSeq(inst.ID, m.nextSeq(inst.ID))
		applied, err := m.db.UpdateInstanceStateIf(ctx, inst.ID, StateDisconnected,
			StateConnected, fresh.Phone, fresh.ADJID, "", nil)
		if err != nil {
			log.Printf("session: health sthiti sudhaar fail (instance %s): %v", inst.ID, err)
		} else if applied {
			m.health.clear(inst.ID)
			log.Printf("session: health ne atki sthiti sudhari (instance %s, %s -> connected)", inst.ID, fresh.State)
		}
		return
	}
	switch fresh.State {
	case StateDisconnected:
		if fresh.ADJID == "" || !autoReconnectAllowed(fresh) {
			return
		}
	case StateRestricted:
		if fresh.ADJID == "" || fresh.RestrictedUntil == nil ||
			!m.health.now().After(*fresh.RestrictedUntil) {
			return
		}
	default:
		return
	}
	m.health.recordReconnectAttempt(inst.ID)
	if err := m.engine.Connect(ctx, inst.ID); err != nil {
		log.Printf("session: health reconnect fail (instance %s, sthiti %s): %v",
			inst.ID, inst.State, err)
	}
}

// --- monitor ki yaad (map + mutex) ---

// prune un instance ki yaad saaf karta hai jo ab suchi me nahi hain
// (delete ho gaye), taaki map badhta na rahe.
func (h *healthMonitor) prune(instances []store.AdminInstance) {
	seen := make(map[string]bool, len(instances))
	for _, inst := range instances {
		seen[inst.ID] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id := range h.probeFails {
		if !seen[id] {
			delete(h.probeFails, id)
		}
	}
	for id := range h.reconnect {
		if !seen[id] {
			delete(h.reconnect, id)
		}
	}
}

// recordProbeFail fail ginati badhakar nayi ginati lautata hai.
func (h *healthMonitor) recordProbeFail(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.probeFails[id]++
	return h.probeFails[id]
}

// clearProbeFails sirf probe fail ginati saaf karta hai.
func (h *healthMonitor) clearProbeFails(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.probeFails, id)
}

// clear instance ki saari yaad saaf karta hai — session theek chal
// raha hai, purana backoff/fail hisaab ab lagu nahi.
func (h *healthMonitor) clear(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.probeFails, id)
	delete(h.reconnect, id)
}

// reconnectDue batata hai ki is instance ki reconnect koshish ka
// samay aa gaya hai ya nahi. Pehli koshish hamesha turant hoti hai.
func (h *healthMonitor) reconnectDue(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.reconnect[id]
	return !ok || !h.now().Before(st.nextAt)
}

// restrictedProbeDue bina-expiry restricted ki dheeri probe ka samay
// tay karta hai. Pehli baar dikhe to probe rok lagne (UpdatedAt) ke
// restrictedProbeBase baad rakhi jaati hai — rok pehle se purani ho
// to turant. Probe ka samay aa jaye to agli probe backoff se aur
// dheere (30m, 60m, 60m...) rakhi jaati hai.
func (h *healthMonitor) restrictedProbeDue(inst *store.Instance) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	st, ok := h.reconnect[inst.ID]
	if !ok {
		st = &reconnectState{attempts: 1}
		st.nextAt = inst.UpdatedAt.Add(restrictedProbeBase)
		h.reconnect[inst.ID] = st
		if now.Before(st.nextAt) {
			return false
		}
		// Rok purani hai — pehli probe abhi, agli cap par.
		st.nextAt = now.Add(restrictedProbeCap)
		return true
	}
	if now.Before(st.nextAt) {
		return false
	}
	delay := restrictedProbeBase << st.attempts
	if delay > restrictedProbeCap || delay <= 0 {
		delay = restrictedProbeCap
	}
	st.attempts++
	st.nextAt = now.Add(delay)
	return true
}

// recordReconnectAttempt koshish darj karta hai aur agli koshish ka
// samay backoff se tay karta hai (1m, 2m, 4m, 8m, cap 15m).
func (h *healthMonitor) recordReconnectAttempt(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.reconnect[id]
	if !ok {
		st = &reconnectState{}
		h.reconnect[id] = st
	}
	delay := reconnectBackoffBase << st.attempts
	if delay > reconnectBackoffCap || delay <= 0 {
		delay = reconnectBackoffCap
	}
	st.attempts++
	st.nextAt = h.now().Add(delay)
}
