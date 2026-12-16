// Package webhook customer ko event bhejta hai — instance.connected,
// instance.disconnected, message.received, message.sent, message.failed
// aadi (docs/architecture.md, Section 4.2).
//
// Har event JSON me jata hai: {event, event_id, instance_id, time,
// data}. event_id har event ke liye alag (UUID) hai — ek hi event ki
// dobara koshishon me wahi event_id rehta hai, taaki customer
// duplicate pehchan sake. Secret set ho to X-WapiX-Signature header
// me poori body ka HMAC-SHA256 (hex) jata hai, taaki customer pushti
// kar sake ki event asal me hamari taraf se aaya hai. Fail ho to kul
// 3 koshish hoti hain (2s, phir 8s ke antar par); phir bhi na jaye to
// log me darj hota hai.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// Pool ki seema: ek samay par zyada se zyada defaultWorkers delivery
// chalti hain aur defaultQueueSize event kataar me ruk sakte hain.
// Ek delivery sabse buri haalat me ~45s le sakti hai (3 koshish × 10s
// + 2s/8s antar + DB), isliye 16 worker aam bheed ke liye kaafi hain
// aur dheeme/mare hue customer endpoint poore server ke goroutine,
// connection aur memory nahi kha sakte. Kataar bhi bhar jaye to naya
// event gira diya jaata hai — Dispatch bulane wale ko kabhi roka
// nahi jaata, aur bina-seema goroutine bhi kabhi nahi banti. Gire
// event ka delivery record (status dropped, karan queue_full,
// event_id samet) peeche ek alag seemit kataar se banta hai, taaki
// panel/audit me dikhe ki event gaya hi nahi; wo kataar bhi bhar
// jaye to record chhod diya jaata hai (log me gin-ti ke saath) —
// bulane wala phir bhi kabhi nahi rukta.
const (
	defaultWorkers   = 16
	defaultQueueSize = 256

	// Gire event ke record ki seema: itne worker peeche record
	// banate hain aur itne record kataar me ruk sakte hain.
	defaultDropWorkers   = 4
	defaultDropQueueSize = 64
)

// Dispatcher webhook event bhejta hai. Dispatch kabhi rukta nahi —
// asal kaam peeche seemit worker pool me hota hai (upar seema dekhein).
// Band karne ke liye Close bulayein: wo naye event rok kar kataar aur
// chal rahi delivery poori hone ka intezaar karta hai.
type Dispatcher struct {
	db     *store.DB
	client *http.Client
	lookup ipLookup

	// workers/queueSize pool ki seema hai; 0 ho to default lagta hai.
	// Pehle Dispatch se pehle hi tay hone chahiye (test chhoti seema
	// lagata hai).
	workers   int
	queueSize int
	// deliverFn test ke liye hai: set ho to worker asal deliver ki
	// jagah ise bulata hai (bina DB ke pool/shutdown jaanchne ke liye).
	deliverFn func(instanceID, event, eventID string, payload any)

	// dropWorkers/dropQueueSize gire event ke record wali kataar
	// ki seema hai; 0 ho to default lagta hai (test chhoti seema
	// lagata hai). dropRecordFn test ke liye hai: set ho to record
	// worker DB ki jagah ise bulata hai.
	dropWorkers   int
	dropQueueSize int
	dropRecordFn  func(rec dropRecord)

	mu       sync.Mutex
	jobs     chan job // nil = pool abhi shuru nahi hua
	dropJobs chan dropRecord
	closed   bool
	done     chan struct{} // pool ke saare worker rukne par band hota hai
	dropDone chan struct{} // record worker rukne par band hota hai
	dropped  atomic.Uint64 // kataar bhari/band hone par gire event ki gin-ti
	// dropRecordsLost: record wali kataar bhi bhari hone par
	// chhode gaye record ki gin-ti.
	dropRecordsLost atomic.Uint64
	seq             atomic.Uint64 // event_id ke fallback ke liye
	closeOne        sync.Once
}

// job kataar me rakha ek event hai. eventID Dispatch ke samay hi
// tay ho jaata hai, taaki kataar bhari hone par gire event ke
// record me bhi wahi pehchan rahe jo bhejne par jaati.
type job struct {
	instanceID string
	event      string
	eventID    string
	payload    any
	// body taar par jaane wala asal JSON hai, Dispatch/Replay
	// par hi ban jaata hai — taaki kataar bhari hone par gire
	// event ke record me bhi wahi payload rakha ja sake jo
	// bheja jaata, aur replay me wahi body dobara jaye.
	body []byte
}

