package batch

// Message-option tests on a fake store — asal number par kuch nahi jaata.

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/gitlokesh1/WapiX/internal/store"
)

// --- fakeStore message-option methods ---

func (f *fakeStore) CreateBatch(_ context.Context, bt *store.Batch, recipients []store.BatchRecipient) (*store.Batch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *bt
	cp.ID = "batch-child"
	if bt.Settings.RequireApproval {
		cp.Status = "awaiting_approval"
	} else if bt.ScheduledAt != nil && bt.ScheduledAt.After(time.Now()) {
		cp.Status = "scheduled"
	} else {
		cp.Status = "running"
	}
	f.childBatch = &cp
	f.childRecips = append([]store.BatchRecipient{}, recipients...)
	out := cp
	return &out, nil
}

func (f *fakeStore) ListBatchRecipients(_ context.Context, batchID string) ([]store.BatchRecipient, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []store.BatchRecipient{}
	for _, r := range f.recipients {
		out = append(out, *r)
	}
	return out, nil
}

func (f *fakeStore) SetRecipientVariant(_ context.Context, id, variant string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.find(id); r != nil {
		r.Variant = variant
	}
	return nil
}

func (f *fakeStore) CountBatchSendsToPhone(_ context.Context, _, phone string, _ time.Time, _ string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.sentHistory[phone]
	for _, r := range f.recipients {
		if r.Phone == phone && r.Status == "sent" {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) HasRepeatChild(_ context.Context, parentID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Asal store jaisa: copy (repeat setting hati hui) repeat
	// baccha nahi hai.
	return f.childBatch != nil && f.childBatch.ParentBatchID == parentID &&
		f.childBatch.Settings.Repeat.Every != "", nil
}

func (f *fakeStore) ListRepeatCandidateBatches(_ context.Context, _ int) ([]store.Batch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batch.Status != "completed" || f.batch.Settings.Repeat.Every == "" {
		return nil, nil
	}
	if f.childBatch != nil && f.childBatch.ParentBatchID == f.batch.ID &&
		f.childBatch.Settings.Repeat.Every != "" {
		return nil, nil
	}
	for _, a := range f.audits {
		if a == "repeat_scheduled" {
			return nil, nil
		}
	}
	f.counts()
	return []store.Batch{*f.batch}, nil
}

func (f *fakeStore) AddBatchAudit(_ context.Context, _, _, action string, _ map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, action)
	return nil
}

func (f *fakeStore) CreateBatchLink(_ context.Context, token, _, _, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.links == nil {
		f.links = map[string]string{}
	}
	f.links[token] = target
	return nil
}

func (f *fakeStore) ScheduleBatchFollowup(_ context.Context, row *store.BatchFollowupRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, old := range f.followups {
		if old.RecipientID == row.RecipientID && old.Step == row.Step {
			return nil
		}
	}
	cp := *row
	cp.ID = "fu-" + row.RecipientID + "-" + string(rune('0'+row.Step))
	cp.Status = "pending"
	// Render ke liye recipient naam/vars bhar do (asal store join
	// se laata hai).
	if r := f.find(row.RecipientID); r != nil {
		cp.RecipientName = r.Name
		cp.Vars = r.Vars
	}
	cp.Links = f.batch.Settings.Links
	f.followups = append(f.followups, &cp)
	return nil
}

func (f *fakeStore) DueBatchFollowups(_ context.Context, limit int) ([]store.BatchFollowupRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.nowFn != nil {
		now = f.nowFn()
	}
	out := []store.BatchFollowupRow{}
	for _, row := range f.followups {
		if (row.Status == "pending" && !row.DueAt.After(now)) ||
			row.Status == "queued" {
			out = append(out, *row)
		}
	}
	return out, nil
}

func (f *fakeStore) MarkFollowupQueued(_ context.Context, id, messageID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.followups {
		if row.ID == id && row.Status == "pending" {
			row.Status = "queued"
			row.QueueMessageID = &messageID
			return nil
		}
	}
	return store.ErrNotFound
}

func (f *fakeStore) FinishBatchFollowup(_ context.Context, id, status, errText string, sentAt *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.followups {
		if row.ID == id {
			row.Status, row.Error, row.SentAt = status, errText, sentAt
		}
	}
	return nil
}

func (f *fakeStore) RecipientReplied(_ context.Context, recipientID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.find(recipientID); r != nil {
		return r.RepliedAt != nil, nil
	}
	return false, nil
}

// --- Test ---

func runMessageOptionsBatch(t *testing.T, bt *store.Batch, recs []store.BatchRecipient) (*fakeStore, *Worker) {
	t.Helper()
	f := newFakeStore(bt, recs)
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), bt.ID, []string{bt.InstanceID})
	return f, w
}

