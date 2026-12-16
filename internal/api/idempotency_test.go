package api

// Idempotency-Key tests: key ki jaanch aur galat key
// par teeno send handler ka 400 bina DB ke (jaanch handler ke
// shuru me hai, auth ke baad — isliye seedhe handler bulakar),
// rate-limit refund ka unit test, aur poora replay contract asal
// PostgreSQL par (WAPIX_TEST_DATABASE_URL set ho tabhi).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

func TestIdempotencyKeyValidation(t *testing.T) {
	// Header hi na ho: nil key, aage badho (purana vyavhaar).
	req := httptest.NewRequest("POST", "/api/v1/instances/x/messages/text", nil)
	rec := httptest.NewRecorder()
	key, ok := idempotencyKey(rec, req)
	if !ok || key != nil {
		t.Fatalf("bina header nil,true chahiye tha, mila %v,%v", key, ok)
	}

	// Sahi key: 1 akshar, 128 akshar, printable ASCII ke kinare.
	for _, want := range []string{"a", strings.Repeat("k", 128), "!~", "order-123_XYZ.abc"} {
		req := httptest.NewRequest("POST", "/x", nil)
		req.Header.Set("Idempotency-Key", want)
		key, ok := idempotencyKey(httptest.NewRecorder(), req)
		if !ok || key == nil || *key != want {
			t.Fatalf("sahi key %q ruki gayi: %v,%v", want, key, ok)
		}
	}

	// Galat key: khaali, 129 akshar, space, tab, non-ASCII,
	// aur ek se zyada header — sab par 400 + pakka code.
	galat := []string{"", strings.Repeat("k", 129), "has space", "tab\tkey", "kéy"}
	for _, bad := range galat {
		req := httptest.NewRequest("POST", "/x", nil)
		req.Header.Set("Idempotency-Key", bad)
		rec := httptest.NewRecorder()
		key, ok := idempotencyKey(rec, req)
		if ok || key != nil {
			t.Fatalf("galat key %q chal gayi", bad)
		}
		if rec.Code != http.StatusBadRequest ||
			!strings.Contains(rec.Body.String(), `"invalid_idempotency_key"`) {
			t.Fatalf("galat key %q par 400+code chahiye tha, mila %d — %s",
				bad, rec.Code, rec.Body.String())
		}
	}
	req = httptest.NewRequest("POST", "/x", nil)
	req.Header.Add("Idempotency-Key", "pehli")
	req.Header.Add("Idempotency-Key", "doosri")
	rec = httptest.NewRecorder()
	if _, ok := idempotencyKey(rec, req); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("do header par 400 chahiye tha, mila %d", rec.Code)
	}
}

// Galat key par teeno send handler DB chhune se pehle 400 dein —
// nil DB par bhi panic nahi hona chahiye.
func TestSendInvalidIdempotencyKeyWithoutDB(t *testing.T) {
	s := &server{}
	cases := []struct {
		handler func(http.ResponseWriter, *http.Request)
		path    string
		body    string
	}{
		{s.sendText, "/api/v1/instances/x/messages/text",
			`{"to":"919999999999","text":"namaste"}`},
		{s.sendMedia, "/api/v1/instances/x/messages/media",
			`{"to":"919999999999","type":"image","url":"https://example.com/a.jpg"}`},
		{s.sendGroup, "/api/v1/instances/x/messages/group",
			`{"group_id":"123456789@g.us","text":"namaste"}`},
	}
	for _, c := range cases {
		req := httptest.NewRequest("POST", c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "galat key")
		req.SetPathValue("id", "x")
		rec := httptest.NewRecorder()
		c.handler(rec, req)
		if rec.Code != http.StatusBadRequest ||
			!strings.Contains(rec.Body.String(), `"invalid_idempotency_key"`) {
			t.Fatalf("%s: galat key par 400+code chahiye tha, mila %d — %s",
				c.path, rec.Code, rec.Body.String())
		}
	}
}

// Replay ka token wapas mile, par kul seema se upar kabhi na badhe.
func TestMessageRateRefund(t *testing.T) {
	rl := newRateLimiter(1, time.Minute)
	if !rl.allow("inst-1") {
		t.Fatal("pehli anumati ruk gayi")
	}
	if rl.allow("inst-1") {
		t.Fatal("seema ke baad bhi anumati mil gayi")
	}
	rl.refund("inst-1")
	rl.refund("inst-1") // doosra refund seema se upar nahi le jayega
	rl.refund("inst-1")
	if !rl.allow("inst-1") {
		t.Fatal("refund ke baad anumati nahi mili")
	}
	if rl.allow("inst-1") {
		t.Fatal("refund ne seema se zyada token bana diye")
	}
	// Anjaan bucket par refund kuch na kare, panic bhi na ho.
	rl.refund("kabhi-aaya-hi-nahi")
}

