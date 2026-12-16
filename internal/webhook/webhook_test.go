package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// sign ka jaana-pehchana vector: HMAC-SHA256(key="key",
// "The quick brown fox jumps over the lazy dog").
func TestSign(t *testing.T) {
	got := sign("key", []byte("The quick brown fox jumps over the lazy dog"))
	want := "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"
	if got != want {
		t.Fatalf("sign = %s, chahiye %s", got, want)
	}
}

// testDispatcher nakli DNS/dial wala dispatcher deta hai: host
// hooks.example.test public IP par resolve hota hai, dial asal me
// test server par jaata hai.
func testDispatcher(t *testing.T, srv *httptest.Server,
	ips []net.IP, dialed *string) *Dispatcher {
	t.Helper()
	srvAddr := strings.TrimPrefix(srv.URL, "http://")
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return ips, nil
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dialed != nil {
			*dialed = addr
		}
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	}
	return &Dispatcher{client: newWebhookClient(lookup, dial, nil), lookup: lookup}
}

func TestPostPublicHostOK(t *testing.T) {
	var gotSignature, gotEvent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSignature = r.Header.Get("X-WapiX-Signature")
		gotEvent = r.Header.Get("X-WapiX-Event")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	_, srvPort, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	var dialed string
	d := testDispatcher(t, srv, []net.IP{net.ParseIP("93.184.216.34")}, &dialed)
	wh := &store.Webhook{
		URL:    "http://hooks.example.test:" + srvPort + "/hook?token=gupt123",
		Secret: "mera-secret",
	}
	if err := d.post(wh, "message.received", "test-event-id", []byte(`{"event":"x"}`)); err != nil {
		t.Fatalf("public webhook fail: %v", err)
	}
	if dialed != "93.184.216.34:"+srvPort {
		t.Fatalf("dial jaanche IP par hona chahiye tha, hua %q", dialed)
	}
	if gotSignature != sign("mera-secret", []byte(`{"event":"x"}`)) || gotEvent != "message.received" {
		t.Fatalf("header galat: signature %q event %q", gotSignature, gotEvent)
	}
}

// Private/loopback/metadata pate par webhook kabhi nahi jaana chahiye,
// aur error me query wala gupt token nahi aana chahiye.
func TestPostPrivateHostRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("private pate par request pahunch gayi")
	}))
	defer srv.Close()

	for _, rawURL := range []string{
		"http://127.0.0.1:9/hook?token=gupt123",
		"http://10.0.0.5/hook?token=gupt123",
		"http://169.254.169.254/latest/meta-data?token=gupt123",
		"ftp://hooks.example.test/hook?token=gupt123",
	} {
		d := testDispatcher(t, srv, []net.IP{net.ParseIP("93.184.216.34")}, nil)
		err := d.post(&store.Webhook{URL: rawURL}, "message.received", "test-event-id", []byte(`{}`))
		if err == nil {
			t.Errorf("%s par mana hona chahiye tha", rawURL)
		} else if strings.Contains(err.Error(), "gupt123") {
			t.Errorf("error me query token leak ho gaya: %v", err)
		}
	}

	// DNS rebinding: ek public, ek private jawab — poora mana, dial nahi.
	dialed := ""
	d := testDispatcher(t, srv,
		[]net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("192.168.1.1")}, &dialed)
	err := d.post(&store.Webhook{URL: "http://hooks.example.test/hook?token=gupt123"},
		"message.received", "test-event-id", []byte(`{}`))
	if err == nil {
		t.Fatal("rebinding wale DNS jawab par mana hona chahiye tha")
	}
	if dialed != "" {
		t.Fatalf("mana host par dial ho gaya: %q", dialed)
	}
	if strings.Contains(err.Error(), "gupt123") {
		t.Fatalf("error me query token leak ho gaya: %v", err)
	}
}

// Redirect follow nahi hona chahiye — 3xx fail hai, aur redirect wale
// pate par request nahi jaani chahiye.
func TestPostRedirectNotFollowed(t *testing.T) {
	targetHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			targetHits++
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "http://127.0.0.1:9/target", http.StatusFound)
	}))
	defer srv.Close()
	_, srvPort, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	d := testDispatcher(t, srv, []net.IP{net.ParseIP("93.184.216.34")}, nil)
	err := d.post(&store.Webhook{
		URL: "http://hooks.example.test:" + srvPort + "/hook?token=gupt123",
	}, "message.received", "test-event-id", []byte(`{}`))
	if err == nil {
		t.Fatal("redirect wala jawab fail maana jaana chahiye tha")
	}
	if targetHits != 0 {
		t.Fatal("redirect follow ho gaya")
	}
	if strings.Contains(err.Error(), "gupt123") {
		t.Fatalf("error me query token leak ho gaya: %v", err)
	}
}

