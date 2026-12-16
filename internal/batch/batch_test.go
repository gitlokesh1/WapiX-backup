package batch

// Nakli store/checker/typer par batch engine ke test — asal
// number par kuch nahi jaata. Ghadi millisecond par hai
// (unit), isliye delay/typing/rest wale test bhi turant hain.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/engine"
	"github.com/gitlokesh1/WapiX/internal/store"
)

type fakeStore struct {
	mu         sync.Mutex
	batch      *store.Batch
	recipients []*store.BatchRecipient
	optouts    map[string]bool
	messages   map[string]*store.Message
	enqueued   []store.Message
	seq        int
	// messageStatus kataar wale message ki sthiti tay karta hai;
	// nil ho to har message 'sent' milta hai.
	messageStatus func(msg *store.Message) string
	// onEnqueue har enqueue ke baad chalta hai — pause/cancel
	// beech me lagane ke liye.
	onEnqueue func(n int)
	// Delivery-settings fake state.
	autoDeletes      []*store.BatchAutoDelete
	autoDeleteStatus map[string]string
	sentLog          []sentEntry // seema ginati ke liye
	nowFn            func() time.Time
	// Message-settings fake state.
	links       map[string]string // token -> target
	followups   []*store.BatchFollowupRow
	audits      []string
	childBatch  *store.Batch
	childRecips []store.BatchRecipient
	sentHistory map[string]int // phone -> pichhle bheje (recipient seema)
}

type sentEntry struct {
	instanceID string
	at         time.Time
}

func newFakeStore(bt *store.Batch, recs []store.BatchRecipient) *fakeStore {
	f := &fakeStore{
		batch: bt, optouts: map[string]bool{},
		messages: map[string]*store.Message{},
	}
	for i := range recs {
		r := recs[i]
		r.ID = fmt.Sprintf("rec-%d", i+1)
		r.BatchID = bt.ID
		if r.Status == "" {
			r.Status = "pending"
		}
		f.recipients = append(f.recipients, &r)
	}
	return f
}

func (f *fakeStore) counts() {
	f.batch.Total = len(f.recipients)
	f.batch.Sent, f.batch.Failed, f.batch.Skipped, f.batch.Pending = 0, 0, 0, 0
	for _, r := range f.recipients {
		switch r.Status {
		case "sent":
			f.batch.Sent++
		case "failed":
			f.batch.Failed++
		case "skipped":
			f.batch.Skipped++
		default:
			f.batch.Pending++
		}
	}
}

func (f *fakeStore) ListRunnableBatches(context.Context) ([]store.Batch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batch.Status != "running" && f.batch.Status != "scheduled" {
		return nil, nil
	}
	f.counts()
	return []store.Batch{*f.batch}, nil
}

func (f *fakeStore) GetBatch(_ context.Context, id string) (*store.Batch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batch.ID != id {
		return nil, store.ErrNotFound
	}
	f.counts()
	cp := *f.batch
	return &cp, nil
}

func (f *fakeStore) GetInstance(_ context.Context, id string) (*store.Instance, error) {
	return &store.Instance{ID: id, CustomerID: f.batch.CustomerID, Phone: "919999999999"}, nil
}

func (f *fakeStore) NextBatchRecipient(_ context.Context, batchID string) (*store.BatchRecipient, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	attempted := 0
	var next *store.BatchRecipient
	for _, r := range f.recipients {
		if r.Status == "sent" || r.Status == "failed" {
			attempted++
		}
		if next == nil && r.Status == "sending" {
			next = r
		}
	}
	if next == nil {
		now := time.Now()
		if f.nowFn != nil {
			now = f.nowFn()
		}
		for _, r := range f.recipients {
			if r.Status == "pending" &&
				(r.NextAttemptAt == nil || !r.NextAttemptAt.After(now)) {
				next = r
				break
			}
		}
	}
	if next == nil {
		return nil, attempted, nil
	}
	cp := *next
	return &cp, attempted, nil
}

