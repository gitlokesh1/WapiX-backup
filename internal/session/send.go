package session

// Kataar se message bhejna aur group/status/check ke seedhe kaam.
//
// Queue worker SendQueued bulata hai; kind ke hisaab se raasta banta hai:
// text -> number, media -> number/group, group -> group JID,
// status -> status broadcast. Media ka data bhejne ke samay laaya jaata
// hai: media_url ho to download (SSRF suraksha ke saath), media_path ho
// to upload file disk se. Upload file sirf safal bhejne par hat-ti hai;
// fail par retry tak bachi rehti hai aur aakhri fail par queue
// CleanupUpload se saaf karti hai — customer ki file server par latki
// bhi na rahe aur retry par gayab bhi na ho.

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// MaxMediaBytes ek media file ki upari seema hai (64 MB).
const MaxMediaBytes = 64 << 20

// SendQueued kataar ka ek message bhejta hai (queue.Sender anubandh).
func (m *Manager) SendQueued(ctx context.Context, msg *store.Message) (string, error) {
	// Instance taiyaar na ho to media download ka kharcha hi mat karo.
	// Upload file yahan NAHI hat-ti — message kataar me wapas jayega
	// aur retry par file chahiye hogi.
	if msg.MediaType != "" && !m.engine.IsReady(msg.InstanceID) {
		return "", fmt.Errorf("engine: instance %s taiyaar nahi hai (connected/logged-in nahi)", msg.InstanceID)
	}
	payload := store.ParsePayload(msg.Payload)
	switch msg.Kind {
	case "", "text":
		// Group JID, mention ya link-preview ho to rich raasta;
		// aam number par seedha text pehle jaisa.
		if strings.HasSuffix(msg.ToPhone, "@g.us") ||
			payload.GroupMentions || payload.LinkPreview {
			return m.sendRichText(ctx, msg, payload)
		}
		return m.engine.SendText(ctx, msg.InstanceID, msg.ToPhone, msg.Text)
	case "poll", "location", "contact":
		rich, err := m.richEngine()
		if err != nil {
			return "", err
		}
		return rich.SendRich(ctx, msg.InstanceID, msg.ToPhone, engine.RichMessage{
			Kind:            msg.Kind,
			PollQuestion:    payload.PollQuestion,
			PollOptions:     payload.PollOptions,
			Lat:             payload.Lat,
			Lng:             payload.Lng,
			LocationName:    payload.LocationName,
			LocationAddress: payload.LocationAddress,
			ContactName:     payload.ContactName,
			ContactPhone:    payload.ContactPhone,
		})
	case "sticker":
		rich, err := m.richEngine()
		if err != nil {
			return "", err
		}
		media, err := m.loadMedia(ctx, msg)
		if err != nil {
			return "", err
		}
		id, err := rich.SendRich(ctx, msg.InstanceID, msg.ToPhone, engine.RichMessage{
			Kind:        "sticker",
			StickerData: media.Data,
			StickerMime: media.MimeType,
		})
		if err == nil {
			m.cleanupUpload(msg)
		}
		return id, err
	case "voice":
		media, err := m.loadMedia(ctx, msg)
		if err != nil {
			return "", err
		}
		// Voice note pakka: mime jo bhi ho, PTT flag lagega;
		// ogg na ho to ogg/opus badlav ki koshish hogi.
		media.VoiceNote = true
		media.Caption = ""
		media.GroupMentions = payload.GroupMentions
		if !strings.HasPrefix(strings.ToLower(media.MimeType), "audio/ogg") {
			if data, err := transcodeToOggOpus(ctx, media.Data); err == nil {
				media.Data = data
				media.MimeType = "audio/ogg; codecs=opus"
			} else {
				log.Printf("session: voice note ogg/opus me nahi badla (message %s, mime %s): %v — asal file PTT ke saath jaayegi", msg.ID, media.MimeType, err)
			}
		}
		if strings.HasPrefix(strings.ToLower(media.MimeType), "audio/ogg") {
			media.Seconds = oggOpusSeconds(media.Data)
		}
		id, err := m.engine.SendMedia(ctx, msg.InstanceID, msg.ToPhone, media)
		if err == nil {
			m.cleanupUpload(msg)
		}
		return id, err
	case "media":
		media, err := m.loadMedia(ctx, msg)
		if err != nil {
			return "", err
		}
		media.GroupMentions = payload.GroupMentions
		// URL wale media ki chat copy yahin banti hai (upload ki
		// copy API parat pehle se bana chuki hoti hai) — bhejna
		// fail bhi ho to chat me media dikhta rahega.
		if msg.MediaURL != "" {
			m.saveOutgoingChatMedia(ctx, msg, media)
		}
		id, err := m.engine.SendMedia(ctx, msg.InstanceID, msg.ToPhone, media)
		if err == nil {
			m.cleanupUpload(msg)
		}
		return id, err
	case "group":
		if msg.MediaType != "" {
			media, err := m.loadMedia(ctx, msg)
			if err != nil {
				return "", err
			}
			media.GroupMentions = payload.GroupMentions
			if msg.MediaURL != "" {
				m.saveOutgoingChatMedia(ctx, msg, media)
			}
			id, err := m.engine.SendMedia(ctx, msg.InstanceID, msg.ToPhone, media)
			if err == nil {
				m.cleanupUpload(msg)
			}
			return id, err
		}
		return m.engine.SendGroupText(ctx, msg.InstanceID, msg.ToPhone, msg.Text)
	case "status":
		if msg.MediaType != "" {
			media, err := m.loadMedia(ctx, msg)
			if err != nil {
				return "", err
			}
			id, err := m.engine.SendStatus(ctx, msg.InstanceID, msg.Text, &media)
			if err == nil {
				m.cleanupUpload(msg)
			}
			return id, err
		}
		return m.engine.SendStatus(ctx, msg.InstanceID, msg.Text, nil)
	default:
		return "", fmt.Errorf("session: message kind %q sahi nahi hai", msg.Kind)
	}
}

