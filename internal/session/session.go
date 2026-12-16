// Package session Session Manager hai — gateway ka dil.
//
// Har instance (customer ka har number) ka jeevan yahi sambhalta hai:
// banna (plan seema jaanch ke saath), link-pending, connected (readiness
// probe ke baad hi), disconnected, restricted (karan + khulne ka samay),
// logged-out (slot bacha rahe, re-link usi me), band (session saaf).
// Restart par collect -> shuffle -> spaced connect -> retry sweep.
// (docs/architecture.md, Section 3.1, 3.4, 3.7)
//
// Instance ke malik ki jaanch API parat karti hai; Manager sirf jeevan
// sambhalta hai, isliye yahan ke method instance ID par bharosa karte hain.
package session

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gitlokesh1/WapiX/internal/billing"
	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
	"github.com/gitlokesh1/WapiX/internal/webhook"
)

// Instance ki sthitiyaan (engine.State ke moolya; DB me yahi string jaati hai).
const (
	StateCreated      = "created"
	StateLinkPending  = "link-pending"
	StateConnected    = "connected"
	StateDisconnected = "disconnected"
	StateRestricted   = "restricted"
	StateLoggedOut    = "logged-out"
	StateClosed       = "closed"
)

// ErrInstanceLimit plan ki instance seema poori hone par milta hai.
var ErrInstanceLimit = errors.New("plan ki instance seema poori ho gayi hai")

// ErrSubscription subscription ki sthiti (grace/suspended/cancelled) ki
// wajah se kaam rukne par milta hai; wajah saath me aati hai.
var ErrSubscription = errors.New("subscription ki sthiti ki wajah se ye kaam ruka hai")

// ErrAlreadyLinked pehle se link instance par dobara link maangne par
// milta hai — purana session anath na ho, isliye pehle logout zaroori hai.
var ErrAlreadyLinked = errors.New("instance pehle se link hai — dobara link se pehle logout karein")

// Khaas detail jinpar health monitor auto-reconnect NAHI karta —
// customer ki marzi ya stream-replaced jaisi sthiti me chup-chaap
// dobara jodna galat hoga.
const (
	manualDisconnectDetail = "band kiya gaya hai"
	streamReplacedPrefix   = "stream-replaced:"
	logoutFailedPrefix     = "logout fail ho gaya:"
)

// Store session parat ko DB se jo chahiye uska anubandh hai — asal
// implementation store.DB hai, test me nakli chal sakta hai.
type Store interface {
	GetCustomer(ctx context.Context, id string) (*store.Customer, error)
	CountInstances(ctx context.Context, customerID string) (int, error)
	CreateInstance(ctx context.Context, customerID, name string) (*store.Instance, error)
	GetInstance(ctx context.Context, id string) (*store.Instance, error)
	ListInstances(ctx context.Context, customerID string) ([]store.Instance, error)
	UpdateInstanceState(ctx context.Context, id, state, phone, adJID, detail string, restrictedUntil *time.Time) error
	// UpdateInstanceStateIf CAS roop hai: sthiti sirf tab badle jab
	// maujooda sthiti expectedState ho (event kram ki daud).
	UpdateInstanceStateIf(ctx context.Context, id, expectedState, state, phone, adJID, detail string, restrictedUntil *time.Time) (bool, error)
	DeleteInstance(ctx context.Context, id string) error
	LogDisconnect(ctx context.Context, instanceID string, reasonCode int, detail string) error
	// ListAllInstances saare customer ke instance deta hai — health
	// monitor har chakkar me yahi padhta hai (health.go).
	ListAllInstances(ctx context.Context) ([]store.AdminInstance, error)
}

// Manager saare instance ka jeevan aur health sambhalta hai.
type Manager struct {
	db       Store
	engine   engine.Engine
	wh       *webhook.Dispatcher
	mediaDir string // upload ki gayi media file yahin rehti hain
	health   *healthMonitor
	// createMu bina-pool wale store par ginati+insert ko ek-ek
	// karke chalata hai (asal DB par transaction + advisory lock
	// ye kaam karta hai — CreateInstance dekho).
	createMu sync.Mutex

	// Event kram: har instance ke event ko kram sankhya
	// milti hai; der se pura hone wala kaam (readiness probe) purani
	// sankhya ke saath nayi sthiti ko nahi kuchal sakta.
	mu         sync.Mutex
	seq        map[string]uint64 // instanceID -> aakhri di gayi sankhya
	appliedSeq map[string]uint64 // instanceID -> aakhri lagu sankhya
	// linkPrev link shuru hone se pehle ki sthiti hai — QR/code ka
	// samay khatm ho to sthiti yahin wapas jaati hai.
	linkPrev map[string]store.Instance

	// Lifecycle lock: har instance ka apna mutex —
	// StartLink / logout / disconnect / restart / delete /
	// checkpoint-import / health-reconnect / event-sthiti ek hi
	// instance par ek samay me ek hi chalega, taaki aadha kaam
	// doosre ke beech me ghuskar sthiti na kuchle. Alag instance
	// ek doosre ko nahi rokte. refs ginati lock ko map se tabhi
	// hatati hai jab koi use pakde/intezaar me na ho (map badhta
	// nahi rehta, aur hataya gaya lock dobara nahi banta jabki
	// koi purane par intezaar kar raha ho).
	locksMu sync.Mutex
	locks   map[string]*instanceLock
}

// instanceLock ek instance ka jeevan-chakra mutex hai; refs
// locksMu ke neeche hi badhta/ghatta hai.
type instanceLock struct {
	mu   sync.Mutex
	refs int
}