func (f *fakeStore) find(id string) *store.BatchRecipient {
	for _, r := range f.recipients {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (f *fakeStore) ClaimBatchRecipient(_ context.Context, id, rendered, instanceID, mediaURL, mediaType string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.Status != "pending" {
		return false, nil
	}
	r.Status = "sending"
	r.RenderedText = rendered
	if instanceID != "" {
		r.InstanceID = instanceID
	}
	r.MediaURL, r.MediaType = mediaURL, mediaType
	r.NextAttemptAt = nil
	return true, nil
}

func (f *fakeStore) SetRecipientQueueMessage(_ context.Context, id, messageID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.Status != "sending" {
		return store.ErrNotFound
	}
	r.QueueMessageID = &messageID
	return nil
}

func (f *fakeStore) FinishBatchRecipient(_ context.Context, id, status, errText string, sentAt *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.Status != "sending" {
		return store.ErrNotFound
	}
	r.Status, r.Error, r.SentAt = status, errText, sentAt
	return nil
}

func (f *fakeStore) ResetBatchRecipient(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.Status != "sending" || r.QueueMessageID != nil {
		return false, nil
	}
	r.Status = "pending"
	if r.SeqStep == 0 {
		r.RenderedText = ""
	}
	return true, nil
}

func (f *fakeStore) SkipPendingBatchRecipients(_ context.Context, batchID, errText string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, r := range f.recipients {
		if r.Status == "pending" {
			r.Status, r.Error = "skipped", errText
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) SetBatchStatus(_ context.Context, id string, from []string, to string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, st := range from {
		if f.batch.Status == st {
			f.batch.Status = to
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) CompleteBatchIfDone(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batch.Status != "running" && f.batch.Status != "scheduled" {
		return false, nil
	}
	for _, r := range f.recipients {
		if r.Status == "pending" || r.Status == "sending" {
			return false, nil
		}
	}
	f.batch.Status = "completed"
	f.batch.WaitReason = ""
	return true, nil
}

func (f *fakeStore) IsOptedOut(_ context.Context, _, phone string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.optouts[phone], nil
}

func (f *fakeStore) EnqueueIdempotent(_ context.Context, msg *store.Message) (*store.Message, bool, error) {
	f.mu.Lock()
	// Asal store jaisa vyavhaar: wahi instance+chaabi dobara
	// aaye to purana message replay me milega, naya nahi banega.
	if msg.IdempotencyKey != nil && *msg.IdempotencyKey != "" {
		for _, old := range f.enqueued {
			if old.InstanceID == msg.InstanceID &&
				old.IdempotencyKey != nil &&
				*old.IdempotencyKey == *msg.IdempotencyKey {
				f.mu.Unlock()
				out := old
				return &out, true, nil
			}
		}
	}
	f.seq++
	cp := *msg
	cp.ID = fmt.Sprintf("msg-%d", f.seq)
	cp.Status = "queued"
	f.messages[cp.ID] = &cp
	f.enqueued = append(f.enqueued, cp)
	now := time.Now()
	if f.nowFn != nil {
		now = f.nowFn()
	}
	f.sentLog = append(f.sentLog, sentEntry{instanceID: cp.InstanceID, at: now})
	n := len(f.enqueued)
	hook := f.onEnqueue
	f.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	out := cp
	return &out, false, nil
}

func (f *fakeStore) GetMessage(_ context.Context, id string) (*store.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msg, ok := f.messages[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *msg
	if f.messageStatus != nil {
		cp.Status = f.messageStatus(&cp)
	} else if cp.Status == "queued" {
		cp.Status = "sent"
		now := time.Now()
		if f.nowFn != nil {
			now = f.nowFn()
		}
		cp.SentAt = &now
	}
	if cp.Status == "failed" && cp.FailReason == "" {
		cp.FailReason = "nakli fail karan"
	}
	if cp.Status == "sent" {
		cp.WAMessageID = "wa-" + cp.ID
		if cp.SentAt == nil {
			now := time.Now()
			if f.nowFn != nil {
				now = f.nowFn()
			}
			cp.SentAt = &now
		}
	}
	return &cp, nil
}

func (f *fakeStore) CancelQueuedMessage(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msg, ok := f.messages[id]
	if !ok || msg.Status != "queued" {
		return false, nil
	}
	msg.Status = "cancelled"
	return true, nil
}

func (f *fakeStore) StopBatch(_ context.Context, id, reason string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batch.Status != "running" {
		return false, nil
	}
	f.batch.Status = "stopped"
	f.batch.StopReason = reason
	f.batch.WaitReason = ""
	return true, nil
}

func (f *fakeStore) SetBatchWaitReason(_ context.Context, id, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batch.WaitReason = reason
	return nil
}

func (f *fakeStore) RequeueBatchRecipient(_ context.Context, id string, nextAt time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.Status != "sending" {
		return false, nil
	}
	r.Status = "pending"
	r.Attempts++
	r.NextAttemptAt = &nextAt
	r.QueueMessageID = nil
	r.Error = ""
	return true, nil
}

func (f *fakeStore) AdvanceRecipientSequence(_ context.Context, id string, nextStep int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.Status != "sending" {
		return store.ErrNotFound
	}
	r.SeqStep = nextStep
	r.QueueMessageID = nil
	return nil
}

func (f *fakeStore) InstanceSentSince(_ context.Context, instanceID string, since time.Time) (int, *time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	var oldest *time.Time
	for _, e := range f.sentLog {
		if e.instanceID == instanceID && e.at.After(since) {
			count++
			if oldest == nil || e.at.Before(*oldest) {
				at := e.at
				oldest = &at
			}
		}
	}
	return count, oldest, nil
}

func (f *fakeStore) ScheduleBatchAutoDelete(_ context.Context, ad *store.BatchAutoDelete) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ad.WAMessageID == "" {
		return nil
	}
	// Asal store ka unique index: ek message, ek record.
	for _, old := range f.autoDeletes {
		if old.BatchID == ad.BatchID && old.WAMessageID == ad.WAMessageID {
			return nil
		}
	}
	cp := *ad
	cp.ID = fmt.Sprintf("ad-%d", len(f.autoDeletes)+1)
	f.autoDeletes = append(f.autoDeletes, &cp)
	return nil
}

func (f *fakeStore) DueBatchAutoDeletes(_ context.Context, limit int) ([]store.BatchAutoDelete, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.nowFn != nil {
		now = f.nowFn()
	}
	out := []store.BatchAutoDelete{}
	for _, ad := range f.autoDeletes {
		if ad.DeleteAt.After(now) {
			continue
		}
		out = append(out, *ad)
	}
	return out, nil
}

func (f *fakeStore) FinishBatchAutoDelete(_ context.Context, id, status, errText string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ad := range f.autoDeletes {
		if ad.ID == id {
			// status nakli record me WAMessageID ke saath nahi;
			// DeleteAt bhavishya me dhakelkar due se hata do aur
			// sthiti alag map me rakho.
			ad.DeleteAt = time.Now().Add(100 * 365 * 24 * time.Hour)
			if f.autoDeleteStatus == nil {
				f.autoDeleteStatus = map[string]string{}
			}
			f.autoDeleteStatus[id] = status + ":" + errText
		}
	}
	return nil
}

func (f *fakeStore) RetryBatchAutoDelete(_ context.Context, id string, nextAt time.Time, errText string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ad := range f.autoDeletes {
		if ad.ID == id {
			ad.Attempts++
			ad.DeleteAt = nextAt
		}
	}
	return nil
}

func (f *fakeStore) autoDeleteAttempts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.autoDeletes) == 0 {
		return 0, 0
	}
	return len(f.autoDeletes), f.autoDeletes[0].Attempts
}

func (f *fakeStore) autoDeleteStatusOf(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.autoDeleteStatus[id]
}

func (f *fakeStore) setStatus(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batch.Status = status
}

type fakeChecker struct{ onWA map[string]bool }

func (c *fakeChecker) CheckNumbers(_ context.Context, _ string, phones []string) ([]engine.NumberCheck, error) {
	out := []engine.NumberCheck{}
	for _, p := range phones {
		out = append(out, engine.NumberCheck{Phone: p, IsIn: c.onWA[p]})
	}
	return out, nil
}

type fakeTyper struct {
	mu    sync.Mutex
	calls []string
}

func (t *fakeTyper) SendTyping(_ context.Context, _, to string, composing bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls = append(t.calls, fmt.Sprintf("%s:%v", to, composing))
	return nil
}

func testWorker(f *fakeStore, checker Checker, typer Typer) *Worker {
	w := NewWorker(f, checker, typer, nil, nil)
	w.unit = time.Millisecond
	w.pollInterval = time.Millisecond
	w.randDelay = func(min, max int) int { return min }
	return w
}

func baseBatch(messages []string, settings store.BatchSettings) *store.Batch {
	return &store.Batch{
		ID: "batch-1", CustomerID: "cust-1", InstanceID: "inst-1",
		Status: "running", Messages: messages, Settings: settings,
	}
}

func rec(phone, name string, vars map[string]any) store.BatchRecipient {
	return store.BatchRecipient{Phone: phone, Name: name, Vars: vars, Status: "pending"}
}

// Rotation baari-baari + {{name}}/{{city}} bharna + anjaan var khaali.
func TestRotationAndVars(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{
			"Namaste {{name}}, {{city}} ke liye offer {{missing}}!",
			"Hello {{Name}} ({{phone}}), dusra sandesh",
		}, store.BatchSettings{}),
		[]store.BatchRecipient{
			rec("919111111111", "Asha", map[string]any{"city": "Mathili"}),
			rec("919222222222", "Biren", map[string]any{"City": "Malkangiri"}),
			rec("919333333333", "Chandra", map[string]any{"city": "Odisha", "amount": float64(5000)}),
		})
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})

	if f.batch.Status != "completed" {
		t.Fatalf("batch completed hona chahiye, mila %s", f.batch.Status)
	}
	want := []string{
		"Namaste Asha, Mathili ke liye offer !",
		"Hello Biren (919222222222), dusra sandesh",
		"Namaste Chandra, Odisha ke liye offer !",
	}
	if len(f.enqueued) != len(want) {
		t.Fatalf("enqueue ginati %d, chahiye %d", len(f.enqueued), len(want))
	}
	for i, text := range want {
		if f.enqueued[i].Text != text {
			t.Errorf("message %d: mila %q, chahiye %q", i, f.enqueued[i].Text, text)
		}
	}
	for _, r := range f.recipients {
		if r.Status != "sent" || r.SentAt == nil {
			t.Errorf("recipient %s status %s, sent hona chahiye", r.Phone, r.Status)
		}
	}
}

