package session

// Lifecycle-lock tests: ek hi instance par link /
// logout / health-reconnect ek samay me ek hi chalega, aur der se
// aaya purana event (link_failed / disconnected) nayi sthiti ko
// nahi kuchlega. Nakli engine/store hi hai — asal WhatsApp ya DB
// nahi chhoota.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// gatedEngine StartLink/Connect ko channel par rok sakta hai, taaki
// doosri goroutine ka vyavhaar beech me jaancha ja sake.
type gatedEngine struct {
	*fakeEngine
	startEntered   chan struct{}
	startRelease   chan struct{}
	connectEntered chan struct{}
	connectRelease chan struct{}

	mu           sync.Mutex
	connectCount int
}

func newGatedEngine() *gatedEngine {
	return &gatedEngine{
		fakeEngine:     &fakeEngine{},
		startEntered:   make(chan struct{}, 4),
		startRelease:   make(chan struct{}),
		connectEntered: make(chan struct{}, 4),
		connectRelease: make(chan struct{}),
	}
}

func (e *gatedEngine) StartLink(ctx context.Context, instanceID, phone string) (engine.LinkResult, error) {
	e.startEntered <- struct{}{}
	<-e.startRelease
	return e.fakeEngine.StartLink(ctx, instanceID, phone)
}

func (e *gatedEngine) Connect(ctx context.Context, instanceID string) error {
	e.mu.Lock()
	e.connectCount++
	e.mu.Unlock()
	e.connectEntered <- struct{}{}
	<-e.connectRelease
	return e.fakeEngine.Connect(ctx, instanceID)
}

func waitEntered(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s samay par shuru nahi hua", what)
	}
}

// Do saath-aayi StartLink request kram se chalengi: pehli engine me
// atki ho to dusri engine tak pahunchegi hi nahi; pehli ke baad
// dusri taaza sthiti (link-pending) dekhkar rukegi. Engine
// StartLink kul ek hi baar bulaya jayega.
func TestConcurrentStartLinkSerializes(t *testing.T) {
	inst := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateCreated}
	eng := newGatedEngine()
	fs := &fakeStore{instances: map[string]*store.Instance{inst.ID: inst}}
	m := New(fs, eng, nil, "")

	errs := make(chan error, 2)
	go func() {
		_, err := m.StartLink(context.Background(), inst.ID, "")
		errs <- err
	}()
	waitEntered(t, eng.startEntered, "pehli StartLink")

	go func() {
		_, err := m.StartLink(context.Background(), inst.ID, "")
		errs <- err
	}()
	// Dusri ko engine tak pahunchne ka poora mauka do — lock use
	// bahar hi rokega.
	time.Sleep(100 * time.Millisecond)
	if n := len(eng.startEntered); n != 0 {
		t.Fatalf("dusri StartLink engine tak pahunch gayi (entered=%d), lock kaam nahi kar raha", n)
	}
	close(eng.startRelease)

	var okCount, errCount int
	for i := 0; i < 2; i++ {
		if err := <-errs; err == nil {
			okCount++
		} else {
			errCount++
		}
	}
	if okCount != 1 || errCount != 1 {
		t.Fatalf("ek StartLink safal aur ek rukni chahiye thi: safal=%d ruki=%d", okCount, errCount)
	}
	if eng.startLinkCalls != 1 {
		t.Fatalf("engine StartLink ek hi baar bulna chahiye tha, bula %d baar", eng.startLinkCalls)
	}
	if inst.State != StateLinkPending {
		t.Fatalf("sthiti link-pending rehni chahiye, mili %s", inst.State)
	}
}

// Link shuru hote samay aaya logout beech me nahi ghusega: pehle
// StartLink poori hogi, phir logout chalega aur aakhri sthiti
// logged-out hogi.
func TestLogoutWaitsForStartLink(t *testing.T) {
	inst := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateCreated}
	eng := newGatedEngine()
	fs := &fakeStore{instances: map[string]*store.Instance{inst.ID: inst}}
	m := New(fs, eng, nil, "")

	linkDone := make(chan error, 1)
	go func() {
		_, err := m.StartLink(context.Background(), inst.ID, "")
		linkDone <- err
	}()
	waitEntered(t, eng.startEntered, "StartLink")

	logoutDone := make(chan error, 1)
	go func() { logoutDone <- m.Logout(context.Background(), inst.ID) }()
	time.Sleep(100 * time.Millisecond)
	if eng.dropCalls != 0 {
		t.Fatal("logout link ke beech me ghus gaya (DropClient pehle hi bul gaya)")
	}
	select {
	case err := <-logoutDone:
		t.Fatalf("logout link se pehle poora ho gaya: %v", err)
	default:
	}

	close(eng.startRelease)
	if err := <-linkDone; err != nil {
		t.Fatalf("StartLink safal honi chahiye thi: %v", err)
	}
	if err := <-logoutDone; err != nil {
		t.Fatalf("logout safal hona chahiye tha: %v", err)
	}
	if inst.State != StateLoggedOut {
		t.Fatalf("aakhri sthiti logged-out honi chahiye, mili %s", inst.State)
	}
	if eng.dropCalls != 1 {
		t.Fatalf("logout par DropClient ek baar bulna chahiye tha, bula %d", eng.dropCalls)
	}
}

