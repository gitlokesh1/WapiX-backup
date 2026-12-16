package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// Nakli store — kataar ke message ek-ek karke deta hai.
type fakeStore struct {
	queued   []*store.Message
	sent     []string
	failed   []string
	requeued []string
	swept    int
	sweepCh  chan struct{}
	claimErr error
	// customer subscription jaanch ke liye hai; nil ho to active.
	customer *store.Customer
	// state instance ki sthiti hai; khali ho to connected.
	state string
}

func (f *fakeStore) ListQueuedInstanceIDs(context.Context) ([]string, error) {
	if len(f.queued) == 0 {
		return nil, nil
	}
	return []string{f.queued[0].InstanceID}, nil
}
func (f *fakeStore) ClaimNextMessage(_ context.Context, instanceID string) (*store.Message, error) {
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	for i, m := range f.queued {
		if m.InstanceID == instanceID {
			// Head-of-line: sabse purana ruka ho to peeche wala
			// nahi uth-ta (store wala hi niyam).
			if m.NextAttemptAt != nil && time.Now().Before(*m.NextAttemptAt) {
				return nil, nil
			}
			f.queued = append(f.queued[:i], f.queued[i+1:]...)
			m.Status = "sending"
			m.Attempts++
			return m, nil
		}
	}
	return nil, nil
}
func (f *fakeStore) RequeueMessage(_ context.Context, id, reason string, nextAttemptAt time.Time) error {
	f.requeued = append(f.requeued, id)
	// Asal store ki tarah message kataar ke aage wapas.
	f.queued = append([]*store.Message{{
		ID: id, InstanceID: "i1", Kind: "text", Status: "queued",
		FailReason: reason, NextAttemptAt: &nextAttemptAt, Attempts: 1,
	}}, f.queued...)
	return nil
}
func (f *fakeStore) SweepStuckSending(_ context.Context, _ time.Duration) (int64, error) {
	f.swept++
	if f.sweepCh != nil {
		select {
		case f.sweepCh <- struct{}{}:
		default:
		}
	}
	return 0, nil
}
func (f *fakeStore) MarkMessageSent(_ context.Context, id, _ string) error {
	f.sent = append(f.sent, id)
	return nil
}
func (f *fakeStore) MarkMessageFailed(_ context.Context, id, _ string) error {
	f.failed = append(f.failed, id)
	return nil
}
func (f *fakeStore) GetInstance(_ context.Context, id string) (*store.Instance, error) {
	state := f.state
	if state == "" {
		state = "connected"
	}
	return &store.Instance{ID: id, CustomerID: "c1", State: state}, nil
}
func (f *fakeStore) GetCustomer(_ context.Context, id string) (*store.Customer, error) {
	if f.customer != nil {
		return f.customer, nil
	}
	return &store.Customer{ID: id, SubscriptionStatus: "active"}, nil
}

type fakeSender struct{ failIDs map[string]bool }

func (s *fakeSender) SendQueued(_ context.Context, msg *store.Message) (string, error) {
	if s.failIDs[msg.ID] {
		return "", errors.New("paane wale ka number galat hai")
	}
	return "wa-" + msg.ID, nil
}

type fakeNotifier struct{ events []string }

func (n *fakeNotifier) Dispatch(_ string, event string, _ any) {
	n.events = append(n.events, event)
}

func TestDrainSendsInOrderAndMarks(t *testing.T) {
	fs := &fakeStore{queued: []*store.Message{
		{ID: "m1", InstanceID: "i1", Kind: "text"},
		{ID: "m2", InstanceID: "i1", Kind: "text"},
		{ID: "m3", InstanceID: "i1", Kind: "text"},
	}}
	nt := &fakeNotifier{}
	w := NewWorker(fs, &fakeSender{failIDs: map[string]bool{"m2": true}}, nt, 0)
	w.drain(context.Background(), "i1")
	if len(fs.sent) != 2 || fs.sent[0] != "m1" || fs.sent[1] != "m3" {
		t.Fatalf("sent galat hai: %v", fs.sent)
	}
	if len(fs.failed) != 1 || fs.failed[0] != "m2" {
		t.Fatalf("failed galat hai: %v", fs.failed)
	}
	want := []string{"message.sent", "message.failed", "message.sent"}
	if len(nt.events) != len(want) {
		t.Fatalf("webhook event galat: %v", nt.events)
	}
	for i := range want {
		if nt.events[i] != want[i] {
			t.Fatalf("webhook event %d = %s, chahiye %s", i, nt.events[i], want[i])
		}
	}
}