// Dedupe + galat number + opt-out batch banne par skipped.
func TestPrepareRecipientsDedupeOptoutInvalid(t *testing.T) {
	in := []store.BatchRecipient{
		{Phone: "+91 91111-11111", Name: "Asha"},
		{Phone: "919111111111", Name: "Asha dobara"},
		{Phone: "123", Name: "Galat"},
		{Phone: "919222222222", Name: "Band"},
		{Phone: "919333333333", Name: "Theek"},
	}
	out := PrepareRecipients(in, true, map[string]bool{"919222222222": true})
	want := []struct{ status, err string }{
		{"pending", ""},
		{"skipped", "duplicate"},
		{"skipped", "invalid_phone"},
		{"skipped", "opted_out"},
		{"pending", ""},
	}
	for i, wnt := range want {
		if out[i].Status != wnt.status || out[i].Error != wnt.err {
			t.Errorf("recipient %d: mila %s/%s, chahiye %s/%s",
				i, out[i].Status, out[i].Error, wnt.status, wnt.err)
		}
	}
	if out[0].Phone != "919111111111" {
		t.Errorf("normalize nahi hua: %q", out[0].Phone)
	}
	// Dedupe band ho to dohra number bhi pending.
	out = PrepareRecipients(in[:2], false, nil)
	if out[1].Status != "pending" {
		t.Errorf("dedupe band par dohra pending hona chahiye, mila %s", out[1].Status)
	}
}

