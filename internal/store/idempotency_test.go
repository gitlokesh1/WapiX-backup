package store

// Message idempotency tests: ek hi
// key se dobara EnqueueIdempotent par naya row nahi banta, purana
// message replay me wapas milta hai; alag instance par wahi key
// naya message hai; khali key par har baar naya. DB wala hissa
// asal PostgreSQL par, WAPIX_TEST_DATABASE_URL set ho tabhi
// chalta hai.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Migration 0012 embedded hai: idempotency_key column aur
// (instance_id, idempotency_key) par partial unique index, dono
// IF NOT EXISTS ke saath (dobara chalne par surakshit).
// messageCols me bhi column hai taaki scanMessage key laaye.
func TestIdempotencyMigrationWiring(t *testing.T) {
	body, err := migrationsFS.ReadFile("migrations/0012_message_idempotency.sql")
	if err != nil {
		t.Fatalf("migration 0012 embedded nahi hai: %v", err)
	}
	sql := string(body)
	for _, want := range []string{
		"ADD COLUMN IF NOT EXISTS idempotency_key TEXT",
		"CREATE UNIQUE INDEX IF NOT EXISTS",
		"ON messages (instance_id, idempotency_key)",
		"WHERE idempotency_key IS NOT NULL",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration 0012 me %q nahi hai:\n%s", want, sql)
		}
	}
	if !strings.Contains(messageCols, "idempotency_key") {
		t.Fatalf("messageCols me idempotency_key nahi hai: %s", messageCols)
	}
}

func idemKeyPtr(s string) *string { return &s }

// Key ka INSERT moolya: sirf useKey ke saath bhari key jaati
// hai; khali key ya aam Enqueue (useKey=false) par nil, matlab
// DB me NULL aur har baar naya message.
func TestIdempotencyKeyParam(t *testing.T) {
	cases := []struct {
		name   string
		msg    *Message
		useKey bool
		want   any
	}{
		{"key bhari, idempotent raasta", &Message{IdempotencyKey: idemKeyPtr("order-1")}, true, "order-1"},
		{"key khali, idempotent raasta", &Message{}, true, nil},
		{"key khali string, idempotent raasta", &Message{IdempotencyKey: idemKeyPtr("")}, true, nil},
		{"key bhari, aam Enqueue", &Message{IdempotencyKey: idemKeyPtr("order-1")}, false, nil},
		{"key khali, aam Enqueue", &Message{}, false, nil},
	}
	for _, c := range cases {
		if got := idempotencyKeyParam(c.msg, c.useKey); got != c.want {
			t.Errorf("%s: idempotencyKeyParam = %v, chahiye tha %v", c.name, got, c.want)
		}
	}
}