// dropRecord kataar bhari hone par gire event ki jaankari hai,
// jiska delivery record peeche banta hai.
type dropRecord struct {
	instanceID string
	event      string
	eventID    string
	reason     string // queue_full
	// body bheja jaane wala JSON hai; record me payload ke
	// roop me rakha jaata hai taaki gira event replay ho sake.
	body []byte
}

// NewDispatcher dispatcher banata hai aur worker pool shuru karta hai.
// Har koshish ki seema 10 second hai.
func NewDispatcher(db *store.DB) *Dispatcher {
	d := &Dispatcher{
		db:     db,
		client: newWebhookClient(nil, nil, nil),
		lookup: defaultLookup,
	}
	d.mu.Lock()
	d.startLocked()
	d.mu.Unlock()
	return d
}

// startLocked worker pool shuru karta hai. d.mu pakda hona chahiye aur
// pool pehle se shuru nahi hona chahiye.
func (d *Dispatcher) startLocked() {
	workers := d.workers
	if workers <= 0 {
		workers = defaultWorkers
	}
	queueSize := d.queueSize
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	d.jobs = make(chan job, queueSize)
	d.done = make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range d.jobs {
				if d.deliverFn != nil {
					d.deliverFn(j.instanceID, j.event, j.eventID, j.payload)
				} else {
					d.deliver(j.instanceID, j.event, j.eventID, j.body)
				}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(d.done)
	}()

	// Gire event ke record wale worker: DB ho (ya test ka
	// dropRecordFn) tabhi chalte hain. Bina DB ke record ban hi
	// nahi sakta, isliye kataar bhi nahi banti.
	if d.db == nil && d.dropRecordFn == nil {
		return
	}
	dropWorkers := d.dropWorkers
	if dropWorkers <= 0 {
		dropWorkers = defaultDropWorkers
	}
	dropQueueSize := d.dropQueueSize
	if dropQueueSize <= 0 {
		dropQueueSize = defaultDropQueueSize
	}
	d.dropJobs = make(chan dropRecord, dropQueueSize)
	d.dropDone = make(chan struct{})
	var dropWG sync.WaitGroup
	for i := 0; i < dropWorkers; i++ {
		dropWG.Add(1)
		go func() {
			defer dropWG.Done()
			for rec := range d.dropJobs {
				d.recordDropped(rec)
			}
		}()
	}
	go func() {
		dropWG.Wait()
		close(d.dropDone)
	}()
}

