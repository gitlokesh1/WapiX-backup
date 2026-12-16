package store

// Webhook delivery record ke test (migration 0010): gira event
// asal status='dropped' + event_id column me banta hai, aur
// dropped/failed chhantni ek dusre me nahi ghusti. Purana
// bandha roop (status='failed', last_error='dropped: ...')
// padhte samay ab dropped NAHI maana jaata (asthayi
// pehchan hati; migration ne purane record backfill kar diye
// the). DB wala hissa asal PostgreSQL par,
// WAPIX_TEST_DATABASE_URL set ho tabhi chalta hai.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Karan ek shabd wala sanket banta hai; khali par queue_full.
func TestDroppedReason(t *testing.T) {
	if got := droppedReason("queue_full"); got != "queue_full" {
		t.Fatalf("karan = %q", got)
	}
	if got := droppedReason(""); got != "queue_full" {
		t.Fatalf("khali karan par %q", got)
	}
	if got := droppedReason("kataar bhari"); got != "kataar_bhari" {
		t.Fatalf("khali sthan wale karan par %q", got)
	}
}

// Chhantni sirf asal status column par hai: dropped me sirf
// status='dropped', failed me sirf status='failed' — dono ek
// dusre me nahi ghuste, aur last_error kabhi nahi dekha jaata.
func TestWebhookDeliveryFilter(t *testing.T) {
	cases := []struct {
		status   string
		wantArgs int
	}{
		{"", 0},
		{"dropped", 1},
		{"failed", 1},
		{"delivered", 1},
		{"pending", 1},
	}
	for _, c := range cases {
		where, args := webhookDeliveryFilter(c.status)
		if where == "" || len(args) != c.wantArgs {
			t.Fatalf("status %q: where=%q args=%v", c.status, where, args)
		}
		if c.wantArgs == 1 && (where != "status = $1" || args[0] != c.status) {
			t.Fatalf("status %q: where=%q tark %v", c.status, where, args)
		}
		if strings.Contains(where, "last_error") {
			t.Fatalf("status %q: chhantni last_error dekhti hai: %s",
				c.status, where)
		}
	}
}

// Purana bandha roop (status='failed', attempts=0,
// last_error='dropped: queue_full event_id=...') ab dropped
// NAHI maana jaata: dropped chhantni sirf status column se
// 'dropped' maangti hai, isliye aisi row failed me hi aayegi,
// dropped me kabhi nahi (migration 0010 ne asal purane record
// pehle hi backfill kar diye the).
func TestWebhookDeliveryFilterLegacyFormNotDropped(t *testing.T) {
	legacy := WebhookDelivery{
		Status:    "failed",
		Attempts:  0,
		LastError: "dropped: queue_full event_id=abc-123",
	}
	droppedWhere, droppedArgs := webhookDeliveryFilter("dropped")
	if droppedWhere != "status = $1" || len(droppedArgs) != 1 ||
		droppedArgs[0] != "dropped" || legacy.Status == droppedArgs[0] {
		t.Fatalf("bandha record dropped me ghus sakta hai: where=%q args=%v row=%+v",
			droppedWhere, droppedArgs, legacy)
	}
	failedWhere, failedArgs := webhookDeliveryFilter("failed")
	if failedWhere != "status = $1" || len(failedArgs) != 1 ||
		failedArgs[0] != legacy.Status {
		t.Fatalf("bandha record failed me nahi aayega: where=%q args=%v row=%+v",
			failedWhere, failedArgs, legacy)
	}
}

// Migration 0010 embedded hai: event_id column + index, status
// CHECK me dropped, bandhe record ka backfill; backup ki
// webhook_deliveries query me bhi event_id hai.
func TestWebhookDroppedMigrationAndBackupWiring(t *testing.T) {
	body, err := migrationsFS.ReadFile(
		"migrations/0010_webhook_dropped_event.sql")
	if err != nil {
		t.Fatalf("migration 0010 embedded nahi hai: %v", err)
	}
	sql := string(body)
	for _, want := range []string{
		"ADD COLUMN IF NOT EXISTS event_id TEXT",
		"webhook_deliveries_event_id_idx",
		"'pending', 'delivered', 'failed', 'dropped'",
		"status = 'dropped'",
		"last_error LIKE 'dropped: %'",
		"attempts = 0",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration 0010 me %q nahi hai:\n%s", want, sql)
		}
	}
	// Backfill CHECK badalne ke baad hi chal sakta hai.
	if strings.Index(sql, "ADD CONSTRAINT") >
		strings.Index(sql, "UPDATE webhook_deliveries") {
		t.Fatal("migration 0010 me backfill CHECK se pehle hai")
	}
	for _, def := range backupSections {
		if def.name == "webhook_deliveries" &&
			!strings.Contains(def.query, "event_id") {
			t.Fatalf("backup webhook_deliveries query me event_id nahi hai: %s",
				def.query)
		}
	}
}

