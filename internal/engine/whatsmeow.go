package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	// PostgreSQL driver ("pgx" naam se register hota hai; whatsmeow ka
	// sqlstore/dbutil use postgres dialect hi maanta hai).
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// WhatsmeowEngine Engine anubandh ki asal implementation hai — hamare
// whatsmeow fork par (third_party/whatsmeow, teen session-suraksha patch
// ke saath).
//
// Ek instance = ek *whatsmeow.Client, ye map + mutex se pakka hai: wahi
// companion pehchan do jagah judegi to takraav tay hai
// (docs/architecture.md, Section 3.2).
type WhatsmeowEngine struct {
	container *sqlstore.Container
	devices   DeviceMap

	mu      sync.Mutex
	clients map[string]*whatsmeow.Client
	// cancels har instance ke connection ctx ka cancel hai —
	// safal connect par ctx zinda rehta hai (neeche connectWhatsApp
	// dekho), client hatne par yahin se band hota hai.
	cancels map[string]context.CancelFunc
	closed  bool

	events chan Event
	done   chan struct{}
}

var _ Engine = (*WhatsmeowEngine)(nil)

// NewWhatsmeow PostgreSQL session store kholta hai aur engine banaata hai.
// databaseURL pgx DSN hai (postgres://...). devices slot<->AD JID ka
// sambandh rakhta hai (store parat degi).
func NewWhatsmeow(databaseURL string, devices DeviceMap) (*WhatsmeowEngine, error) {
	if devices == nil {
		return nil, errors.New("engine: DeviceMap nil hai")
	}
	ctx := context.Background()
	container, err := sqlstore.New(ctx, "pgx", databaseURL,
		waLog.Stdout("WapiX-SessionDB", "WARN", false))
	if err != nil {
		return nil, fmt.Errorf("engine: session store kholna fail: %w", err)
	}
	// sqlstore.New andar hi Upgrade chala deta hai; dobara bulana
	// surakshit hai (version pehle se taaza ho to kuch nahi hota) aur
	// schema ki pushti pakki kar deta hai.
	if err := container.Upgrade(ctx); err != nil {
		_ = container.Close()
		return nil, fmt.Errorf("engine: session store upgrade fail: %w", err)
	}
	engine := &WhatsmeowEngine{
		container: container,
		devices:   devices,
		clients:   make(map[string]*whatsmeow.Client),
		cancels:   make(map[string]context.CancelFunc),
		events:    make(chan Event, 512),
		done:      make(chan struct{}),
	}
	go engine.refreshWAVersionLoop()
	return engine, nil
}

// refreshWAVersionLoop WhatsApp web ka taaza version boot par aur
// phir har 6 ghante me lekar laga deta hai. Fork me bandha version
// purana pad jaaye to server naye link ko chup-chaap kaat sakta hai;
// taaza version us kinare ko hatata hai. Fail ho to purana version
// chalta rehta hai, sirf log me karan darj hota hai.
func (e *WhatsmeowEngine) refreshWAVersionLoop() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		latest, err := whatsmeow.GetLatestVersion(ctx, nil)
		cancel()
		if err != nil {
			log.Printf("engine: WhatsApp version taaza karna fail (purana %s chalega): %v",
				store.GetWAVersion(), err)
		} else if latest != nil && store.GetWAVersion().LessThan(*latest) {
			log.Printf("engine: WhatsApp version %s se %s kiya", store.GetWAVersion(), *latest)
			store.SetWAVersion(*latest)
		}
		select {
		case <-time.After(6 * time.Hour):
		case <-e.done:
			return
		}
	}
}

// whatsmeowLogLevel WAPIX_WHATSAPP_LOG_LEVEL se whatsmeow ke log ka
// star tay karta hai (DEBUG/INFO/WARN/ERROR), default INFO. Pehle
// logger nil tha, isliye connection katne ki asal wajah log me kahin
// dikhti hi nahi thi. DEBUG par WhatsApp ke andar ke node
// bhi chhap sakte hain — sirf jaanch ke samay lagayein.
func whatsmeowLogLevel() string {
	switch strings.ToUpper(strings.TrimSpace(os.Getenv("WAPIX_WHATSAPP_LOG_LEVEL"))) {
	case "DEBUG", "INFO", "WARN", "ERROR":
		return strings.ToUpper(strings.TrimSpace(os.Getenv("WAPIX_WHATSAPP_LOG_LEVEL")))
	default:
		return "INFO"
	}
}

// clientLogger ek instance ke client ka logger hai — naam me instance
// ki chhoti pehchan hai taaki kataav ki wajah sahi instance ke saath
// log me dikhe.
func clientLogger(instanceID string) waLog.Logger {
	short := instanceID
	if len(short) > 8 {
		short = short[:8]
	}
	return waLog.Stdout("WapiX/"+short, whatsmeowLogLevel(), false)
}

