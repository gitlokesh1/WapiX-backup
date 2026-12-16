package session

// Health monitor ke test — nakli engine/store se, asal WhatsApp ya
// DB nahi chhoota. Webhook dispatcher nil hai (dispatch surakshit
// roop se kuch nahi karta); zombie par sthiti + disconnect log +
// Disconnect/Connect koshish yahan jaanchi jaati hai.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// healthManager ek instance ke saath Manager banata hai.
func healthManager(inst *store.Instance, eng *fakeEngine) (*Manager, *fakeStore) {
	fs := &fakeStore{instances: map[string]*store.Instance{inst.ID: inst}}
	return New(fs, eng, nil, ""), fs
}

func connectedInstance() *store.Instance {
	return &store.Instance{
		ID: "inst-1", CustomerID: "c1", Name: "Dukaan",
		Phone: "919999999999", ADJID: "919999999999:1@s.whatsapp.net",
		State: StateConnected,
	}
}

// Ek probe fail par kuch nahi hona chahiye — pal bhar ki gadbad par
// session nahi todte.
func TestHealthOneProbeFailDoesNothing(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true, probeErr: errors.New("jawab nahi aaya")}
	m, fs := healthManager(inst, eng)

	m.checkOnce(context.Background())

	if inst.State != StateConnected {
		t.Fatalf("ek fail par sthiti connected rehni chahiye, mili %s", inst.State)
	}
	if len(fs.disconnectLogs) != 0 || eng.disconnectCalls != 0 || eng.connectCalls != 0 {
		t.Fatalf("ek fail par koi kaarwai nahi honi chahiye: logs=%d disconnect=%d connect=%d",
			len(fs.disconnectLogs), eng.disconnectCalls, eng.connectCalls)
	}
}

// Lagataar 2 probe fail = zombie: sthiti disconnected saaf wajah ke
// saath, disconnect log, aur Disconnect + Connect ki koshish.
func TestHealthZombieAfterTwoProbeFails(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true, probeErr: errors.New("jawab nahi aaya")}
	m, fs := healthManager(inst, eng)

	m.checkOnce(context.Background())
	m.checkOnce(context.Background())

	if inst.State != StateDisconnected {
		t.Fatalf("zombie par sthiti disconnected honi chahiye, mili %s", inst.State)
	}
	if inst.Detail != zombieDetail {
		t.Fatalf("zombie detail galat: %q", inst.Detail)
	}
	if len(fs.disconnectLogs) != 1 {
		t.Fatalf("ek disconnect log hona chahiye, mile %d", len(fs.disconnectLogs))
	}
	if log := fs.disconnectLogs[0]; log.InstanceID != inst.ID || log.ReasonCode != 0 || log.Detail != zombieDetail {
		t.Fatalf("disconnect log galat: %+v", log)
	}
	if eng.disconnectCalls != 1 || eng.connectCalls != 1 {
		t.Fatalf("Disconnect + Connect ek-ek baar hona chahiye: disconnect=%d connect=%d",
			eng.disconnectCalls, eng.connectCalls)
	}
}

// Probe safal ho jaye to fail ginati saaf — uske baad ek fail phir
// se pehla fail hi gina jayega, zombie nahi banega.
func TestHealthProbeSuccessResetsFailCount(t *testing.T) {
	inst := connectedInstance()
	eng := &fakeEngine{ready: true, probeErr: errors.New("jawab nahi aaya")}
	m, _ := healthManager(inst, eng)

	m.checkOnce(context.Background()) // fail 1
	eng.probeErr = nil
	m.checkOnce(context.Background()) // safal — ginati saaf
	eng.probeErr = errors.New("jawab nahi aaya")
	m.checkOnce(context.Background()) // phir fail 1

	if inst.State != StateConnected || eng.disconnectCalls != 0 {
		t.Fatalf("ginati saaf hone ke baad zombie nahi banna chahiye: sthiti=%s disconnect=%d",
			inst.State, eng.disconnectCalls)
	}
}

// Customer ne khud band kiya ho to monitor reconnect ki koshish
// kabhi nahi karega.
func TestHealthManualDisconnectNotReconnected(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateDisconnected
	inst.Detail = manualDisconnectDetail
	eng := &fakeEngine{ready: true}
	m, _ := healthManager(inst, eng)

	m.checkOnce(context.Background())
	m.checkOnce(context.Background())

	if eng.connectCalls != 0 {
		t.Fatalf("manual band par reconnect nahi hona chahiye, connect=%d", eng.connectCalls)
	}
}