// Asal DB par: naya dropped record asal roop me, aam record me
// event_id, filter vyavhaar, aur migration dobara chalane par
// bandhe record ka backfill + idempotency.
func TestWebhookDeliveryDroppedIntegration(t *testing.T) {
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

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	customer, err := db.CreateCustomer(ctx, "Dropped Test "+suffix, "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := db.CreateInstance(ctx, customer.ID, "Dropped "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.Pool().Exec(ctx,
			`DELETE FROM webhook_deliveries WHERE instance_id = $1`, inst.ID)
		_ = db.DeleteCustomer(ctx, customer.ID)
	}()

	// Aam delivery: event_id column me darj.
	normalID, err := db.CreateWebhookDeliveryWithEventID(ctx, inst.ID,
		inst.Name, "message.sent", "https://example.com/hook",
		"evt-normal-"+suffix)
	if err != nil {
		t.Fatal(err)
	}
	// Gira event: asal dropped roop.
	droppedID, err := db.CreateDroppedWebhookDelivery(ctx, inst.ID,
		inst.Name, "message.sent", "https://example.com/hook",
		"evt-drop-"+suffix, "queue full")
	if err != nil {
		t.Fatal(err)
	}
	// Asal asafal delivery.
	failedID, err := db.CreateWebhookDeliveryWithEventID(ctx, inst.ID,
		inst.Name, "message.sent", "https://example.com/hook",
		"evt-fail-"+suffix)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateWebhookDelivery(ctx, failedID, "failed", 3,
		"jawab 500"); err != nil {
		t.Fatal(err)
	}

	// DB me asal roop pakka karo (suchi ki sajawat nahi).
	var status, lastError, eventID string
	var attempts int
	err = db.Pool().QueryRow(ctx, `
		SELECT status, attempts, last_error, COALESCE(event_id, '')
		FROM webhook_deliveries WHERE id = $1`, droppedID).
		Scan(&status, &attempts, &lastError, &eventID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "dropped" || attempts != 0 || lastError != "queue_full" ||
		eventID != "evt-drop-"+suffix {
		t.Fatalf("dropped record ka asal roop galat: %s %d %q %q",
			status, attempts, lastError, eventID)
	}

	// Suchi + filter (instance wali suchi; admin suchi wahi
	// filter istemal karti hai).
	byStatus := func(status string) map[string]WebhookDelivery {
		list, _, err := db.ListInstanceWebhookDeliveries(
			ctx, inst.ID, status, 50, 0)
		if err != nil {
			t.Fatalf("suchi %q fail: %v", status, err)
		}
		out := make(map[string]WebhookDelivery, len(list))
		for _, w := range list {
			out[w.ID] = w
		}
		return out
	}
	all := byStatus("")
	if len(all) != 3 {
		t.Fatalf("kul 3 record chahiye the, %d mile", len(all))
	}
	if all[normalID].EventID != "evt-normal-"+suffix ||
		all[normalID].Status != "pending" {
		t.Fatalf("aam record galat: %+v", all[normalID])
	}
	dropped := byStatus("dropped")
	if len(dropped) != 1 || dropped[droppedID].EventID != "evt-drop-"+suffix {
		t.Fatalf("dropped chhantni galat: %+v", dropped)
	}
	failed := byStatus("failed")
	if len(failed) != 1 || failed[failedID].EventID != "evt-fail-"+suffix {
		t.Fatalf("failed chhantni galat (dropped ghusa?): %+v", failed)
	}

	// Purana bandha record seedha daalo, phir migration ka body
	// dobara chalao: backfill use asal roop me badle aur baaki
	// kadam dobara chalne par na tootein.
	var legacyID string
	err = db.Pool().QueryRow(ctx, `
		INSERT INTO webhook_deliveries
			(instance_id, instance_name, event, url, status, attempts,
			 last_error)
		VALUES ($1, $2, 'message.sent', 'https://example.com/hook',
			'failed', 0, $3) RETURNING id::text`,
		inst.ID, inst.Name,
		"dropped: queue_full event_id=evt-legacy-"+suffix).Scan(&legacyID)
	if err != nil {
		t.Fatal(err)
	}
	// Koshish hui wali 'dropped:' error backfill se bache.
	var triedID string
	err = db.Pool().QueryRow(ctx, `
		INSERT INTO webhook_deliveries
			(instance_id, instance_name, event, url, status, attempts,
			 last_error)
		VALUES ($1, $2, 'message.sent', 'https://example.com/hook',
			'failed', 2, 'dropped: queue_full') RETURNING id::text`,
		inst.ID, inst.Name).Scan(&triedID)
	if err != nil {
		t.Fatal(err)
	}
	body, err := migrationsFS.ReadFile(
		"migrations/0010_webhook_dropped_event.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(ctx, string(body)); err != nil {
		t.Fatalf("migration 0010 dobara chalane par tooti: %v", err)
	}
	err = db.Pool().QueryRow(ctx, `
		SELECT status, last_error, COALESCE(event_id, '')
		FROM webhook_deliveries WHERE id = $1`, legacyID).
		Scan(&status, &lastError, &eventID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "dropped" || lastError != "queue_full" ||
		eventID != "evt-legacy-"+suffix {
		t.Fatalf("backfill galat: %s %q %q", status, lastError, eventID)
	}
	err = db.Pool().QueryRow(ctx,
		`SELECT status FROM webhook_deliveries WHERE id = $1`, triedID).
		Scan(&status)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("koshish wali row backfill me badal gayi: %s", status)
	}

	// CHECK anjaan status roke.
	if _, err := db.Pool().Exec(ctx, `
		INSERT INTO webhook_deliveries (instance_id, event, status)
		VALUES ($1, 'message.sent', 'kuch-bhi')`, inst.ID); err == nil {
		t.Fatal("anjaan status par CHECK nahi laga")
	}
}

