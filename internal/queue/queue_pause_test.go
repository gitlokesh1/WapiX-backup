package queue

import (
	"context"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// Admin kataar rok de to worker message nahi uthayega; resume par
// kataar aage badhegi. Send interval bhi setting se badlega.
func TestWorkerPauseResumeAndInterval(t *testing.T) {
	fs := &fakeStore{queued: []*store.Message{
		{ID: "m1", InstanceID: "i1", Kind: "text"},
		{ID: "m2", InstanceID: "i1", Kind: "text"},
	}}
	w := NewWorker(fs, &fakeSender{}, nil, 3*time.Second)
	if w.Interval() != 3*time.Second {
		t.Fatalf("interval = %v, chahiye 3s", w.Interval())
	}
	w.SetInterval(1500 * time.Millisecond)
	if w.Interval() != 1500*time.Millisecond {
		t.Fatalf("interval badla nahi: %v", w.Interval())
	}
	w.SetInterval(0)

	w.SetPaused(true)
	if !w.Paused() {
		t.Fatal("paused true hona chahiye tha")
	}
	w.cycle(context.Background())
	w.drain(context.Background(), "i1")
	if len(fs.sent) != 0 || len(fs.queued) != 2 {
		t.Fatalf("paused par message utha: sent=%v queued=%d", fs.sent, len(fs.queued))
	}

	w.SetPaused(false)
	if w.Paused() {
		t.Fatal("paused false hona chahiye tha")
	}
	w.drain(context.Background(), "i1")
	if len(fs.sent) != 2 {
		t.Fatalf("resume par message jana chahiye tha, sent=%v", fs.sent)
	}
}