// Events engine ke sanket ka channel lautaata hai. Session Manager ise
// lagataar padhta rahe — channel bhar jaye to emit rukega (event khoyega
// nahi, lekin ack me deri hogi).
func (e *WhatsmeowEngine) Events() <-chan Event {
	return e.events
}

func (e *WhatsmeowEngine) emit(ev Event) {
	select {
	case e.events <- ev:
	case <-e.done:
	}
}

// newClient ek instance ke liye client banaata hai, suraksha flag ON
// karke, aur event handler jodkar. Caller ke paas e.mu hona chahiye;
// client map me yahi rakha jaata hai (ek instance, ek client).
func (e *WhatsmeowEngine) newClient(instanceID string, device *store.Device) *whatsmeow.Client {
	client := whatsmeow.NewClient(device, clientLogger(instanceID))
	// Disconnect ke samay message na khoye (9 Dec ka sabak).
	client.SynchronousAck = true
	client.EnableDecryptedEventBuffer = true
	// Kharab app-state patch par poora session na kate (fork patch).
	client.SkipBrokenAppStatePatches = true
	client.AddEventHandler(func(evt any) {
		e.handleEvent(instanceID, client, evt)
	})
	e.clients[instanceID] = client
	return client
}

func (e *WhatsmeowEngine) getClient(instanceID string) *whatsmeow.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.clients[instanceID]
}

// dropClient instance ke client ko Disconnect karke map se hata deta
// hai (session store bacha rehta hai). onlyIf diya ho to sirf tabhi
// hatata hai jab map me wahi client ho — daud me naya client ban gaya
// ho to use haath nahi lagta. Hataya gaya client (ya nil) lautata hai.
func (e *WhatsmeowEngine) dropClient(instanceID string, onlyIf *whatsmeow.Client) *whatsmeow.Client {
	e.mu.Lock()
	client, ok := e.clients[instanceID]
	var cancel context.CancelFunc
	if ok && (onlyIf == nil || client == onlyIf) {
		delete(e.clients, instanceID)
		cancel = e.cancels[instanceID]
		delete(e.cancels, instanceID)
	} else {
		client = nil
	}
	e.mu.Unlock()
	if client != nil {
		client.Disconnect()
	}
	if cancel != nil {
		cancel()
	}
	return client
}

// DropClient engine anubandh ka hissa hai: checkpoint import ke baad
// purana client hatana, taaki agli Connect nayi pehchan load kare
// . Client na ho to bhi safalta hai.
func (e *WhatsmeowEngine) DropClient(_ context.Context, instanceID string) error {
	e.dropClient(instanceID, nil)
	return nil
}

// clientIdentity client ki bandhi pehchan (AD JID) deta hai; link na
// hua ho to khali string.
func clientIdentity(client *whatsmeow.Client) string {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return ""
	}
	return client.Store.ID.String()
}