func TestSafeURLForLog(t *testing.T) {
	got := safeURLForLog("https://user:pass@hooks.example.test/hook?token=gupt123#hissa")
	if got != "https://hooks.example.test/hook" {
		t.Fatalf("safeURLForLog = %q", got)
	}
	if got := safeURLForLog("::galat::"); got != "(galat URL)" {
		t.Fatalf("galat URL par %q mila", got)
	}
	err := sanitizeErr(&url.Error{
		Op:  "Post",
		URL: "https://hooks.example.test/hook?token=gupt123",
		Err: errors.New("connection band"),
	}, "https://hooks.example.test/hook?token=gupt123")
	if strings.Contains(err.Error(), "gupt123") {
		t.Fatalf("sanitizeErr me token leak: %v", err)
	}
}

// waitFor shart poori hone ka intezaar karta hai, seema ke saath.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("intezaar khatm: %s", what)
}

// Bheed me pool ki seema kabhi nahi tootni chahiye: ek samay par
// workers se zyada delivery nahi, kataar se zyada intezaar nahi, aur
// Dispatch bulane wale ko kabhi rokta nahi — zyada event gir jaate hain.
func TestPoolBoundUnderBurst(t *testing.T) {
	release := make(chan struct{})
	var cur, maxCur, processed atomic.Int64
	d := &Dispatcher{workers: 2, queueSize: 2}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		n := cur.Add(1)
		for {
			m := maxCur.Load()
			if n <= m || maxCur.CompareAndSwap(m, n) {
				break
			}
		}
		<-release
		cur.Add(-1)
		processed.Add(1)
	}

	// Pehle dono worker busy karo, phir bheed bhejo — gin-ti pakki rahegi.
	d.Dispatch("inst", "message.received", nil)
	d.Dispatch("inst", "message.received", nil)
	waitFor(t, "dono worker busy", func() bool { return cur.Load() == 2 })

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 18; i++ {
			d.Dispatch("inst", "message.received", nil)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Dispatch kataar bhari hone par ruk gaya — rukna nahi chahiye tha")
	}
	if got := d.dropped.Load(); got != 16 {
		t.Fatalf("gire event = %d, chahiye 16 (2 chal rahe + 2 kataar me)", got)
	}
	if got := maxCur.Load(); got != 2 {
		t.Fatalf("ek saath delivery = %d, seema 2 thi", got)
	}

	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.Close(ctx); err != nil {
		t.Fatalf("Close fail: %v", err)
	}
	if got := processed.Load(); got != 4 {
		t.Fatalf("poore hue event = %d, chahiye 4", got)
	}
}

