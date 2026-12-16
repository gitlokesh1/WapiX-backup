package batch

// Worker option tests: monthly repeat,
// estimate seema, preset force, followup rok, repeat recovery,
// idempotent enqueue, status auto-delete, quiet recheck,
// check_failed karan, auto-stop audit.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

// Monthly repeat: Jan 31 -> Feb 28 -> Mar 31 (anchor din bacha rahe).
func TestNextRepeatTimeMonthly(t *testing.T) {
	base := time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC)
	rep := store.BatchRepeat{Every: "monthly", Time: "10:00", Timezone: "UTC"}
	next, err := NextRepeatTime(rep, base, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 2, 28, 10, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Fatalf("monthly Feb galat: mila %v chahiye %v", next, want)
	}
	// Anchor din 31 ke saath Feb 28 ke baad Mar 31 aaye.
	rep.Day = 31
	next, err = NextRepeatTime(rep, next, next)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 3, 31, 10, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Fatalf("monthly Mar galat: mila %v chahiye %v", next, want)
	}
	// Leap saal Feb 29.
	rep.Day = 0
	base = time.Date(2028, 1, 31, 10, 0, 0, 0, time.UTC)
	next, err = NextRepeatTime(rep, base, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2028, 2, 29, 10, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Fatalf("monthly leap galat: mila %v chahiye %v", next, want)
	}
}

// Estimate ghanta/din seema aur status ka hisaab rakhe.
func TestEstimateSecondsLimitsAndStatus(t *testing.T) {
	// 250 recipient, hourly 100, ek instance: 2 khidki intezaar.
	if got := EstimateSeconds(250, store.BatchSettings{HourlyLimit: 100}); got != 7200 {
		t.Errorf("hourly estimate galat: %d", got)
	}
	// Rotation 2 instance: capacity 200, 1 khidki.
	if got := EstimateSeconds(250, store.BatchSettings{
		HourlyLimit: 100, InstanceIDs: []string{"a", "b"}}); got != 3600 {
		t.Errorf("rotation estimate galat: %d", got)
	}
	// Daily seema.
	if got := EstimateSeconds(1500, store.BatchSettings{DailyLimit: 1000}); got != 86400 {
		t.Errorf("daily estimate galat: %d", got)
	}
	// Status ek hi baar lagta hai — 100 recipient par bhi typing ek baar.
	if got := EstimateSeconds(100, store.BatchSettings{
		Kind: "status", TypingSeconds: 5,
		DelayMinSeconds: 10, DelayMaxSeconds: 10}); got != 5 {
		t.Errorf("status estimate galat: %d", got)
	}
	// Sequence ke 3 kadam seema me gin-te hain: 40*3=120 > 100.
	if got := EstimateSeconds(40, store.BatchSettings{
		HourlyLimit: 100,
		Sequence: []store.BatchSequenceStep{
			{Type: "text", Text: "a"}, {Type: "text", Text: "b"},
			{Type: "text", Text: "c"}}}); got != 3600 {
		t.Errorf("sequence estimate galat: %d", got)
	}
}

// Preset force purane maan badal de (PATCH preset badlav).
func TestApplyPresetForce(t *testing.T) {
	s := store.BatchSettings{
		Preset: "safe", DelayMinSeconds: 3, DelayMaxSeconds: 8,
		BatchSize: 100, RestSeconds: 120,
	}
	ApplyPresetForce(&s)
	if s.DelayMinSeconds != 30 || s.DelayMaxSeconds != 60 ||
		s.BatchSize != 20 || s.RestSeconds != 600 {
		t.Fatalf("preset force nahi laga: %+v", s)
	}
}

