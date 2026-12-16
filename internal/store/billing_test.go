package store

// Ye test asal PostgreSQL maangta hai — WAPIX_TEST_DATABASE_URL set ho
// tabhi chalta hai, warna chhod diya jaata hai (CI me DB na ho to bhi
// baaki test chalte rahein).

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestBillingStoreIntegration(t *testing.T) {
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

	customer, err := db.CreateCustomer(ctx, "Test Dukaan", "starter", 1)
	if err != nil {
		t.Fatalf("customer nahi bana: %v", err)
	}
	if customer.SubscriptionStatus != "active" {
		t.Fatalf("naya customer active hona chahiye, mila %s", customer.SubscriptionStatus)
	}

	// Plan badlo: growth + subscription taarikh.
	plan, limit := "growth", 5
	ends := time.Now().AddDate(0, 1, 0)
	updated, err := db.UpdateCustomerPlan(ctx, customer.ID, PlanUpdate{
		Plan: &plan, InstanceLimit: &limit, EndsAt: &ends,
	})
	if err != nil {
		t.Fatalf("plan nahi badla: %v", err)
	}
	if updated.Plan != "growth" || updated.InstanceLimit != 5 || updated.SubscriptionEndsAt == nil {
		t.Fatalf("plan badlav galat darj hua: %+v", updated)
	}

	// Taarikh saaf karo, suspended lagao.
	status := "suspended"
	updated, err = db.UpdateCustomerPlan(ctx, customer.ID, PlanUpdate{
		Status: &status, ClearEnds: true,
	})
	if err != nil {
		t.Fatalf("status nahi badla: %v", err)
	}
	if updated.SubscriptionStatus != "suspended" || updated.SubscriptionEndsAt != nil {
		t.Fatalf("status/taarikh saaf galat: %+v", updated)
	}

	// Usage aur overview me customer dikhna chahiye.
	testInst, err := db.CreateInstance(ctx, customer.ID, "Test instance")
	if err != nil {
		t.Fatalf("instance nahi bana: %v", err)
	}
	usage, err := db.ListCustomersUsage(ctx)
	if err != nil {
		t.Fatalf("usage suchi fail: %v", err)
	}
	found := false
	for _, u := range usage {
		if u.Customer.ID == customer.ID && u.InstanceCount == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("usage me test customer instance ke saath nahi dikha")
	}
	overview, err := db.Overview(ctx)
	if err != nil {
		t.Fatalf("overview fail: %v", err)
	}
	if overview.Customers < 1 || overview.Instances < 1 {
		t.Fatalf("overview ankde galat: %+v", overview)
	}
	all, err := db.ListAllInstances(ctx)
	if err != nil || len(all) < 1 {
		t.Fatalf("saare instance nahi mile: %v", err)
	}

	// Disconnect karan: do kataav darj karo, sabse taaza wala mile;
	// jis instance ka kataav nahi, wo map me na ho. Overview me
	// pichhle 24 ghante ki ginati bhi badhni chahiye.
	if err := db.LogDisconnect(ctx, testInst.ID, 401, "device hataya gaya (401)"); err != nil {
		t.Fatalf("disconnect darj nahi hua: %v", err)
	}
	if err := db.LogDisconnect(ctx, testInst.ID, 0, "zombie session"); err != nil {
		t.Fatalf("dusra disconnect darj nahi hua: %v", err)
	}
	last, err := db.LastDisconnects(ctx, []string{testInst.ID})
	if err != nil {
		t.Fatalf("aakhri disconnect nahi mila: %v", err)
	}
	rec, ok := last[testInst.ID]
	if !ok || rec.ReasonCode != 0 || rec.Detail != "zombie session" || rec.CreatedAt.IsZero() {
		t.Fatalf("sabse taaza disconnect galat: %+v (map me hai: %v)", rec, ok)
	}
	empty, err := db.LastDisconnects(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("khali suchi par khali map chahiye tha: %v %v", empty, err)
	}
	overview, err = db.Overview(ctx)
	if err != nil {
		t.Fatalf("overview dobara fail: %v", err)
	}
	if overview.DisconnectsLast24h < 2 {
		t.Fatalf("pichhle 24 ghante ke disconnect ginati me aane chahiye, mile %d",
			overview.DisconnectsLast24h)
	}
}