// Har event ki body me alag event_id hona chahiye, purane hisse waise
// ke waise, aur header wala event_id body wale se milna chahiye.
func TestEventIDPresentAndUnique(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	var headerIDs, signatures []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		headerIDs = append(headerIDs, r.Header.Get("X-WapiX-Event-ID"))
		signatures = append(signatures, r.Header.Get("X-WapiX-Signature"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	_, srvPort, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	d := testDispatcher(t, srv, []net.IP{net.ParseIP("93.184.216.34")}, nil)
	wh := &store.Webhook{
		URL:    "http://hooks.example.test:" + srvPort + "/hook",
		Secret: "mera-secret",
	}
	for i := 0; i < 2; i++ {
		d.deliverTo(wh, "inst-1", "message.received", "",
			map[string]any{"text": "namaste"})
	}
	if len(bodies) != 2 {
		t.Fatalf("request = %d, chahiye 2", len(bodies))
	}
	ids := map[string]bool{}
	for i, body := range bodies {
		var env map[string]any
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("body JSON nahi hai: %v", err)
		}
		id, _ := env["event_id"].(string)
		if len(id) != 36 || id[14] != '4' {
			t.Fatalf("event_id UUIDv4 jaisa nahi hai: %q", id)
		}
		if ids[id] {
			t.Fatalf("event_id dohra gaya: %q", id)
		}
		ids[id] = true
		if headerIDs[i] != id {
			t.Fatalf("header event_id %q, body wala %q", headerIDs[i], id)
		}
		if signatures[i] != sign("mera-secret", body) {
			t.Fatal("signature body se nahi milta")
		}
		// Purane hisse pehle jaise hi rehne chahiye.
		if env["event"] != "message.received" || env["instance_id"] != "inst-1" ||
			env["time"] == "" || env["time"] == nil {
			t.Fatalf("purane hisse badal gaye: %v", env)
		}
		data, _ := env["data"].(map[string]any)
		if data["text"] != "namaste" {
			t.Fatalf("data badal gaya: %v", env["data"])
		}
	}
}

// Close kataar + chal rahi delivery poori karke lautna chahiye, aur
// uske baad ke Dispatch bina panic/deadlock ke gir jaane chahiye.
func TestCloseDrainsAndRejectsAfter(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var processed []string
	started := make(chan struct{}, 1)
	d := &Dispatcher{workers: 1, queueSize: 4}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		mu.Lock()
		processed = append(processed, event)
		mu.Unlock()
	}

	d.Dispatch("inst", "pehla", nil)
	<-started // pehla chal raha hai
	d.Dispatch("inst", "dusra", nil)
	d.Dispatch("inst", "teesra", nil)

	closeErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		closeErr <- d.Close(ctx)
	}()
	waitFor(t, "dispatcher band chinhit", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.closed
	})
	select {
	case err := <-closeErr:
		t.Fatalf("Close delivery poori hone se pehle laut aaya: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	// Band hone ke baad ka event girna chahiye, rukna/panic nahi.
	d.Dispatch("inst", "chautha", nil)
	if got := d.dropped.Load(); got != 1 {
		t.Fatalf("band ke baad gire = %d, chahiye 1", got)
	}

	close(release)
	select {
	case err := <-closeErr:
		if err != nil {
			t.Fatalf("Close fail: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close kataar khaali hone par bhi nahi lauta")
	}
	mu.Lock()
	got := strings.Join(processed, ",")
	mu.Unlock()
	if got != "pehla,dusra,teesra" {
		t.Fatalf("poore hue = %q, chahiye pehla,dusra,teesra", got)
	}

	// Dobara Close aur band ke baad Dispatch — dono surakshit.
	if err := d.Close(context.Background()); err != nil {
		t.Fatalf("dusra Close fail: %v", err)
	}
	d.Dispatch("inst", "paanchva", nil)
	if got := d.dropped.Load(); got != 2 {
		t.Fatalf("kul gire = %d, chahiye 2", got)
	}
}

// Close ki seema khatm ho to wo error dekar lautna chahiye (hamesha
// ke liye atka nahi), aur baad me dobara Close asal drain poora kare.
func TestCloseTimeoutThenDrain(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	var processed atomic.Int64
	d := &Dispatcher{workers: 1, queueSize: 2}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		processed.Add(1)
	}
	d.Dispatch("inst", "message.received", nil)
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := d.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("seema par Close = %v, chahiye DeadlineExceeded", err)
	}
	d.Dispatch("inst", "message.received", nil) // band hai — girna chahiye
	if got := d.dropped.Load(); got != 1 {
		t.Fatalf("gire = %d, chahiye 1", got)
	}

	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if err := d.Close(ctx2); err != nil {
		t.Fatalf("dusra Close fail: %v", err)
	}
	if got := processed.Load(); got != 1 {
		t.Fatalf("poore hue = %d, chahiye 1", got)
	}
}