// Batch chalte hue STOP (opt-out) aaya number skip hoga, kataar
// me nahi jayega.
func TestOptoutSkipDuringRun(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"sandesh {{name}}"}, store.BatchSettings{}),
		[]store.BatchRecipient{
			rec("919111111111", "Asha", nil),
			rec("919222222222", "Band", nil),
			rec("919333333333", "Chandra", nil),
		})
	f.optouts["919222222222"] = true
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})

	if len(f.enqueued) != 2 {
		t.Fatalf("sirf 2 message jaane chahiye, gaye %d", len(f.enqueued))
	}
	if f.recipients[1].Status != "skipped" || f.recipients[1].Error != "opted_out" {
		t.Errorf("opt-out recipient: %s/%s", f.recipients[1].Status, f.recipients[1].Error)
	}
	// Skipped rotation nahi khata — teesra pehla template hi lega
	// (ek hi template hai, isliye ginati se jaanch).
	if f.batch.Sent != 2 || f.batch.Skipped != 1 || f.batch.Pending != 0 {
		t.Errorf("ginati galat: %+v", f.batch)
	}
}

// check_numbers: WhatsApp par na ho to skipped/not_on_whatsapp.
func TestCheckNumbersSkip(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"sandesh"}, store.BatchSettings{CheckNumbers: true}),
		[]store.BatchRecipient{
			rec("919111111111", "Asha", nil),
			rec("919222222222", "NahiHai", nil),
		})
	checker := &fakeChecker{onWA: map[string]bool{"919111111111": true}}
	w := testWorker(f, checker, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})

	if len(f.enqueued) != 1 || f.recipients[1].Status != "skipped" ||
		f.recipients[1].Error != "not_on_whatsapp" {
		t.Fatalf("check skip galat: enqueued=%d rec=%s/%s",
			len(f.enqueued), f.recipients[1].Status, f.recipients[1].Error)
	}
}