// StartLink naya link shuru karta hai: phone khali ho to QR code,
// phone diya ho to pairing code. Pehla QR/code 30 second ke andar
// lautaaya jaata hai; QR refresh background me chalta rehta hai aur
// link safal hone par pair_success + connected event aata hai.
//
// Pehle se bandhi pehchan (AD JID) ho to naya link MANA hai — naya
// device bana dene se purana session anath (orphan) ho jata hai aur
// slot ka milan bigad jata hai. Pehle logout, phir link.
// Har fail raaste par aadha bana client Disconnect karke map se
// hat-ta hai, aur QR/code ka samay khatm ho jaye to
// background se "link_failed" event jaata hai taaki upar ki parat
// sthiti purani jagah wapas le jaye.
func (e *WhatsmeowEngine) StartLink(ctx context.Context, instanceID, phone string) (LinkResult, error) {
	// Slot se pehchan bandhi hai to dobara link mana — session parat
	// bhi yahi jaanch karti hai, ye doosri deewaar hai.
	adJID, err := e.devices.GetADJID(ctx, instanceID)
	if err != nil {
		return LinkResult{}, fmt.Errorf("engine: AD JID padhna fail: %w", err)
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return LinkResult{}, errors.New("engine: band hai")
	}
	if old, ok := e.clients[instanceID]; ok {
		if old.IsLoggedIn() || clientIdentity(old) != "" {
			e.mu.Unlock()
			return LinkResult{}, fmt.Errorf(
				"engine: instance %s pehle se link hai — dobara link se pehle logout karein", instanceID)
		}
		// Aadha-adhura purana link prayas hatao — naya device, naya QR.
		delete(e.clients, instanceID)
		old.Disconnect()
	} else if adJID != "" {
		// Client yaad me nahi, par slot se pehchan bandhi hai: valid
		// session DB me pada ho sakta hai, use anath mat karo.
		// (Logged-out ke baad session parat ye raasta kholti hai —
		// wahan pehchan bandhi rehti hai par session mar chuka hota
		// hai; isliye ye jaanch sirf tab mana karti hai jab device
		// store me asal session maujood ho.)
		e.mu.Unlock()
		if e.sessionExists(ctx, adJID) {
			return LinkResult{}, fmt.Errorf(
				"engine: instance %s pehle se link hai — dobara link se pehle logout karein", instanceID)
		}
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return LinkResult{}, errors.New("engine: band hai")
		}
		if _, ok := e.clients[instanceID]; ok {
			e.mu.Unlock()
			return LinkResult{}, fmt.Errorf(
				"engine: instance %s par link pehle se chal raha hai", instanceID)
		}
	}
	client := e.newClient(instanceID, e.container.NewDevice())
	e.mu.Unlock()

	// fail har nakami par aadha bana client saaf karke error deta hai.
	fail := func(err error) (LinkResult, error) {
		e.dropClient(instanceID, client)
		return LinkResult{}, err
	}

	// QR channel Connect se PEHLE lena zaroori hai. Channel ki umar
	// caller ke ctx se nahi baandhte — QR refresh background me chalega
	// jab tak link ho ya code khatm ho jayein (~160s).
	qrChan, err := client.GetQRChannel(context.Background())
	if err != nil {
		return fail(fmt.Errorf("engine: QR channel fail: %w", err))
	}
	if err := e.connectWhatsApp(ctx, instanceID, client); err != nil {
		log.Printf("engine: link connect fail (instance %s): %v", instanceID, err)
		return fail(fmt.Errorf("engine: link ke liye connect fail: %w", err))
	}

	// Pehla code aane tak ruko (pairing code ke liye bhi yahi sabse
	// pakka sanket hai ki connection poori tarah ban gaya hai).
	var firstQR string
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
waitFirst:
	for {
		select {
		case item, ok := <-qrChan:
			if !ok {
				return fail(errors.New("engine: QR channel band ho gaya, code nahi mila"))
			}
			switch item.Event {
			case whatsmeow.QRChannelEventCode:
				firstQR = item.Code
				break waitFirst
			case whatsmeow.QRChannelEventError:
				return fail(fmt.Errorf("engine: link fail: %w", item.Error))
			default:
				return fail(fmt.Errorf("engine: link fail: %s", item.Event))
			}
		case <-timeout.C:
			return fail(errors.New("engine: 30 second me QR code nahi aaya"))
		case <-ctx.Done():
			return fail(ctx.Err())
		}
	}

	// Baaki QR refresh background me padho. Aakhri item safalta na ho
	// (samay khatm / error) to client hatao aur link_failed bhejo —
	// sthiti link-pending me latki na rahe.
	go e.watchLink(instanceID, client, qrChan)

	phone = digitsOnly(phone)
	if phone == "" {
		return LinkResult{QR: firstQR}, nil
	}
	// Display naam "Browser (OS)" roop me hi chalega — server jaanchta
	// hai, galat roop par 400 aata hai (fork ke PairPhone dastavej).
	code, err := client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Windows)")
	if err != nil {
		// Ek aur koshish: WhatsApp kabhi pal-bhar ke liye code-link
		// mana kar deta hai (IQ timeout / 429 jaisa), dusri koshish
		// aksar chal jaati hai. Asal manaahi par wahi error lautega.
		log.Printf("engine: pairing code pehli koshish fail (instance %s): %v — dobara koshish", instanceID, err)
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return fail(fmt.Errorf("engine: pairing code fail: %w", err))
		}
		code, err = client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Windows)")
	}
	if err != nil {
		return fail(fmt.Errorf("engine: pairing code fail: %w", err))
	}
	return LinkResult{PairingCode: code}, nil
}

// sessionExists batata hai ki diye AD JID ka session device store me
// asal me maujood hai ya nahi. Jaanch fail ho to true maano — shak me
// purana session anath karne se rukna behtar hai.
func (e *WhatsmeowEngine) sessionExists(ctx context.Context, adJID string) bool {
	jid, err := types.ParseJID(adJID)
	if err != nil {
		return true
	}
	device, err := e.container.GetDevice(ctx, jid)
	if err != nil {
		log.Printf("engine: session jaanch fail (AD JID %s): %v", adJID, err)
		return true
	}
	return device != nil
}