func TestDrainEmptyQueue(t *testing.T) {
	fs := &fakeStore{}
	w := NewWorker(fs, &fakeSender{}, nil, 0)
	w.drain(context.Background(), "i1") // atakna nahi chahiye
	if len(fs.sent) != 0 || len(fs.failed) != 0 {
		t.Fatal("khaali kataar me kuch nahi hona chahiye tha")
	}
}

func TestWaitInterval(t *testing.T) {
	w := NewWorker(&fakeStore{}, &fakeSender{}, nil, 50*time.Millisecond)
	if !w.waitInterval(context.Background(), "i1") {
		t.Fatal("pehli baar antar nahi lagna chahiye")
	}
	w.lastSent["i1"] = time.Now()
	start := time.Now()
	if !w.waitInterval(context.Background(), "i1") {
		t.Fatal("antar ke baad aage badhna chahiye tha")
	}
	if time.Since(start) < 40*time.Millisecond {
		t.Fatal("antar ka intezaar nahi hua")
	}
	// ctx band ho to turant lautna chahiye.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.lastSent["i1"] = time.Now()
	if w.waitInterval(ctx, "i1") {
		t.Fatal("ctx band par false chahiye tha")
	}
}

// Suspended/cancelled (ya grace khatm) par kataar wala message
// nahi jana chahiye, aur fail bhi nahi hona chahiye — kataar me
// ruka rahe taaki subscription chaalu hone par ja sake.
func TestDrainBlockedBySubscription(t *testing.T) {
	old := time.Now().AddDate(0, 0, -30) // grace bhi khatm
	cases := []struct {
		name     string
		customer *store.Customer
	}{
		{"suspended", &store.Customer{ID: "c1", SubscriptionStatus: "suspended"}},
		{"cancelled", &store.Customer{ID: "c1", SubscriptionStatus: "cancelled"}},
		{"grace khatm", &store.Customer{ID: "c1", SubscriptionStatus: "active",
			SubscriptionEndsAt: &old}},
	}
	for _, c := range cases {
		fs := &fakeStore{
			queued:   []*store.Message{{ID: "m1", InstanceID: "i1", Kind: "text"}},
			customer: c.customer,
		}
		nt := &fakeNotifier{}
		w := NewWorker(fs, &fakeSender{}, nt, 0)
		w.drain(context.Background(), "i1")
		if len(fs.sent) != 0 || len(fs.failed) != 0 || len(nt.events) != 0 {
			t.Fatalf("%s: message gaya/fail hua — sent=%v failed=%v events=%v",
				c.name, fs.sent, fs.failed, nt.events)
		}
		if len(fs.queued) != 1 {
			t.Fatalf("%s: message kataar me ruka rehna chahiye tha, queued=%d",
				c.name, len(fs.queued))
		}
	}
	// Grace chal rahi ho to bhejna chalna chahiye.
	past := time.Now().AddDate(0, 0, -2)
	fs := &fakeStore{
		queued: []*store.Message{{ID: "m1", InstanceID: "i1", Kind: "text"}},
		customer: &store.Customer{ID: "c1", SubscriptionStatus: "active",
			SubscriptionEndsAt: &past},
	}
	w := NewWorker(fs, &fakeSender{}, nil, 0)
	w.drain(context.Background(), "i1")
	if len(fs.sent) != 1 {
		t.Fatalf("grace me message jana chahiye tha, sent=%v", fs.sent)
	}
}