// Pause beech me: agla recipient nahi uthega; resume par batch
// pura hoga.
func TestPauseAndResume(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"sandesh"}, store.BatchSettings{}),
		[]store.BatchRecipient{
			rec("919111111111", "A", nil),
			rec("919222222222", "B", nil),
			rec("919333333333", "C", nil),
		})
	f.onEnqueue = func(n int) {
		if n == 1 {
			f.setStatus("paused")
		}
	}
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if len(f.enqueued) != 1 {
		t.Fatalf("pause ke baad sirf 1 message jaana chahiye, gaye %d", len(f.enqueued))
	}
	if f.recipients[0].Status != "sent" || f.recipients[1].Status != "pending" {
		t.Fatalf("pause sthiti galat: %s, %s", f.recipients[0].Status, f.recipients[1].Status)
	}
	f.onEnqueue = nil
	f.setStatus("running")
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	if f.batch.Status != "completed" || len(f.enqueued) != 3 {
		t.Fatalf("resume ke baad completed + 3 message chahiye: %s, %d",
			f.batch.Status, len(f.enqueued))
	}
}

// Cancel beech me: kataar wala message rokne ki koshish, baaki
// pending skipped/cancelled.
func TestCancelDuringRun(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"sandesh"}, store.BatchSettings{}),
		[]store.BatchRecipient{
			rec("919111111111", "A", nil),
			rec("919222222222", "B", nil),
			rec("919333333333", "C", nil),
		})
	// Kataar wala message 'queued' hi rahega taaki cancel use
	// rok sake.
	f.messageStatus = func(msg *store.Message) string { return msg.Status }
	f.onEnqueue = func(n int) {
		if n == 1 {
			f.setStatus("cancelled")
		}
	}
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})

	if len(f.enqueued) != 1 {
		t.Fatalf("cancel ke baad aur message nahi jaana chahiye, gaye %d", len(f.enqueued))
	}
	for i, r := range f.recipients {
		if r.Status != "skipped" || r.Error != "cancelled" {
			t.Errorf("recipient %d: %s/%s, chahiye skipped/cancelled", i, r.Status, r.Error)
		}
	}
}

