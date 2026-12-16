package engine

// Limits: aane wale media download ki ek-saath seema.
// Seema bhari ho to download kataar me rukta hai aur context
// khatm hone par saaf error deta hai — RAM bina seema nahi bharti.

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

func TestDownloadMediaLimit(t *testing.T) {
	e := testEngine(&fakeDevices{})
	// Client map me hai (download tak baat jaayegi), par seema
	// bhari hone par asal download shuru hi nahi hona chahiye.
	e.clients["inst-1"] = &whatsmeow.Client{}
	ref := &MediaRef{downloadable: &waE2E.ImageMessage{}}

	// Saare slot bhar do.
	filled := 0
	for {
		select {
		case incomingMediaSlots <- struct{}{}:
			filled++
		default:
			goto bhara
		}
	}
bhara:
	if filled == 0 {
		t.Fatal("seema pehle se bhari hai — pichhla test slot chhodna bhool gaya")
	}
	defer func() {
		for i := 0; i < filled; i++ {
			<-incomingMediaSlots
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.DownloadMedia(ctx, "inst-1", ref)
	if err == nil || !strings.Contains(err.Error(), "kataar") {
		t.Fatalf("seema bhari par kataar wala error chahiye tha, mila %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("kataar intezaar context se zyada chala: %v", took)
	}
	if len(incomingMediaSlots) != filled {
		t.Fatalf("slot ginti badal gayi: %d, chahiye %d", len(incomingMediaSlots), filled)
	}
}