// Close naye event lena band karta hai aur kataar me rakhe + chal
// rahe event poore hone ka intezaar karta hai (retry/backoff samet);
// gire event ke bache hue record bhi isi intezaar me ban jaate hain.
// ctx ki seema pehle khatm ho jaye to ctx ka error lautata hai aur
// bachi delivery peeche chalti rehti hai. Close dobara bulana surakshit
// hai — dusri baar bhi wahi intezaar hota hai. Close ke baad ke
// Dispatch chup-chaap gir jaate hain (panic/deadlock kabhi nahi);
// band hone ke baad gire event ka record nahi banta, sirf log
// gin-ti hoti hai.
func (d *Dispatcher) Close(ctx context.Context) error {
	d.closeOne.Do(func() {
		d.mu.Lock()
		d.closed = true
		if d.jobs != nil {
			// jobs band karne se worker kataar khaali karke rukte
			// hain. Dispatch bhi yahi mu pakadkar bhejta hai, isliye
			// band channel par bhejna kabhi nahi hoga.
			close(d.jobs)
		}
		if d.dropJobs != nil {
			close(d.dropJobs)
		}
		d.mu.Unlock()
	})
	d.mu.Lock()
	done, dropDone := d.done, d.dropDone
	d.mu.Unlock()
	for _, ch := range []chan struct{}{done, dropDone} {
		if ch == nil {
			continue // pool/record kataar kabhi shuru hi nahi hui
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// logDrop gira hua event gin-ta hai. Har gira event log karne se
// bheed ke samay log bhar jayega, isliye pehla aur har 100va log
// hota hai, kul gin-ti ke saath.
func (d *Dispatcher) logDrop(instanceID, event, eventID, reason string) {
	n := d.dropped.Add(1)
	if n == 1 || n%100 == 0 {
		log.Printf("webhook: event %s (event_id %s) instance %s gira (%s) — kul gire %d",
			event, eventID, instanceID, reason, n)
	}
}

// queueDropRecord gire event ka record peeche banne ke liye
// seemit kataar me rakhta hai. d.mu pakda hona chahiye (Close
// kataar band karta hai, isliye bhejna usi taale ke andar hota
// hai). Kataar bhari ho to record chhod diya jaata hai — bulane
// wala kabhi nahi rukta.
func (d *Dispatcher) queueDropRecord(rec dropRecord) {
	if d.dropJobs == nil {
		return
	}
	select {
	case d.dropJobs <- rec:
	default:
		n := d.dropRecordsLost.Add(1)
		if n == 1 || n%100 == 0 {
			log.Printf("webhook: gire event %s (event_id %s) ka record bhi chhoda gaya — record kataar bhari hai, kul chhode record %d",
				rec.event, rec.eventID, n)
		}
	}
}

// recordDropped gire event ka delivery record DB me banata hai
// (status dropped, karan queue_full, event_id samet). Webhook set
// hi na ho to record nahi banta — event waise bhi kahin nahi
// jaata tha, uska 'gira' record shor hota.
func (d *Dispatcher) recordDropped(rec dropRecord) {
	if d.dropRecordFn != nil {
		d.dropRecordFn(rec)
		return
	}
	if d.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wh, err := d.db.GetWebhook(ctx, rec.instanceID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && wh.URL == "") {
		return
	}
	if err != nil {
		log.Printf("webhook: gire event %s (event_id %s) ke liye instance %s ka webhook nahi mila: %v",
			rec.event, rec.eventID, rec.instanceID, err)
		return
	}
	name := ""
	if inst, err := d.db.GetInstance(ctx, rec.instanceID); err == nil && inst != nil {
		name = inst.Name
	}
	if _, err := d.db.CreateDroppedWebhookDeliveryWithPayload(ctx,
		rec.instanceID, name, rec.event, safeURLForLog(wh.URL),
		rec.eventID, rec.reason, payloadForStore(rec.body)); err != nil {
		log.Printf("webhook: gire event %s (event_id %s) ka record nahi bana (instance %s): %v",
			rec.event, rec.eventID, rec.instanceID, err)
	}
}

// SSRF suraksha: webhook URL customer deta hai, isliye bhejne se pehle
// host ke saare IP public hone chahiye, aur connection sirf jaanche
// hue IP par banta hai (pinned dial — DNS rebinding se private pate
// par nahi ja sakta). Redirect follow nahi hota: 3xx jawab fail maana
// jaata hai, taaki public URL redirect karke andar ke pate par na
// le jaye. (Ye jaanch session/send.go wali jaisi hi hai; wahan se
// import nahi ho sakta kyunki session package webhook ko import
// karta hai — gol ghumav ban jata.)

// ipLookup host ke IP deta hai; test me nakli lookup lag sakta hai.
type ipLookup func(ctx context.Context, host string) ([]net.IP, error)

// rawDial asal TCP connection banata hai; test me nakli dial lag sakta hai.
type rawDial func(ctx context.Context, network, addr string) (net.Conn, error)

func defaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// newWebhookClient pinned-dial wala, redirect-na-follow-karne wala
// client banata hai. lookup/dial/tlsCfg nil hon to asal DNS/TCP/system
// CA chalta hai (tlsCfg sirf test ke liye hai).
func newWebhookClient(lookup ipLookup, dial rawDial, tlsCfg *tls.Config) *http.Client {
	if lookup == nil {
		lookup = defaultLookup
	}
	if dial == nil {
		d := &net.Dialer{Timeout: 10 * time.Second}
		dial = d.DialContext
	}
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	dialer := &pinnedDialer{lookup: lookup, dial: dial}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			// Proxy band: env proxy pinned dial ko bypass kar deta.
			Proxy:                 nil,
			DialContext:           dialer.dialContext,
			TLSClientConfig:       tlsCfg,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
		},
		// Redirect band — 3xx jawab jaisa hai waisa lautega aur
		// post() use fail maangega.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// pinnedDialer host resolve karke sirf jaanche hue public IP dial
// karta hai. addr me asal hostname rehta hai, isliye TLS ServerName
// (SNI + certificate jaanch) asal host hi rehta hai, IP nahi.
type pinnedDialer struct {
	lookup ipLookup
	dial   rawDial
}

func (p *pinnedDialer) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("webhook: pata sahi nahi hai: %w", err)
	}
	ips, err := resolvePublicIPs(ctx, host, p.lookup)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ip := range ips {
		if network == "tcp4" && ip.To4() == nil {
			continue
		}
		if network == "tcp6" && ip.To4() != nil {
			continue
		}
		conn, err := p.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("webhook: host %q ke liye sahi IP nahi mila", host)
	}
	return nil, lastErr
}

// resolvePublicIPs host ke IP laakar jaanchta hai — ek bhi private/
// loopback/link-local/reserved ho to poora host mana hai.
func resolvePublicIPs(ctx context.Context, host string, lookup ipLookup) ([]net.IP, error) {
	if host == "" {
		return nil, errors.New("webhook: URL me host nahi hai")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateIP(ip) {
			return nil, errors.New("webhook: URL private pate par hai, mana hai")
		}
		return []net.IP{ip}, nil
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("webhook: host %q nahi mila: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("webhook: host %q ka pata nahi mila", host)
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return nil, errors.New("webhook: URL private pate par hai, mana hai")
		}
	}
	return ips, nil
}

func isPrivateIP(ip net.IP) bool {
	return ip.IsPrivate() || !ip.IsGlobalUnicast()
}

// checkPublicHost bhejne se pehle ki saaf jaanch hai: sirf http/https,
// host maujood, saare IP public. Asal bandish dial par pinned jaanch
// hai, jo har koshish par dobara chalti hai.
func checkPublicHost(ctx context.Context, rawURL string, lookup ipLookup) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("webhook: URL sahi http/https pata hona chahiye")
	}
	if _, err := resolvePublicIPs(ctx, u.Hostname(), lookup); err != nil {
		return nil, err
	}
	return u, nil
}