// New ek naya Manager banata hai. mediaDir upload file ka folder hai
// (khali ho to "data/media").
func New(db Store, e engine.Engine, wh *webhook.Dispatcher, mediaDir string) *Manager {
	if mediaDir == "" {
		mediaDir = "data/media"
	}
	return &Manager{
		db: db, engine: e, wh: wh, mediaDir: mediaDir, health: newHealthMonitor(),
		seq: make(map[string]uint64), appliedSeq: make(map[string]uint64),
		linkPrev: make(map[string]store.Instance),
		locks:    make(map[string]*instanceLock),
	}
}

// MediaDir upload file ka folder deta hai (API parat upload yahin rakhegi).
func (m *Manager) MediaDir() string { return m.mediaDir }

// nextSeq instance ke agle event/kaam ki kram sankhya deta hai.
func (m *Manager) nextSeq(instanceID string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq[instanceID]++
	return m.seq[instanceID]
}

// claimSeq batata hai ki diye kram ka kaam ab bhi lagu ho sakta hai
// ya usse nayi sthiti pehle hi lag chuki hai. Lagu ho sakta ho to
// sankhya darj karke true deta hai.
func (m *Manager) claimSeq(instanceID string, seq uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if seq < m.appliedSeq[instanceID] {
		return false
	}
	m.appliedSeq[instanceID] = seq
	return true
}

// lockInstance instance ka jeevan-chakra lock leta hai (zaroorat
// pade to intezaar karke) aur chhodne wala func deta hai. Customer/
// admin ke seedhe kaam (link/logout/disconnect/restart/delete) aur
// event se sthiti likhne wale raaste yahi istemal karte hain — unka
// kaam chhodna nahi, kram se hona hai. Lock ke andar engine call ho
// sakta hai (30s tak): us dauraan aaye event channel (512 buffer) me
// intezaar karte hain aur baad me kram/CAS jaanch se lagu hote hain,
// isliye purani khabar nayi sthiti nahi kuchalti.
func (m *Manager) lockInstance(instanceID string) func() {
	l := m.refLock(instanceID)
	l.mu.Lock()
	return func() { m.unrefLock(instanceID, l) }
}

// tryLockInstance lock turant mile tabhi leta hai, warna (nil,
// false) deta hai. Health monitor yahi istemal karta hai: jeevan-
// chakra ka kaam chal raha ho to is chakkar me instance ko chhod
// do, agla chakkar dekhega — health ki wajah se customer ka kaam
// ya event raasta kabhi atakta nahi, aur ek instance par ek samay
// me ek hi reconnect koshish hoti hai (CAS jaisa vyavhaar).
func (m *Manager) tryLockInstance(instanceID string) (func(), bool) {
	l := m.refLock(instanceID)
	if !l.mu.TryLock() {
		m.unrefLockRef(instanceID, l)
		return nil, false
	}
	return func() { m.unrefLock(instanceID, l) }, true
}

// refLock instance ka lock dhoondh/banakar refs badhata hai.
func (m *Manager) refLock(instanceID string) *instanceLock {
	m.locksMu.Lock()
	defer m.locksMu.Unlock()
	l, ok := m.locks[instanceID]
	if !ok {
		l = &instanceLock{}
		m.locks[instanceID] = l
	}
	l.refs++
	return l
}

// unrefLock lock chhodkar refs ghatata hai; aakhri istemal par
// map se hat jata hai.
func (m *Manager) unrefLock(instanceID string, l *instanceLock) {
	l.mu.Unlock()
	m.unrefLockRef(instanceID, l)
}

// unrefLockRef sirf refs ghatata hai (tryLock nakam hone par lock
// liya hi nahi gaya tha).
func (m *Manager) unrefLockRef(instanceID string, l *instanceLock) {
	m.locksMu.Lock()
	defer m.locksMu.Unlock()
	l.refs--
	if l.refs == 0 && m.locks[instanceID] == l {
		delete(m.locks, instanceID)
	}
}

// CheckpointImported checkpoint import safal hone ke baad bulaya jata
// hai: purana client engine ki yaad se hat-ta hai taaki agli Connect
// nayi pehchan load kare, aur health ka backoff saaf hota hai
// taaki naya session bina deri jude. API parat import ke turant baad
// ye bulaye; na bhi bulaye to engine.Connect pehchan mel na khane par
// purana client khud hata deta hai.
func (m *Manager) CheckpointImported(ctx context.Context, instanceID string) {
	unlock := m.lockInstance(instanceID)
	defer unlock()
	if err := m.engine.DropClient(ctx, instanceID); err != nil {
		log.Printf("session: checkpoint import ke baad purana client hatana fail (%s): %v", instanceID, err)
	}
	m.health.clear(instanceID)
	m.mu.Lock()
	delete(m.linkPrev, instanceID)
	m.mu.Unlock()
}

// CreateInstance naya slot banata hai. Plan ki seema aur subscription
// ki sthiti yahin jaanchi jaati hai (Section 6): seema poori ho to
// ErrInstanceLimit, grace/suspended/cancelled ho to ErrSubscription —
// dono wajah ke saath, taaki customer ko saaf pata chale kyun ruka.
func (m *Manager) CreateInstance(ctx context.Context, customerID, name string) (*store.Instance, error) {
	// Asal DB ho to ginati + insert ek hi transaction me hoga
	// (advisory lock ke saath), taaki do saath-aayi request seema
	// se aage na nikal jayein. Store parat ke paas aisa bandha
	// hua method nahi hai, isliye pool yahin se liya jata hai.
	if ps, ok := m.db.(interface{ Pool() *pgxpool.Pool }); ok && ps.Pool() != nil {
		return m.createInstanceTx(ctx, ps.Pool(), customerID, name)
	}
	// Bina pool wala store (test): ek samay me ek hi create.
	m.createMu.Lock()
	defer m.createMu.Unlock()
	customer, err := m.db.GetCustomer(ctx, customerID)
	if err != nil {
		return nil, fmt.Errorf("customer padhna: %w", err)
	}
	count, err := m.db.CountInstances(ctx, customerID)
	if err != nil {
		return nil, fmt.Errorf("instance ginna: %w", err)
	}
	if err := checkCanCreate(customer, count); err != nil {
		return nil, err
	}
	inst, err := m.db.CreateInstance(ctx, customerID, name)
	if err != nil {
		return nil, fmt.Errorf("instance banana: %w", err)
	}
	return inst, nil
}

