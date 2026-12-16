package queue

// Queue retry tests: transient karan par kataar me
// wapas (attempts + backoff), pakke karan par fail, koshish seema,
// sweep, aur mark ke liye alag ctx.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

type scriptedSender struct {
	err       error
	cleaned   []string
	onSend    func()
	sendCalls int
}

func (s *scriptedSender) SendQueued(_ context.Context, _ *store.Message) (string, error) {
	s.sendCalls++
	if s.onSend != nil {
		s.onSend()
	}
	if s.err != nil {
		return "", s.err
	}
	return "wa-1", nil
}
func (s *scriptedSender) CleanupUpload(msg *store.Message) {
	s.cleaned = append(s.cleaned, msg.ID)
}

// disconnected/taiyaar-nahi par message fail nahi, kataar me
// wapas — aur peeche wala message kram todkar aage nahi badhta.
func TestTransientErrorRequeuesAndStopsDrain(t *testing.T) {
	fs := &fakeStore{queued: []*store.Message{
		{ID: "m1", InstanceID: "i1", Kind: "text"},
		{ID: "m2", InstanceID: "i1", Kind: "text"},
	}}
	sender := &scriptedSender{err: errors.New(
		"engine: instance i1 taiyaar nahi hai (connected/logged-in nahi)")}
	nt := &fakeNotifier{}
	w := NewWorker(fs, sender, nt, 0)
	w.drain(context.Background(), "i1")

	if len(fs.failed) != 0 {
		t.Fatalf("transient karan par fail nahi hona chahiye tha: %v", fs.failed)
	}
	if len(fs.requeued) != 1 || fs.requeued[0] != "m1" {
		t.Fatalf("m1 kataar me wapas jana chahiye tha: %v", fs.requeued)
	}
	if sender.sendCalls != 1 {
		t.Fatalf("peeche wala message nahi uthna chahiye tha, send=%d", sender.sendCalls)
	}
	if len(nt.events) != 0 {
		t.Fatalf("retry par message.failed webhook nahi jana chahiye: %v", nt.events)
	}
	if len(fs.queued) != 2 || fs.queued[0].ID != "m1" ||
		fs.queued[0].NextAttemptAt == nil ||
		!fs.queued[0].NextAttemptAt.After(time.Now()) {
		t.Fatalf("wapas gaya message backoff ke saath aage hona chahiye: %+v", fs.queued)
	}
}

// pakka karan (galat number) turant fail + upload safaai + webhook.
func TestPermanentErrorFailsAndCleansUpload(t *testing.T) {
	fs := &fakeStore{queued: []*store.Message{
		{ID: "m1", InstanceID: "i1", Kind: "media", MediaType: "image", MediaPath: "p.jpg"},
	}}
	sender := &scriptedSender{err: errors.New("engine: number \"abc\" galat hai")}
	nt := &fakeNotifier{}
	w := NewWorker(fs, sender, nt, 0)
	w.drain(context.Background(), "i1")

	if len(fs.failed) != 1 || len(fs.requeued) != 0 {
		t.Fatalf("pakka karan fail hona chahiye tha: failed=%v requeued=%v", fs.failed, fs.requeued)
	}
	if len(sender.cleaned) != 1 {
		t.Fatalf("pakke fail par upload file saaf honi chahiye thi: %v", sender.cleaned)
	}
	if len(nt.events) != 1 || nt.events[0] != "message.failed" {
		t.Fatalf("message.failed webhook chahiye tha: %v", nt.events)
	}
}

// koshishon ki seema khatm ho to transient bhi pakka fail.
func TestAttemptsExhaustedFails(t *testing.T) {
	fs := &fakeStore{queued: []*store.Message{
		{ID: "m1", InstanceID: "i1", Kind: "text", Attempts: maxAttempts - 1},
	}}
	sender := &scriptedSender{err: errors.New("connection reset by peer")}
	w := NewWorker(fs, sender, nil, 0)
	w.drain(context.Background(), "i1")
	if len(fs.failed) != 1 || len(fs.requeued) != 0 {
		t.Fatalf("seema khatm par fail hona chahiye tha: failed=%v requeued=%v",
			fs.failed, fs.requeued)
	}
}