// watchLink QR channel ke aakhri item tak dekhta hai. Safalta par kuch
// nahi (pair_success/connected event apna kaam karenge); samay khatm
// ya error par client hata kar link_failed event bhejta hai. Client
// pehle hi map se hat chuka ho (logout/drop) to chup rehta hai.
func (e *WhatsmeowEngine) watchLink(instanceID string, client *whatsmeow.Client, qrChan <-chan whatsmeow.QRChannelItem) {
	for item := range qrChan {
		switch item.Event {
		case whatsmeow.QRChannelEventCode:
			continue // QR refresh — kuch nahi karna
		case "success":
			return
		default:
			detail := "link ka samay khatm ho gaya, dobara link karein"
			if item.Event == whatsmeow.QRChannelEventError && item.Error != nil {
				detail = fmt.Sprintf("link fail ho gaya: %v", item.Error)
			} else if item.Event != "timeout" {
				detail = fmt.Sprintf("link fail ho gaya (%s), dobara link karein", item.Event)
			}
			if e.dropClient(instanceID, client) != nil {
				e.emit(Event{InstanceID: instanceID, Kind: "link_failed", Detail: detail})
			}
			return
		}
	}
}

// Connect pehle se link session ko connect karta hai. Slot ka AD JID
// DeviceMap se milega; na mile to error (link pehle karna hoga).
//
// Yaad me pada purana client tabhi chalega jab uski pehchan slot ke
// AD JID se mel khaye — checkpoint import ke baad pehchan badal chuki
// hoti hai, purana client reconnect karna galat number jod dega, isliye
// mel na khaye to purana hata kar nayi pehchan load hoti hai.
// Client connected ho par logged-in na ho to wo taiyaar nahi hai:
// Disconnect karke asal Connect hota hai.
func (e *WhatsmeowEngine) Connect(ctx context.Context, instanceID string) error {
	adJID, err := e.devices.GetADJID(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("engine: AD JID padhna fail: %w", err)
	}

	if client := e.getClient(instanceID); client != nil {
		identity := clientIdentity(client)
		switch {
		case adJID != "" && identity != adJID:
			// Pehchan badal gayi (checkpoint import) ya ye aadha
			// link prayas hai jabki asal session DB me hai — purana
			// hatao, neeche nayi pehchan load hogi.
			log.Printf("engine: instance %s ka purana client hataya (pehchan %q, slot par %q)",
				instanceID, identity, adJID)
			e.dropClient(instanceID, client)
		case adJID == "" && identity == "":
			// Link chal raha hai, pehchan abhi bandhi nahi — Connect
			// ka kaam nahi hai, link pura hone do.
			return fmt.Errorf("engine: instance %s ka link abhi pura nahi hua hai", instanceID)
		default:
			return e.connectClient(ctx, instanceID, client)
		}
	}

	if adJID == "" {
		return fmt.Errorf("engine: instance %s link nahi hai (AD JID nahi mila)", instanceID)
	}
	jid, err := types.ParseJID(adJID)
	if err != nil {
		return fmt.Errorf("engine: AD JID %q galat hai: %w", adJID, err)
	}
	device, err := e.container.GetDevice(ctx, jid)
	if err != nil {
		return fmt.Errorf("engine: device store padhna fail: %w", err)
	}
	if device == nil {
		return fmt.Errorf("engine: instance %s ka session store me nahi mila (AD JID %s)", instanceID, adJID)
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return errors.New("engine: band hai")
	}
	// Daud me doosra goroutine client bana gaya ho to wahi chalao —
	// ek instance, ek client. Par pehchan mel na khaye to badal do.
	client, ok := e.clients[instanceID]
	if ok && clientIdentity(client) != adJID {
		delete(e.clients, instanceID)
		client.Disconnect()
		ok = false
	}
	if !ok {
		client = e.newClient(instanceID, device)
	}
	e.mu.Unlock()

	return e.connectClient(ctx, instanceID, client)
}

// connectClient client ko asal me connect karta hai: connected +
// logged-in dono hon tabhi "ho gaya" hai; connected par logged-in na
// ho to pehle Disconnect, phir Connect.
func (e *WhatsmeowEngine) connectClient(ctx context.Context, instanceID string, client *whatsmeow.Client) error {
	if client.IsConnected() && client.IsLoggedIn() {
		return nil
	}
	if client.IsConnected() {
		client.Disconnect()
	}
	return e.connectWhatsApp(ctx, instanceID, client)
}

// connectWhatsApp client ko WhatsApp se jodta hai, judne ki koshish
// par 30 second ki seema ke saath.
//
// 🔴 ConnectContext ko diya gaya ctx connection ki POORI umar ka ctx
// hai: whatsmeow ka socket (read pump) aur node handler usi par
// chalte hain. Isliye use timeout/request ctx dena galti hai —
// ctx cancel ya expire hote hi socket band ho jaata hai, QR aane se
// pehle hi "Disconnected" aa jaata hai (live bug: har
// link "Could not connect to WhatsApp" par ruk raha tha, jabki
// handshake asal me ho raha tha). Isliye connection ko apna
// lambi-umar wala ctx milta hai; 30s ki seema sirf judne ki
// koshish par hai — seema paar ho ya caller ruk jaaye tabhi cancel
// hota hai. Safal judne par cancel jaan-bujhkar NAHI bulaya jaata:
// socket usi ctx par zinda rehta hai aur Disconnect use band karta
// hai (FrameSocket.Close apna cancel bulata hai).
func (e *WhatsmeowEngine) connectWhatsApp(ctx context.Context, instanceID string, client *whatsmeow.Client) error {
	return connectWithTimeout(ctx, client.ConnectContext, func(cancel context.CancelFunc) {
		e.mu.Lock()
		old := e.cancels[instanceID]
		e.cancels[instanceID] = cancel
		e.mu.Unlock()
		if old != nil {
			old()
		}
	})
}

