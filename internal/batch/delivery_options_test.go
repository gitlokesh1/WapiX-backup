package batch

// Delivery-option tests — nakli store/revoker par, asal number par
// kuch nahi jaata. Ghadi w.now se bandhi hai taaki schedule/
// quiet/seema bina asal intezaar ke jaanche ja sakein.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

type fakeRevoker struct {
	mu    sync.Mutex
	calls []string
	fail  bool
}

func (r *fakeRevoker) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.calls...)
}

func (r *fakeRevoker) RevokeMessage(_ context.Context, instanceID, to, waID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fmt.Sprintf("%s|%s|%s", instanceID, to, waID))
	if r.fail {
		return fmt.Errorf("nakli revoke fail")
	}
	return nil
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func deliveryWorker(f *fakeStore, revoker Revoker, clock *testClock) *Worker {
	w := NewWorker(f, nil, nil, revoker, nil)
	w.unit = time.Millisecond
	w.pollInterval = time.Millisecond
	w.randDelay = func(min, max int) int { return min }
	if clock != nil {
		w.now = clock.now
		f.nowFn = clock.now
	}
	return w
}

func threeRecs() []store.BatchRecipient {
	return []store.BatchRecipient{
		rec("919111111111", "A", nil),
		rec("919222222222", "B", nil),
		rec("919333333333", "C", nil),
	}
}

// Schedule: samay se pehle batch nahi chalega (status scheduled),
// samay aate hi chalega.
func TestScheduledBatchWaits(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	at := clock.now().Add(time.Hour)
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{})
	bt.Status = "scheduled"
	bt.ScheduledAt = &at
	f := newFakeStore(bt, threeRecs())
	w := deliveryWorker(f, nil, clock)

	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 0 || f.batch.Status != "scheduled" {
		t.Fatalf("samay se pehle chala: enqueued=%d status=%s", len(f.enqueued), f.batch.Status)
	}
	clock.set(at.Add(time.Minute))
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" || len(f.enqueued) != 3 {
		t.Fatalf("samay ke baad completed + 3 chahiye: %s, %d", f.batch.Status, len(f.enqueued))
	}
}

// Quiet hours: band samay me rukega (wait_reason darj), khulte
// hi chalega. 22 -> 7 aadhi raat paar wala roop.
func TestQuietHours(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	clock := &testClock{t: time.Date(2026, 12, 15, 23, 30, 0, 0, loc)} // raat 11:30
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{
		QuietHours: store.BatchQuietHours{
			Enabled: true, StartHour: 22, EndHour: 7, Timezone: "Asia/Kolkata",
		},
	})
	f := newFakeStore(bt, threeRecs())
	w := deliveryWorker(f, nil, clock)

	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 0 {
		t.Fatalf("quiet hours me message gaya: %d", len(f.enqueued))
	}
	if f.batch.WaitReason != "quiet_hours" {
		t.Fatalf("wait_reason quiet_hours chahiye, mila %q", f.batch.WaitReason)
	}
	clock.set(time.Date(2026, 12, 16, 7, 5, 0, 0, loc))
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" || len(f.enqueued) != 3 {
		t.Fatalf("quiet ke baad completed chahiye: %s, %d", f.batch.Status, len(f.enqueued))
	}
	if f.batch.WaitReason != "" {
		t.Errorf("wait_reason saaf hona chahiye, mila %q", f.batch.WaitReason)
	}
}

// Ghanta seema instance-wise: seema 2, teesra rukega; purane
// message khidki se bahar hote hi chalega.
func TestHourlyLimit(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{HourlyLimit: 2})
	f := newFakeStore(bt, threeRecs())
	w := deliveryWorker(f, nil, clock)

	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 2 || f.batch.Status != "running" {
		t.Fatalf("seema par 2 bhejkar rukna chahiye: enqueued=%d status=%s",
			len(f.enqueued), f.batch.Status)
	}
	if f.batch.WaitReason != "hourly_limit" {
		t.Fatalf("wait_reason hourly_limit chahiye, mila %q", f.batch.WaitReason)
	}
	clock.set(clock.now().Add(61 * time.Minute))
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" || len(f.enqueued) != 3 {
		t.Fatalf("khidki khulne par completed chahiye: %s, %d", f.batch.Status, len(f.enqueued))
	}
}

// Din seema bhi waisi hi.
func TestDailyLimit(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{DailyLimit: 1})
	f := newFakeStore(bt, threeRecs()[:2])
	w := deliveryWorker(f, nil, clock)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 1 || f.batch.WaitReason != "daily_limit" {
		t.Fatalf("din seema: enqueued=%d wait=%q", len(f.enqueued), f.batch.WaitReason)
	}
	clock.set(clock.now().Add(25 * time.Hour))
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" || len(f.enqueued) != 2 {
		t.Fatalf("din ke baad completed chahiye: %s, %d", f.batch.Status, len(f.enqueued))
	}
}