// Kataar bhari hone par gira event sirf log gin-ti nahi — uska
// dropped record peeche banna chahiye, event_id samet, aur
// Dispatch bulane wale ko rukna nahi chahiye. Close bache record
// bhi poore karke laute.
func TestQueueFullDropRecordedAsync(t *testing.T) {
	release := make(chan struct{})
	started := make(chan string, 4)
	d := &Dispatcher{workers: 1, queueSize: 1, dropWorkers: 1, dropQueueSize: 4}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		started <- eventID
		<-release
	}
	var mu sync.Mutex
	var records []dropRecord
	d.dropRecordFn = func(rec dropRecord) {
		mu.Lock()
		records = append(records, rec)
		mu.Unlock()
	}

	d.Dispatch("inst-1", "message.received", nil)
	acceptedID := <-started                       // worker busy
	d.Dispatch("inst-1", "message.received", nil) // kataar me

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.Dispatch("inst-1", "message.received", nil) // gira
		d.Dispatch("inst-1", "message.sent", nil)     // gira
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Dispatch kataar bhari hone par ruk gaya")
	}
	if got := d.dropped.Load(); got != 2 {
		t.Fatalf("gire event = %d, chahiye 2", got)
	}

	// Record peeche bante hain — bina Close ke bhi aa jaane chahiye.
	waitFor(t, "dono dropped record", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(records) == 2
	})
	mu.Lock()
	got := append([]dropRecord(nil), records...)
	mu.Unlock()
	seen := map[string]bool{acceptedID: true}
	for _, rec := range got {
		if rec.instanceID != "inst-1" || rec.reason != "queue_full" {
			t.Fatalf("record galat: %+v", rec)
		}
		if len(rec.eventID) != 36 {
			t.Fatalf("record me event_id nahi hai: %+v", rec)
		}
		if seen[rec.eventID] {
			t.Fatalf("event_id dohra gaya: %q", rec.eventID)
		}
		seen[rec.eventID] = true
	}
	if got[0].event != "message.received" || got[1].event != "message.sent" {
		t.Fatalf("record ke event galat: %+v", got)
	}
	if n := d.dropRecordsLost.Load(); n != 0 {
		t.Fatalf("record chhode gaye = %d, chahiye 0", n)
	}

	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.Close(ctx); err != nil {
		t.Fatalf("Close fail: %v", err)
	}
	// Band hone ke baad gira event record nahi banata, sirf gin-ti.
	d.Dispatch("inst-1", "message.received", nil)
	if n := d.dropped.Load(); n != 3 {
		t.Fatalf("kul gire = %d, chahiye 3", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(records) != 2 {
		t.Fatalf("band hone ke baad record ban gaya: %+v", records)
	}
}

// Record wali kataar bhi seemit hai: wo bhar jaye to record chhod
// diya jaata hai (gin-ti ke saath), par Dispatch kabhi nahi rukta
// aur bina-seema goroutine nahi banti.
func TestDropRecordQueueBounded(t *testing.T) {
	releaseDeliver := make(chan struct{})
	releaseRecord := make(chan struct{})
	deliverStarted := make(chan struct{}, 1)
	recordStarted := make(chan struct{}, 1)
	var recorded atomic.Int64
	d := &Dispatcher{workers: 1, queueSize: 1, dropWorkers: 1, dropQueueSize: 1}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		select {
		case deliverStarted <- struct{}{}:
		default:
		}
		<-releaseDeliver
	}
	d.dropRecordFn = func(rec dropRecord) {
		select {
		case recordStarted <- struct{}{}:
		default:
		}
		<-releaseRecord
		recorded.Add(1)
	}

	d.Dispatch("inst", "message.received", nil)
	<-deliverStarted
	d.Dispatch("inst", "message.received", nil) // kataar me
	d.Dispatch("inst", "message.received", nil) // gira, record chal raha hai
	<-recordStarted
	d.Dispatch("inst", "message.received", nil) // gira, record kataar me

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.Dispatch("inst", "message.received", nil) // gira, record chhoda gaya
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("record kataar bhari hone par Dispatch ruk gaya")
	}
	if got := d.dropped.Load(); got != 3 {
		t.Fatalf("gire event = %d, chahiye 3", got)
	}
	if got := d.dropRecordsLost.Load(); got != 1 {
		t.Fatalf("chhode record = %d, chahiye 1", got)
	}

	close(releaseDeliver)
	close(releaseRecord)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.Close(ctx); err != nil {
		t.Fatalf("Close fail: %v", err)
	}
	if got := recorded.Load(); got != 2 {
		t.Fatalf("bane record = %d, chahiye 2 (1 chhoda gaya tha)", got)
	}
}

// Payload seema: 64KB tak store, usse bada bilkul nahi (NULL
// rahega) taaki DB na phoole.
func TestPayloadForStoreCap(t *testing.T) {
	atCap := make([]byte, store.MaxWebhookPayloadBytes)
	if got := payloadForStore(atCap); len(got) != len(atCap) {
		t.Fatalf("seema barabar payload store nahi hua: %d", len(got))
	}
	over := make([]byte, store.MaxWebhookPayloadBytes+1)
	if got := payloadForStore(over); got != "" {
		t.Fatalf("seema se bada payload store ho gaya: %d byte", len(got))
	}
	if got := payloadForStore(nil); got != "" {
		t.Fatalf("khali payload par %q", got)
	}
	if got := payloadForStore([]byte(`{"event":"x"}`)); got != `{"event":"x"}` {
		t.Fatalf("chhota payload badal gaya: %q", got)
	}
}