// Kate hue (manual nahi) instance ko reconnect koshish milti hai;
// backoff ki wajah se turant dusri koshish nahi, samay beetne par hoti hai.
func TestHealthDisconnectedReconnectWithBackoff(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateDisconnected
	inst.Detail = "connection kata"
	eng := &fakeEngine{ready: false}
	m, _ := healthManager(inst, eng)

	now := time.Now()
	m.health.now = func() time.Time { return now }

	m.checkOnce(context.Background()) // pehli koshish turant
	if eng.connectCalls != 1 {
		t.Fatalf("pehli reconnect koshish turant honi chahiye, connect=%d", eng.connectCalls)
	}
	m.checkOnce(context.Background()) // backoff — abhi nahi
	if eng.connectCalls != 1 {
		t.Fatalf("backoff me dusri koshish nahi honi chahiye, connect=%d", eng.connectCalls)
	}
	now = now.Add(reconnectBackoffBase + time.Second)
	m.checkOnce(context.Background()) // samay beet gaya — dusri koshish
	if eng.connectCalls != 2 {
		t.Fatalf("backoff beetne par dusri koshish honi chahiye, connect=%d", eng.connectCalls)
	}
	// Sthiti yahan nahi badalti — connected event hi badlega.
	if inst.State != StateDisconnected {
		t.Fatalf("reconnect koshish se sthiti nahi badalni chahiye, mili %s", inst.State)
	}
}

// Restricted ka samay beet gaya ho to reconnect koshish; samay baki
// ho to haath nahi lagta.
func TestHealthRestrictedReconnectAfterExpiry(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	inst := connectedInstance()
	inst.State = StateRestricted
	inst.RestrictedUntil = &past
	eng := &fakeEngine{ready: true}
	m, _ := healthManager(inst, eng)

	m.checkOnce(context.Background())
	if eng.connectCalls != 1 {
		t.Fatalf("samay beet chuke restricted par reconnect hona chahiye, connect=%d", eng.connectCalls)
	}

	future := time.Now().Add(time.Hour)
	inst2 := connectedInstance()
	inst2.State = StateRestricted
	inst2.RestrictedUntil = &future
	eng2 := &fakeEngine{ready: true}
	m2, _ := healthManager(inst2, eng2)

	m2.checkOnce(context.Background())
	if eng2.connectCalls != 0 {
		t.Fatalf("rok chal rahi ho to reconnect nahi hona chahiye, connect=%d", eng2.connectCalls)
	}
}

// Baaki sthiti (created/link-pending/logged-out/closed) ko monitor
// haath nahi lagata — na probe, na reconnect.
func TestHealthOtherStatesUntouched(t *testing.T) {
	for _, state := range []string{StateCreated, StateLinkPending, StateLoggedOut, StateClosed} {
		inst := connectedInstance()
		inst.State = state
		eng := &fakeEngine{ready: true}
		m, _ := healthManager(inst, eng)

		m.checkOnce(context.Background())

		if eng.probeCalls != 0 || eng.connectCalls != 0 || eng.disconnectCalls != 0 {
			t.Fatalf("%s: monitor ko haath nahi lagana chahiye tha (probe=%d connect=%d disconnect=%d)",
				state, eng.probeCalls, eng.connectCalls, eng.disconnectCalls)
		}
	}
}

// Engine taiyaar ho par DB disconnected bole (connected khabar kho
// gayi) to health sthiti seedha sudhare — Connect no-op hota aur
// sthiti hamesha atki rehti.
func TestHealthReconcilesStuckDisconnected(t *testing.T) {
	inst := connectedInstance()
	inst.State = StateDisconnected
	inst.Detail = "connection kata"
	eng := &fakeEngine{ready: true}
	m, _ := healthManager(inst, eng)

	m.checkOnce(context.Background())
	if inst.State != StateConnected {
		t.Fatalf("atki sthiti connected honi chahiye thi, mili %s", inst.State)
	}
	if eng.connectCalls != 0 {
		t.Fatalf("taiyaar engine par Connect nahi marna chahiye, connect=%d", eng.connectCalls)
	}
}