// Preset khali delay/batch/rest bharata hai, di hui setting
// nahi badalta.
func TestApplyPreset(t *testing.T) {
	s := store.BatchSettings{Preset: "safe"}
	ApplyPreset(&s)
	if s.DelayMinSeconds != 30 || s.DelayMaxSeconds != 60 ||
		s.BatchSize != 20 || s.RestSeconds != 600 {
		t.Errorf("safe preset galat: %+v", s)
	}
	s = store.BatchSettings{Preset: "fast", DelayMinSeconds: 1, DelayMaxSeconds: 2,
		BatchSize: 5}
	ApplyPreset(&s)
	if s.DelayMinSeconds != 1 || s.BatchSize != 5 || s.RestSeconds != 120 {
		t.Errorf("di hui setting badal gayi: %+v", s)
	}
	s = store.BatchSettings{Preset: ""}
	ApplyPreset(&s)
	if s.DelayMaxSeconds != 0 || s.BatchSize != 0 {
		t.Errorf("khali preset par kuch bhara: %+v", s)
	}
}

// Number rotation: recipient baari-baari instance se; ek
// instance ki seema poori ho to agla number chalega.
func TestInstanceRotation(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	bt := baseBatch([]string{"sandesh {{name}}"}, store.BatchSettings{
		InstanceIDs: []string{"inst-1", "inst-2"},
	})
	bt.InstanceIDs = []string{"inst-1", "inst-2"}
	recs := append(threeRecs(), rec("919444444444", "D", nil))
	f := newFakeStore(bt, recs)
	w := deliveryWorker(f, nil, clock)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1", "inst-2"})
	want := []string{"inst-1", "inst-2", "inst-1", "inst-2"}
	for i, inst := range want {
		if f.enqueued[i].InstanceID != inst {
			t.Errorf("recipient %d instance %s, chahiye %s", i, f.enqueued[i].InstanceID, inst)
		}
		if f.recipients[i].InstanceID != inst {
			t.Errorf("report me instance darj nahi: %q", f.recipients[i].InstanceID)
		}
	}
}

func TestRotationSkipsLimitedInstance(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{
		InstanceIDs: []string{"inst-1", "inst-2"}, HourlyLimit: 1,
	})
	bt.InstanceIDs = []string{"inst-1", "inst-2"}
	f := newFakeStore(bt, threeRecs())
	w := deliveryWorker(f, nil, clock)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1", "inst-2"})
	// Har instance se 1-1, teesra dono seema par ruka.
	if len(f.enqueued) != 2 {
		t.Fatalf("2 message jaane chahiye, gaye %d", len(f.enqueued))
	}
	if f.enqueued[0].InstanceID == f.enqueued[1].InstanceID {
		t.Errorf("dono ek hi instance se gaye: %s", f.enqueued[0].InstanceID)
	}
}

// Media rotation (media_urls) + caption rotation + link rotation.
func TestMediaAndLinkRotation(t *testing.T) {
	bt := baseBatch([]string{
		"Offer {{name}}: {{link}}",
		" Dusra {{name}}: {{link}}",
	}, store.BatchSettings{
		MediaURLs: []string{
			"https://example.com/a.jpg",
			"https://example.com/b.mp4",
		},
		Links: []string{"https://example.com/x", "https://example.com/y"},
	})
	f := newFakeStore(bt, threeRecs())
	w := deliveryWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 3 {
		t.Fatalf("3 media message chahiye, gaye %d", len(f.enqueued))
	}
	checks := []struct{ kind, mediaType, url, text string }{
		{"media", "image", "https://example.com/a.jpg", "Offer A: https://example.com/x"},
		{"media", "video", "https://example.com/b.mp4", " Dusra B: https://example.com/y"},
		{"media", "image", "https://example.com/a.jpg", "Offer C: https://example.com/x"},
	}
	for i, c := range checks {
		m := f.enqueued[i]
		if m.Kind != c.kind || m.MediaType != c.mediaType ||
			m.MediaURL != c.url || m.Text != c.text {
			t.Errorf("message %d: %+v, chahiye %+v", i, m, c)
		}
	}
}

// Ek media, caption_rotation band: caption pehla template hi.
func TestMediaCaptionRotationOff(t *testing.T) {
	bt := baseBatch([]string{"pehla {{name}}", "dusra {{name}}"},
		store.BatchSettings{Media: store.BatchMedia{
			Type: "image", URL: "https://example.com/a.jpg",
			CaptionRotation: false,
		}})
	f := newFakeStore(bt, threeRecs()[:2])
	w := deliveryWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	for i, m := range f.enqueued {
		if !strings.HasPrefix(m.Text, "pehla") {
			t.Errorf("message %d caption %q, pehla template chahiye", i, m.Text)
		}
	}
}