// Payload seema: 64KB tak rakho, usse bada khali (NULL) — DB
// na phoole.
func TestCappedWebhookPayload(t *testing.T) {
	atCap := strings.Repeat("a", MaxWebhookPayloadBytes)
	if got := cappedWebhookPayload(atCap); got != atCap {
		t.Fatalf("seema barabar payload kata gaya: %d", len(got))
	}
	over := strings.Repeat("a", MaxWebhookPayloadBytes+1)
	if got := cappedWebhookPayload(over); got != "" {
		t.Fatalf("seema se bada payload rakha gaya: %d", len(got))
	}
	if got := cappedWebhookPayload(""); got != "" {
		t.Fatalf("khali payload par %q", got)
	}
}

// Galat UUID par GetWebhookDelivery bina DB chhuye ErrNotFound
// de (handler isse 404 banata hai).
func TestGetWebhookDeliveryBadUUID(t *testing.T) {
	db := &DB{}
	valid := "123e4567-e89b-42d3-a456-426614174000"
	for _, pair := range [][2]string{
		{"galat", valid}, {valid, "galat"}, {"", ""},
	} {
		if _, err := db.GetWebhookDelivery(context.Background(),
			pair[0], pair[1]); err != ErrNotFound {
			t.Fatalf("GetWebhookDelivery(%q, %q) = %v, chahiye ErrNotFound",
				pair[0], pair[1], err)
		}
	}
}

// Payload store + GetWebhookDelivery (migration 0011 ke baad):
// payload wapas mile, doosre instance ko na mile, seema se
// bada store na ho, aur suchi me payload kabhi na aaye.
func TestWebhookDeliveryPayloadIntegration(t *testing.T) {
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
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	customer, err := db.CreateCustomer(ctx, "Payload Test "+suffix, "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := db.CreateInstance(ctx, customer.ID, "Payload "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateInstance(ctx, customer.ID, "Doosra "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.Pool().Exec(ctx,
			`DELETE FROM webhook_deliveries WHERE instance_id IN ($1, $2)`,
			inst.ID, other.ID)
		_ = db.DeleteCustomer(ctx, customer.ID)
	}()

	payload := `{"event":"message.received","event_id":"evt-` + suffix + `"}`
	id, err := db.CreateWebhookDeliveryWithPayload(ctx, inst.ID,
		inst.Name, "message.received", "https://example.com/hook",
		"evt-"+suffix, payload)
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.GetWebhookDelivery(ctx, inst.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Payload != payload || got.EventID != "evt-"+suffix {
		t.Fatalf("payload wapas galat mila: %+v", got)
	}
	// Doosre instance se wahi record nahi milna chahiye.
	if _, err := db.GetWebhookDelivery(ctx, other.ID, id); err != ErrNotFound {
		t.Fatalf("doosre instance ko record mil gaya: %v", err)
	}
	// Seema se bada payload store nahi hoga.
	bigID, err := db.CreateDroppedWebhookDeliveryWithPayload(ctx,
		inst.ID, inst.Name, "message.received",
		"https://example.com/hook", "evt-big-"+suffix, "queue_full",
		strings.Repeat("a", MaxWebhookPayloadBytes+1))
	if err != nil {
		t.Fatal(err)
	}
	big, err := db.GetWebhookDelivery(ctx, inst.ID, bigID)
	if err != nil {
		t.Fatal(err)
	}
	if big.Payload != "" || big.Status != "dropped" {
		t.Fatalf("bada payload store ho gaya ya status galat: %q %s",
			big.Payload, big.Status)
	}
	// Suchi me payload kabhi nahi aana chahiye.
	list, _, err := db.ListInstanceWebhookDeliveries(ctx, inst.ID, "", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Payload != "" {
			t.Fatalf("suchi me payload aa gaya (record %s)", w.ID)
		}
	}
}