// loadMedia message ke media bytes laata hai — URL se download ya upload
// file se. Dono na hon to saaf error.
func (m *Manager) loadMedia(ctx context.Context, msg *store.Message) (engine.MediaInput, error) {
	media := engine.MediaInput{
		Kind:     engine.MediaKind(msg.MediaType),
		MimeType: msg.MimeType,
		FileName: msg.FileName,
		Caption:  msg.Text,
	}
	payload := store.ParsePayload(msg.Payload)
	switch {
	case payload.ImageB64 != "":
		// Naam-wali photo (name_image): bytes payload me hi hain.
		data, err := base64.StdEncoding.DecodeString(payload.ImageB64)
		if err != nil || len(data) == 0 {
			return media, errors.New("session: naam-wali photo ka data sahi nahi hai")
		}
		media.Data = data
		if media.MimeType == "" {
			media.MimeType = "image/png"
		}
	case msg.MediaURL != "":
		data, mime, err := DownloadMedia(ctx, msg.MediaURL)
		if err != nil {
			return media, err
		}
		media.Data = data
		if media.MimeType == "" {
			media.MimeType = mime
		}
		if media.FileName == "" {
			media.FileName = fileNameFromURL(msg.MediaURL)
		}
	case msg.MediaPath != "":
		// Path hamesha mediaDir ke andar hi hona chahiye — bahar ka
		// raasta (../) kabhi nahi chalega.
		full := filepath.Join(m.mediaDir, filepath.Base(msg.MediaPath))
		data, err := os.ReadFile(full)
		if err != nil {
			return media, fmt.Errorf("session: upload file padhna fail: %w", err)
		}
		if len(data) > MaxMediaBytes {
			return media, fmt.Errorf("session: media %d MB se bada hai", MaxMediaBytes>>20)
		}
		media.Data = data
	default:
		return media, errors.New("session: media ka URL ya upload file dono nahi hain")
	}
	if media.MimeType == "" {
		media.MimeType = http.DetectContentType(media.Data)
	}
	// Voice note ho to PTT + zaroorat par ogg/opus badlav
	// (voice.go) — WhatsApp webm/m4a voice note pakke taur par
	// nahi chalata.
	prepareVoiceNote(ctx, msg, &media)
	return media, nil
}