// connectWithTimeout connectWhatsApp ka jaanchne layak hissa hai.
// Safal connect par cancel retain ko saunpa jaata hai — wahi use
// client hatne par bulayega.
func connectWithTimeout(ctx context.Context, connect func(context.Context) error, retain func(context.CancelFunc)) error {
	connCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- connect(connCtx) }()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			cancel()
			log.Printf("engine: WhatsApp connect fail: %v", err)
		} else if retain != nil {
			retain(cancel)
		} else {
			// Retain karne wala koi nahi — ctx ko zinda rakhna hai,
			// isliye cancel yahan bhi nahi bulaya jaata.
			_ = cancel
		}
		return err
	case <-timer.C:
		cancel()
		<-done
		err := errors.New("30 second me WhatsApp se connect nahi hua")
		log.Printf("engine: WhatsApp connect fail: %v", err)
		return err
	case <-ctx.Done():
		cancel()
		<-done
		return ctx.Err()
	}
}

// Disconnect shaant kataav hai — session store ko haath nahi lagta.
func (e *WhatsmeowEngine) Disconnect(ctx context.Context, instanceID string) error {
	if client := e.getClient(instanceID); client != nil {
		client.Disconnect()
	}
	return nil
}

// Logout device ko unlink karta hai (WhatsApp taraf se companion hatata
// hai aur local device store saaf karta hai). Slot record bacha rahega —
// wo upar ki parat ka kaam hai, re-link usi slot me hoga.
// Dhyaan: khud ke logout par logged_out event NAHI aata (fork ka
// vyavhaar) — bulane wale ko pehle se pata hai.
//
// Kabhi link na hua ho to logout idempotent safalta hai.
// Logout fail ho to client Disconnect karke map se hat-ta hai taaki
// health use chup-chaap zinda na kar de; device store bacha rehta hai
// taaki logout dobara koshish ho sake.
func (e *WhatsmeowEngine) Logout(ctx context.Context, instanceID string) error {
	client := e.getClient(instanceID)
	if client == nil {
		adJID, err := e.devices.GetADJID(ctx, instanceID)
		if err != nil {
			return fmt.Errorf("engine: AD JID padhna fail: %w", err)
		}
		if adJID == "" {
			return nil // kabhi link hi nahi hua — ho gaya samjho
		}
		// Client nahi hai to pehle session load karke unlink karo.
		if err := e.Connect(ctx, instanceID); err != nil {
			return err
		}
		client = e.getClient(instanceID)
		if client == nil {
			return fmt.Errorf("engine: instance %s ka client nahi mila", instanceID)
		}
	}
	if clientIdentity(client) == "" {
		// Aadha link prayas hai, unlink karne ko kuch nahi — hata do.
		e.dropClient(instanceID, client)
		return nil
	}
	if err := client.Logout(ctx); err != nil {
		e.dropClient(instanceID, client)
		return fmt.Errorf("engine: logout fail: %w", err)
	}
	e.dropClient(instanceID, client)
	return nil
}

// DeleteSession device store saaf karta hai — sirf customer ke spasht
// band karne par. Slot record mitana upar ki parat ka kaam hai.
func (e *WhatsmeowEngine) DeleteSession(ctx context.Context, instanceID string) error {
	e.mu.Lock()
	client, ok := e.clients[instanceID]
	var cancel context.CancelFunc
	if ok {
		delete(e.clients, instanceID)
		cancel = e.cancels[instanceID]
		delete(e.cancels, instanceID)
	}
	e.mu.Unlock()

	var device *store.Device
	if ok {
		client.Disconnect()
		if cancel != nil {
			cancel()
		}
		device = client.Store
	} else {
		adJID, err := e.devices.GetADJID(ctx, instanceID)
		if err != nil {
			return fmt.Errorf("engine: AD JID padhna fail: %w", err)
		}
		if adJID == "" {
			return nil // kuch saaf karne ko hai hi nahi
		}
		jid, err := types.ParseJID(adJID)
		if err != nil {
			return fmt.Errorf("engine: AD JID %q galat hai: %w", adJID, err)
		}
		device, err = e.container.GetDevice(ctx, jid)
		if err != nil {
			return fmt.Errorf("engine: device store padhna fail: %w", err)
		}
		if device == nil {
			return nil
		}
	}
	if device == nil || device.ID == nil {
		return nil // kabhi link hi nahi hua, store me kuch nahi hai
	}
	if err := e.container.DeleteDevice(ctx, device); err != nil {
		return fmt.Errorf("engine: device store saaf karna fail: %w", err)
	}
	return nil
}