// Followup cancel/quiet/seema par nahi jayega.
func TestFollowupGuards(t *testing.T) {
	mk := func(settings store.BatchSettings, status string) (*fakeStore, *Worker, *store.BatchFollowupRow) {
		bt := baseBatch([]string{"Hi"}, settings)
		bt.Status = status
		f := newFakeStore(bt, []store.BatchRecipient{
			rec("919111111111", "Asha", nil)})
		f.recipients[0].Status = "sent"
		row := &store.BatchFollowupRow{
			ID: "fu-1", BatchID: bt.ID, RecipientID: f.recipients[0].ID,
			CustomerID: bt.CustomerID, InstanceID: bt.InstanceID,
			Phone: "919111111111", Step: 0, Template: "Yaad hai?",
			DueAt: time.Now().Add(-time.Hour), Status: "pending",
			RecipientName: "Asha",
		}
		f.followups = append(f.followups, row)
		return f, testWorker(f, nil, nil), row
	}

	// Cancelled batch: followup cancelled darj ho, jaye nahi.
	f, w, row := mk(store.BatchSettings{}, "cancelled")
	w.stepFollowup(context.Background(), row)
	if row.Status != "cancelled" || len(f.enqueued) != 0 {
		t.Fatalf("cancel par followup gaya: %s %+v", row.Status, f.enqueued)
	}

	// Quiet hours: pending rahe, jaye nahi.
	now := time.Now().UTC()
	quiet := store.BatchSettings{QuietHours: store.BatchQuietHours{
		Enabled: true, StartHour: now.Hour(),
		EndHour: (now.Hour() + 1) % 24, Timezone: "UTC"}}
	f, w, row = mk(quiet, "completed")
	w.stepFollowup(context.Background(), row)
	if row.Status != "pending" || len(f.enqueued) != 0 {
		t.Fatalf("quiet me followup gaya: %s %+v", row.Status, f.enqueued)
	}

	// Ghanta seema poori: pending rahe.
	f, w, row = mk(store.BatchSettings{HourlyLimit: 1}, "completed")
	f.sentLog = append(f.sentLog,
		sentEntry{instanceID: "inst-1", at: time.Now()})
	w.stepFollowup(context.Background(), row)
	if row.Status != "pending" || len(f.enqueued) != 0 {
		t.Fatalf("seema paar followup gaya: %s %+v", row.Status, f.enqueued)
	}

	// Sab saaf ho to followup jaye, idempotency chaabi ke saath.
	f, w, row = mk(store.BatchSettings{}, "completed")
	w.stepFollowup(context.Background(), row)
	if row.Status != "queued" || len(f.enqueued) != 1 {
		t.Fatalf("followup nahi gaya: %s %+v", row.Status, f.enqueued)
	}
	if k := f.enqueued[0].IdempotencyKey; k == nil ||
		*k != "batch-followup:fu-1" {
		t.Fatalf("followup idempotency chaabi galat: %v", k)
	}
}

// Repeat recovery: completed batch jiska repeat nahi bana (copy
// bana tha, repeat baccha nahi) — recovery chakkar bana dega.
func TestRepeatRecoveryAfterCopy(t *testing.T) {
	bt := baseBatch([]string{"Roz ka offer"}, store.BatchSettings{
		Kind:   "text",
		Repeat: store.BatchRepeat{Every: "daily", Time: "09:00", Timezone: "UTC"},
	})
	bt.Status = "completed"
	bt.CreatedAt = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	f := newFakeStore(bt, []store.BatchRecipient{
		{Phone: "919111111111", Name: "Asha", Status: "sent"}})
	// Copy pehle ban chuki hai (repeat setting hati hui) — pehle
	// yahi repeat ko rok deti thi.
	f.childBatch = &store.Batch{
		ID: "batch-copy", ParentBatchID: bt.ID,
		Settings: store.BatchSettings{Kind: "text"},
	}
	w := testWorker(f, nil, nil)
	w.now = func() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) }
	w.processRepeatCandidates(context.Background())
	if f.childBatch == nil || f.childBatch.ID != "batch-child" ||
		f.childBatch.Settings.Repeat.Every != "daily" {
		t.Fatalf("repeat recovery nahi hua: %+v", f.childBatch)
	}
}

// Batch message idempotency chaabi recipient+kadam+koshish se bane.
func TestBatchEnqueueIdempotencyKey(t *testing.T) {
	f := newFakeStore(baseBatch([]string{"Hi {{name}}"}, store.BatchSettings{}),
		[]store.BatchRecipient{rec("919111111111", "Asha", nil)})
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 1 {
		t.Fatalf("ek message jana chahiye: %+v", f.enqueued)
	}
	k := f.enqueued[0].IdempotencyKey
	if k == nil || *k != "batch:rec-1:0:0" {
		t.Fatalf("idempotency chaabi galat: %v", k)
	}
	// Wahi chaabi dobara enqueue ho to naya message nahi bane.
	_, replay, err := f.EnqueueIdempotent(context.Background(), &store.Message{
		InstanceID: "inst-1", ToPhone: "919111111111", Text: "Hi Asha",
		Kind: "text", IdempotencyKey: k,
	})
	if err != nil || !replay || len(f.enqueued) != 1 {
		t.Fatalf("replay nahi hua: replay=%v err=%v enqueued=%d",
			replay, err, len(f.enqueued))
	}
}