// CleanupUpload message ki upload file hata deta hai. Queue ise
// aakhri (pakke) fail par bulati hai; safal bhejne par SendQueued
// khud saaf kar deta hai. Retry baki ho to file bachi rehti hai.
func (m *Manager) CleanupUpload(msg *store.Message) {
	m.cleanupUpload(msg)
}

// cleanupUpload upload file disk se hata deta hai. Chat wali copy
// (mediaDir/chat/ ke andar, alag file) isse kabhi nahi udti — wo
// chat itihaas ke liye bachi rehti hai.
func (m *Manager) cleanupUpload(msg *store.Message) {
	if msg.MediaPath == "" {
		return
	}
	_ = os.Remove(filepath.Join(m.mediaDir, filepath.Base(msg.MediaPath)))
}

func fileNameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name := filepath.Base(u.Path)
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// DownloadMedia URL se media laata hai, SSRF suraksha ke saath: sirf
// http/https, aur host ka IP private/loopback/link-local ho to mana.
// Redirect bhi har kadam par yahi jaanch se guzarta hai.
//
// DNS rebinding ka poora ilaaj dial par hai: host ek hi baar resolve
// hota hai, saare IP jaanche jaate hain, aur connection sirf unhi
// jaanche hue IP par banta hai (pinned dial). Jaanch aur dial ke beech
// DNS badal jaaye to bhi private pate par connection nahi jayega.
// TLS me ServerName (SNI + certificate jaanch) asal hostname hi rehta
// hai, IP nahi — isliye certificate jaanch kamzor nahi hoti.
func DownloadMedia(ctx context.Context, rawURL string) ([]byte, string, error) {
	return downloadMedia(ctx, rawURL, newMediaClient(nil, nil, nil), defaultLookup)
}

// ipLookup host ke IP deta hai; test me nakli lookup lag sakta hai.
type ipLookup func(ctx context.Context, host string) ([]net.IP, error)

// rawDial asal TCP connection banata hai; test me nakli dial lag sakta hai.
type rawDial func(ctx context.Context, network, addr string) (net.Conn, error)

func defaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// newMediaClient pinned-dial wala HTTP client banata hai. lookup/dial
// nil hon to asal DNS/TCP chalta hai; tlsCfg test ke liye hai (nil =
// system ke root CA).
func newMediaClient(lookup ipLookup, dial rawDial, tlsCfg *tls.Config) *http.Client {
	if lookup == nil {
		lookup = defaultLookup
	}
	if dial == nil {
		d := &net.Dialer{Timeout: 30 * time.Second}
		dial = d.DialContext
	}
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	dialer := &pinnedDialer{lookup: lookup, dial: dial}
	transport := &http.Transport{
		// Proxy jaan-boojhkar band: env wala proxy pinned dial ko
		// bypass karke SSRF jaanch bekaar kar deta.
		Proxy:                 nil,
		DialContext:           dialer.dialContext,
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{
		Timeout:   60 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("session: media URL par redirect bahut zyada hain")
			}
			return checkPublicHostWith(req.Context(), req.URL, lookup)
		},
	}
}

// pinnedDialer host ko resolve karke sirf jaanche hue public IP hi
// dial karta hai. addr me asal hostname rehta hai (http.Transport
// TLS ServerName usi se leta hai), par TCP connection IP par banta hai.
type pinnedDialer struct {
	lookup ipLookup
	dial   rawDial
}

func (p *pinnedDialer) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("session: media pata sahi nahi hai: %w", err)
	}
	ips, err := resolvePublicIPs(ctx, host, p.lookup)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ip := range ips {
		// network tcp4/tcp6 ho to usi parivar ka IP chalega.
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
		lastErr = fmt.Errorf("session: media host %q ke liye sahi IP nahi mila", host)
	}
	return nil, lastErr
}

// resolvePublicIPs host ke IP laakar jaanchta hai — ek bhi private/
// loopback/link-local/reserved ho to poora host mana hai (rebinding
// wali chaal me ek public aur ek private jawab aata hai).
func resolvePublicIPs(ctx context.Context, host string, lookup ipLookup) ([]net.IP, error) {
	if host == "" {
		return nil, errors.New("session: media URL me host nahi hai")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateIP(ip) {
			return nil, errors.New("session: media URL private pate par hai, mana hai")
		}
		return []net.IP{ip}, nil
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("session: media host %q nahi mila: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("session: media host %q ka pata nahi mila", host)
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return nil, errors.New("session: media URL private pate par hai, mana hai")
		}
	}
	return ips, nil
}

