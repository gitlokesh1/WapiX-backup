package store

// API key last_used_at ke test (migration 0009): nayi key par
// khali, touch par samay lagta hai, 5 minute ki throttle doosre
// touch ko rok ti hai, band key par kuch nahi hota. DB wala
// hissa asal PostgreSQL par, WAPIX_TEST_DATABASE_URL set ho
// tabhi chalta hai.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// Galat roop ki ID par TouchAPIKeyLastUsed DB tak jaye bina
// ErrNotFound de (RevokeAPIKey wala hi niyam). Pool nil hai:
// guard na ho to test panic se fail hoga.
func TestTouchAPIKeyLastUsedBadUUIDWithoutDB(t *testing.T) {
	db := &DB{}
	if err := db.TouchAPIKeyLastUsed(context.Background(), "galat-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TouchAPIKeyLastUsed: %v", err)
	}
}

// Migration 0009 embedded hai aur last_used_at jodti hai; backup
// ki api_keys query me bhi column hai.
func TestAPIKeyLastUsedMigrationAndBackupWiring(t *testing.T) {
	body, err := migrationsFS.ReadFile("migrations/0009_api_key_last_used.sql")
	if err != nil {
		t.Fatalf("migration 0009 embedded nahi hai: %v", err)
	}
	if !strings.Contains(string(body), "ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ") {
		t.Fatalf("migration 0009 me last_used_at wala ALTER nahi hai:\n%s", body)
	}
	if !strings.Contains(apiKeyCols, "last_used_at") {
		t.Fatalf("apiKeyCols me last_used_at nahi hai: %s", apiKeyCols)
	}
	for _, def := range backupSections {
		if def.name == "api_keys" && !strings.Contains(def.query, "last_used_at") {
			t.Fatalf("backup api_keys query me last_used_at nahi hai: %s", def.query)
		}
	}
}

func TestAPIKeyLastUsedIntegration(t *testing.T) {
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

	customer, err := db.CreateCustomer(ctx, "Last Used Test", "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DeleteCustomer(ctx, customer.ID) }()

	plain, key, err := db.CreateAPIKey(ctx, customer.ID, nil, "jaanch")
	if err != nil {
		t.Fatal(err)
	}
	// Nayi key: last_used_at khali, Create/List/Lookup teeno par.
	if key.LastUsedAt != nil {
		t.Fatalf("nayi key ka last_used_at khali hona chahiye tha: %v", key.LastUsedAt)
	}
	rec, err := db.LookupAPIKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if rec.LastUsedAt != nil {
		t.Fatalf("lookup par last_used_at khali hona chahiye tha: %v", rec.LastUsedAt)
	}

	// Pehla touch samay lagata hai.
	if err := db.TouchAPIKeyLastUsed(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	rec, err = db.LookupAPIKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if rec.LastUsedAt == nil {
		t.Fatal("touch ke baad last_used_at lagna chahiye tha")
	}
	first := *rec.LastUsedAt

	// Turant doosra touch throttle se rukta hai — samay wahi
	// rehta hai, aur error bhi nahi milta (auth nahi rukna chahiye).
	if err := db.TouchAPIKeyLastUsed(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	rec, err = db.LookupAPIKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if rec.LastUsedAt == nil || !rec.LastUsedAt.Equal(first) {
		t.Fatalf("throttle me last_used_at nahi badalna chahiye tha: pehle %v, ab %v",
			first, rec.LastUsedAt)
	}

	// 5 minute se purana samay ho to touch use aage badhata hai.
	if _, err := db.Pool().Exec(ctx,
		`UPDATE api_keys SET last_used_at = now() - interval '10 minutes' WHERE id = $1`,
		key.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.TouchAPIKeyLastUsed(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	rec, err = db.LookupAPIKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if rec.LastUsedAt == nil || !rec.LastUsedAt.After(first) {
		t.Fatalf("purana last_used_at aage badhna chahiye tha: pehle %v, ab %v",
			first, rec.LastUsedAt)
	}

	// List me bhi samay dikhta hai.
	keys, err := db.ListAPIKeys(ctx, customer.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range keys {
		if k.ID == key.ID {
			found = true
			if k.LastUsedAt == nil {
				t.Fatal("list me last_used_at khali hai")
			}
		}
	}
	if !found {
		t.Fatal("key list me nahi mili")
	}

	// Band (revoked) key par touch kuch nahi karta.
	_, revoked, err := db.CreateAPIKey(ctx, customer.ID, nil, "band wali")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeAPIKey(ctx, customer.ID, revoked.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.TouchAPIKeyLastUsed(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	keys, err = db.ListAPIKeys(ctx, customer.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.ID == revoked.ID && k.LastUsedAt != nil {
			t.Fatalf("band key ka last_used_at nahi lagna chahiye tha: %v", k.LastUsedAt)
		}
	}
}