// Sequence: ek recipient ko gap ke saath kai message, kram se.
func TestSequence(t *testing.T) {
	bt := baseBatch(nil, store.BatchSettings{
		Sequence: []store.BatchSequenceStep{
			{Type: "text", Text: "Namaste {{name}}"},
			{Type: "media", MediaURL: "https://example.com/p.jpg",
				Text: "photo {{name}}", GapSeconds: 5},
			{Type: "text", Text: "aakhri {{link}}", GapSeconds: 5},
		},
		Links: []string{"https://example.com/z"},
	})
	f := newFakeStore(bt, threeRecs()[:2])
	w := deliveryWorker(f, nil, nil)
	start := time.Now()
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" || len(f.enqueued) != 6 {
		t.Fatalf("completed + 6 message chahiye: %s, %d", f.batch.Status, len(f.enqueued))
	}
	// Gap 5ms x 4 baar (har recipient ke 2 gap) kam se kam.
	if time.Since(start) < 20*time.Millisecond {
		t.Errorf("sequence gap nahi laga: %v", time.Since(start))
	}
	wantTexts := []string{"Namaste A", "photo A", "aakhri https://example.com/z",
		"Namaste B", "photo B", "aakhri https://example.com/z"}
	for i, want := range wantTexts {
		if f.enqueued[i].Text != want {
			t.Errorf("message %d %q, chahiye %q", i, f.enqueued[i].Text, want)
		}
	}
	if f.enqueued[1].Kind != "media" || f.enqueued[1].MediaType != "image" {
		t.Errorf("sequence media kadam galat: %+v", f.enqueued[1])
	}
}

// Sequence beech me restart: seq_step DB me hai, wahin se aage
// badhega — pehle kadam dobara nahi jayega.
func TestSequenceResumeAfterRestart(t *testing.T) {
	bt := baseBatch(nil, store.BatchSettings{
		Sequence: []store.BatchSequenceStep{
			{Type: "text", Text: "pehla"},
			{Type: "text", Text: "dusra"},
		},
	})
	r := rec("919111111111", "A", nil)
	r.Status = "sending"
	r.SeqStep = 1
	r.InstanceID = "inst-1"
	f := newFakeStore(bt, []store.BatchRecipient{r})
	w := deliveryWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 1 || f.enqueued[0].Text != "dusra" {
		t.Fatalf("sirf dusra kadam jaana chahiye: %+v", f.enqueued)
	}
	if f.batch.Status != "completed" {
		t.Errorf("completed chahiye, mila %s", f.batch.Status)
	}
}