// SendText text message bhejta hai. to me sirf ank rakho (desh-code
// samet); baaki akshar hata diye jaate hain.
func (e *WhatsmeowEngine) SendText(ctx context.Context, instanceID, to, text string) (string, error) {
	client := e.getClient(instanceID)
	if client == nil {
		return "", fmt.Errorf("engine: instance %s ka client nahi hai", instanceID)
	}
	if !client.IsConnected() || !client.IsLoggedIn() {
		return "", fmt.Errorf("engine: instance %s taiyaar nahi hai (connected/logged-in nahi)", instanceID)
	}
	digits := digitsOnly(to)
	if digits == "" {
		return "", errors.New("engine: paane wale ka number khali hai")
	}
	jid, err := types.ParseJID(digits + "@s.whatsapp.net")
	if err != nil {
		return "", fmt.Errorf("engine: number %q galat hai: %w", to, err)
	}
	resp, err := client.SendMessage(ctx, jid, &waE2E.Message{Conversation: &text})
	if err != nil {
		return "", fmt.Errorf("engine: message bhejna fail: %w", err)
	}
	return string(resp.ID), nil
}

// SendTyping chat me typing (composing) presence bhejta hai —
// batch bhejne me message se pehle "typing..." dikhane ke liye.
// composing=false par paused presence jaati hai (typing hatao).
func (e *WhatsmeowEngine) SendTyping(ctx context.Context, instanceID, to string, composing bool) error {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return err
	}
	jid, err := recipientJID(to)
	if err != nil {
		return err
	}
	state := types.ChatPresencePaused
	if composing {
		state = types.ChatPresenceComposing
	}
	if err := client.SendChatPresence(ctx, jid.ToNonAD(), state, types.ChatPresenceMediaText); err != nil {
		return fmt.Errorf("engine: typing presence fail: %w", err)
	}
	return nil
}

var _ TypingEngine = (*WhatsmeowEngine)(nil)

// RevokeMessage bheja hua message sabke liye delete karta hai
// (batch auto-delete isi se hota hai). Instance taiyaar na ho ya
// WhatsApp ki delete samay-seema nikal gayi ho to error milega.
func (e *WhatsmeowEngine) RevokeMessage(ctx context.Context, instanceID, to, waMessageID string) error {
	client, err := e.readyClient(instanceID)
	if err != nil {
		return err
	}
	if waMessageID == "" {
		return errors.New("engine: delete karne ke liye message ID khali hai")
	}
	jid, err := recipientJID(to)
	if err != nil {
		return err
	}
	if _, err := client.RevokeMessage(ctx, jid.ToNonAD(), types.MessageID(waMessageID)); err != nil {
		return fmt.Errorf("engine: message delete nahi hua: %w", err)
	}
	return nil
}

var _ RevokeEngine = (*WhatsmeowEngine)(nil)

// IsReady batata hai ki instance asal me connected aur logged-in hai.
func (e *WhatsmeowEngine) IsReady(instanceID string) bool {
	client := e.getClient(instanceID)
	return client != nil && client.IsConnected() && client.IsLoggedIn()
}

// Probe active jaanch hai: client hai, connected hai, logged-in hai —
// aur apne hi JID par GetUserInfo ka asal roundtrip server se jawab
// laata hai ya nahi. Zombie session (socket aadha mara hua, IsConnected
// phir bhi true) yahin pakad me aata hai. Timeout caller ctx se dega.
func (e *WhatsmeowEngine) Probe(ctx context.Context, instanceID string) error {
	client := e.getClient(instanceID)
	if client == nil {
		return fmt.Errorf("engine: instance %s ka client nahi hai", instanceID)
	}
	if !client.IsConnected() {
		return fmt.Errorf("engine: instance %s connected nahi hai", instanceID)
	}
	if !client.IsLoggedIn() {
		return fmt.Errorf("engine: instance %s logged-in nahi hai", instanceID)
	}
	if client.Store == nil || client.Store.ID == nil {
		return fmt.Errorf("engine: instance %s ki pehchan (JID) nahi mili", instanceID)
	}
	own := client.Store.ID.ToNonAD()
	if _, err := client.GetUserInfo(ctx, []types.JID{own}); err != nil {
		return fmt.Errorf("engine: instance %s jawab nahi de raha: %w", instanceID, err)
	}
	return nil
}