func TestTransientClassifierAndBackoff(t *testing.T) {
	transient := []string{
		"engine: instance i1 taiyaar nahi hai (connected/logged-in nahi)",
		"engine: instance i1 ka client nahi hai",
		"connection reset by peer",
		"dial tcp: i/o timeout",
		"engine: message bhejna fail: websocket closed",
		"session: media download fail: EOF",
		"session: media download par server ne 503 diya",
		"koi anjaan gadbad",
	}
	for _, msg := range transient {
		if !isTransientError(errors.New(msg)) {
			t.Errorf("%q transient hona chahiye tha", msg)
		}
	}
	permanent := []string{
		"engine: number \"abc\" galat hai",
		"engine: paane wale ka number khali hai",
		"session: message kind \"xyz\" sahi nahi hai",
		"session: media URL private pate par hai, mana hai",
		"session: media 64 MB se bada hai",
		"session: media download par server ne 404 diya",
		"session: upload file padhna fail: no such file",
	}
	for _, msg := range permanent {
		if isTransientError(errors.New(msg)) {
			t.Errorf("%q pakka karan hona chahiye tha", msg)
		}
	}
	if !isTransientError(context.DeadlineExceeded) {
		t.Error("deadline transient hona chahiye tha")
	}
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute,
		4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, d := range want {
		if got := retryBackoff(i + 1); got != d {
			t.Errorf("retryBackoff(%d) = %s, chahiye %s", i+1, got, d)
		}
	}
}

// Run boot par sweep chalata hai.
func TestRunSweepsOnBoot(t *testing.T) {
	fs := &fakeStore{sweepCh: make(chan struct{}, 1)}
	w := NewWorker(fs, &scriptedSender{}, nil, 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	select {
	case <-fs.sweepCh:
	case <-time.After(2 * time.Second):
		t.Fatal("boot par sweep chalna chahiye tha")
	}
	cancel()
	<-done
}

// bhejte samay ctx band ho jaye tab bhi mark alag ctx se pura ho.
func TestMarkUsesDetachedContext(t *testing.T) {
	fs := &fakeStore{queued: []*store.Message{
		{ID: "m1", InstanceID: "i1", Kind: "text"},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	sender := &scriptedSender{onSend: cancel} // bhejte samay shutdown
	w := NewWorker(fs, sender, nil, 0)
	w.drain(ctx, "i1")
	if len(fs.sent) != 1 {
		t.Fatalf("ctx band hone par bhi sent darj hona chahiye tha: %v", fs.sent)
	}
}

// Instance connected na ho to message uthna hi nahi chahiye —
// warna koshishein "taiyaar nahi" par jal kar message bina asal
// koshish ke pakka fail ho jata. Judte hi kataar aage badhe.
func TestDisconnectedInstanceDoesNotBurnAttempts(t *testing.T) {
	fs := &fakeStore{
		queued: []*store.Message{{ID: "m1", InstanceID: "i1", Kind: "text"}},
		state:  "disconnected",
	}
	w := NewWorker(fs, &fakeSender{}, nil, 0)
	w.drain(context.Background(), "i1")
	if len(fs.sent) != 0 || len(fs.failed) != 0 || len(fs.requeued) != 0 || len(fs.queued) != 1 {
		t.Fatalf("disconnected par message chhua gaya: sent=%v failed=%v requeued=%v queued=%d",
			fs.sent, fs.failed, fs.requeued, len(fs.queued))
	}
	fs.state = "connected"
	w.drain(context.Background(), "i1")
	if len(fs.sent) != 1 {
		t.Fatalf("judne par message jana chahiye tha, sent=%v", fs.sent)
	}
}