// Keyed send bucket khaali hone par bhi seemit debt tak aage
// jaye (replay atke na), par debt ki seema pakki ho aur aam
// (bina key) anumati debt se na mile.
func TestAllowWindowDebt(t *testing.T) {
	rl := newRateLimiter(1, time.Minute)
	steps := []struct {
		debt float64
		want bool
	}{
		{2, true},  // token 1 -> 0
		{2, true},  // 0 -> -1 (debt)
		{2, true},  // -1 -> -2 (debt seema)
		{2, false}, // seema paar
		{0, false}, // bina debt chhoot ke nahi
	}
	for i, st := range steps {
		if got := rl.allowWindowDebt("inst-1", 1, time.Minute, st.debt); got != st.want {
			t.Fatalf("kadam %d: anumati %v, chahiye %v", i, got, st.want)
		}
	}
	// Replay ka refund debt ek kam kare — ek aur keyed chal jaye.
	rl.refund("inst-1")
	if !rl.allowWindowDebt("inst-1", 1, time.Minute, 2) {
		t.Fatal("refund ke baad keyed anumati nahi mili")
	}
}

func TestIdempotencyReplayIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("DB khula nahi: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migration fail: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	cust, err := db.CreateCustomer(ctx, "Idem "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust.ID)
	inst, err := db.CreateInstance(ctx, cust.ID, "Dukaan "+suffix)
	if err != nil {
		t.Fatal(err)
	}

	s := &server{
		deps:      Deps{DB: db},
		messageRL: newRateLimiter(30, time.Minute),
	}
	call := func(handler func(http.ResponseWriter, *http.Request),
		path, body, idemKey string) (int, map[string]any, http.Header, string) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		req.SetPathValue("id", inst.ID)
		req = req.WithContext(context.WithValue(req.Context(), ctxKey{},
			authInfo{customerID: cust.ID}))
		rec := httptest.NewRecorder()
		handler(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Header(), rec.Body.String()
	}
	// Do baar wahi key: doosri baar wahi message ID, wahi 202,
	// aur Idempotent-Replay: true; pehli baar header nahi.
	replayCheck := func(naam string,
		handler func(http.ResponseWriter, *http.Request), path, body string) {
		t.Helper()
		key := "idem-" + naam + "-" + suffix
		code1, out1, head1, raw1 := call(handler, path, body, key)
		if code1 != http.StatusAccepted {
			t.Fatalf("%s pehli baar: status %d, chahiye 202 — %s", naam, code1, raw1)
		}
		if head1.Get("Idempotent-Replay") != "" {
			t.Fatalf("%s pehli baar replay header aa gaya", naam)
		}
		code2, out2, head2, raw2 := call(handler, path, body, key)
		if code2 != http.StatusAccepted {
			t.Fatalf("%s replay: status %d, chahiye 202 — %s", naam, code2, raw2)
		}
		if out1["message_id"] == nil || out1["message_id"] != out2["message_id"] {
			t.Fatalf("%s replay me message ID badal gaya: %v -> %v",
				naam, out1["message_id"], out2["message_id"])
		}
		if head2.Get("Idempotent-Replay") != "true" {
			t.Fatalf("%s replay par Idempotent-Replay: true nahi aaya", naam)
		}
	}

	base := "/api/v1/instances/" + inst.ID + "/messages"
	replayCheck("text", s.sendText, base+"/text",
		`{"to":"919999999999","text":"namaste idem"}`)
	replayCheck("group", s.sendGroup, base+"/group",
		`{"group_id":"123456789@g.us","text":"namaste group"}`)
	// Media URL wala raasta (upload file wala replay safai
	// enqueueQueued me discardUpload se hoti hai; yahan Manager
	// nahi hai isliye file wala hissa is test me nahi hai).
	replayCheck("media", s.sendMedia, base+"/media",
		`{"to":"919999999999","type":"image","url":"https://example.com/a.jpg","caption":"photo"}`)

	// Alag key aur bina key: har baar naya message.
	_, outA, _, _ := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"alag key"}`, "idem-alag-"+suffix)
	_, outB, headB, _ := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"bina key"}`, "")
	_, outC, _, _ := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"bina key doosra"}`, "")
	if outA["message_id"] == outB["message_id"] ||
		outB["message_id"] == outC["message_id"] {
		t.Fatalf("alag/bina key par naya message banna chahiye tha: %v %v %v",
			outA["message_id"], outB["message_id"], outC["message_id"])
	}
	if headB.Get("Idempotent-Replay") != "" {
		t.Fatal("bina key replay header aa gaya")
	}

	// Rate-limit ginati replay par dobara na lage, aur bucket
	// khaali hone par bhi replay 429 par na atke. Alag customer
	// jiski seema 2 message/min hai (refill na ke barabar, isliye
	// samay ka asar nahi padega).
	cust2, err := db.CreateCustomer(ctx, "IdemRate "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust2.ID)
	two := 2
	if _, err := db.SetCustomerRateLimit(ctx, cust2.ID, nil, &two); err != nil {
		t.Fatal(err)
	}
	inst2, err := db.CreateInstance(ctx, cust2.ID, "Rate "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	cust, inst = cust2, inst2 // call() ab isi jodi par bhejta hai
	base = "/api/v1/instances/" + inst.ID + "/messages"
	rateKey := "idem-rate-" + suffix
	// Token 2 -> 1 (keyed), phir 1 -> 0 (bina key).
	if code, _, _, raw := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"pehla"}`, rateKey); code != http.StatusAccepted {
		t.Fatalf("pehla send: status %d — %s", code, raw)
	}
	if code, _, _, raw := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"doosra"}`, ""); code != http.StatusAccepted {
		t.Fatalf("doosra send: status %d — %s", code, raw)
	}
	// Bucket khaali hai, phir bhi replay chale (debt + refund).
	if code, _, head, raw := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"pehla"}`, rateKey); code != http.StatusAccepted ||
		head.Get("Idempotent-Replay") != "true" {
		t.Fatalf("khaali bucket par replay: status %d, header %q — %s",
			code, head.Get("Idempotent-Replay"), raw)
	}
	// Refund ne naya token nahi banaya: bina key wala ab bhi 429.
	if code, _, _, raw := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"teesra"}`, ""); code != http.StatusTooManyRequests {
		t.Fatalf("seema ke baad bina key: status %d, chahiye 429 — %s", code, raw)
	}

	// Suspended customer ka replay checkCanSend ke 403 par
	// nahi atkega. Teeno endpoint par pehle keyed send,
	// phir customer suspend, phir wahi key dobara — wahi 202,
	// wahi message ID, Idempotent-Replay: true. Nayi key wala
	// send suspended par 403 hi dega (naya send badla nahi).
	cust3, err := db.CreateCustomer(ctx, "IdemSuspended "+suffix, "growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust3.ID)
	inst3, err := db.CreateInstance(ctx, cust3.ID, "Suspended "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	cust, inst = cust3, inst3
	base = "/api/v1/instances/" + inst.ID + "/messages"
	suspendedCases := []struct {
		naam    string
		handler func(http.ResponseWriter, *http.Request)
		path    string
		body    string
	}{
		{"text", s.sendText, base + "/text",
			`{"to":"919999999999","text":"suspend se pehle"}`},
		{"media", s.sendMedia, base + "/media",
			`{"to":"919999999999","type":"image","url":"https://example.com/a.jpg","caption":"photo"}`},
		{"group", s.sendGroup, base + "/group",
			`{"group_id":"123456789@g.us","text":"group pehle"}`},
	}
	firstIDs := map[string]any{}
	for _, c := range suspendedCases {
		code, out, _, raw := call(c.handler, c.path, c.body,
			"idem-suspended-"+c.naam+"-"+suffix)
		if code != http.StatusAccepted {
			t.Fatalf("%s suspend se pehle: status %d — %s", c.naam, code, raw)
		}
		firstIDs[c.naam] = out["message_id"]
	}
	if _, err := db.Pool().Exec(ctx,
		`UPDATE customers SET subscription_status = 'suspended' WHERE id = $1`,
		cust3.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range suspendedCases {
		code, out, head, raw := call(c.handler, c.path, c.body,
			"idem-suspended-"+c.naam+"-"+suffix)
		if code != http.StatusAccepted ||
			out["message_id"] != firstIDs[c.naam] ||
			head.Get("Idempotent-Replay") != "true" {
			t.Fatalf("%s suspended replay: status %d, id %v (chahiye %v), header %q — %s",
				c.naam, code, out["message_id"], firstIDs[c.naam],
				head.Get("Idempotent-Replay"), raw)
		}
	}
	// Replay rate-limit token nahi kaatta: debt cap (10) se
	// zyada baar replay bhi har baar 202 dega, 429 kabhi nahi.
	for i := 0; i < 12; i++ {
		if code, _, _, raw := call(s.sendText, base+"/text",
			`{"to":"919999999999","text":"suspend se pehle"}`,
			"idem-suspended-text-"+suffix); code != http.StatusAccepted {
			t.Fatalf("suspended replay #%d: status %d — %s", i, code, raw)
		}
	}
	// Nayi key = naya send: suspended par 403 hi milega.
	if code, _, _, raw := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"naya send"}`,
		"idem-nayi-key-"+suffix); code != http.StatusForbidden {
		t.Fatalf("suspended par nayi key: status %d, chahiye 403 — %s", code, raw)
	}
	// Doosra customer wahi instance+key maange to 404 — replay
	// lookup ownedInstance ke baad hai, leak nahi hoga.
	cust = cust2
	if code, _, _, raw := call(s.sendText, base+"/text",
		`{"to":"919999999999","text":"suspend se pehle"}`,
		"idem-suspended-text-"+suffix); code != http.StatusNotFound {
		t.Fatalf("doosre customer ka replay: status %d, chahiye 404 — %s", code, raw)
	}
	cust = cust3
}
