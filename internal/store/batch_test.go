package store

// Batch/opt-out ke shudh (bina DB) hisse: number normalize,
// STOP pehchan, JID se number.

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestNormalizePhone(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"919876543210", "919876543210", true},
		{"+91 98765-43210", "919876543210", true},
		{"+1 (555) 123-4567", "15551234567", true},
		{"123", "", false},
		{"9198765432101234", "", false}, // 16 ank, seema se bahar
		{"abcdefghij", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := NormalizePhone(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("NormalizePhone(%q) = %q,%v chahiye %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestIsStopMessage(t *testing.T) {
	for _, s := range []string{"STOP", "stop", " Stop ", "sToP"} {
		if !IsStopMessage(s) {
			t.Errorf("%q STOP maana jaana chahiye", s)
		}
	}
	for _, s := range []string{"STOP please", "please stop", "stopping", "", "STOP!"} {
		if IsStopMessage(s) {
			t.Errorf("%q akela STOP nahi hai", s)
		}
	}
}

func TestPhoneFromJID(t *testing.T) {
	if phone, ok := PhoneFromJID("919876543210@s.whatsapp.net"); !ok || phone != "919876543210" {
		t.Errorf("user JID: %q %v", phone, ok)
	}
	if phone, ok := PhoneFromJID("919876543210:12@s.whatsapp.net"); !ok || phone != "919876543210" {
		t.Errorf("device JID: %q %v", phone, ok)
	}
	for _, jid := range []string{
		"120363000000000000@g.us", // group
		"123456789012345@lid",     // LID — ank asal number nahi
		"status@broadcast",
		"",
	} {
		if _, ok := PhoneFromJID(jid); ok {
			t.Errorf("%q se number nahi nikalna chahiye", jid)
		}
	}
}

// Asal PostgreSQL par poora batch/opt-out raasta —
// WAPIX_TEST_DATABASE_URL set ho tabhi chalta hai.
func TestBatchOptoutIntegration(t *testing.T) {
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
	customer, err := db.CreateCustomer(ctx, "Batch Test", "business", 5)
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateCustomer(ctx, "Batch Other", "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := db.CreateInstance(ctx, customer.ID, "Batch Instance")
	if err != nil {
		t.Fatal(err)
	}

	// Opt-out: jodo, dobara jodo (created=false), suchi, jaanch.
	o, created, err := db.AddOptout(ctx, customer.ID, "919222222222", "manual")
	if err != nil || !created || o.Source != "manual" {
		t.Fatalf("opt-out judna chahiye tha: %+v %v %v", o, created, err)
	}
	if _, created, err = db.AddOptout(ctx, customer.ID, "919222222222", "stop"); err != nil || created {
		t.Fatalf("dobara opt-out created=false hona chahiye: %v %v", created, err)
	}
	// STOP raasta instance se malik ki suchi me jode.
	if added, err := db.AddOptoutForInstance(ctx, inst.ID, "919444444444", "stop"); err != nil || !added {
		t.Fatalf("STOP opt-out judna chahiye tha: %v %v", added, err)
	}
	optouts, err := db.OptedOutPhones(ctx, customer.ID,
		[]string{"919111111111", "919222222222", "919444444444"})
	if err != nil || optouts["919111111111"] || !optouts["919222222222"] || !optouts["919444444444"] {
		t.Fatalf("opt-out jaanch galat: %v %v", optouts, err)
	}

	// Batch banao: 2 pending + 1 skipped, ginati sahi aaye.
	bt, err := db.CreateBatch(ctx, &Batch{
		CustomerID: customer.ID, InstanceID: inst.ID, Name: "Test batch",
		Messages:        []string{"Hello {{name}}", "Hi {{name}}"},
		Settings:        BatchSettings{TypingSeconds: 2, DelayMinSeconds: 5, DelayMaxSeconds: 10, Dedupe: true},
		EstimateSeconds: 42,
	}, []BatchRecipient{
		{Phone: "919111111111", Name: "Asha", Vars: map[string]any{"city": "Mathili"}, Status: "pending"},
		{Phone: "919222222222", Name: "Band", Status: "skipped", Error: "opted_out"},
		{Phone: "919333333333", Name: "Chandra", Status: "pending"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bt.Status != "running" || bt.Total != 3 || bt.Pending != 2 || bt.Skipped != 1 {
		t.Fatalf("batch ginati galat: %+v", bt)
	}
	if len(bt.Messages) != 2 || bt.Settings.TypingSeconds != 2 || !bt.Settings.Dedupe {
		t.Fatalf("batch settings/messages galat: %+v", bt)
	}
	// Doosre customer ko batch nahi dikhega.
	if _, err := db.GetBatchForCustomer(ctx, other.ID, bt.ID); err == nil {
		t.Fatal("doosre customer ko batch dikh gaya")
	}
	// Suchi me apna batch aaye, instance filter ke saath bhi.
	list, err := db.ListBatchesForCustomer(ctx, customer.ID, inst.ID)
	if err != nil || len(list) != 1 || list[0].ID != bt.ID {
		t.Fatalf("batch suchi galat: %v %v", list, err)
	}

	// Recipient kram: pehle Asha pending, attempted 0.
	rec, attempted, err := db.NextBatchRecipient(ctx, bt.ID)
	if err != nil || rec == nil || rec.Phone != "919111111111" || attempted != 0 {
		t.Fatalf("agla recipient galat: %+v %d %v", rec, attempted, err)
	}
	if rec.Vars["city"] != "Mathili" {
		t.Fatalf("vars nahi bache: %v", rec.Vars)
	}
	claimed, err := db.ClaimBatchRecipient(ctx, rec.ID, "Hello Asha", "", "", "")
	if err != nil || !claimed {
		t.Fatalf("claim hona chahiye tha: %v %v", claimed, err)
	}
	if claimed, _ := db.ClaimBatchRecipient(ctx, rec.ID, "dobara", "", "", ""); claimed {
		t.Fatal("dobara claim nahi hona chahiye tha")
	}
	// Kataar message jodo aur sent darj karo.
	msg, err := db.EnqueueMessage(ctx, inst.ID, rec.Phone, "Hello Asha")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetRecipientQueueMessage(ctx, rec.ID, msg.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.FinishBatchRecipient(ctx, rec.ID, "sent", "", &now); err != nil {
		t.Fatal(err)
	}
	// Agla Chandra, attempted 1 (rotation aage badha).
	rec, attempted, err = db.NextBatchRecipient(ctx, bt.ID)
	if err != nil || rec == nil || rec.Phone != "919333333333" || attempted != 1 {
		t.Fatalf("dusra recipient galat: %+v %d %v", rec, attempted, err)
	}

	// Pause/resume/cancel CAS.
	if ok, _ := db.SetBatchStatus(ctx, bt.ID, []string{"paused"}, "running"); ok {
		t.Fatal("running batch resume nahi hona chahiye tha")
	}
	if ok, err := db.SetBatchStatus(ctx, bt.ID, []string{"running"}, "paused"); err != nil || !ok {
		t.Fatalf("pause hona chahiye tha: %v %v", ok, err)
	}
	if ok, err := db.SetBatchStatus(ctx, bt.ID, []string{"paused"}, "cancelled"); err != nil || !ok {
		t.Fatalf("cancel hona chahiye tha: %v %v", ok, err)
	}
	if n, err := db.SkipPendingBatchRecipients(ctx, bt.ID, "cancelled"); err != nil || n != 1 {
		t.Fatalf("pending skip 1 hona chahiye tha: %d %v", n, err)
	}
	fresh, err := db.GetBatch(ctx, bt.ID)
	if err != nil || fresh.Sent != 1 || fresh.Skipped != 2 || fresh.Pending != 0 {
		t.Fatalf("aakhri ginati galat: %+v %v", fresh, err)
	}
	report, err := db.ListBatchRecipients(ctx, bt.ID)
	if err != nil || len(report) != 3 || report[2].Error != "cancelled" {
		t.Fatalf("report galat: %+v %v", report, err)
	}

	// Opt-out hatao.
	if deleted, err := db.DeleteOptout(ctx, customer.ID, "919222222222"); err != nil || !deleted {
		t.Fatalf("opt-out hatna chahiye tha: %v %v", deleted, err)
	}
	if ok, err := db.IsOptedOut(ctx, customer.ID, "919222222222"); err != nil || ok {
		t.Fatalf("hatne ke baad opt-out nahi hona chahiye: %v %v", ok, err)
	}
}

// Delivery settings in the store: scheduled batch, settings echo, claim plan,
// retry/sequence, seema ginati, auto-delete, auto-stop — asal
// PostgreSQL par (WAPIX_TEST_DATABASE_URL set ho tabhi).
func TestBatchDeliverySettingsIntegration(t *testing.T) {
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
	suffix := time.Now().Format("150405.000000")
	cust, err := db.CreateCustomer(ctx, "Delivery Settings "+suffix, "business", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust.ID)
	inst1, err := db.CreateInstance(ctx, cust.ID, "W2-1 "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	inst2, err := db.CreateInstance(ctx, cust.ID, "W2-2 "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	bt, err := db.CreateBatch(ctx, &Batch{
		CustomerID: cust.ID, InstanceID: inst1.ID,
		InstanceIDs: []string{inst1.ID, inst2.ID},
		Name:        "delivery-settings", Messages: []string{"hi {{name}} {{link}}"},
		ScheduledAt: &at,
		Settings: BatchSettings{
			Preset: "safe", DelayMinSeconds: 30, DelayMaxSeconds: 60,
			BatchSize: 20, RestSeconds: 600, HourlyLimit: 100,
			QuietHours:  BatchQuietHours{Enabled: true, StartHour: 22, EndHour: 7, Timezone: "Asia/Kolkata"},
			InstanceIDs: []string{inst1.ID, inst2.ID},
			MediaURLs:   []string{"https://example.com/a.jpg"},
			Links:       []string{"https://example.com/x"},
			Sequence: []BatchSequenceStep{
				{Type: "text", Text: "pehla"},
				{Type: "text", Text: "dusra", GapSeconds: 5},
			},
			AutoDeleteSeconds: 3600, RetryCount: 2, RetryDelaySeconds: 30,
			AutoStopFailPercent: 50, AutoStopMinSent: 2,
		},
	}, []BatchRecipient{
		{Phone: "919111111111", Name: "A", Status: "pending"},
		{Phone: "919222222222", Name: "B", Status: "pending"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bt.Status != "scheduled" {
		t.Fatalf("scheduled status chahiye, mila %s", bt.Status)
	}
	if bt.Settings.Preset != "safe" || bt.Settings.HourlyLimit != 100 ||
		len(bt.Settings.InstanceIDs) != 2 || len(bt.Settings.Sequence) != 2 ||
		bt.Settings.QuietHours.Timezone != "Asia/Kolkata" ||
		bt.Settings.ScheduledAt == "" || bt.ScheduledAt == nil {
		t.Fatalf("settings echo galat: %+v", bt.Settings)
	}
	// Samay se pehle runnable nahi.
	runnable, err := db.ListRunnableBatches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runnable {
		if r.ID == bt.ID {
			t.Fatal("scheduled batch samay se pehle runnable hai")
		}
	}
	// Claim plan + sequence advance + retry requeue.
	rec, _, err := db.NextBatchRecipient(ctx, bt.ID)
	if err != nil || rec == nil {
		t.Fatalf("agla recipient: %v %v", rec, err)
	}
	claimed, err := db.ClaimBatchRecipient(ctx, rec.ID, "pehla", inst2.ID,
		"https://example.com/a.jpg", "image")
	if err != nil || !claimed {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if err := db.AdvanceRecipientSequence(ctx, rec.ID, 1); err != nil {
		t.Fatal(err)
	}
	requeued, err := db.RequeueBatchRecipient(ctx, rec.ID, time.Now().Add(time.Hour))
	if err != nil || !requeued {
		t.Fatalf("requeue: %v %v", requeued, err)
	}
	// Retry due nahi — agla recipient dusra hoga.
	next, _, err := db.NextBatchRecipient(ctx, bt.ID)
	if err != nil || next == nil || next.Phone != "919222222222" {
		t.Fatalf("retry-delay wala chhodkar dusra aana chahiye: %+v %v", next, err)
	}
	recs, err := db.ListBatchRecipients(ctx, bt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recs[0].InstanceID != inst2.ID || recs[0].Attempts != 1 ||
		recs[0].SeqStep != 1 || recs[0].MediaType != "image" {
		t.Fatalf("recipient delivery-settings haal galat: %+v", recs[0])
	}
	// Seema ginati messages se.
	msg, err := db.Enqueue(ctx, &Message{InstanceID: inst1.ID,
		ToPhone: "919111111111", Text: "hi", Kind: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimNextMessage(ctx, inst1.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkMessageSent(ctx, msg.ID, "wa-123"); err != nil {
		t.Fatal(err)
	}
	count, oldest, err := db.InstanceSentSince(ctx, inst1.ID, time.Now().Add(-time.Hour))
	if err != nil || count != 1 || oldest == nil {
		t.Fatalf("seema ginati: %d %v %v", count, oldest, err)
	}
	// Auto-delete record due + finish.
	if err := db.ScheduleBatchAutoDelete(ctx, &BatchAutoDelete{
		BatchID: bt.ID, InstanceID: inst1.ID, Phone: "919111111111",
		WAMessageID: "wa-123", DeleteAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	due, err := db.DueBatchAutoDeletes(ctx, 50)
	if err != nil || len(due) == 0 {
		t.Fatalf("due auto-delete: %v %v", due, err)
	}
	found := false
	for _, ad := range due {
		if ad.BatchID == bt.ID {
			found = true
			if err := db.FinishBatchAutoDelete(ctx, ad.ID, "done", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found {
		t.Fatal("apna auto-delete due suchi me nahi mila")
	}
	// Auto-stop sirf running par; pehle scheduled -> running.
	if changed, err := db.SetBatchStatus(ctx, bt.ID,
		[]string{"scheduled"}, "running"); err != nil || !changed {
		t.Fatalf("scheduled->running: %v %v", changed, err)
	}
	if err := db.SetBatchWaitReason(ctx, bt.ID, "quiet_hours"); err != nil {
		t.Fatal(err)
	}
	stopped, err := db.StopBatch(ctx, bt.ID, "auto_stop_fail_percent: test")
	if err != nil || !stopped {
		t.Fatalf("stop: %v %v", stopped, err)
	}
	fresh, err := db.GetBatch(ctx, bt.ID)
	if err != nil || fresh.Status != "stopped" ||
		fresh.StopReason == "" || fresh.WaitReason != "" {
		t.Fatalf("stopped haal galat: %+v %v", fresh, err)
	}
	// Resume par stop karan saaf.
	if changed, err := db.SetBatchStatus(ctx, bt.ID,
		[]string{"stopped"}, "running"); err != nil || !changed {
		t.Fatalf("resume: %v %v", changed, err)
	}
	fresh, _ = db.GetBatch(ctx, bt.ID)
	if fresh.StopReason != "" {
		t.Errorf("resume par stop_reason saaf hona chahiye: %q", fresh.StopReason)
	}
}

// Copy must not block repeat; repeat
// ummeedvaar suchi, auto-delete dedupe, link target bina click.
func TestBatchRepeatAndAutoDeleteIntegration(t *testing.T) {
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
	suffix := time.Now().Format("150405.000000")
	cust, err := db.CreateCustomer(ctx, "RepeatFix "+suffix, "business", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, cust.ID)
	inst, err := db.CreateInstance(ctx, cust.ID, "RF "+suffix)
	if err != nil {
		t.Fatal(err)
	}
	repeat := BatchSettings{Kind: "text",
		Repeat: BatchRepeat{Every: "monthly", Time: "09:00", Timezone: "UTC"}}
	// Saare recipient skipped: batch seedha completed, repeat
	// ummeedvaar me aana chahiye.
	parent, err := db.CreateBatch(ctx, &Batch{
		CustomerID: cust.ID, InstanceID: inst.ID, Name: "mool",
		Messages: []string{"hi"}, Settings: repeat,
	}, []BatchRecipient{
		{Phone: "123", Status: "skipped", Error: "invalid_phone"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if parent.Status != "completed" {
		t.Fatalf("completed chahiye, mila %s", parent.Status)
	}
	// Copy (repeat hati hui) repeat baccha nahi hai.
	if _, err := db.CreateBatch(ctx, &Batch{
		CustomerID: cust.ID, InstanceID: inst.ID, Name: "copy",
		Messages: []string{"hi"}, ParentBatchID: parent.ID,
		Settings: BatchSettings{Kind: "text"},
	}, []BatchRecipient{
		{Phone: "919111111111", Status: "pending"},
	}); err != nil {
		t.Fatal(err)
	}
	if has, err := db.HasRepeatChild(ctx, parent.ID); err != nil || has {
		t.Fatalf("copy repeat baccha maana gaya: has=%v err=%v", has, err)
	}
	candidates, err := db.ListRepeatCandidateBatches(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range candidates {
		if c.ID == parent.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("completed repeat batch ummeedvaar suchi me nahi hai")
	}
	// Repeat baccha ban jaye to ummeedvaar suchi se hate.
	child, err := db.CreateBatch(ctx, &Batch{
		CustomerID: cust.ID, InstanceID: inst.ID, Name: "mool",
		Messages: []string{"hi"}, ParentBatchID: parent.ID,
		Settings: repeat,
	}, []BatchRecipient{
		{Phone: "919111111111", Status: "pending"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if has, err := db.HasRepeatChild(ctx, parent.ID); err != nil || !has {
		t.Fatalf("repeat baccha nahi mila: has=%v err=%v", has, err)
	}
	candidates, err = db.ListRepeatCandidateBatches(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range candidates {
		if c.ID == parent.ID {
			t.Fatal("repeat banne ke baad bhi ummeedvaar suchi me hai")
		}
	}
	_ = child

	// Auto-delete: ek message ka ek hi record.
	ad := &BatchAutoDelete{
		BatchID: parent.ID, InstanceID: inst.ID,
		Phone: "919111111111", WAMessageID: "wa-retry-1",
		DeleteAt: time.Now().Add(-time.Minute),
	}
	if err := db.ScheduleBatchAutoDelete(ctx, ad); err != nil {
		t.Fatal(err)
	}
	if err := db.ScheduleBatchAutoDelete(ctx, ad); err != nil {
		t.Fatal(err)
	}
	due, err := db.DueBatchAutoDeletes(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range due {
		if d.WAMessageID == "wa-retry-1" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("auto-delete record %d bane, 1 chahiye", n)
	}

	// Link target bina click gine mile.
	recs, err := db.ListBatchRecipients(ctx, child.ID)
	if err != nil || len(recs) != 1 {
		t.Fatalf("recipient: %v %d", err, len(recs))
	}
	token := "fixtoken" + suffix
	if err := db.CreateBatchLink(ctx, token, child.ID, recs[0].ID,
		"https://example.com/x"); err != nil {
		t.Fatal(err)
	}
	target, err := db.GetBatchLinkTarget(ctx, token)
	if err != nil || target != "https://example.com/x" {
		t.Fatalf("link target galat: %q %v", target, err)
	}
	links, err := db.ListBatchLinks(ctx, child.ID)
	if err != nil || len(links) != 1 || links[0].Clicks != 0 {
		t.Fatalf("preview fetch click gin gaya: %+v %v", links, err)
	}
}