func downloadMedia(ctx context.Context, rawURL string, client *http.Client, lookup ipLookup) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, "", errors.New("session: media URL sahi http/https pata hona chahiye")
	}
	// Jaanch pehle saaf error ke liye; asal suraksha dial par pinned
	// jaanch hai, jo redirect par bhi har baar chalti hai.
	if err := checkPublicHostWith(ctx, u, lookup); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("session: media request nahi bani: %w", err)
	}
	req.Header.Set("User-Agent", "WapiX/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("session: media download fail: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("session: media download par server ne %d diya", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxMediaBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("session: media padhna fail: %w", err)
	}
	if len(data) > MaxMediaBytes {
		return nil, "", fmt.Errorf("session: media %d MB se bada hai", MaxMediaBytes>>20)
	}
	if len(data) == 0 {
		return nil, "", errors.New("session: media URL se khali file aayi")
	}
	mime := resp.Header.Get("Content-Type")
	if i := strings.Index(mime, ";"); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	return data, mime, nil
}

// checkPublicHost host ke saare IP jaanchta hai — ek bhi private ho to
// mana. Ye sirf pehle ki saaf jaanch hai; dial par pinnedDialer wahi
// jaanch dobara karke sirf jaancha IP dial karta hai.
func checkPublicHost(ctx context.Context, u *url.URL) error {
	return checkPublicHostWith(ctx, u, defaultLookup)
}

func checkPublicHostWith(ctx context.Context, u *url.URL, lookup ipLookup) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("session: media URL sirf http/https ho sakta hai")
	}
	_, err := resolvePublicIPs(ctx, u.Hostname(), lookup)
	return err
}

// isPrivateIP public internet par na jaane wala har pata pakadta hai:
// private, loopback, link-local, multicast, unspecified, aur reserved/
// documentation range (IsGlobalUnicast false wale) bhi.
func isPrivateIP(ip net.IP) bool {
	return ip.IsPrivate() || !ip.IsGlobalUnicast()
}

// --- Group / status / check ke seedhe kaam (API parat se) ---
// Malik ki jaanch API parat karti hai; yahan sirf engine tak pahunch hai.

func (m *Manager) ListGroups(ctx context.Context, instanceID string) ([]engine.Group, error) {
	return m.engine.ListGroups(ctx, instanceID)
}

func (m *Manager) CreateGroup(ctx context.Context, instanceID, name string, participants []string) (*engine.Group, error) {
	return m.engine.CreateGroup(ctx, instanceID, name, participants)
}

func (m *Manager) GroupMembers(ctx context.Context, instanceID, groupJID string) ([]engine.GroupMember, error) {
	return m.engine.GroupMembers(ctx, instanceID, groupJID)
}

func (m *Manager) UpdateGroupParticipants(ctx context.Context, instanceID, groupJID string, participants []string, action string) ([]engine.GroupMember, error) {
	return m.engine.UpdateGroupParticipants(ctx, instanceID, groupJID, participants, action)
}

func (m *Manager) GroupInviteLink(ctx context.Context, instanceID, groupJID string, reset bool) (string, error) {
	return m.engine.GroupInviteLink(ctx, instanceID, groupJID, reset)
}

func (m *Manager) CheckNumbers(ctx context.Context, instanceID string, phones []string) ([]engine.NumberCheck, error) {
	return m.engine.CheckNumbers(ctx, instanceID, phones)
}

// SendTyping typing (composing) presence bhejta hai — batch
// engine message se pehle yahi bulata hai. Engine typing na
// jaanta ho (nakli engine) to saaf error milega; batch worker
// use log karke aage badh jaata hai, message nahi rukta.
func (m *Manager) SendTyping(ctx context.Context, instanceID, to string, composing bool) error {
	te, ok := m.engine.(engine.TypingEngine)
	if !ok {
		return errors.New("session: engine typing presence nahi bhej sakta")
	}
	return te.SendTyping(ctx, instanceID, to, composing)
}