// Close saare client disconnect karke session store band karta hai.
// Events channel band NAHI hota (der se aane wala handler panic na kare);
// emit done dekhkar ruk jaata hai.
func (e *WhatsmeowEngine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	clients := e.clients
	e.clients = make(map[string]*whatsmeow.Client)
	cancels := e.cancels
	e.cancels = make(map[string]context.CancelFunc)
	e.mu.Unlock()

	close(e.done)
	for _, client := range clients {
		client.Disconnect()
	}
	for _, cancel := range cancels {
		cancel()
	}
	return e.container.Close()
}

// handleEvent whatsmeow ke event ko engine Event me badalkar upar bhejta
// hai. Karan code aur expire time hamesha saath jayega — customer ko
// andhere me nahi rakhenge (Section 3.7).
func (e *WhatsmeowEngine) handleEvent(instanceID string, client *whatsmeow.Client, evt any) {
	switch v := evt.(type) {
	case *events.Connected:
		ev := Event{InstanceID: instanceID, Kind: "connected"}
		if client.Store != nil && client.Store.ID != nil {
			ev.ADJID = client.Store.ID.String()
			ev.Phone = client.Store.ID.User
		}
		e.emit(ev)
	case *events.Disconnected:
		e.emit(Event{InstanceID: instanceID, Kind: "disconnected", Detail: "connection kata"})
	case *events.LoggedOut:
		code := int(v.Reason)
		detail := v.Reason.String()
		if code == 0 {
			// Stream error se aaya logout — 401 device_removed.
			code = 401
			detail = "device hataya gaya (401)"
		}
		// Session mar chuka hai — client yaad me rakhne se purani
		// pehchan dobara judne ki koshish karegi. Hata do; re-link
		// naya client banayega.
		client.EnableAutoReconnect = false
		e.dropClient(instanceID, client)
		e.emit(Event{InstanceID: instanceID, Kind: "logged_out", ReasonCode: code, Detail: detail})
	case *events.TemporaryBan:
		ev := Event{
			InstanceID: instanceID,
			Kind:       "restricted",
			ReasonCode: 402,
			Detail:     v.String(),
		}
		if v.Expire > 0 {
			expires := time.Now().Add(v.Expire)
			ev.ExpiresAt = &expires
		} else {
			ev.Detail += " — khulne ka samay WhatsApp ne nahi diya, dheere-dheere dobara koshish hogi"
		}
		e.emit(ev)
	case *events.PairSuccess:
		adJID := v.ID.String()
		ev := Event{
			InstanceID: instanceID,
			Kind:       "pair_success",
			Phone:      v.ID.User,
			ADJID:      adJID,
		}
		// Slot ko nayi pehchan se baandho — re-link par bhi slot wahi.
		// DB pal bhar ke liye atka ho to kuch koshish aur karo; phir
		// bhi na bandhe to wajah Detail me upar jayegi taaki sthiti
		// aur webhook me saaf dikhe — chup-chaap nahi.
		if err := e.bindADJID(instanceID, adJID); err != nil {
			log.Printf("engine: AD JID slot me likhna fail (instance %s): %v", instanceID, err)
			ev.Detail = fmt.Sprintf("link ho gaya par pehchan slot me nahi bandhi: %v", err)
		}
		e.emit(ev)
	case *events.Message:
		if v.Info.IsFromMe {
			return // apne bheje hue chhodo
		}
		// Poll vote: decrypt karke chune option ke hash upar
		// bhejo — option ke naam batch settings se milenge.
		// Decrypt fail ho to vote darj nahi hoga, log me karan
		// rahega (chup-chaap gayab nahi).
		if v.Message.GetPollUpdateMessage() != nil {
			creationID := v.Message.GetPollUpdateMessage().
				GetPollCreationMessageKey().GetID()
			dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			vote, err := client.DecryptPollVote(dctx, v)
			cancel()
			if err != nil {
				log.Printf("engine: poll vote decrypt nahi hua (instance %s): %v", instanceID, err)
				return
			}
			e.emit(Event{
				InstanceID:     instanceID,
				Kind:           "message_received",
				From:           v.Info.Sender.ToNonAD().String(),
				WAMessageID:    string(v.Info.ID),
				MessageType:    "poll_vote",
				ChatJID:        v.Info.Chat.ToNonAD().String(),
				IsGroup:        v.Info.IsGroup,
				Timestamp:      v.Info.Timestamp,
				PushName:       v.Info.PushName,
				PollCreationID: creationID,
				PollVoteHashes: pollVoteHashes(vote.GetSelectedOptions()),
			})
			return
		}
		msgType, text, caption := describeMessage(v.Message)
		fileName, mimeType, mediaSize, downloadable := describeMedia(v.Message)
		ev := Event{
			InstanceID:  instanceID,
			Kind:        "message_received",
			From:        v.Info.Sender.ToNonAD().String(),
			Text:        text,
			WAMessageID: string(v.Info.ID),
			MessageType: msgType,
			Caption:     caption,
			ChatJID:     v.Info.Chat.ToNonAD().String(),
			IsGroup:     v.Info.IsGroup,
			Timestamp:   v.Info.Timestamp,
			PushName:    v.Info.PushName,
			FileName:    fileName,
			MimeType:    mimeType,
			MediaSize:   mediaSize,
		}
		if downloadable != nil {
			ev.MediaRef = &MediaRef{downloadable: downloadable}
		}
		e.emit(ev)
	case *events.StreamReplaced:
		// Wahi session kisi aur jagah se jud gaya hai. Yahan se
		// auto-reconnect karna do client ki ladai shuru kar dega —
		// band karo, client hatao, aur customer ko saaf karan do
		//. Dobara jodna customer ke spasht action se hoga.
		client.EnableAutoReconnect = false
		e.dropClient(instanceID, client)
		e.emit(Event{
			InstanceID: instanceID,
			Kind:       "stream_replaced",
			Detail: "stream-replaced: ye session kisi aur jagah se jud gaya hai, " +
				"isliye yahan connection band ho gaya — auto-reconnect nahi hoga, " +
				"dobara connect/link aapko khud karna hoga",
		})
	case *events.ConnectFailure:
		// 403 (lock/checkpoint) restriction hai, logout nahi — fork
		// session bachakar rakhta hai, hum karan saaf dikhate hain.
		kind := "disconnected"
		detail := v.Reason.String()
		if v.Reason == events.ConnectFailureMainDeviceGone {
			kind = "restricted"
			detail += " — khulne ka samay pata nahi, dheere-dheere dobara koshish hogi"
		}
		e.emit(Event{
			InstanceID: instanceID,
			Kind:       kind,
			ReasonCode: int(v.Reason),
			Detail:     detail,
		})
	case *events.ClientOutdated:
		e.emit(Event{
			InstanceID: instanceID,
			Kind:       "disconnected",
			ReasonCode: 405,
			Detail:     "client outdated: whatsmeow update chahiye",
		})
	}
}