// Replay wahi event_id rakhta hai (receiver duplicate pehchane)
// aur kataar se hi jaata hai; band dispatcher par false.
func TestReplayKeepsEventID(t *testing.T) {
	var mu sync.Mutex
	var got []string
	d := &Dispatcher{workers: 1, queueSize: 4}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		mu.Lock()
		got = append(got, instanceID+"|"+event+"|"+eventID)
		mu.Unlock()
	}
	body := []byte(`{"event":"message.received","event_id":"evt-42","instance_id":"inst-1","time":"2026-12-14T00:00:00Z","data":{"text":"namaste"}}`)
	if !d.Replay("inst-1", "message.received", "evt-42", body) {
		t.Fatal("replay kataar me nahi gaya")
	}
	// eventID khali ho to payload ke andar wala liya jaye.
	if !d.Replay("inst-1", "message.received", "", body) {
		t.Fatal("bina event_id wala replay kataar me nahi gaya")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.Close(ctx); err != nil {
		t.Fatalf("Close fail: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != "inst-1|message.received|evt-42" ||
		got[1] != "inst-1|message.received|evt-42" {
		t.Fatalf("replay event_id badal gaya: %v", got)
	}
	if d.Replay("inst-1", "message.received", "evt-42", body) {
		t.Fatal("band dispatcher par replay true de gaya")
	}
}

// Replay ka asal bhejna (deliverBody): body jaisa rakha tha
// waisa hi jaata hai, header me wahi event_id, aur signature
// maujooda secret se banta hai.
func TestDeliverBodyVerbatimReplay(t *testing.T) {
	var gotBody []byte
	var gotEventID, gotSignature string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		gotEventID = r.Header.Get("X-WapiX-Event-ID")
		gotSignature = r.Header.Get("X-WapiX-Signature")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	_, srvPort, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	d := testDispatcher(t, srv, []net.IP{net.ParseIP("93.184.216.34")}, nil)
	wh := &store.Webhook{
		URL:    "http://hooks.example.test:" + srvPort + "/naya-hook",
		Secret: "naya-secret",
	}
	body := []byte(`{"event":"message.received","event_id":"evt-42","instance_id":"inst-1","time":"2026-12-14T00:00:00Z","data":{"text":"namaste"}}`)
	d.deliverBody(wh, "inst-1", "message.received", "evt-42", body)
	if string(gotBody) != string(body) {
		t.Fatalf("replay body badal gaya: %s", gotBody)
	}
	if gotEventID != "evt-42" {
		t.Fatalf("header event_id = %q, chahiye evt-42", gotEventID)
	}
	if gotSignature != sign("naya-secret", body) {
		t.Fatal("signature maujooda secret se nahi bana")
	}
}

// Kataar bhari hone par gire event ke record me payload bhi
// jaana chahiye — replay ke liye sabse zaroori wahi hai.
func TestDropRecordCarriesPayload(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	d := &Dispatcher{workers: 1, queueSize: 1, dropWorkers: 1, dropQueueSize: 4}
	d.deliverFn = func(instanceID, event, eventID string, payload any) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}
	var mu sync.Mutex
	var records []dropRecord
	d.dropRecordFn = func(rec dropRecord) {
		mu.Lock()
		records = append(records, rec)
		mu.Unlock()
	}
	d.Dispatch("inst-1", "message.received", map[string]any{"text": "pehla"})
	<-started
	d.Dispatch("inst-1", "message.received", map[string]any{"text": "kataar"})
	d.Dispatch("inst-1", "message.received", map[string]any{"text": "gira-hua"})
	waitFor(t, "dropped record", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(records) == 1
	})
	mu.Lock()
	rec := records[0]
	mu.Unlock()
	var env map[string]any
	if err := json.Unmarshal(rec.body, &env); err != nil {
		t.Fatalf("dropped record ka payload JSON nahi hai: %v", err)
	}
	if env["event_id"] != rec.eventID {
		t.Fatalf("payload event_id %v, record wala %q", env["event_id"], rec.eventID)
	}
	data, _ := env["data"].(map[string]any)
	if data["text"] != "gira-hua" {
		t.Fatalf("dropped payload galat event ka hai: %v", env["data"])
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.Close(ctx); err != nil {
		t.Fatalf("Close fail: %v", err)
	}
}