// RevokeMessage bheja message sabke liye delete karta hai — batch
// auto-delete yahi bulata hai. Engine revoke na jaanta ho (nakli
// engine) to saaf error milega; batch worker use auto-delete
// record me darj karke aage badhta hai.
func (m *Manager) RevokeMessage(ctx context.Context, instanceID, to, waMessageID string) error {
	re, ok := m.engine.(engine.RevokeEngine)
	if !ok {
		return errors.New("session: engine message delete nahi kar sakta")
	}
	return re.RevokeMessage(ctx, instanceID, to, waMessageID)
}

// richEngine engine ka rich hissa deta hai; na ho to saaf error —
// rich message chup-chaap text bankar nahi jayega.
func (m *Manager) richEngine() (engine.RichEngine, error) {
	rich, ok := m.engine.(engine.RichEngine)
	if !ok {
		return nil, errors.New("session: engine rich message (poll/location/contact/sticker) nahi bhej sakta")
	}
	return rich, nil
}

// sendRichText group/mention/link-preview wala text bhejta hai.
// Link preview ke liye pehle link ka title/description surakshit
// tareeke se (pinned-dial, SSRF jaanch ke saath) laaya jaata hai;
// na mile to sirf link ke saath message jayega, rukega nahi.
func (m *Manager) sendRichText(ctx context.Context, msg *store.Message, payload store.MessagePayload) (string, error) {
	rich, err := m.richEngine()
	if err != nil {
		// Rich raasta na ho par group text aam raaste se ja sakta
		// hai — mention/preview chhootega, log me saaf rahega.
		if strings.HasSuffix(msg.ToPhone, "@g.us") && !payload.GroupMentions {
			return m.engine.SendGroupText(ctx, msg.InstanceID, msg.ToPhone, msg.Text)
		}
		return "", err
	}
	rm := engine.RichMessage{
		Kind:          "text",
		Text:          msg.Text,
		GroupMentions: payload.GroupMentions,
	}
	if payload.LinkPreview {
		if link := engine.FirstURL(msg.Text); link != "" {
			rm.LinkURL = link
			title, desc := fetchLinkPreview(ctx, link)
			rm.LinkTitle, rm.LinkDescription = title, desc
		}
	}
	return rich.SendRich(ctx, msg.InstanceID, msg.ToPhone, rm)
}

var (
	reHTMLTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reHTMLDesc  = regexp.MustCompile(`(?is)<meta[^>]+(?:name|property)=["'](?:description|og:description)["'][^>]+content=["']([^"']*)["']`)
	reHTMLDesc2 = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]+(?:name|property)=["'](?:description|og:description)["']`)
	reHTMLTag   = regexp.MustCompile(`<[^>]+>`)
)

// fetchLinkPreview link ka title/description laata hai — wahi
// SSRF-surakshit client jo media download me chalta hai, sirf
// pehle 256 KB padhe jaate hain. Fail par khali milega.
func fetchLinkPreview(ctx context.Context, rawURL string) (string, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", ""
	}
	if err := checkPublicHost(ctx, u); err != nil {
		return "", ""
	}
	client := newMediaClient(nil, nil, nil)
	client.Timeout = 10 * time.Second
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("User-Agent", "WapiX/1.0")
	// Apna {{link}} redirect ho to ye fetch click na gina jaye
	// (api.linkRedirect is header ko pehchanta hai).
	req.Header.Set("X-WapiX-Preview", "1")
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", ""
	}
	return parseLinkPreview(data)
}

// parseLinkPreview HTML se title/description nikaalta hai.
func parseLinkPreview(data []byte) (string, string) {
	clean := func(s string) string {
		s = reHTMLTag.ReplaceAllString(s, " ")
		s = strings.Join(strings.Fields(s), " ")
		if len([]rune(s)) > 200 {
			s = string([]rune(s)[:200])
		}
		return s
	}
	title, desc := "", ""
	if m := reHTMLTitle.FindSubmatch(data); m != nil {
		title = clean(string(m[1]))
	}
	if m := reHTMLDesc.FindSubmatch(data); m != nil {
		desc = clean(string(m[1]))
	} else if m := reHTMLDesc2.FindSubmatch(data); m != nil {
		desc = clean(string(m[1]))
	}
	return title, desc
}
