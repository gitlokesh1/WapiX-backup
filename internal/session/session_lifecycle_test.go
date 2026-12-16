package session

// Session lifecycle tests: dobara-link manaahi, QR expiry
// par purani sthiti, pair_success, stream-replaced, logout ke raaste,
// event kram, restricted probe aur RestartAll ka samman.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

func lifecycleManager(inst *store.Instance, eng *fakeEngine) (*Manager, *fakeStore) {
	fs := &fakeStore{instances: map[string]*store.Instance{inst.ID: inst}}
	return New(fs, eng, nil, ""), fs
}

// pehchan bandhi + session zinda ho sakta ho to dobara link mana.
func TestStartLinkRefusedWhenAlreadyLinked(t *testing.T) {
	for _, state := range []string{StateConnected, StateDisconnected, StateRestricted, StateLinkPending} {
		inst := connectedInstance()
		inst.State = state
		eng := &fakeEngine{ready: true}
		m, _ := lifecycleManager(inst, eng)
		_, err := m.StartLink(context.Background(), inst.ID, "")
		if !errors.Is(err, ErrAlreadyLinked) {
			t.Fatalf("%s: ErrAlreadyLinked chahiye tha, mila %v", state, err)
		}
		if eng.startLinkCalls != 0 {
			t.Fatalf("%s: engine StartLink nahi bulna chahiye tha", state)
		}
		if inst.State != state {
			t.Fatalf("%s: sthiti badalni nahi chahiye thi, mili %s", state, inst.State)
		}
	}
}

// logged-out ke baad re-link khula hai; QR expiry par sthiti
// wapas logged-out.
func TestStartLinkAfterLogoutAndQRExpiryRestores(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateLoggedOut
	inst.Detail = "logout ho gaya hai, dobara link karein"
	eng := &fakeEngine{}
	m, _ := lifecycleManager(inst, eng)

	if _, err := m.StartLink(context.Background(), inst.ID, ""); err != nil {
		t.Fatalf("logged-out ke baad link khula hona chahiye: %v", err)
	}
	if inst.State != StateLinkPending {
		t.Fatalf("link-pending chahiye, mili %s", inst.State)
	}
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "link_failed",
		Detail: "link ka samay khatm ho gaya, dobara link karein",
	})
	if inst.State != StateLoggedOut {
		t.Fatalf("QR expiry par purani sthiti logged-out chahiye, mili %s", inst.State)
	}
}

// engine StartLink fail ho to purani sthiti wapas.
func TestStartLinkEngineFailureRestores(t *testing.T) {
	inst := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateCreated}
	eng := &fakeEngine{startLinkErr: errors.New("QR nahi aaya")}
	m, _ := lifecycleManager(inst, eng)
	if _, err := m.StartLink(context.Background(), inst.ID, ""); err == nil {
		t.Fatal("engine fail par error chahiye tha")
	}
	if inst.State != StateCreated {
		t.Fatalf("purani sthiti created chahiye, mili %s", inst.State)
	}
}

// Link-pending me aaya aam disconnected sthiti nahi kuchalta;
// link_failed hi purani sthiti lagata hai.
func TestDisconnectedDuringLinkPendingIgnored(t *testing.T) {
	inst := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateCreated}
	eng := &fakeEngine{}
	m, fs := lifecycleManager(inst, eng)
	if _, err := m.StartLink(context.Background(), inst.ID, ""); err != nil {
		t.Fatal(err)
	}
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "disconnected", Detail: "connection kata",
	})
	if inst.State != StateLinkPending {
		t.Fatalf("link-pending bacha rehna chahiye tha, mili %s", inst.State)
	}
	if len(fs.disconnectLogs) != 0 {
		t.Fatal("link ke dauraan ke disconnected ka log nahi banna chahiye tha")
	}
}

// pair_success sthiti + pehchan darj karta hai; bandhna fail
// hua ho to wajah detail me dikhti hai.
func TestPairSuccessHandling(t *testing.T) {
	inst := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateLinkPending}
	m, _ := lifecycleManager(inst, &fakeEngine{})
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "pair_success",
		Phone: "919999999999", ADJID: "919999999999:3@s.whatsapp.net",
	})
	if inst.State != StateDisconnected || inst.ADJID != "919999999999:3@s.whatsapp.net" ||
		inst.Phone != "919999999999" {
		t.Fatalf("pair_success ke baad sthiti/pehchan galat: %+v", inst)
	}
	if !strings.Contains(inst.Detail, "link ho gaya") {
		t.Fatalf("detail me link ki khabar chahiye: %q", inst.Detail)
	}

	inst2 := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateLinkPending}
	m2, _ := lifecycleManager(inst2, &fakeEngine{})
	m2.handleEvent(context.Background(), engine.Event{
		InstanceID: inst2.ID, Kind: "pair_success",
		Phone: "919999999999", ADJID: "919999999999:3@s.whatsapp.net",
		Detail: "link ho gaya par pehchan slot me nahi bandhi: DB band hai",
	})
	if !strings.Contains(inst2.Detail, "nahi bandhi") {
		t.Fatalf("SetADJID fail detail me dikhna chahiye: %q", inst2.Detail)
	}
}