// safeURLForLog URL ka log-layak roop deta hai — query, fragment aur
// userinfo hata kar, kyunki webhook URL ke query me aksar gupt token
// hota hai jo log me nahi jaana chahiye.
func safeURLForLog(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "(galat URL)"
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	u.User = nil
	return u.String()
}

// sanitizeErr error se URL ka query hissa hatata hai — http client ke
// error me poora URL (query samet) aa jaata hai.
func sanitizeErr(err error, rawURL string) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%s %s: %w", urlErr.Op, safeURLForLog(rawURL), urlErr.Err)
	}
	return err
}

// envelope taar par jaane wala JSON hai. event_id naya hissa hai;
// baaki hisse pehle jaise hi hain, isliye purane customer ka code
// bina badlav chalta rahega.
type envelope struct {
	Event      string `json:"event"`
	EventID    string `json:"event_id"`
	InstanceID string `json:"instance_id"`
	Time       string `json:"time"`
	Data       any    `json:"data"`
}

// newEventID har event ke liye alag pehchan (UUIDv4) banata hai.
// Random na mile (lagbhag asambhav) to samay+gin-ti se bhi alag
// pehchan banti hai — khaali event_id kabhi nahi jaata.
func (d *Dispatcher) newEventID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d-%d", time.Now().UnixNano(), d.seq.Add(1))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Dispatch event ko instance ke webhook URL par bhejne ke liye kataar
// me rakhta hai. Webhook set na ho to delivery ke samay chup-chaap
// kuch nahi hota. Ye turant laut aata hai — kataar bhari ho to
// event gir jaata hai aur uska dropped record peeche banta hai,
// dispatcher band ho chuka ho to event sirf log gin-ti me girta
// hai; bulane wala kabhi rukta nahi.
func (d *Dispatcher) Dispatch(instanceID, event string, payload any) {
	eventID := d.newEventID()
	body, err := marshalEnvelope(instanceID, event, eventID, payload)
	if err != nil {
		log.Printf("webhook: event %s ka JSON nahi bana: %v", event, err)
		return
	}
	d.enqueue(job{
		instanceID: instanceID, event: event, eventID: eventID,
		payload: payload, body: body,
	})
}