// Der se aaya purana link_failed nayi sthiti (connected ya
// logged-out) ko nahi kuchlega — restore sirf link-pending se
// hota hai (CAS). Logout ke baad ka purana disconnected bhi slot
// ko disconnected nahi banayega, warna health use dobara jod deta.
func TestStaleLinkFailedDoesNotClobberNewerState(t *testing.T) {
	for _, state := range []string{StateConnected, StateLoggedOut} {
		inst := connectedInstance()
		inst.State = state
		inst.Detail = "taaza sthiti"
		m, fs := lifecycleManager(inst, &fakeEngine{})

		m.handleEvent(context.Background(), engine.Event{
			InstanceID: inst.ID, Kind: "link_failed",
			Detail: "link ka samay khatm ho gaya, dobara link karein",
		})
		if inst.State != state || inst.Detail != "taaza sthiti" {
			t.Fatalf("%s: purana link_failed sthiti kuchal gaya: %+v", state, inst)
		}
		if len(fs.disconnectLogs) != 0 {
			t.Fatalf("%s: purane link_failed par disconnect log nahi banna chahiye tha", state)
		}
	}

	inst := connectedInstance()
	inst.State = StateLoggedOut
	inst.Detail = "logout ho gaya hai, dobara link karein"
	m, fs := lifecycleManager(inst, &fakeEngine{})
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "disconnected", Detail: "connection kata",
	})
	if inst.State != StateLoggedOut {
		t.Fatalf("logout ke baad purana disconnected sthiti kuchal gaya: %s", inst.State)
	}
	if len(fs.disconnectLogs) != 0 {
		t.Fatal("purane disconnected par disconnect log nahi banna chahiye tha")
	}
}

// Ek instance par ek samay me ek hi reconnect koshish: pehli
// Connect me atki ho to dusri tryReconnect turant lautegi, engine
// Connect kul ek hi baar bulaya jayega.
func TestTryReconnectOnlyOneAtATime(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateDisconnected
	inst.Detail = "connection kata"
	eng := newGatedEngine()
	fs := &fakeStore{instances: map[string]*store.Instance{inst.ID: inst}}
	m := New(fs, eng, nil, "")

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.tryReconnect(context.Background(), inst)
		}()
	}
	waitEntered(t, eng.connectEntered, "reconnect Connect")
	// Dusri koshish ko mauka do — use lock nahi milega.
	time.Sleep(100 * time.Millisecond)
	if n := len(eng.connectEntered); n != 0 {
		t.Fatalf("dusri reconnect koshish bhi Connect tak pahunch gayi (entered=%d)", n)
	}
	close(eng.connectRelease)
	wg.Wait()

	eng.mu.Lock()
	defer eng.mu.Unlock()
	if eng.connectCount != 1 {
		t.Fatalf("engine Connect ek hi baar bulna chahiye tha, bula %d baar", eng.connectCount)
	}
}

// Health ka purana snapshot (disconnected) logout ho chuke slot ko
// connected nahi banayega, chahe engine taiyaar hi kyun na dikhe.
func TestHealthReconcileDoesNotClobberLogout(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateLoggedOut
	inst.Detail = "logout ho gaya hai, dobara link karein"
	eng := &fakeEngine{ready: true}
	m, _ := healthManager(inst, eng)

	stale := *inst
	stale.State = StateDisconnected
	stale.Detail = "connection kata"
	m.tryReconnect(context.Background(), &stale)

	if inst.State != StateLoggedOut {
		t.Fatalf("purana snapshot logout kuchal gaya: sthiti %s", inst.State)
	}
	if eng.connectCalls != 0 {
		t.Fatalf("logged-out slot par Connect nahi marna chahiye tha, connect=%d", eng.connectCalls)
	}
}