// stream-replaced alag detail ke saath disconnected, aur
// health use auto-reconnect nahi karta.
func TestStreamReplacedNoAutoReconnect(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true}
	m, _ := lifecycleManager(inst, eng)
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "stream_replaced",
		Detail: "stream-replaced: ye session kisi aur jagah se jud gaya hai",
	})
	if inst.State != StateDisconnected || !strings.HasPrefix(inst.Detail, streamReplacedPrefix) {
		t.Fatalf("stream-replaced sthiti/detail galat: %s %q", inst.State, inst.Detail)
	}
	m.checkOnce(context.Background())
	if eng.connectCalls != 0 {
		t.Fatalf("stream-replaced par auto-reconnect nahi hona chahiye, connect=%d", eng.connectCalls)
	}
}

// kabhi link na hua logout idempotent safalta, sthiti logged-out.
func TestLogoutNeverLinkedIdempotent(t *testing.T) {
	inst := &store.Instance{ID: "inst-1", CustomerID: "c1", State: StateCreated}
	eng := &fakeEngine{}
	m, _ := lifecycleManager(inst, eng)
	if err := m.Logout(context.Background(), inst.ID); err != nil {
		t.Fatalf("kabhi-link-na-hua logout safal hona chahiye: %v", err)
	}
	if inst.State != StateLoggedOut {
		t.Fatalf("sthiti logged-out chahiye, mili %s", inst.State)
	}
	if eng.logoutCalls != 0 {
		t.Fatal("engine logout bulna hi nahi chahiye tha")
	}
}

// logout fail par sthiti disconnected + saaf karan, health
// use zinda nahi karta.
func TestLogoutFailureHealthDoesNotRevive(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true, logoutErr: errors.New("network kata")}
	m, _ := lifecycleManager(inst, eng)
	if err := m.Logout(context.Background(), inst.ID); err == nil {
		t.Fatal("logout fail par error chahiye tha")
	}
	if inst.State != StateDisconnected || !strings.HasPrefix(inst.Detail, logoutFailedPrefix) {
		t.Fatalf("logout fail sthiti/detail galat: %s %q", inst.State, inst.Detail)
	}
	m.checkOnce(context.Background())
	if eng.connectCalls != 0 {
		t.Fatalf("logout fail ke baad health reconnect nahi karega, connect=%d", eng.connectCalls)
	}
}

// purana connected probe nayi disconnected sthiti ko nahi kuchalta.
func TestStaleConnectedDoesNotOverride(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true}
	m, _ := lifecycleManager(inst, eng)

	staleSeq := m.nextSeq(inst.ID) // connected event pehle aaya
	m.handleEvent(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "disconnected", Detail: "connection kata",
	})
	if inst.State != StateDisconnected {
		t.Fatalf("disconnected lagna chahiye tha, mili %s", inst.State)
	}
	// Der se pura hua readiness probe purani sankhya ke saath aaya.
	m.confirmConnected(context.Background(), engine.Event{
		InstanceID: inst.ID, Kind: "connected",
		Phone: inst.Phone, ADJID: inst.ADJID,
	}, staleSeq)
	if inst.State != StateDisconnected {
		t.Fatalf("purana connected nayi sthiti ko kuchal gaya: %s", inst.State)
	}
}

// zombie ghoshna se pehle sthiti dobara padhi jaati hai.
func TestZombieDeclarationRereadsState(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true, probeErr: errors.New("jawab nahi")}
	m, fs := lifecycleManager(inst, eng)
	// Probe ke beech customer ne logout kar diya.
	inst.State = StateLoggedOut
	m.declareZombie(context.Background(), inst)
	if inst.State != StateLoggedOut || eng.disconnectCalls != 0 || eng.connectCalls != 0 {
		t.Fatalf("badli sthiti par zombie ghoshna nahi honi chahiye thi: %s disconnect=%d connect=%d",
			inst.State, eng.disconnectCalls, eng.connectCalls)
	}
	if len(fs.disconnectLogs) != 0 {
		t.Fatal("zombie log nahi banna chahiye tha")
	}
}

// restricted bina expiry — pehli probe 30 minute baad, phir dheere.
func TestRestrictedNoExpirySlowProbe(t *testing.T) {
	now := time.Now()
	inst := connectedInstance()
	inst.State = StateRestricted
	inst.RestrictedUntil = nil
	inst.UpdatedAt = now
	eng := &fakeEngine{ready: true}
	m, _ := lifecycleManager(inst, eng)
	m.health.now = func() time.Time { return now }

	m.checkOnce(context.Background())
	if eng.connectCalls != 0 {
		t.Fatalf("taaza rok par turant probe nahi hona chahiye, connect=%d", eng.connectCalls)
	}
	now = now.Add(restrictedProbeBase + time.Minute)
	m.checkOnce(context.Background())
	if eng.connectCalls != 1 {
		t.Fatalf("30 minute baad probe hona chahiye tha, connect=%d", eng.connectCalls)
	}
	m.checkOnce(context.Background())
	if eng.connectCalls != 1 {
		t.Fatalf("agli probe dheere honi chahiye, connect=%d", eng.connectCalls)
	}
	now = now.Add(restrictedProbeCap + time.Minute)
	m.checkOnce(context.Background())
	if eng.connectCalls != 2 {
		t.Fatalf("60 minute baad dusri probe honi chahiye thi, connect=%d", eng.connectCalls)
	}
}