// JSON me khali key dikhni nahi chahiye (omitempty), bhari key
// idempotency_key naam se dikhe.
func TestMessageIdempotencyKeyJSON(t *testing.T) {
	raw, err := json.Marshal(Message{ID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "idempotency_key") {
		t.Fatalf("khali key JSON me dikh gayi: %s", raw)
	}
	raw, err = json.Marshal(Message{ID: "m1", IdempotencyKey: idemKeyPtr("order-1")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"idempotency_key":"order-1"`) {
		t.Fatalf("bhari key JSON me nahi dikhi: %s", raw)
	}
}

func TestEnqueueIdempotentIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai — DB test chhoda gaya")
	}
	ctx := context.Background()
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("DB khula nahi: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migration fail: %v", err)
	}

	customer, err := db.CreateCustomer(ctx, "Idempotency Test", "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := db.CreateInstance(ctx, customer.ID, "Dukaan")
	if err != nil {
		t.Fatal(err)
	}
	inst2, err := db.CreateInstance(ctx, customer.ID, "Doosri Dukaan")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.DeleteInstance(ctx, inst.ID)
		_ = db.DeleteInstance(ctx, inst2.ID)
		_ = db.DeleteCustomer(ctx, customer.ID)
	}()

	count := func(instanceID string) int {
		t.Helper()
		var n int
		if err := db.Pool().QueryRow(ctx,
			`SELECT count(*) FROM messages WHERE instance_id = $1`,
			instanceID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Pehli baar key ke saath: naya message, replay nahi, key
	// wapas bhi aati hai.
	first, replay, err := db.EnqueueIdempotent(ctx, &Message{
		InstanceID:     inst.ID,
		ToPhone:        "919999999999",
		Text:           "order pakka",
		Kind:           "text",
		IdempotencyKey: idemKeyPtr("order-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if replay {
		t.Fatal("pehli baar replay=true aaya")
	}
	if first.IdempotencyKey == nil || *first.IdempotencyKey != "order-1" {
		t.Fatalf("pehle message par key wapas nahi aayi: %v", first.IdempotencyKey)
	}

	// Wahi key dobara (text badla hua bhi): purana message hi
	// wapas, replay=true, kataar me row ek hi.
	again, replay, err := db.EnqueueIdempotent(ctx, &Message{
		InstanceID:     inst.ID,
		ToPhone:        "919999999999",
		Text:           "order pakka (dobara bheja)",
		Kind:           "text",
		IdempotencyKey: idemKeyPtr("order-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !replay {
		t.Fatal("doosri baar replay=false aaya")
	}
	if again.ID != first.ID {
		t.Fatalf("replay par ID badal gayi: pehle %s, ab %s", first.ID, again.ID)
	}
	if again.Text != "order pakka" {
		t.Fatalf("replay par purana text nahi aaya: %q", again.Text)
	}
	if n := count(inst.ID); n != 1 {
		t.Fatalf("ek key par row ginati %d hai, 1 honi chahiye thi", n)
	}
	// Chat mirror bhi ek hi bana hoga, dobara nahi.
	var mirrors int
	if err := db.Pool().QueryRow(ctx,
		`SELECT count(*) FROM chat_messages WHERE queue_message_id = $1`,
		first.ID).Scan(&mirrors); err != nil {
		t.Fatal(err)
	}
	if mirrors != 1 {
		t.Fatalf("chat mirror ginati %d hai, 1 honi chahiye thi", mirrors)
	}

	// Alag instance par wahi key: naya message, replay nahi.
	other, replay, err := db.EnqueueIdempotent(ctx, &Message{
		InstanceID:     inst2.ID,
		ToPhone:        "919999999999",
		Text:           "order pakka",
		Kind:           "text",
		IdempotencyKey: idemKeyPtr("order-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if replay || other.ID == first.ID {
		t.Fatalf("alag instance par wahi key naya message hona chahiye tha: %+v replay=%v", other, replay)
	}

	// Khali key: har baar naya message, replay kabhi nahi.
	for i := 0; i < 2; i++ {
		m, replay, err := db.EnqueueIdempotent(ctx, &Message{
			InstanceID: inst.ID,
			ToPhone:    "919999999999",
			Text:       "bina key wala",
			Kind:       "text",
		})
		if err != nil {
			t.Fatal(err)
		}
		if replay {
			t.Fatal("khali key par replay=true aaya")
		}
		if m.IdempotencyKey != nil {
			t.Fatalf("khali key wale message par key aa gayi: %q", *m.IdempotencyKey)
		}
	}
	if n := count(inst.ID); n != 3 {
		t.Fatalf("instance par kul row %d hain, 3 hone chahiye the", n)
	}

	// Aam Enqueue key ko nahi lagata: key bhari hone par bhi
	// har baar naya message aur DB me key NULL rehti hai, isliye
	// EnqueueIdempotent ki wahi key usse takrati nahi.
	plain, err := db.Enqueue(ctx, &Message{
		InstanceID:     inst.ID,
		ToPhone:        "919999999999",
		Text:           "aam enqueue",
		Kind:           "text",
		IdempotencyKey: idemKeyPtr("order-2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if plain.IdempotencyKey != nil {
		t.Fatalf("aam Enqueue ne key laga di: %q", *plain.IdempotencyKey)
	}
	keyed, replay, err := db.EnqueueIdempotent(ctx, &Message{
		InstanceID:     inst.ID,
		ToPhone:        "919999999999",
		Text:           "key wala",
		Kind:           "text",
		IdempotencyKey: idemKeyPtr("order-2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if replay || keyed.ID == plain.ID {
		t.Fatalf("Enqueue ke baad wahi key naya message hona chahiye tha: %+v replay=%v", keyed, replay)
	}

	// GetMessageByIdempotencyKey: send se pehle wala
	// replay lookup. Mile to wahi purana message; na mile, khali
	// key, ya galat instance roop par (nil, nil) — naya send aam
	// raaste se jayega. Alag instance par wahi key usi instance
	// ka message deti hai, doosre ka kabhi nahi.
	found, err := db.GetMessageByIdempotencyKey(ctx, inst.ID, "order-1")
	if err != nil {
		t.Fatal(err)
	}
	if found == nil || found.ID != first.ID {
		t.Fatalf("lookup par purana message nahi mila: %+v", found)
	}
	foundOther, err := db.GetMessageByIdempotencyKey(ctx, inst2.ID, "order-1")
	if err != nil {
		t.Fatal(err)
	}
	if foundOther == nil || foundOther.ID != other.ID {
		t.Fatalf("alag instance lookup galat message laya: %+v", foundOther)
	}
	for _, c := range []struct{ instanceID, key string }{
		{inst.ID, "kabhi-aayi-hi-nahi"},
		{inst.ID, ""},
		{"galat-roop", "order-1"},
		{"", "order-1"},
	} {
		m, err := db.GetMessageByIdempotencyKey(ctx, c.instanceID, c.key)
		if err != nil || m != nil {
			t.Fatalf("lookup (%q,%q) = %+v, %v; chahiye tha nil, nil",
				c.instanceID, c.key, m, err)
		}
	}
}
