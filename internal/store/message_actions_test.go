package store

// Message cancel/retry tests: status guard bina DB,
// poora badlav asal PostgreSQL par (WAPIX_TEST_DATABASE_URL set
// ho tabhi). DB wala hissa 'cancelled' status wali migration
// maangta hai — bina uske cancel CHECK par rukega.

import (
	"context"
	"os"
	"testing"
	"time"
)

// Guard pakka hai: cancel sirf queued, retry sirf failed/cancelled.
func TestMessageActionGuards(t *testing.T) {
	cases := []struct {
		status        string
		cancel, retry bool
	}{
		{"queued", true, false},
		{"sending", false, false},
		{"sent", false, false},
		{"failed", false, true},
		{"cancelled", false, true},
		{"received", false, false},
		{"", false, false},
		{"QUEUED", false, false},
		{"kuch-bhi", false, false},
	}
	for _, c := range cases {
		if got := CanCancelMessage(c.status); got != c.cancel {
			t.Errorf("CanCancelMessage(%q) = %v, chahiye %v", c.status, got, c.cancel)
		}
		if got := CanRetryMessage(c.status); got != c.retry {
			t.Errorf("CanRetryMessage(%q) = %v, chahiye %v", c.status, got, c.retry)
		}
	}
}

func TestMessageCancelRetryIntegration(t *testing.T) {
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

	customer, err := db.CreateCustomer(ctx, "Cancel Retry Test", "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, customer.ID)
	inst, err := db.CreateInstance(ctx, customer.ID, "Dukaan")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DeleteInstance(ctx, inst.ID) }()

	mirrorStatus := func(queueID string) string {
		t.Helper()
		var status string
		err := db.Pool().QueryRow(ctx,
			`SELECT status FROM chat_messages WHERE queue_message_id = $1`,
			queueID).Scan(&status)
		if err != nil {
			t.Fatalf("chat mirror nahi mila (%s): %v", queueID, err)
		}
		return status
	}
	mustStatus := func(id, want string) *Message {
		t.Helper()
		m, err := db.GetMessage(ctx, id)
		if err != nil {
			t.Fatalf("message padhna fail (%s): %v", id, err)
		}
		if m.Status != want {
			t.Fatalf("message %s status %q, chahiye %q", id, m.Status, want)
		}
		if got := mirrorStatus(id); got != want {
			t.Fatalf("chat mirror %s status %q, chahiye %q", id, got, want)
		}
		return m
	}

	// --- Cancel: queued -> cancelled, dobara cancel nahi ---
	m1, err := db.EnqueueMessage(ctx, inst.ID, "919999999999", "cancel wala")
	if err != nil {
		t.Fatal(err)
	}
	done, err := db.CancelQueuedMessage(ctx, m1.ID)
	if err != nil || !done {
		t.Fatalf("queued cancel hona chahiye tha: done=%v err=%v", done, err)
	}
	mustStatus(m1.ID, "cancelled")
	done, err = db.CancelQueuedMessage(ctx, m1.ID)
	if err != nil || done {
		t.Fatalf("cancelled dobara cancel nahi hona chahiye: done=%v err=%v", done, err)
	}

	// --- Retry: cancelled -> queued, attempts/karan saaf ---
	// Pehle purani nishaniyaan lagao taaki saaf hona dikhe.
	if _, err := db.Pool().Exec(ctx, `
		UPDATE messages SET attempts = 3, fail_reason = 'purana karan',
			next_attempt_at = now() + interval '1 hour'
		WHERE id = $1`, m1.ID); err != nil {
		t.Fatal(err)
	}
	done, err = db.RetryFailedMessage(ctx, m1.ID)
	if err != nil || !done {
		t.Fatalf("cancelled retry hona chahiye tha: done=%v err=%v", done, err)
	}
	m := mustStatus(m1.ID, "queued")
	if m.Attempts != 0 || m.FailReason != "" || m.ClaimedAt != nil {
		t.Fatalf("retry par attempts/karan/lease saaf nahi: %+v", m)
	}
	if m.NextAttemptAt == nil || m.NextAttemptAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("retry par next_attempt_at abhi ka hona chahiye: %+v", m.NextAttemptAt)
	}
	// Queued dobara retry nahi hoga.
	done, err = db.RetryFailedMessage(ctx, m1.ID)
	if err != nil || done {
		t.Fatalf("queued retry nahi hona chahiye: done=%v err=%v", done, err)
	}

	// --- Failed -> retry; sending/sent par cancel/retry nahi ---
	claimed, err := db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != m1.ID {
		t.Fatalf("retry wala message uthna chahiye tha: %+v err=%v", claimed, err)
	}
	done, err = db.CancelQueuedMessage(ctx, m1.ID)
	if err != nil || done {
		t.Fatalf("sending cancel nahi hona chahiye: done=%v err=%v", done, err)
	}
	done, err = db.RetryFailedMessage(ctx, m1.ID)
	if err != nil || done {
		t.Fatalf("sending retry nahi hona chahiye: done=%v err=%v", done, err)
	}
	if err := db.MarkMessageFailed(ctx, m1.ID, "number band hai"); err != nil {
		t.Fatal(err)
	}
	mustStatus(m1.ID, "failed")
	done, err = db.CancelQueuedMessage(ctx, m1.ID)
	if err != nil || done {
		t.Fatalf("failed cancel nahi hona chahiye: done=%v err=%v", done, err)
	}
	done, err = db.RetryFailedMessage(ctx, m1.ID)
	if err != nil || !done {
		t.Fatalf("failed retry hona chahiye tha: done=%v err=%v", done, err)
	}
	m = mustStatus(m1.ID, "queued")
	if m.Attempts != 0 || m.FailReason != "" {
		t.Fatalf("failed retry par attempts/karan saaf nahi: %+v", m)
	}

	// Sent par dono band.
	claimed, err = db.ClaimNextMessage(ctx, inst.ID)
	if err != nil || claimed == nil || claimed.ID != m1.ID {
		t.Fatalf("dobara kataar wala uthna chahiye tha: %+v err=%v", claimed, err)
	}
	if err := db.MarkMessageSent(ctx, m1.ID, "wamid-test"); err != nil {
		t.Fatal(err)
	}
	mustStatus(m1.ID, "sent")
	for _, apply := range []func(context.Context, string) (bool, error){
		db.CancelQueuedMessage, db.RetryFailedMessage,
	} {
		done, err = apply(ctx, m1.ID)
		if err != nil || done {
			t.Fatalf("sent par kaam nahi hona chahiye: done=%v err=%v", done, err)
		}
	}

	// --- Galat / na-mila ID: (false, nil), panic nahi ---
	for _, id := range []string{
		"", "kuch-bhi", "123",
		"00000000-0000-0000-0000-000000000000",
	} {
		for _, apply := range []func(context.Context, string) (bool, error){
			db.CancelQueuedMessage, db.RetryFailedMessage,
		} {
			done, err = apply(ctx, id)
			if err != nil || done {
				t.Fatalf("ID %q par (false,nil) chahiye tha: done=%v err=%v", id, done, err)
			}
		}
	}
}