// denialError manaahi ka karan hai: sandesh sirf billing wala
// karan hai (machine-code samet, dohra nahi), aur errors.Is se
// ErrInstanceLimit / ErrSubscription pehchana jata hai.
type denialError struct {
	sentinel error
	reason   string
}

func (e *denialError) Error() string { return e.reason }
func (e *denialError) Unwrap() error { return e.sentinel }

// checkCanCreate subscription sthiti + seema jaanchta hai.
func checkCanCreate(customer *store.Customer, count int) error {
	status := billing.Subscription{
		StoredStatus: customer.SubscriptionStatus,
		EndsAt:       customer.SubscriptionEndsAt,
		GraceEndsAt:  customer.GraceEndsAt,
	}.EffectiveStatus(time.Now())
	if ok, reason := billing.CanCreateInstance(status, count, customer.EffectiveInstanceLimit()); !ok {
		if status == billing.StatusActive {
			return &denialError{sentinel: ErrInstanceLimit, reason: reason}
		}
		return &denialError{sentinel: ErrSubscription, reason: reason}
	}
	return nil
}

// createInstanceTx ginati aur insert ko ek transaction me bandhta
// hai: pehle customer ke naam ka advisory lock, phir customer row
// FOR UPDATE (taaki plan/seema badalna bhi beech me na ghuse),
// phir ginati, jaanch aur insert. Do saath-aayi request me dusri
// pehli ke commit tak rukegi aur taaza ginati dekhegi.
// Dhyaan: insert ka SQL store.CreateInstance jaisa hi hai —
// instances table ka roop badle to dono jagah badalna hoga.
func (m *Manager) createInstanceTx(ctx context.Context, pool *pgxpool.Pool, customerID, name string) (*store.Instance, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("instance banana: transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext($1))`,
		"wapix_instance_limit:"+customerID); err != nil {
		return nil, fmt.Errorf("instance banana: seema lock nahi mila: %w", err)
	}

	customer := &store.Customer{ID: customerID}
	err = tx.QueryRow(ctx, `
		SELECT instance_limit, subscription_status,
		       subscription_ends_at, grace_ends_at, custom_instance_limit
		FROM customers WHERE id = $1 FOR UPDATE`, customerID).
		Scan(&customer.InstanceLimit, &customer.SubscriptionStatus,
			&customer.SubscriptionEndsAt, &customer.GraceEndsAt,
			&customer.CustomInstanceLimit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("customer padhna: %w", store.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("customer padhna: %w", err)
	}

	var count int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM instances WHERE customer_id = $1`,
		customerID).Scan(&count); err != nil {
		return nil, fmt.Errorf("instance ginna: %w", err)
	}
	if err := checkCanCreate(customer, count); err != nil {
		return nil, err
	}

	inst := &store.Instance{}
	err = tx.QueryRow(ctx, `
		INSERT INTO instances (customer_id, name)
		VALUES ($1, $2)
		RETURNING id::text, customer_id::text, name,
			COALESCE(phone, ''), COALESCE(ad_jid, ''), state,
			COALESCE(detail, ''), restricted_until,
			created_at, updated_at`, customerID, name).
		Scan(&inst.ID, &inst.CustomerID, &inst.Name, &inst.Phone,
			&inst.ADJID, &inst.State, &inst.Detail,
			&inst.RestrictedUntil, &inst.CreatedAt, &inst.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("instance banana: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("instance banana: commit fail: %w", err)
	}
	return inst, nil
}

// StartLink QR / pairing code se link shuru karta hai. phone khali ho to
// QR milega, phone diya ho to pairing code. Link ke dauraan sthiti
// link-pending rehti hai; engine fail ho to purani sthiti wapas lag
// jaati hai, aur QR/code ka samay khatm ho jaye to link_failed event
// par bhi purani sthiti hi wapas aati hai.
//
// Pehchan (AD JID) bandhi ho aur session zinda ho sakta ho
// (connected/disconnected/restricted/link-pending) to dobara link
// MANA hai — naya device purane session ko anath kar dega. Pehle
// logout karein, phir link. Logged-out/created par link khula hai.
func (m *Manager) StartLink(ctx context.Context, instanceID, phone string) (engine.LinkResult, error) {
	// Poora link-shuruaat ek kram me: do saath-aayi StartLink
	// request me dusri pehli ke baad taaza sthiti (link-pending)
	// dekhegi aur engine ko dobara nahi bulayegi.
	unlock := m.lockInstance(instanceID)
	defer unlock()
	inst, err := m.db.GetInstance(ctx, instanceID)
	if err != nil {
		return engine.LinkResult{}, fmt.Errorf("instance padhna: %w", err)
	}
	if inst.ADJID != "" {
		switch inst.State {
		case StateConnected, StateDisconnected, StateRestricted, StateLinkPending:
			return engine.LinkResult{}, fmt.Errorf("%w (sthiti: %s)", ErrAlreadyLinked, inst.State)
		}
	}
	if inst.State == StateLinkPending {
		return engine.LinkResult{}, fmt.Errorf(
			"instance par link pehle se chal raha hai — QR/code ka samay khatm hone dein ya logout karein")
	}
	// Purani sthiti yaad rakho aur kram aage badhao, taaki pehle ke
	// der se aane wale event (readiness probe) link-pending ko na
	// kuchlein.
	m.claimSeq(instanceID, m.nextSeq(instanceID))
	m.mu.Lock()
	m.linkPrev[instanceID] = *inst
	m.mu.Unlock()
	if err := m.setState(ctx, inst, StateLinkPending, inst.Phone, inst.ADJID, "link ka intezaar hai", nil); err != nil {
		return engine.LinkResult{}, err
	}
	res, err := m.engine.StartLink(ctx, instanceID, phone)
	if err != nil {
		// Purani sthiti wapas — aadha-adhura link-pending latka na rahe.
		m.restoreAfterLinkFail(ctx, instanceID, err.Error())
		return engine.LinkResult{}, fmt.Errorf("link shuru karna: %w", err)
	}
	return res, nil
}

// restoreAfterLinkFail link nakam hone par (engine fail ya QR expiry)
// sthiti link se pehle wali jagah wapas le jaata hai. Sirf tab jab
// sthiti ab bhi link-pending ho (CAS) — beech me pair/connected ho
// gaya ho to use haath nahi lagta, isliye der se aaya purana
// link_failed nayi (connected/logged-out) sthiti kabhi nahi kuchalta.
// Caller ke paas instance lock hona chahiye (StartLink / handleEvent).
func (m *Manager) restoreAfterLinkFail(ctx context.Context, instanceID, detail string) {
	m.mu.Lock()
	prev, ok := m.linkPrev[instanceID]
	delete(m.linkPrev, instanceID)
	m.mu.Unlock()
	if !ok {
		// Yaad nahi hai (server restart beech me?) — pehchan bandhi
		// ho to logged-out, warna created hi imaandaar sthiti hai.
		inst, err := m.db.GetInstance(ctx, instanceID)
		if err != nil {
			log.Printf("session: link fail par instance padhna fail (%s): %v", instanceID, err)
			return
		}
		prev = *inst
		if inst.ADJID != "" {
			prev.State = StateLoggedOut
		} else {
			prev.State = StateCreated
		}
		prev.Detail = detail
		prev.RestrictedUntil = nil
	}
	applied, err := m.db.UpdateInstanceStateIf(ctx, instanceID, StateLinkPending,
		prev.State, prev.Phone, prev.ADJID, prev.Detail, prev.RestrictedUntil)
	if err != nil {
		log.Printf("session: link fail ke baad sthiti wapas lagana fail (instance %s): %v", instanceID, err)
		return
	}
	if applied {
		m.dispatch(instanceID, "instance.link_failed", map[string]any{
			"instance_id": instanceID,
			"state":       prev.State,
			"detail":      detail,
		})
	}
}

// Logout device ko WhatsApp se hatata hai, lekin slot, API key, webhook
// aur itihaas bacha rehta hai — customer usi slot me dobara link karega.
//
// Kabhi link na hua ho to logout idempotent safalta hai aur sthiti
// logged-out ho jaati hai. Logout fail ho jaye to sthiti
// disconnected + saaf karan darj hota hai aur health use chup-chaap
// zinda nahi karta — customer dobara logout ki koshish karega.
func (m *Manager) Logout(ctx context.Context, instanceID string) error {
	unlock := m.lockInstance(instanceID)
	defer unlock()
	inst, err := m.db.GetInstance(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("instance padhna: %w", err)
	}
	m.claimSeq(instanceID, m.nextSeq(instanceID))
	m.mu.Lock()
	delete(m.linkPrev, instanceID)
	m.mu.Unlock()
	m.health.clear(instanceID)

	if inst.ADJID == "" && !m.engine.IsReady(instanceID) {
		// Kabhi link nahi hua (ya aadha link chal raha hai) — chal
		// raha link prayas band karo aur ho gaya samjho.
		_ = m.engine.DropClient(ctx, instanceID)
		return m.setState(ctx, inst, StateLoggedOut, inst.Phone, inst.ADJID,
			"logout ho gaya hai, dobara link karein", nil)
	}
	if err := m.engine.Logout(ctx, instanceID); err != nil {
		detail := fmt.Sprintf("%s %v — dobara logout ki koshish karein", logoutFailedPrefix, err)
		if serr := m.setState(ctx, inst, StateDisconnected, inst.Phone, inst.ADJID, detail, nil); serr != nil {
			log.Printf("session: logout fail ki sthiti darj fail (%s): %v", instanceID, serr)
		}
		m.dispatch(instanceID, "instance.disconnected", map[string]any{
			"instance_id": instanceID,
			"state":       StateDisconnected,
			"phone":       inst.Phone,
			"ad_jid":      inst.ADJID,
			"detail":      detail,
		})
		return fmt.Errorf("logout: %w", err)
	}
	if err := m.setState(ctx, inst, StateLoggedOut, inst.Phone, inst.ADJID,
		"logout ho gaya hai, dobara link karein", nil); err != nil {
		return err
	}
	m.dispatch(instanceID, "instance.logged_out", map[string]any{
		"instance_id": instanceID,
		"state":       StateLoggedOut,
		"phone":       inst.Phone,
		"ad_jid":      inst.ADJID,
		"detail":      "logout ho gaya hai, dobara link karein",
	})
	return nil
}

// Disconnect session ko shaant tareeke se kaat-ta hai; session DB me
// bacha rehta hai, dobara Connect ho sakta hai. Customer ne khud band
// kiya hai, isliye health monitor ise dobara nahi jodega.
func (m *Manager) Disconnect(ctx context.Context, instanceID string) error {
	unlock := m.lockInstance(instanceID)
	defer unlock()
	inst, err := m.db.GetInstance(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("instance padhna: %w", err)
	}
	m.claimSeq(instanceID, m.nextSeq(instanceID))
	if err := m.engine.Disconnect(ctx, instanceID); err != nil {
		return fmt.Errorf("disconnect: %w", err)
	}
	return m.setState(ctx, inst, StateDisconnected, inst.Phone, inst.ADJID, manualDisconnectDetail, nil)
}

// Restart instance ko disconnect karke dobara connect ki koshish
// karta hai (admin ka kaam). Pehchan (AD JID) bandhi na ho to
// connect ho hi nahi sakta — ErrAlreadyLinked ka ulta, saaf galti
// milti hai. Connect ki koshish fail ho jaye to bhi galti nahi
// lautti: sthiti disconnected darj hoti hai aur health monitor
// backoff se dobara koshish karega; asal sthiti connected event se
// hi badlegi.
func (m *Manager) Restart(ctx context.Context, instanceID string) error {
	unlock := m.lockInstance(instanceID)
	defer unlock()
	inst, err := m.db.GetInstance(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("instance padhna: %w", err)
	}
	if inst.ADJID == "" {
		return fmt.Errorf("instance link nahi hai — restart ke liye pehle link karein")
	}
	m.claimSeq(instanceID, m.nextSeq(instanceID))
	m.health.clear(instanceID)
	if err := m.engine.Disconnect(ctx, instanceID); err != nil {
		log.Printf("session: restart par disconnect fail (%s): %v", instanceID, err)
	}
	// Detail khali rakho — manual-disconnect wala detail health
	// reconnect aur connected event dono rok deta hai.
	if err := m.setState(ctx, inst, StateDisconnected, inst.Phone, inst.ADJID, "", nil); err != nil {
		return err
	}
	if err := m.engine.Connect(ctx, instanceID); err != nil {
		log.Printf("session: restart par connect fail (%s): %v", instanceID, err)
		if serr := m.setState(ctx, inst, StateDisconnected, inst.Phone, inst.ADJID,
			"restart ke baad connect nahi ho paya", nil); serr != nil {
			log.Printf("session: restart fail ki sthiti darj fail (%s): %v", instanceID, serr)
		}
	}
	return nil
}

// Delete instance ko hamesha ke liye band karta hai: pehle engine ka
// session saaf, phir DB se slot hatao. Engine fail ho to slot nahi hat-ta,
// taaki aadhi safaai chup-chaap na ho.
func (m *Manager) Delete(ctx context.Context, instanceID string) error {
	// Delete sabse aakhri kaam hai — chal rahe link/logout/health
	// kaam ke beech me slot nahi udna chahiye, aur delete ke baad
	// koi purana kaam sthiti likhne na aaye.
	unlock := m.lockInstance(instanceID)
	defer unlock()
	if err := m.engine.DeleteSession(ctx, instanceID); err != nil {
		return fmt.Errorf("session saaf karna: %w", err)
	}
	if err := m.db.DeleteInstance(ctx, instanceID); err != nil {
		return fmt.Errorf("instance hatana: %w", err)
	}
	// Yaad saaf: kram/linkPrev/health hisaab ab is slot ka nahi raha.
	m.health.clear(instanceID)
	m.mu.Lock()
	delete(m.seq, instanceID)
	delete(m.appliedSeq, instanceID)
	delete(m.linkPrev, instanceID)
	m.mu.Unlock()
	return nil
}

// Close engine ko band karta hai (server shutdown par).
func (m *Manager) Close() error {
	return m.engine.Close()
}

// RestartAll server restart ke baad session wapas uthata hai:
// collect -> shuffle -> spaced connect (2 second antar) -> ek retry sweep.
// Jo instance pehle connected/disconnected/restricted the, sirf wahi
// uthte hain; created/link-pending/logged-out ko haath nahi lagta.
//
// Restricted ka samman: rok ka samay (RestrictedUntil) abhi
// baki ho to connect ki koshish hi nahi hogi — health monitor samay
// beetne par uthayega. Samay pata na ho (nil) aur rok taaza ho to bhi
// nahi; purani rok par ek probe koshish hogi. Restricted instance
// connect na ho to uski sthiti restricted hi rehti hai, disconnected
// se kuchli nahi jaati.
func (m *Manager) RestartAll(ctx context.Context, customerIDs []string) {
	now := time.Now()
	var todo []store.Instance
	for _, customerID := range customerIDs {
		instances, err := m.db.ListInstances(ctx, customerID)
		if err != nil {
			log.Printf("session: restart ke liye instance padhna fail (customer %s): %v", customerID, err)
			continue
		}
		for _, inst := range instances {
			switch inst.State {
			case StateConnected, StateDisconnected:
				if inst.ADJID != "" && inst.Detail != manualDisconnectDetail &&
					!strings.HasPrefix(inst.Detail, streamReplacedPrefix) &&
					!strings.HasPrefix(inst.Detail, logoutFailedPrefix) {
					todo = append(todo, inst)
				}
			case StateRestricted:
				if inst.ADJID == "" {
					continue
				}
				if inst.RestrictedUntil != nil && now.Before(*inst.RestrictedUntil) {
					log.Printf("session: restart par instance %s restricted hai (%s tak), connect nahi hoga",
						inst.ID, inst.RestrictedUntil.UTC().Format(time.RFC3339))
					continue
				}
				if inst.RestrictedUntil == nil && now.Sub(inst.UpdatedAt) < restrictedProbeBase {
					log.Printf("session: restart par instance %s restricted hai (samay pata nahi, taaza rok), probe baad me hoga", inst.ID)
					continue
				}
				todo = append(todo, inst)
			}
		}
	}
	if len(todo) == 0 {
		log.Printf("session: restart par uthane ke liye koi instance nahi")
		return
	}

	// Shuffle: har baar wahi number pehle na mare.
	rand.Shuffle(len(todo), func(i, j int) { todo[i], todo[j] = todo[j], todo[i] })
	log.Printf("session: restart — %d instance spaced connect se uth rahe hain", len(todo))

	failed := m.connectSpaced(ctx, todo)
	if len(failed) == 0 || ctx.Err() != nil {
		return
	}
	// Retry sweep: jo pehli baar me na jude, unke liye dusra chakkar.
	// Restricted walo ko dusri baar turant nahi thokte — health ka
	// dheera probe unka kaam hai.
	var retry []store.Instance
	for _, inst := range failed {
		if inst.State == StateRestricted {
			log.Printf("session: restart par restricted instance %s nahi juda, sthiti restricted hi rahegi", inst.ID)
			continue
		}
		retry = append(retry, inst)
	}
	if len(retry) == 0 {
		return
	}
	log.Printf("session: restart retry sweep — %d instance dobara koshish", len(retry))
	still := m.connectSpaced(ctx, retry)
	for _, inst := range still {
		// Lock + CAS: beech me event/customer se sthiti badal gayi
		// ho (connected/logged-out/link-pending) to use mat kuchlo.
		unlock := m.lockInstance(inst.ID)
		applied, err := m.db.UpdateInstanceStateIf(ctx, inst.ID, inst.State,
			StateDisconnected, inst.Phone, inst.ADJID,
			"restart ke baad connect nahi ho paya", inst.RestrictedUntil)
		unlock()
		if err != nil {
			log.Printf("session: sthiti darj karna fail (instance %s): %v", inst.ID, err)
		} else if applied {
			log.Printf("session: restart par instance %s nahi juda, sthiti disconnected darj", inst.ID)
		}
	}
}

// connectSpaced ek-ek karke 2 second ke antar par connect karta hai aur
// jo na jude unki suchi lautata hai. Har connect instance lock ke
// andar taaza sthiti jaanchkar hota hai: suchi banne ke baad
// customer ne logout/band kar diya ho ya link shuru kar diya ho to
// purana snapshot use dobara zinda nahi karega (aise instance
// nakam bhi nahi gine jaate — unka kaam customer ke haath me hai).
func (m *Manager) connectSpaced(ctx context.Context, instances []store.Instance) []store.Instance {
	var failed []store.Instance
	for i, inst := range instances {
		if i > 0 {
			select {
			case <-ctx.Done():
				return append(failed, instances[i:]...)
			case <-time.After(2 * time.Second):
			}
		}
		unlock := m.lockInstance(inst.ID)
		fresh, err := m.db.GetInstance(ctx, inst.ID)
		if err != nil {
			unlock()
			log.Printf("session: restart connect se pehle instance padhna fail (instance %s): %v", inst.ID, err)
			failed = append(failed, inst)
			continue
		}
		if !restartConnectAllowed(fresh) {
			unlock()
			log.Printf("session: restart connect chhoda (instance %s, sthiti ab %s hai)", inst.ID, fresh.State)
			continue
		}
		err = m.engine.Connect(ctx, inst.ID)
		unlock()
		if err != nil {
			log.Printf("session: connect fail (instance %s): %v", inst.ID, err)
			// Taaza snapshot lautao taaki retry/CAS sahi sthiti par ho.
			failed = append(failed, *fresh)
		}
	}
	return failed
}

// restartConnectAllowed RestartAll ke snapshot ki taaza jaanch hai:
// sirf wahi sthiti connect hogi jo RestartAll uthata hai, aur
// customer ki marzi wale detail (manual band/stream-replaced/
// logout-fail) par kabhi nahi.
func restartConnectAllowed(inst *store.Instance) bool {
	if inst.ADJID == "" || !autoReconnectAllowed(inst) {
		return false
	}
	switch inst.State {
	case StateConnected, StateDisconnected, StateRestricted:
		return true
	}
	return false
}

// Run engine ke event sunta hai aur sthiti DB + webhook me darj karta hai.
// ctx band hone ya event channel band hone par laut aata hai.
func (m *Manager) Run(ctx context.Context) {
	events := m.engine.Events()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				log.Printf("session: engine event channel band ho gaya")
				return
			}
			m.handleEvent(ctx, ev)
		}
	}
}

// handleEvent ek engine event ko kram sankhya dekar lagu karta hai.
// Connected ka readiness probe alag goroutine me jaata hai, par uski
// sankhya purani rehti hai — beech me disconnected/restricted/logout
// aa jaye to probe ka purana faisla nayi sthiti ko nahi kuchlega
// .
func (m *Manager) handleEvent(ctx context.Context, ev engine.Event) {
	seq := m.nextSeq(ev.InstanceID)
	switch normalizeKind(ev.Kind) {
	case "connected":
		go m.confirmConnected(ctx, ev, seq)
	case "disconnected":
		m.applyDown(ctx, ev, seq, StateDisconnected, "instance.disconnected")
	case "restricted":
		m.applyDown(ctx, ev, seq, StateRestricted, "instance.restricted")
	case "logged_out":
		m.applyDown(ctx, ev, seq, StateLoggedOut, "instance.logged_out")
	case "stream_replaced":
		// Alag event + alag detail; sthiti disconnected hai par
		// health is detail par auto-reconnect nahi karega.
		m.applyDown(ctx, ev, seq, StateDisconnected, "instance.stream_replaced")
	case "pair_success":
		m.applyPairSuccess(ctx, ev, seq)
	case "link_failed":
		// Lock ke andar: chal rahe StartLink/logout ke beech me
		// purana link_failed ghuskar sthiti na badle; restore ka
		// CAS (sirf link-pending se) nayi sthiti ko waise bhi
		// bachata hai.
		unlock := m.lockInstance(ev.InstanceID)
		m.claimSeq(ev.InstanceID, seq)
		m.restoreAfterLinkFail(ctx, ev.InstanceID, ev.Detail)
		unlock()
	case "message_received":
		// Akela "STOP" aaya ho to number opt-out suchi me —
		// chat/webhook se pehle, taaki batch worker turant
		// use skip kare.
		m.applyStopOptout(ctx, ev)
		// Batch jawab/poll vote: followup rukega, vote gina jayega.
		m.applyBatchReply(ctx, ev)
		// Pehle chat itihaas me darj (media download peeche
		// chalega), phir webhook — dono ek doosre ko nahi rokte.
		m.storeIncoming(ctx, ev)
		payload := map[string]any{
			"instance_id":   ev.InstanceID,
			"from":          ev.From,
			"text":          ev.Text,
			"wa_message_id": ev.WAMessageID,
			"type":          ev.MessageType,
			"caption":       ev.Caption,
			"chat_jid":      ev.ChatJID,
			"is_group":      ev.IsGroup,
			"push_name":     ev.PushName,
		}
		if ev.MessageType == "poll_vote" {
			payload["poll_creation_id"] = ev.PollCreationID
			payload["poll_vote_hashes"] = ev.PollVoteHashes
		}
		if !ev.Timestamp.IsZero() {
			payload["timestamp"] = ev.Timestamp.UTC().Format(time.RFC3339)
		}
		m.dispatch(ev.InstanceID, "message.received", payload)
	default:
		log.Printf("session: anjaan engine event %q (instance %s)", ev.Kind, ev.InstanceID)
	}
}

// normalizeKind event ke naam ke chhote-bade roop ek karta hai
// ("logged-out" / "logged_out", "message.received" / "message_received").
func normalizeKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	k = strings.ReplaceAll(k, "-", "_")
	k = strings.ReplaceAll(k, ".", "_")
	k = strings.TrimPrefix(k, "instance_")
	return k
}

// applyPairSuccess link safal hone ki khabar darj karta hai:
// phone/AD JID slot par, sthiti disconnected (connect ka intezaar —
// connected event aate hi confirmConnected use connected karega),
// aur instance.pair_success webhook. Pehchan bandhna fail hua ho to
// wajah detail + webhook dono me saaf dikhegi.
func (m *Manager) applyPairSuccess(ctx context.Context, ev engine.Event, seq uint64) {
	unlock := m.lockInstance(ev.InstanceID)
	defer unlock()
	if !m.claimSeq(ev.InstanceID, seq) {
		return
	}
	inst, err := m.db.GetInstance(ctx, ev.InstanceID)
	if err != nil {
		log.Printf("session: pair_success par instance padhna fail (%s): %v", ev.InstanceID, err)
		return
	}
	if inst.State == StateLoggedOut || inst.State == StateClosed {
		// Logout/delete ke baad aaya purana pair_success slot ko
		// dobara zinda nahi karega.
		log.Printf("session: purana pair_success chhoda (instance %s, sthiti %s)", ev.InstanceID, inst.State)
		return
	}
	m.mu.Lock()
	delete(m.linkPrev, ev.InstanceID)
	m.mu.Unlock()
	phone := firstNonEmpty(ev.Phone, inst.Phone)
	adJID := firstNonEmpty(ev.ADJID, inst.ADJID)
	state := StateDisconnected
	detail := "link ho gaya hai, connect ka intezaar hai"
	if ev.Detail != "" {
		detail = ev.Detail
	}
	if inst.State == StateConnected {
		// Pehle hi connected darj hai — use peeche mat dhakelo.
		state = StateConnected
		if ev.Detail == "" {
			detail = ""
		}
	}
	if err := m.setState(ctx, inst, state, phone, adJID, detail, nil); err != nil {
		log.Printf("session: pair_success sthiti darj fail (%s): %v", ev.InstanceID, err)
		return
	}
	payload := map[string]any{
		"instance_id": ev.InstanceID,
		"state":       state,
		"phone":       phone,
		"ad_jid":      adJID,
		"detail":      detail,
	}
	if ev.Detail != "" {
		payload["error"] = ev.Detail
	}
	m.dispatch(ev.InstanceID, "instance.pair_success", payload)
}

// confirmConnected readiness probe hai: "link ho gaya" aur "kaam ke liye
// taiyaar hai" do alag baatein hain. 10 second tak IsReady jaancho; taiyaar
// ho tabhi sthiti connected aur webhook. Na ho to imaandaar disconnected.
// Kram sankhya purani pad gayi ho (beech me kataav/logout aa gaya) to
// chup-chaap chhod do — nayi sthiti hi sach hai.
func (m *Manager) confirmConnected(ctx context.Context, ev engine.Event, seq uint64) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		if m.engine.IsReady(ev.InstanceID) {
			break
		}
		if time.Now().After(deadline) {
			log.Printf("session: readiness probe fail (instance %s), sthiti disconnected", ev.InstanceID)
			ev.Detail = "link hua lekin session taiyaar nahi ho paya (readiness probe fail)"
			m.applyDown(ctx, ev, seq, StateDisconnected, "instance.disconnected")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}

	// Probe lock ke bahar hua (10s tak); sthiti likhna lock ke
	// andar hai taaki logout/disconnect ke saath daud na ho.
	unlock := m.lockInstance(ev.InstanceID)
	defer unlock()
	if !m.claimSeq(ev.InstanceID, seq) {
		log.Printf("session: purana connected event chhoda (instance %s) — nayi sthiti pehle lag chuki hai", ev.InstanceID)
		return
	}
	inst, err := m.db.GetInstance(ctx, ev.InstanceID)
	if err != nil {
		log.Printf("session: connected par instance padhna fail (%s): %v", ev.InstanceID, err)
		return
	}
	// Customer ne beech me band/logout kar diya ho to connected mat
	// lagao — uski marzi sabse upar hai.
	if inst.State == StateLoggedOut || inst.Detail == manualDisconnectDetail ||
		strings.HasPrefix(inst.Detail, streamReplacedPrefix) ||
		strings.HasPrefix(inst.Detail, logoutFailedPrefix) {
		log.Printf("session: connected event chhoda (instance %s, sthiti %s)", ev.InstanceID, inst.State)
		return
	}
	phone := firstNonEmpty(ev.Phone, inst.Phone)
	adJID := firstNonEmpty(ev.ADJID, inst.ADJID)
	// CAS: padhne aur likhne ke beech sthiti badli ho to purana
	// faisla chhod do.
	applied, err := m.db.UpdateInstanceStateIf(ctx, ev.InstanceID, inst.State,
		StateConnected, phone, adJID, "", nil)
	if err != nil {
		log.Printf("session: connected sthiti darj fail (%s): %v", ev.InstanceID, err)
		return
	}
	if !applied {
		log.Printf("session: connected sthiti CAS me ruki (instance %s) — sthiti beech me badal gayi", ev.InstanceID)
		return
	}
	m.health.clear(ev.InstanceID)
	m.dispatch(ev.InstanceID, "instance.connected", map[string]any{
		"instance_id": ev.InstanceID,
		"state":       StateConnected,
		"phone":       phone,
		"ad_jid":      adJID,
	})
}

// applyDown disconnected / restricted / logged-out / stream-replaced
// event ko DB me darj karta hai: sthiti + karan + (restricted ho to)
// khulne ka samay, disconnect log, aur webhook. Kram purana ho to
// kuch nahi hota. Link-pending ke dauraan aaya aam disconnected
// link_failed ka hissa hai — purani sthiti restoreAfterLinkFail
// lagayega, yahan disconnected kuchalna galat hoga.
func (m *Manager) applyDown(ctx context.Context, ev engine.Event, seq uint64, state, webhookEvent string) {
	unlock := m.lockInstance(ev.InstanceID)
	defer unlock()
	if !m.claimSeq(ev.InstanceID, seq) {
		return
	}
	inst, err := m.db.GetInstance(ctx, ev.InstanceID)
	if err != nil {
		log.Printf("session: %s par instance padhna fail (%s): %v", state, ev.InstanceID, err)
		return
	}
	if state == StateDisconnected && inst.State == StateLinkPending &&
		webhookEvent == "instance.disconnected" {
		return
	}
	if inst.State == StateLoggedOut && state != StateLoggedOut {
		// Logout ke baad kata hua purana disconnected/restricted
		// event slot ko disconnected nahi banayega — warna health
		// use auto-reconnect karke logout ki marzi kuchal deta.
		log.Printf("session: logout ke baad ka purana %s event chhoda (instance %s)", state, ev.InstanceID)
		return
	}
	phone := firstNonEmpty(ev.Phone, inst.Phone)
	adJID := firstNonEmpty(ev.ADJID, inst.ADJID)
	detail := firstNonEmpty(ev.Detail, inst.Detail)
	var restrictedUntil *time.Time
	if state == StateRestricted {
		restrictedUntil = ev.ExpiresAt
		if restrictedUntil == nil {
			restrictedUntil = inst.RestrictedUntil
		}
	}
	applied, err := m.db.UpdateInstanceStateIf(ctx, ev.InstanceID, inst.State,
		state, phone, adJID, detail, restrictedUntil)
	if err != nil {
		log.Printf("session: %s sthiti darj fail (%s): %v", state, ev.InstanceID, err)
		return
	}
	if !applied {
		log.Printf("session: %s sthiti CAS me ruki (instance %s) — sthiti beech me badal gayi", state, ev.InstanceID)
		return
	}
	if err := m.db.LogDisconnect(ctx, ev.InstanceID, ev.ReasonCode, detail); err != nil {
		log.Printf("session: disconnect log fail (%s): %v", ev.InstanceID, err)
	}
	payload := map[string]any{
		"instance_id": ev.InstanceID,
		"state":       state,
		"phone":       phone,
		"ad_jid":      adJID,
		"detail":      detail,
		"reason_code": ev.ReasonCode,
	}
	if restrictedUntil != nil {
		payload["restricted_until"] = restrictedUntil.UTC().Format(time.RFC3339)
	}
	m.dispatch(ev.InstanceID, webhookEvent, payload)
}

// setState sthiti DB me likhta hai. UpdateInstanceState saare field ek
// saath leta hai, isliye caller ko phone/ADJID/detail hamesha poora
// (purana ya naya) dena hota hai — khali matlab khali hi darj hoga.
func (m *Manager) setState(ctx context.Context, inst *store.Instance, state, phone, adJID, detail string, restrictedUntil *time.Time) error {
	if err := m.db.UpdateInstanceState(ctx, inst.ID, state, phone, adJID, detail, restrictedUntil); err != nil {
		return fmt.Errorf("sthiti darj karna (%s): %w", inst.ID, err)
	}
	return nil
}

func (m *Manager) dispatch(instanceID, event string, payload any) {
	if m.wh == nil {
		return
	}
	m.wh.Dispatch(instanceID, event, payload)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