// RestartAll RestrictedUntil ka samman karta hai.
func TestRestartAllRespectsRestricted(t *testing.T) {
	future := time.Now().Add(time.Hour)
	inst := connectedInstance()
	inst.State = StateRestricted
	inst.RestrictedUntil = &future
	eng := &fakeEngine{ready: true}
	m, _ := lifecycleManager(inst, eng)
	m.RestartAll(context.Background(), []string{"c1"})
	if eng.connectCalls != 0 {
		t.Fatalf("rok chal rahi ho to restart connect nahi karega, connect=%d", eng.connectCalls)
	}
	if inst.State != StateRestricted {
		t.Fatalf("sthiti restricted rehni chahiye, mili %s", inst.State)
	}

	// Samay beet chuka ho to connect hoga.
	past := time.Now().Add(-time.Hour)
	inst2 := connectedInstance()
	inst2.State = StateRestricted
	inst2.RestrictedUntil = &past
	eng2 := &fakeEngine{ready: true}
	m2, _ := lifecycleManager(inst2, eng2)
	m2.RestartAll(context.Background(), []string{"c1"})
	if eng2.connectCalls != 1 {
		t.Fatalf("rok beetne par restart connect karega, connect=%d", eng2.connectCalls)
	}

	// Manual band wala restart par bhi nahi uthega.
	inst3 := connectedInstance()
	inst3.State = StateDisconnected
	inst3.Detail = manualDisconnectDetail
	eng3 := &fakeEngine{ready: true}
	m3, _ := lifecycleManager(inst3, eng3)
	m3.RestartAll(context.Background(), []string{"c1"})
	if eng3.connectCalls != 0 {
		t.Fatalf("manual band restart par nahi uthna chahiye, connect=%d", eng3.connectCalls)
	}
}

// checkpoint import ke baad purana client hat-ta hai.
func TestCheckpointImportedDropsClient(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateDisconnected
	eng := &fakeEngine{}
	m, _ := lifecycleManager(inst, eng)
	m.CheckpointImported(context.Background(), inst.ID)
	if eng.dropCalls != 1 {
		t.Fatalf("purana client hatna chahiye tha, drop=%d", eng.dropCalls)
	}
}

// media upload file fail/retry par bachi rehti hai, safalta par hat-ti hai.
func TestSendQueuedMediaFileKeptUntilSuccess(t *testing.T) {
	dir := t.TempDir()
	inst := connectedInstance()
	msg := &store.Message{
		ID: "m1", InstanceID: inst.ID, Kind: "media", MediaType: "image",
		ToPhone: "919999999999", MediaPath: "photo.jpg", MimeType: "image/jpeg",
	}
	writeFile := func() {
		if err := os.WriteFile(filepath.Join(dir, "photo.jpg"), []byte("jpegdata"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func() bool {
		_, err := os.Stat(filepath.Join(dir, "photo.jpg"))
		return err == nil
	}

	// Instance taiyaar nahi — file bachi rahe.
	writeFile()
	eng := &fakeEngine{ready: false}
	fs := &fakeStore{instances: map[string]*store.Instance{inst.ID: inst}}
	m := New(fs, eng, nil, dir)
	if _, err := m.SendQueued(context.Background(), msg); err == nil {
		t.Fatal("taiyaar na ho to error chahiye tha")
	}
	if !exists() {
		t.Fatal("not-ready par upload file hatni nahi chahiye thi")
	}

	// Bhejna fail — file retry tak bachi rahe.
	eng.ready = true
	eng.sendMediaErr = errors.New("connection kata")
	if _, err := m.SendQueued(context.Background(), msg); err == nil {
		t.Fatal("send fail par error chahiye tha")
	}
	if !exists() {
		t.Fatal("send fail par upload file retry tak bachi rehni chahiye thi")
	}

	// Safalta — file hat jaye.
	eng.sendMediaErr = nil
	if _, err := m.SendQueued(context.Background(), msg); err != nil {
		t.Fatalf("safal bhejna chahiye tha: %v", err)
	}
	if exists() {
		t.Fatal("safalta ke baad upload file hatni chahiye thi")
	}

	// CleanupUpload (pakke fail par queue bulati hai) bhi saaf kare.
	writeFile()
	m.CleanupUpload(msg)
	if exists() {
		t.Fatal("CleanupUpload se file hatni chahiye thi")
	}
}