// Replay pehle se bane payload (asal bheja gaya JSON body) ko
// wahi event_id lekar dobara bhejne ke liye kataar me rakhta
// hai, taaki receiver duplicate pehchan sake. Bhejna instance
// ke MAUJOODA webhook URL/secret se hota hai (purane URL par
// nahi), naya delivery record banta hai (payload samet), aur
// kaam wahi seemit pool se jaata hai — bulane wala kabhi nahi
// rukta. Kataar bhari ho to gira record banta hai (payload
// samet, phir replay ho sakta hai) aur tab bhi true milta hai;
// sirf dispatcher band ho to false milta hai. eventID khali ho
// to payload ke andar wala event_id liya jaata hai; wo bhi na
// mile to naya banta hai.
func (d *Dispatcher) Replay(instanceID, event, eventID string, payload []byte) bool {
	if eventID == "" {
		eventID = eventIDFromBody(payload)
	}
	if eventID == "" {
		eventID = d.newEventID()
	}
	return d.enqueue(job{
		instanceID: instanceID, event: event, eventID: eventID,
		body: payload,
	})
}

// eventIDFromBody payload JSON se event_id nikaalta hai; na
// mile ya JSON galat ho to khali.
func eventIDFromBody(body []byte) string {
	var env struct {
		EventID string `json:"event_id"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return ""
	}
	return strings.TrimSpace(env.EventID)
}

// enqueue job ko seemit kataar me rakhta hai. Kataar bhari ho
// to event gir jaata hai aur uska dropped record (payload
// samet) peeche banta hai. Dispatcher band ho chuka ho to
// false milta hai aur event sirf log gin-ti me girta hai.
// Bulane wala kabhi nahi rukta.
func (d *Dispatcher) enqueue(j job) bool {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.logDrop(j.instanceID, j.event, j.eventID, "dispatcher band ho chuka hai")
		return false
	}
	if d.jobs == nil {
		// Struct seedha banaya gaya ho (test) to pool yahin shuru
		// ho jaata hai.
		d.startLocked()
	}
	select {
	case d.jobs <- j:
		d.mu.Unlock()
	default:
		// Record kataar me daalna bhi bina ruke hota hai aur
		// yahi taala pakda hai, isliye Close se takraav nahi.
		d.queueDropRecord(dropRecord{
			instanceID: j.instanceID, event: j.event,
			eventID: j.eventID, reason: "queue_full", body: j.body,
		})
		d.mu.Unlock()
		d.logDrop(j.instanceID, j.event, j.eventID, "kataar bhari hai")
	}
	return true
}

func (d *Dispatcher) deliver(instanceID, event, eventID string, body []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	wh, err := d.db.GetWebhook(ctx, instanceID)
	cancel()
	if errors.Is(err, store.ErrNotFound) || (err == nil && wh.URL == "") {
		return // webhook set hi nahi — chup raho
	}
	if err != nil {
		log.Printf("webhook: instance %s ka webhook nahi mila: %v", instanceID, err)
		return
	}
	d.deliverBody(wh, instanceID, event, eventID, body)
}

// deliverTo tay webhook par event bhejta hai: body ek baar banti hai,
// isliye har koshish me wahi event_id aur wahi signature jaata hai.
// eventID Dispatch par tay hua hota hai; khali ho to yahin banta hai.
func (d *Dispatcher) deliverTo(wh *store.Webhook, instanceID, event, eventID string, payload any) {
	if eventID == "" {
		eventID = d.newEventID()
	}
	body, err := marshalEnvelope(instanceID, event, eventID, payload)
	if err != nil {
		log.Printf("webhook: event %s ka JSON nahi bana: %v", event, err)
		return
	}
	d.deliverBody(wh, instanceID, event, eventID, body)
}

// marshalEnvelope taar par jaane wala JSON body banata hai.
func marshalEnvelope(instanceID, event, eventID string, payload any) ([]byte, error) {
	return json.Marshal(envelope{
		Event:      event,
		EventID:    eventID,
		InstanceID: instanceID,
		Time:       time.Now().UTC().Format(time.RFC3339),
		Data:       payload,
	})
}

// payloadForStore record me rakha jaane wala payload deta hai:
// seema (store.MaxWebhookPayloadBytes) se bada body store
// nahi hota — khali milega aur column NULL rahega, taaki DB
// na phoole. Aisi delivery replay nahi ho sakti.
func payloadForStore(body []byte) string {
	if len(body) > store.MaxWebhookPayloadBytes {
		return ""
	}
	return string(body)
}

// deliverBody tay webhook par bana-banaya body bhejta hai —
// aam delivery aur replay dono ka raasta yahi hai, isliye
// replay me bhi naya record (payload samet) banta hai aur
// signature maujooda secret se banta hai.
func (d *Dispatcher) deliverBody(wh *store.Webhook, instanceID, event, eventID string, body []byte) {

	// Delivery record: har prayas admin panel me dikhega (safal
	// ya asafal). Record na bane to bhi webhook jayega — record
	// ki galti event ko nahi rokegi. URL bina query ke rakha
	// jaata hai (query me aksar gupt token hota hai).
	deliveryID := d.startDeliveryRecord(instanceID, event, eventID, wh.URL, body)

	// Kul 3 koshish: turant, 2s baad, 8s baad.
	backoff := []time.Duration{0, 2 * time.Second, 8 * time.Second}
	var lastErr error
	for attempt, wait := range backoff {
		if wait > 0 {
			time.Sleep(wait)
		}
		if lastErr = d.post(wh, event, eventID, body); lastErr == nil {
			d.updateDeliveryRecord(deliveryID, "delivered", attempt+1, "")
			return
		}
		status := "pending"
		if attempt == len(backoff)-1 {
			status = "failed"
		}
		d.updateDeliveryRecord(deliveryID, status, attempt+1, lastErr.Error())
		log.Printf("webhook: event %s instance %s koshish %d fail: %v",
			event, instanceID, attempt+1, lastErr)
	}
	log.Printf("webhook: event %s instance %s 3 koshish ke baad bhi nahi gaya: %v",
		event, instanceID, lastErr)
}

// startDeliveryRecord delivery ka record banata hai — event_id
// samet, wahi jo body/header me customer ko jaata hai, taaki
// panel ka record us event se milaya ja sake. Na bane to khali
// ID lautata hai aur bhejna jaari rehta hai.
func (d *Dispatcher) startDeliveryRecord(instanceID, event, eventID, rawURL string, body []byte) string {
	if d.db == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := ""
	if inst, err := d.db.GetInstance(ctx, instanceID); err == nil && inst != nil {
		name = inst.Name
	}
	id, err := d.db.CreateWebhookDeliveryWithPayload(ctx, instanceID, name,
		event, safeURLForLog(rawURL), eventID, payloadForStore(body))
	if err != nil {
		log.Printf("webhook: delivery record nahi bana (instance %s): %v", instanceID, err)
		return ""
	}
	return id
}

// updateDeliveryRecord koshish ka nateeja record me darj karta hai.
func (d *Dispatcher) updateDeliveryRecord(id, status string, attempts int, lastError string) {
	if d.db == nil || id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.db.UpdateWebhookDelivery(ctx, id, status, attempts, lastError); err != nil {
		log.Printf("webhook: delivery record taaza nahi hua (%s): %v", id, err)
	}
}

// post ek koshish hai. 2xx jawab hi safalta hai. Bhejne se pehle
// public-host jaanch hoti hai; redirect follow nahi hota (3xx fail).
// Error me URL ka query hissa kabhi nahi aata.
func (d *Dispatcher) post(wh *store.Webhook, event, eventID string, body []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lookup := d.lookup
	if lookup == nil {
		lookup = defaultLookup
	}
	u, err := checkPublicHost(ctx, wh.URL, lookup)
	if err != nil {
		return fmt.Errorf("%s: %w", safeURLForLog(wh.URL), err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("URL galat hai (%s)", safeURLForLog(wh.URL))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-WapiX-Event", event)
	if eventID != "" {
		// Body wala hi event_id header me bhi — customer bina body
		// padhe duplicate pehchan sakta hai.
		req.Header.Set("X-WapiX-Event-ID", eventID)
	}
	if wh.Secret != "" {
		req.Header.Set("X-WapiX-Signature", sign(wh.Secret, body))
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return sanitizeErr(err, wh.URL)
	}
	defer resp.Body.Close()
	// Body padhkar band karo taaki connection dobara kaam aa sake.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("jawab %s (%s)", resp.Status, safeURLForLog(wh.URL))
	}
	return nil
}

// sign body ka HMAC-SHA256 hex me deta hai.
func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