// Failed message recipient par failed darj hoga aur rotation
// aage badhega (koshish ginati me aayega).
func TestFailedRecipientAdvancesRotation(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"pehla {{name}}", "dusra {{name}}"}, store.BatchSettings{}),
		[]store.BatchRecipient{
			rec("919111111111", "A", nil),
			rec("919222222222", "B", nil),
		})
	f.messageStatus = func(msg *store.Message) string {
		if msg.ToPhone == "919111111111" {
			return "failed"
		}
		return "sent"
	}
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})

	if f.recipients[0].Status != "failed" || f.recipients[0].Error == "" {
		t.Errorf("pehla failed hona chahiye karan ke saath: %s/%q",
			f.recipients[0].Status, f.recipients[0].Error)
	}
	if len(f.enqueued) != 2 || !strings.HasPrefix(f.enqueued[1].Text, "dusra") {
		t.Errorf("rotation aage nahi badha: %+v", f.enqueued)
	}
	if f.batch.Failed != 1 || f.batch.Sent != 1 {
		t.Errorf("ginati galat: %+v", f.batch)
	}
}

// Typing presence har message se pehle composing, baad me paused.
func TestTypingPresence(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"sandesh"}, store.BatchSettings{TypingSeconds: 2}),
		[]store.BatchRecipient{
			rec("919111111111", "A", nil),
			rec("919222222222", "B", nil),
		})
	typer := &fakeTyper{}
	w := testWorker(f, nil, typer)
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})

	want := []string{
		"919111111111:true", "919111111111:false",
		"919222222222:true", "919222222222:false",
	}
	if strings.Join(typer.calls, ",") != strings.Join(want, ",") {
		t.Errorf("typing calls: mila %v, chahiye %v", typer.calls, want)
	}
}

// Delay har beech wale kadam par, rest batch_size ke baad —
// samay millisecond ghadi par naapa gaya hai.
func TestDelayAndRest(t *testing.T) {
	f := newFakeStore(
		baseBatch([]string{"sandesh"}, store.BatchSettings{
			DelayMinSeconds: 3, DelayMaxSeconds: 9,
			BatchSize: 2, RestSeconds: 20,
		}),
		[]store.BatchRecipient{
			rec("919111111111", "A", nil),
			rec("919222222222", "B", nil),
			rec("919333333333", "C", nil),
		})
	w := testWorker(f, nil, nil)
	delayCalls := 0
	w.randDelay = func(min, max int) int {
		delayCalls++
		if min != 3 || max != 9 {
			t.Errorf("delay seema galat: %d-%d", min, max)
		}
		return min
	}
	start := time.Now()
	w.runBatch(context.Background(), "batch-1", []string{"inst-1"})
	elapsed := time.Since(start)
	// 2 delay (3ms) + 1 rest (20ms) kam se kam.
	if elapsed < 26*time.Millisecond {
		t.Errorf("delay/rest nahi laga: kul %v", elapsed)
	}
	if delayCalls != 2 {
		t.Errorf("delay 2 baar lagna chahiye, laga %d", delayCalls)
	}
	if f.batch.Status != "completed" {
		t.Errorf("batch completed hona chahiye, mila %s", f.batch.Status)
	}
}

func TestEstimateSeconds(t *testing.T) {
	cases := []struct {
		count    int
		settings store.BatchSettings
		want     int
	}{
		{0, store.BatchSettings{TypingSeconds: 5}, 0},
		{1, store.BatchSettings{TypingSeconds: 5, DelayMinSeconds: 10, DelayMaxSeconds: 20}, 5},
		// 10 recipient: typing 10*2=20, delay 9*15=135, rest (9/5)=1*60
		{10, store.BatchSettings{TypingSeconds: 2, DelayMinSeconds: 10, DelayMaxSeconds: 20, BatchSize: 5, RestSeconds: 60}, 215},
		// batch_size 0 = rest nahi
		{3, store.BatchSettings{DelayMinSeconds: 10, DelayMaxSeconds: 10, RestSeconds: 60}, 20},
		// ausat delay aadha ho to upar round
		{2, store.BatchSettings{DelayMinSeconds: 1, DelayMaxSeconds: 2}, 2},
	}
	for _, c := range cases {
		if got := EstimateSeconds(c.count, c.settings); got != c.want {
			t.Errorf("EstimateSeconds(%d, %+v) = %d, chahiye %d",
				c.count, c.settings, got, c.want)
		}
	}
}