func TestMessageOptionsPollLocationContactStickerVoiceStatus(t *testing.T) {
	// Poll
	f, _ := runMessageOptionsBatch(t, baseBatch(nil, store.BatchSettings{
		Kind: "poll",
		Poll: store.BatchPoll{Question: "Pasand {{name}}?", Options: []string{"Haan", "Nahi"}},
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	if len(f.enqueued) != 1 || f.enqueued[0].Kind != "poll" {
		t.Fatalf("poll enqueue galat: %+v", f.enqueued)
	}
	payload := store.ParsePayload(f.enqueued[0].Payload)
	if payload.PollQuestion != "Pasand Asha?" || len(payload.PollOptions) != 2 {
		t.Fatalf("poll payload galat: %+v", payload)
	}

	// Location
	f, _ = runMessageOptionsBatch(t, baseBatch(nil, store.BatchSettings{
		Kind:     "location",
		Location: store.BatchLocation{Lat: 18.35, Lng: 82.1, Name: "Dukaan", Address: "Mathili"},
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	payload = store.ParsePayload(f.enqueued[0].Payload)
	if f.enqueued[0].Kind != "location" || payload.Lat != 18.35 || payload.LocationName != "Dukaan" {
		t.Fatalf("location galat: %+v %+v", f.enqueued[0], payload)
	}

	// Contact
	f, _ = runMessageOptionsBatch(t, baseBatch(nil, store.BatchSettings{
		Kind:    "contact",
		Contact: store.BatchContact{Name: "Support", Phone: "+91 99999 99999"},
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	payload = store.ParsePayload(f.enqueued[0].Payload)
	if f.enqueued[0].Kind != "contact" || payload.ContactPhone != "919999999999" {
		t.Fatalf("contact galat: %+v %+v", f.enqueued[0], payload)
	}

	// Sticker + voice
	f, _ = runMessageOptionsBatch(t, baseBatch(nil, store.BatchSettings{
		Kind: "sticker", StickerURL: "https://example.com/s.webp",
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	if f.enqueued[0].Kind != "sticker" || f.enqueued[0].MediaURL != "https://example.com/s.webp" {
		t.Fatalf("sticker galat: %+v", f.enqueued[0])
	}
	f, _ = runMessageOptionsBatch(t, baseBatch(nil, store.BatchSettings{
		Kind: "voice", VoiceURL: "https://example.com/v.ogg",
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	payload = store.ParsePayload(f.enqueued[0].Payload)
	if f.enqueued[0].Kind != "voice" || f.enqueued[0].MediaType != "audio" || !payload.VoiceNote {
		t.Fatalf("voice galat: %+v %+v", f.enqueued[0], payload)
	}

	// Status: ek hi baar, baaki skipped status_posted_once.
	f, _ = runMessageOptionsBatch(t, baseBatch(nil, store.BatchSettings{
		Kind:   "status",
		Status: store.BatchStatusSetting{Type: "text", Text: "Aaj ka offer"},
	}), []store.BatchRecipient{
		rec("919111111111", "Asha", nil),
		rec("919222222222", "Biren", nil),
		rec("919333333333", "Chandra", nil),
	})
	if len(f.enqueued) != 1 || f.enqueued[0].Kind != "status" ||
		f.enqueued[0].ToPhone != "status@broadcast" {
		t.Fatalf("status ek baar hona chahiye: %+v", f.enqueued)
	}
	if f.recipients[0].Status != "sent" ||
		f.recipients[1].Status != "skipped" || f.recipients[1].Error != "status_posted_once" ||
		f.recipients[2].Error != "status_posted_once" {
		t.Fatalf("status recipient sthiti galat: %+v %+v %+v",
			f.recipients[0], f.recipients[1], f.recipients[2])
	}
}

func TestMessageOptionsLanguageABSegmentLimit(t *testing.T) {
	// Bhasha: vars.lang se template, anjaan par en.
	f, _ := runMessageOptionsBatch(t, baseBatch([]string{"fallback"}, store.BatchSettings{
		Kind: "text",
		LanguageMessages: map[string]string{
			"en": "Hello {{name}}", "hi": "Namaste {{name}}", "zh": "Nihao {{name}}",
		},
	}), []store.BatchRecipient{
		rec("919111111111", "Asha", map[string]any{"lang": "hi"}),
		rec("919222222222", "Li", map[string]any{"lang": "zh"}),
		rec("919333333333", "Sam", map[string]any{"lang": "fr"}),
	})
	want := []string{"Namaste Asha", "Nihao Li", "Hello Sam"}
	for i, text := range want {
		if f.enqueued[i].Text != text {
			t.Errorf("bhasha %d: mila %q chahiye %q", i, f.enqueued[i].Text, text)
		}
	}

	// A/B: aadhe pehla, aadhe dusra, variant darj.
	f, _ = runMessageOptionsBatch(t, baseBatch([]string{"Pehla {{name}}", "Dusra {{name}}"},
		store.BatchSettings{Kind: "text", ABTest: true}),
		[]store.BatchRecipient{
			rec("919111111111", "A", nil), rec("919222222222", "B", nil),
			rec("919333333333", "C", nil), rec("919444444444", "D", nil),
		})
	wantTexts := []string{"Pehla A", "Dusra B", "Pehla C", "Dusra D"}
	wantVar := []string{"A", "B", "A", "B"}
	for i := range wantTexts {
		if f.enqueued[i].Text != wantTexts[i] || f.recipients[i].Variant != wantVar[i] {
			t.Errorf("A/B %d: mila %q/%s chahiye %q/%s", i,
				f.enqueued[i].Text, f.recipients[i].Variant, wantTexts[i], wantVar[i])
		}
	}

	// Segment: label na mile to skipped.
	f, _ = runMessageOptionsBatch(t, baseBatch([]string{"Offer"}, store.BatchSettings{
		Kind: "text", SegmentLabel: "vip",
	}), []store.BatchRecipient{
		rec("919111111111", "Asha", map[string]any{"label": "VIP"}),
		rec("919222222222", "Biren", map[string]any{"label": "aam"}),
		rec("919333333333", "Chandra", nil),
	})
	if len(f.enqueued) != 1 || f.recipients[1].Error != "segment_mismatch" ||
		f.recipients[2].Error != "segment_mismatch" {
		t.Fatalf("segment galat: enqueued %d, %+v %+v", len(f.enqueued),
			f.recipients[1], f.recipients[2])
	}

	// Recipient seema: pichhle bheje seema par hon to skipped.
	bt := baseBatch([]string{"Offer"}, store.BatchSettings{
		Kind: "text", RecipientLimitDays: 7, RecipientLimitCount: 2,
	})
	f2 := newFakeStore(bt, []store.BatchRecipient{
		rec("919111111111", "Asha", nil), rec("919222222222", "Biren", nil),
	})
	f2.sentHistory = map[string]int{"919111111111": 2, "919222222222": 1}
	w := testWorker(f2, nil, nil)
	w.runBatch(context.Background(), bt.ID, []string{bt.InstanceID})
	if len(f2.enqueued) != 1 || f2.recipients[0].Error != "recipient_limit" ||
		f2.recipients[1].Status != "sent" {
		t.Fatalf("recipient seema galat: %+v %+v", f2.recipients[0], f2.recipients[1])
	}
}

func TestMessageOptionsGroupMentionLinkClickNameImage(t *testing.T) {
	// Group recipient + mention payload + link redirect.
	bt := baseBatch([]string{"Offer dekho {{link}}"}, store.BatchSettings{
		Kind: "text", GroupMentions: true, LinkPreview: true,
		Links: []string{"https://example.com/offer"},
	})
	f := newFakeStore(bt, []store.BatchRecipient{
		rec("120207123456789012@g.us", "Group", nil),
	})
	w := testWorker(f, nil, nil)
	w.SetPublicBaseURL("https://wapix.example.com")
	w.runBatch(context.Background(), bt.ID, []string{bt.InstanceID})
	if len(f.enqueued) != 1 || f.enqueued[0].ToPhone != "120207123456789012@g.us" {
		t.Fatalf("group enqueue galat: %+v", f.enqueued)
	}
	payload := store.ParsePayload(f.enqueued[0].Payload)
	if !payload.GroupMentions || !payload.LinkPreview {
		t.Fatalf("mention/preview payload galat: %+v", payload)
	}
	if !strings.Contains(f.enqueued[0].Text, "https://wapix.example.com/r/") ||
		strings.Contains(f.enqueued[0].Text, "example.com/offer") {
		t.Fatalf("link redirect nahi hua: %q", f.enqueued[0].Text)
	}
	if len(f.links) != 1 {
		t.Fatalf("link token record 1 hona chahiye, mila %d", len(f.links))
	}
	for _, target := range f.links {
		if target != "https://example.com/offer" {
			t.Fatalf("link target galat: %q", target)
		}
	}

	// Public base na ho to asal link jayega.
	f2, _ := runMessageOptionsBatch(t, baseBatch([]string{"Dekho {{link}}"}, store.BatchSettings{
		Kind: "text", Links: []string{"https://example.com/x"},
	}), []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	if f2.enqueued[0].Text != "Dekho https://example.com/x" {
		t.Fatalf("bina public base asal link chahiye: %q", f2.enqueued[0].Text)
	}

	// Naam photo: media image + PNG payload + caption.
	f3, _ := runMessageOptionsBatch(t, baseBatch([]string{"Namaste {{name}}!"}, store.BatchSettings{
		Kind: "text", NameImage: true,
	}), []store.BatchRecipient{rec("919111111111", "Asha Bhumia", nil)})
	msg := f3.enqueued[0]
	payload = store.ParsePayload(msg.Payload)
	if msg.Kind != "media" || msg.MediaType != "image" || msg.Text != "Namaste Asha Bhumia!" {
		t.Fatalf("naam photo message galat: %+v", msg)
	}
	raw, err := base64.StdEncoding.DecodeString(payload.ImageB64)
	if err != nil {
		t.Fatalf("naam photo b64 galat: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("naam photo PNG nahi hai: %v", err)
	}
	if img.Bounds().Dx() != 1080 || img.Bounds().Dy() != 1080 {
		t.Fatalf("naam photo aakar galat: %v", img.Bounds())
	}
	// Safed akshar ke pixel hone chahiye (photo khali nahi hai).
	white := 0
	for y := 0; y < 1080; y += 4 {
		for x := 0; x < 1080; x += 4 {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 0xf000 && g > 0xf000 && b > 0xf000 {
				white++
			}
		}
	}
	if white < 100 {
		t.Fatalf("naam photo me akshar nahi dikhe (safed pixel %d)", white)
	}
}

func TestMessageOptionsFollowupAndReplyStops(t *testing.T) {
	bt := baseBatch([]string{"Offer {{name}}"}, store.BatchSettings{
		Kind: "text",
		Followup: store.BatchFollowup{
			AfterDays: []int{1, 3},
			Messages:  []string{"Yaad dilaya {{name}}", "Aakhri mauka {{name}}"},
		},
	})
	f := newFakeStore(bt, []store.BatchRecipient{
		rec("919111111111", "Asha", nil),
		rec("919222222222", "Biren", nil),
	})
	w := testWorker(f, nil, nil)
	w.runBatch(context.Background(), bt.ID, []string{bt.InstanceID})
	if len(f.followups) != 4 {
		t.Fatalf("followup record 4 hone chahiye, mile %d", len(f.followups))
	}
	// Samay aage badhao: pehla kadam due, dusra nahi.
	f.mu.Lock()
	for _, row := range f.followups {
		if row.Step == 0 {
			row.DueAt = time.Now().Add(-time.Hour)
		}
	}
	// Biren ne jawab diya — uska followup nahi jayega.
	now := time.Now()
	f.recipients[1].RepliedAt = &now
	f.mu.Unlock()
	w.processFollowups(context.Background())
	// processFollowups goroutine me hai — thoda intezaar.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		done := 0
		for _, row := range f.followups {
			if row.Step == 0 && row.Status != "pending" {
				done++
			}
		}
		f.mu.Unlock()
		if done == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Asha ka followup kataar me, Biren ka cancelled.
	ashaStatus, _ := followupState(f, "919111111111", 0)
	birenStatus, birenErr := followupState(f, "919222222222", 0)
	if ashaStatus != "queued" {
		t.Fatalf("Asha followup queued hona chahiye: %s", ashaStatus)
	}
	if birenStatus != "cancelled" || birenErr != "replied" {
		t.Fatalf("Biren followup jawab par rukna chahiye: %s/%s", birenStatus, birenErr)
	}
	found := false
	f.mu.Lock()
	enqueued := append([]store.Message{}, f.enqueued...)
	f.mu.Unlock()
	for _, msg := range enqueued {
		if msg.Text == "Yaad dilaya Asha" {
			found = true
		}
		if msg.Text == "Yaad dilaya Biren" {
			t.Fatal("jawab wale ko followup gaya")
		}
	}
	if !found {
		t.Fatal("Asha followup kataar me nahi gaya")
	}
	// Queued followup ki asal sthiti agle chakkar me darj hogi.
	w.processFollowups(context.Background())
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, _ := followupState(f, "919111111111", 0); st == "sent" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st, _ := followupState(f, "919111111111", 0); st != "sent" {
		t.Fatalf("followup sent darj hona chahiye, mila %s", st)
	}
}

func TestMessageOptionsRepeatAndApproval(t *testing.T) {
	// Repeat: complete par agla scheduled batch, recipient taaza.
	bt := baseBatch([]string{"Roz ka offer"}, store.BatchSettings{
		Kind:   "text",
		Repeat: store.BatchRepeat{Every: "daily", Time: "09:00", Timezone: "Asia/Kolkata"},
	})
	bt.CreatedAt = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	f := newFakeStore(bt, []store.BatchRecipient{
		rec("919111111111", "Asha", nil),
		{Phone: "123", Name: "Galat", Status: "skipped", Error: "invalid_phone"},
	})
	w := testWorker(f, nil, nil)
	w.now = func() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) }
	w.runBatch(context.Background(), bt.ID, []string{bt.InstanceID})
	if f.childBatch == nil {
		t.Fatal("repeat batch nahi bana")
	}
	if f.childBatch.ParentBatchID != bt.ID || f.childBatch.ScheduledAt == nil {
		t.Fatalf("repeat baccha galat: %+v", f.childBatch)
	}
	// 16 Dec 09:00 IST = 03:30 UTC.
	want := time.Date(2026, 12, 16, 3, 30, 0, 0, time.UTC)
	if !f.childBatch.ScheduledAt.Equal(want) {
		t.Fatalf("repeat samay galat: mila %v chahiye %v", f.childBatch.ScheduledAt, want)
	}
	if len(f.childRecips) != 2 || f.childRecips[0].Status != "pending" ||
		f.childRecips[1].Status != "skipped" {
		t.Fatalf("repeat recipient galat: %+v", f.childRecips)
	}
	// Dobara spawn nahi hoga (baccha pehle se hai). Audit me
	// completed + repeat_scheduled dono honge, dobara spawn par
	// teesri entry nahi badhegi.
	w.spawnRepeat(context.Background(), bt)
	if len(f.audits) != 2 || f.audits[0] != "completed" ||
		f.audits[1] != "repeat_scheduled" {
		t.Fatalf("repeat audit galat: %v", f.audits)
	}

	// Approval: awaiting_approval batch worker nahi uthayega.
	bt2 := baseBatch([]string{"Offer"}, store.BatchSettings{
		Kind: "text", RequireApproval: true,
	})
	bt2.Status = "awaiting_approval"
	f2 := newFakeStore(bt2, []store.BatchRecipient{rec("919111111111", "Asha", nil)})
	w2 := testWorker(f2, nil, nil)
	w2.runBatch(context.Background(), bt2.ID, []string{bt2.InstanceID})
	if len(f2.enqueued) != 0 || f2.recipients[0].Status != "pending" {
		t.Fatalf("bina approve batch chal gaya: %+v", f2.enqueued)
	}
}

func TestNextRepeatTimeWeekly(t *testing.T) {
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) // Mangalvaar
	next, err := NextRepeatTime(store.BatchRepeat{
		Every: "weekly", Time: "10:00", Timezone: "UTC",
	}, base, base)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("weekly repeat galat: mila %v chahiye %v", next, want)
	}
	if _, err := NextRepeatTime(store.BatchRepeat{Every: "daily", Time: "25:00"}, base, base); err == nil {
		t.Fatal("galat repeat time chal gaya")
	}
}

func TestPrepareRecipientsGroup(t *testing.T) {
	out := PrepareRecipients([]store.BatchRecipient{
		{Phone: "120207123456789012@g.us", Name: "Group"},
		{Phone: "120207123456789012@g.us", Name: "Group dobara"},
		{Phone: "galat@g.us", Name: "Galat"},
	}, true, nil)
	if out[0].Status != "pending" || out[1].Error != "duplicate" ||
		out[2].Error != "invalid_phone" {
		t.Fatalf("group recipient taiyaari galat: %+v", out)
	}
}

// followupState lock ke saath followup ki sthiti deta hai.
func followupState(f *fakeStore, phone string, step int) (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.followups {
		if row.Phone == phone && row.Step == step {
			return row.Status, row.Error
		}
	}
	return "", ""
}