// bindADJID slot ko pehchan se baandhta hai, pal bhar ki DB gadbad par
// teen koshish tak. Har koshish ka apna chhota timeout hai taaki event
// handler atka na rahe.
func (e *WhatsmeowEngine) bindADJID(instanceID, adJID string) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = e.devices.SetADJID(ctx, instanceID, adJID)
		cancel()
		if err == nil {
			return nil
		}
	}
	return err
}

// describeMessage aaye hue message ka prakar, text aur caption
// nikaalta hai — customer ke webhook ko sirf text nahi,
// poori pehchan milegi.
func describeMessage(msg *waE2E.Message) (msgType, text, caption string) {
	if msg == nil {
		return "unknown", "", ""
	}
	switch {
	case msg.GetConversation() != "":
		return "text", msg.GetConversation(), ""
	case msg.GetExtendedTextMessage() != nil:
		return "text", msg.GetExtendedTextMessage().GetText(), ""
	case msg.GetImageMessage() != nil:
		return "image", "", msg.GetImageMessage().GetCaption()
	case msg.GetVideoMessage() != nil:
		return "video", "", msg.GetVideoMessage().GetCaption()
	case msg.GetDocumentMessage() != nil:
		return "document", "", msg.GetDocumentMessage().GetCaption()
	case msg.GetAudioMessage() != nil:
		return "audio", "", ""
	case msg.GetStickerMessage() != nil:
		return "sticker", "", ""
	case msg.GetLocationMessage() != nil:
		loc := msg.GetLocationMessage()
		// Chat me dikhane layak text: naam/pata/comment jo mile,
		// warna nirdeshank.
		parts := []string{}
		for _, p := range []string{loc.GetName(), loc.GetAddress(), loc.GetComment()} {
			if strings.TrimSpace(p) != "" {
				parts = append(parts, strings.TrimSpace(p))
			}
		}
		if len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("%f, %f",
				loc.GetDegreesLatitude(), loc.GetDegreesLongitude()))
		}
		return "location", strings.Join(parts, " — "), ""
	case msg.GetContactMessage() != nil:
		return "contact", msg.GetContactMessage().GetDisplayName(), ""
	case msg.GetReactionMessage() != nil:
		return "reaction", msg.GetReactionMessage().GetText(), ""
	case msg.GetPollCreationMessage() != nil:
		return "poll", msg.GetPollCreationMessage().GetName(), ""
	case msg.GetButtonsResponseMessage() != nil:
		return "buttons_response", msg.GetButtonsResponseMessage().GetSelectedDisplayText(), ""
	case msg.GetListResponseMessage() != nil:
		return "list_response", msg.GetListResponseMessage().GetTitle(), ""
	default:
		return "unknown", "", ""
	}
}

// digitsOnly string se sirf ank rakhta hai.
func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