// Status auto-delete revoke status@broadcast par jaye.
func TestStatusAutoDeletePhone(t *testing.T) {
	f := newFakeStore(baseBatch(nil, store.BatchSettings{
		Kind:              "status",
		Status:            store.BatchStatusSetting{Type: "text", Text: "Offer"},
		AutoDeleteSeconds: 3600,
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.autoDeletes) != 1 ||
		f.autoDeletes[0].Phone != "status@broadcast" {
		t.Fatalf("status auto-delete pata galat: %+v", f.autoDeletes)
	}
}

// Delay ke beech quiet hours shuru ho to doosra message ruk jaye.
func TestQuietRecheckAfterDelay(t *testing.T) {
	bt := baseBatch([]string{"Hi"}, store.BatchSettings{
		DelayMinSeconds: 12, DelayMaxSeconds: 12,
		QuietHours: store.BatchQuietHours{
			Enabled: true, StartHour: 22, EndHour: 7, Timezone: "UTC"},
	})
	f := newFakeStore(bt, []store.BatchRecipient{
		rec("919111111111", "Asha", nil),
		rec("919222222222", "Biren", nil),
	})
	w := testWorker(f, nil, nil)
	w.unit = 10 * time.Millisecond
	// Ghadi 1000 guna tez: 21:59 se shuru, delay (120ms asal)
	// 120 second nakli samay hai — quiet 22:00 delay ke beech
	// shuru hoga.
	start := time.Now()
	base := time.Date(2026, 12, 15, 21, 59, 0, 0, time.UTC)
	w.now = func() time.Time {
		return base.Add(time.Since(start) * 1000)
	}
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 1 {
		t.Fatalf("quiet me doosra message gaya: %d", len(f.enqueued))
	}
	if f.batch.WaitReason != "quiet_hours" {
		t.Fatalf("wait_reason quiet_hours chahiye, mila %q", f.batch.WaitReason)
	}
	if f.recipients[1].Status != "pending" {
		t.Fatalf("doosra recipient pending rehna chahiye: %s",
			f.recipients[1].Status)
	}
}

type errChecker struct{}

func (errChecker) CheckNumbers(_ context.Context, _ string, _ []string) ([]engine.NumberCheck, error) {
	return nil, errors.New("instance band hai")
}

// Number jaanch fail ho to wait_reason check_failed dikhe.
func TestCheckFailedWaitReason(t *testing.T) {
	bt := baseBatch([]string{"Hi"}, store.BatchSettings{CheckNumbers: true})
	f := newFakeStore(bt, []store.BatchRecipient{
		rec("919111111111", "Asha", nil)})
	w := testWorker(f, errChecker{}, nil)
	// Ek kadam hi chalao (jaanch fail par kadam rukta hai).
	done, err := w.step(context.Background(), bt)
	if err != nil || done {
		t.Fatalf("step galat: done=%v err=%v", done, err)
	}
	if f.batch.WaitReason != "check_failed" {
		t.Fatalf("wait_reason check_failed chahiye, mila %q", f.batch.WaitReason)
	}
	if len(f.enqueued) != 0 {
		t.Fatalf("jaanch fail par message gaya: %+v", f.enqueued)
	}
}

// Auto-stop audit me darj ho.
func TestAutoStopAudit(t *testing.T) {
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{
		AutoStopFailPercent: 50, AutoStopMinSent: 2,
	})
	f := newFakeStore(bt, []store.BatchRecipient{
		rec("919111111111", "A", nil), rec("919222222222", "B", nil),
		rec("919333333333", "C", nil),
	})
	f.messageStatus = func(msg *store.Message) string { return "failed" }
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "stopped" {
		t.Fatalf("stopped chahiye, mila %s", f.batch.Status)
	}
	found := false
	for _, a := range f.audits {
		if a == "auto_stopped" {
			found = true
		}
	}
	if !found || !strings.Contains(f.batch.StopReason, "auto_stop") {
		t.Fatalf("auto-stop audit nahi: %v karan %q", f.audits, f.batch.StopReason)
	}
}
