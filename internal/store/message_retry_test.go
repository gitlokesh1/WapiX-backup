package store

// Message retry/lease DB tests — asal
// PostgreSQL par, WAPIX_TEST_DATABASE_URL set ho tabhi chalte hain.

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestMessageRetryAndSweepIntegration(t *testing.T) {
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

	customer, err := db.CreateCustomer(ctx, "Retry Test", "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := db.CreateInstance(ctx, customer.ID, "Dukaan")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DeleteInstance(ctx, inst.ID) }()

	m1, err := db.EnqueueMessage(ctx, inst.ID, "919999999999", "pehla")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := db.EnqueueMessage(ctx, inst.ID, "919999999999", "doosra")
	if err != nil {
		t.Fatal(err)
	}

	// Claim: sabse purana, attempts 1, claimed_at laga.
	claimed, err := db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != m1.ID {
		t.Fatalf("pehla message uthna chahiye tha: %+v err=%v", claimed, err)
	}
	if claimed.Attempts != 1 || claimed.ClaimedAt == nil || claimed.Status != "sending" {
		t.Fatalf("claim par attempts/lease galat: %+v", claimed)
	}

	// Transient fail: kataar me wapas, backoff ke saath. Head ruka hai
	// to peeche wala bhi nahi uthna chahiye (kram pakka).
	if err := db.RequeueMessage(ctx, m1.ID, "connection kata",
		time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	claimed, err = db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed != nil {
		t.Fatalf("ruke head ke peeche wala nahi uthna chahiye tha: %+v err=%v", claimed, err)
	}
	ids, err := db.ListQueuedInstanceIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if id == inst.ID {
			t.Fatal("backoff wala instance suchi me nahi aana chahiye tha")
		}
	}

	// Backoff beet gaya maano (seedha DB me samay peeche karo) —
	// wahi message dobara uthe, attempts 2.
	if _, err := db.Pool().Exec(ctx,
		`UPDATE messages SET next_attempt_at = now() - interval '1 minute' WHERE id = $1`,
		m1.ID); err != nil {
		t.Fatal(err)
	}
	claimed, err = db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != m1.ID || claimed.Attempts != 2 {
		t.Fatalf("retry par wahi message attempts=2 ke saath uthna chahiye tha: %+v err=%v",
			claimed, err)
	}

	// Lease sweep: claimed_at purana karo, sweep kataar me wapas laye.
	if _, err := db.Pool().Exec(ctx,
		`UPDATE messages SET claimed_at = now() - interval '10 minutes' WHERE id = $1`,
		m1.ID); err != nil {
		t.Fatal(err)
	}
	n, err := db.SweepStuckSending(ctx, 3*time.Minute)
	if err != nil || n < 1 {
		t.Fatalf("sweep me atka message aana chahiye tha: n=%d err=%v", n, err)
	}
	got, err := db.GetMessage(ctx, m1.ID)
	if err != nil || got.Status != "queued" || got.ClaimedAt != nil {
		t.Fatalf("sweep ke baad message queued hona chahiye tha: %+v err=%v", got, err)
	}

	// Sweep ke baad purani koshish ka mark nayi sthiti nahi kuchlega.
	if err := db.MarkMessageSent(ctx, m1.ID, "wa-old"); err == nil {
		t.Fatal("queued message par MarkMessageSent fail hona chahiye tha")
	}

	// Aam raasta: claim -> sent, phir doosra message.
	claimed, err = db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != m1.ID {
		t.Fatalf("sweep ke baad pehla hi uthna chahiye tha: %+v err=%v", claimed, err)
	}
	if err := db.MarkMessageSent(ctx, m1.ID, "wa-1"); err != nil {
		t.Fatal(err)
	}
	claimed, err = db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != m2.ID {
		t.Fatalf("doosra message uthna chahiye tha: %+v err=%v", claimed, err)
	}
	if err := db.MarkMessageFailed(ctx, m2.ID, "number galat hai"); err != nil {
		t.Fatal(err)
	}

	// CAS state update: galat expected par kuch nahi, sahi par badle.
	applied, err := db.UpdateInstanceStateIf(ctx, inst.ID, "connected",
		"disconnected", "", "", "test", nil)
	if err != nil || applied {
		t.Fatalf("galat expected par CAS rukna chahiye tha: applied=%v err=%v", applied, err)
	}
	applied, err = db.UpdateInstanceStateIf(ctx, inst.ID, "created",
		"disconnected", "", "", "test", nil)
	if err != nil || !applied {
		t.Fatalf("sahi expected par CAS lagna chahiye tha: applied=%v err=%v", applied, err)
	}
}