// Auto-delete: sent ke baad record banta hai, samay par revoke
// hota hai; revoke fail ho to retry darj hota hai.
func TestAutoDelete(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{AutoDeleteSeconds: 60})
	f := newFakeStore(bt, threeRecs()[:1])
	revoker := &fakeRevoker{}
	w := deliveryWorker(f, revoker, clock)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.autoDeletes) != 1 {
		t.Fatalf("auto-delete record 1 chahiye, mila %d", len(f.autoDeletes))
	}
	ad := f.autoDeletes[0]
	if ad.WAMessageID != "wa-msg-1" || ad.Phone != "919111111111" ||
		!ad.DeleteAt.Equal(clock.now().Add(60*time.Millisecond)) {
		t.Fatalf("auto-delete record galat: %+v", ad)
	}
	// Samay se pehle revoke nahi.
	w.processAutoDeletes(context.Background())
	time.Sleep(20 * time.Millisecond)
	if len(revoker.snapshot()) != 0 {
		t.Fatalf("samay se pehle revoke hua: %v", revoker.snapshot())
	}
	clock.set(clock.now().Add(time.Second))
	w.processAutoDeletes(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for len(revoker.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(revoker.snapshot()) != 1 ||
		revoker.snapshot()[0] != "inst-1|919111111111|wa-msg-1" {
		t.Fatalf("revoke call galat: %v", revoker.snapshot())
	}
	deadline = time.Now().Add(2 * time.Second)
	for f.autoDeleteStatusOf(ad.ID) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := f.autoDeleteStatusOf(ad.ID); got != "done:" {
		t.Errorf("auto-delete sthiti done chahiye, mili %q", got)
	}
}

func TestAutoDeleteRetryOnFail(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{AutoDeleteSeconds: 1})
	f := newFakeStore(bt, threeRecs()[:1])
	revoker := &fakeRevoker{fail: true}
	w := deliveryWorker(f, revoker, clock)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	clock.set(clock.now().Add(time.Second))
	w.processAutoDeletes(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for len(revoker.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		n, attempts := f.autoDeleteAttempts()
		if n == 1 && attempts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fail par retry darj hona chahiye: records=%d attempts=%d", n, attempts)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Retry: fail recipient retry_delay ke baad dobara, wahi text;
// retry khatm ho to failed darj.
func TestRetryThenSuccess(t *testing.T) {
	bt := baseBatch([]string{"sandesh {{name}}"}, store.BatchSettings{
		RetryCount: 2, RetryDelaySeconds: 1,
	})
	f := newFakeStore(bt, threeRecs()[:1])
	attempts := 0
	f.messageStatus = func(msg *store.Message) string {
		attempts++
		if attempts == 1 {
			return "failed"
		}
		return "sent"
	}
	w := deliveryWorker(f, nil, nil)
	// Retry delay 1ms (unit) — runBatch deferred par rukega,
	// dusra chakkar due hone par pura karega.
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	time.Sleep(5 * time.Millisecond)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.recipients[0].Status != "sent" || f.recipients[0].Attempts != 1 {
		t.Fatalf("retry ke baad sent + attempts 1 chahiye: %s/%d",
			f.recipients[0].Status, f.recipients[0].Attempts)
	}
	if len(f.enqueued) != 2 || f.enqueued[0].Text != f.enqueued[1].Text {
		t.Errorf("retry me wahi text jaana chahiye: %+v", f.enqueued)
	}
}

func TestRetryExhausted(t *testing.T) {
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{
		RetryCount: 1, RetryDelaySeconds: 0,
	})
	f := newFakeStore(bt, threeRecs()[:1])
	f.messageStatus = func(msg *store.Message) string { return "failed" }
	w := deliveryWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.recipients[0].Status != "failed" || len(f.enqueued) != 2 {
		t.Fatalf("1 retry ke baad failed + 2 koshish chahiye: %s, %d",
			f.recipients[0].Status, len(f.enqueued))
	}
	if f.batch.Status != "completed" {
		t.Errorf("completed chahiye, mila %s", f.batch.Status)
	}
}

// Auto-stop: fail percent seema paar hote hi status stopped +
// karan, pending bache rahenge (resume mumkin).
func TestAutoStop(t *testing.T) {
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{
		AutoStopFailPercent: 50, AutoStopMinSent: 2,
	})
	recs := append(threeRecs(), rec("919444444444", "D", nil))
	f := newFakeStore(bt, recs)
	f.messageStatus = func(msg *store.Message) string { return "failed" }
	w := deliveryWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "stopped" {
		t.Fatalf("stopped chahiye, mila %s", f.batch.Status)
	}
	if !strings.Contains(f.batch.StopReason, "auto_stop_fail_percent") {
		t.Errorf("stop karan darj nahi: %q", f.batch.StopReason)
	}
	if len(f.enqueued) != 2 {
		t.Errorf("min_sent 2 ke baad rukna chahiye, gaye %d", len(f.enqueued))
	}
	pending := 0
	for _, r := range f.recipients {
		if r.Status == "pending" {
			pending++
		}
	}
	if pending != 2 {
		t.Errorf("2 pending bache rehne chahiye, mile %d", pending)
	}
}

// Auto-stop percent seema ke neeche na ruke.
func TestAutoStopNotTriggered(t *testing.T) {
	bt := baseBatch([]string{"sandesh"}, store.BatchSettings{
		AutoStopFailPercent: 60, AutoStopMinSent: 2,
	})
	f := newFakeStore(bt, threeRecs())
	f.messageStatus = func(msg *store.Message) string {
		if msg.ToPhone == "919111111111" {
			return "failed"
		}
		return "sent"
	}
	w := deliveryWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" {
		t.Errorf("completed chahiye, mila %s (%s)", f.batch.Status, f.batch.StopReason)
	}
}

func TestQuietUntilWrap(t *testing.T) {
	q := store.BatchQuietHours{Enabled: true, StartHour: 22, EndHour: 7, Timezone: "UTC"}
	in, until := QuietUntil(q, time.Date(2026, 12, 15, 23, 0, 0, 0, time.UTC))
	if !in || until.Hour() != 7 || until.Day() != 16 {
		t.Errorf("raat 11 baje quiet + subah 7 tak chahiye: %v %v", in, until)
	}
	in, _ = QuietUntil(q, time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC))
	if in {
		t.Error("dopahar quiet nahi hona chahiye")
	}
	q2 := store.BatchQuietHours{Enabled: true, StartHour: 13, EndHour: 15, Timezone: "UTC"}
	in, until = QuietUntil(q2, time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC))
	if !in || until.Hour() != 15 {
		t.Errorf("13-15 quiet chahiye: %v %v", in, until)
	}
}
