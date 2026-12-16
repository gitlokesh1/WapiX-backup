package store

// Admin-access tests: customer ki API key /
// session suchi aur band karna, signup/maintenance helper, naam/
// email badalna. DB wala hissa asal PostgreSQL par,
// WAPIX_TEST_DATABASE_URL set ho tabhi chalta hai.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// Galat roop ki ID par DB tak jaye bina ErrNotFound mile.
// Pool nil hai: guard na ho to test panic se fail hoga.
func TestAdminAccessBadUUIDWithoutDB(t *testing.T) {
	db := &DB{}
	ctx := context.Background()
	if _, err := db.RevokeCustomerAPIKey(ctx, "galat", "galat"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeCustomerAPIKey: %v", err)
	}
	if _, err := db.RevokeCustomerSession(ctx, "galat", "galat"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeCustomerSession: %v", err)
	}
	name := "Naam"
	if _, _, _, err := db.UpdateCustomerProfile(ctx, "galat", &name, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateCustomerProfile: %v", err)
	}
}

func TestAdminAccessIntegration(t *testing.T) {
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

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	hash, err := HashPassword("test-password-1")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := db.CreateCustomerAccount(ctx, "Access "+suffix,
		"access-"+suffix+"@example.com", hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, acc.ID)
	other, err := db.CreateCustomerAccount(ctx, "Doosra "+suffix,
		"doosra-"+suffix+"@example.com", hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DeleteCustomer(ctx, other.ID)

	// --- API key suchi / band karna ---
	plain1, key1, err := db.CreateAPIKey(ctx, acc.ID, nil, "pehli")
	if err != nil {
		t.Fatal(err)
	}
	_, key2, err := db.CreateAPIKey(ctx, acc.ID, nil, "doosri")
	if err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := db.CreateAPIKey(ctx, other.ID, nil, "doosre ki")
	if err != nil {
		t.Fatal(err)
	}

	keys, err := db.ListCustomerAPIKeys(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("key suchi me 2 hone chahiye the, mile %d", len(keys))
	}
	for _, k := range keys {
		if k.Prefix != "" {
			t.Fatalf("admin suchi me prefix nahi aana chahiye tha: %+v", k)
		}
	}
	if _, err := db.ListCustomerAPIKeys(ctx,
		"00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anjaan customer ki key suchi: %v", err)
	}

	// Doosre customer ki key band karne ki koshish = 404 wala
	// ErrNotFound, aur key chalu rahe.
	if _, err := db.RevokeCustomerAPIKey(ctx, acc.ID, otherKey.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("doosre ki key band karna: %v", err)
	}
	already, err := db.RevokeCustomerAPIKey(ctx, acc.ID, key1.ID)
	if err != nil || already {
		t.Fatalf("pehli key band: already=%v err=%v", already, err)
	}
	if _, err := db.LookupAPIKey(ctx, plain1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("band key lookup par nahi milni chahiye thi: %v", err)
	}
	// Idempotent: dobara band karna bhi safal.
	already, err = db.RevokeCustomerAPIKey(ctx, acc.ID, key1.ID)
	if err != nil || !already {
		t.Fatalf("dobara band: already=%v err=%v", already, err)
	}
	revoked, err := db.RevokeAllCustomerAPIKeys(ctx, acc.ID)
	if err != nil || revoked != 1 {
		t.Fatalf("revoke-all keys: revoked=%d err=%v (key2 bachi thi)", revoked, err)
	}
	_ = key2

	// --- Session suchi / band karna (admin session surakshit) ---
	admin, err := db.UpsertAdmin(ctx, "access-admin-"+suffix+"@example.com", hash)
	if err != nil {
		t.Fatal(err)
	}
	defer db.pool.Exec(ctx, `DELETE FROM admins WHERE id = $1`, admin.ID)
	expires := time.Now().Add(time.Hour)
	if err := db.CreateAuthSession(ctx, "admin", "", admin.ID,
		"admin-token-hash-"+suffix, expires); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAuthSession(ctx, "customer", acc.ID, "",
		"cust-token-hash-"+suffix, expires); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateViewAsSession(ctx, acc.ID,
		"viewas-token-hash-"+suffix, expires); err != nil {
		t.Fatal(err)
	}
	sessionID := func(tokenHash string) string {
		t.Helper()
		var id string
		if err := db.pool.QueryRow(ctx,
			`SELECT id::text FROM auth_sessions WHERE token_hash = $1`,
			tokenHash).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	custSessionID := sessionID("cust-token-hash-" + suffix)
	adminSessionID := sessionID("admin-token-hash-" + suffix)

	sessions, err := db.ListCustomerSessions(ctx, acc.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("session suchi me 2 hone chahiye the (customer+view-as), mile %d", len(sessions))
	}
	readOnlySeen := false
	for _, s := range sessions {
		if s.ReadOnly {
			readOnlySeen = true
		}
		if s.ID == adminSessionID {
			t.Fatal("admin session customer suchi me aa gaya")
		}
	}
	if !readOnlySeen {
		t.Fatal("view-as session read_only=true ke saath dikhna chahiye tha")
	}
	// Admin session ko customer ke naam par band karna = 404.
	if _, err := db.RevokeCustomerSession(ctx, acc.ID, adminSessionID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("admin session band karne ki koshish: %v", err)
	}
	already, err = db.RevokeCustomerSession(ctx, acc.ID, custSessionID)
	if err != nil || already {
		t.Fatalf("customer session band: already=%v err=%v", already, err)
	}
	already, err = db.RevokeCustomerSession(ctx, acc.ID, custSessionID)
	if err != nil || !already {
		t.Fatalf("dobara session band: already=%v err=%v", already, err)
	}
	revoked, err = db.RevokeAllCustomerSessions(ctx, acc.ID)
	if err != nil || revoked != 1 {
		t.Fatalf("revoke-all sessions: revoked=%d err=%v (view-as bacha tha)", revoked, err)
	}
	// Admin session ab bhi chalu hai.
	if _, err := db.LookupAuthSession(ctx, "admin-token-hash-"+suffix); err != nil {
		t.Fatalf("admin session band ho gaya: %v", err)
	}

	// --- Naam/email badalna ---
	newName := "Naya Naam " + suffix
	customer, emailChanged, sessionsRevoked, err :=
		db.UpdateCustomerProfile(ctx, acc.ID, &newName, nil)
	if err != nil || emailChanged || sessionsRevoked != 0 {
		t.Fatalf("naam badlaav: changed=%v revoked=%d err=%v",
			emailChanged, sessionsRevoked, err)
	}
	if customer.Name != newName {
		t.Fatalf("naam nahi badla: %q", customer.Name)
	}
	// Doosre ka email = ErrEmailTaken (bade akshar me bhi).
	taken := "DOOSRA-" + suffix + "@EXAMPLE.COM"
	if _, _, _, err := db.UpdateCustomerProfile(ctx, acc.ID, nil, &taken); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("takraav wala email: %v", err)
	}
	// Wahi email dobara: session nahi band honge.
	if err := db.CreateAuthSession(ctx, "customer", acc.ID, "",
		"cust2-token-hash-"+suffix, expires); err != nil {
		t.Fatal(err)
	}
	same := "ACCESS-" + suffix + "@example.com"
	_, emailChanged, sessionsRevoked, err =
		db.UpdateCustomerProfile(ctx, acc.ID, nil, &same)
	if err != nil || emailChanged || sessionsRevoked != 0 {
		t.Fatalf("wahi email: changed=%v revoked=%d err=%v",
			emailChanged, sessionsRevoked, err)
	}
	// Naya email: normalize hoga, session band honge, API key
	// (doosre customer ki yahan jaanch ke liye nahi — apni nayi
	// key banakar) bani rahegi.
	plain3, _, err := db.CreateAPIKey(ctx, acc.ID, nil, "email ke baad")
	if err != nil {
		t.Fatal(err)
	}
	fresh := "  Naya-" + suffix + "@Example.COM "
	customer, emailChanged, sessionsRevoked, err =
		db.UpdateCustomerProfile(ctx, acc.ID, nil, &fresh)
	if err != nil || !emailChanged || sessionsRevoked != 1 {
		t.Fatalf("naya email: changed=%v revoked=%d err=%v",
			emailChanged, sessionsRevoked, err)
	}
	if customer.Email != "naya-"+suffix+"@example.com" {
		t.Fatalf("email normalize nahi hua: %q", customer.Email)
	}
	if _, err := db.LookupAuthSession(ctx, "cust2-token-hash-"+suffix); !errors.Is(err, ErrNotFound) {
		t.Fatalf("email badalne par purana session band hona chahiye tha: %v", err)
	}
	if _, err := db.LookupAPIKey(ctx, plain3); err != nil {
		t.Fatalf("email badalne par API key bani rehni chahiye thi: %v", err)
	}

	// --- Signup/maintenance helper (purani setting bacha kar) ---
	restore := func(key string) {
		value, ok, err := db.GetSetting(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		// Cleanup defer db.Close() ke baad chalta hai — taaza
		// connection kholo warna restore chup-chaap fail hoga.
		t.Cleanup(func() {
			db2, err := Open(ctx, url)
			if err != nil {
				return
			}
			defer db2.Close()
			if ok {
				_ = db2.SetSetting(ctx, key, value)
			} else {
				_ = db2.DeleteSetting(ctx, key)
			}
		})
	}
	restore(SettingSignupEnabled)
	restore(SettingMaintenanceMode)
	if err := db.DeleteSetting(ctx, SettingSignupEnabled); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSetting(ctx, SettingMaintenanceMode); err != nil {
		t.Fatal(err)
	}
	if enabled, err := db.SignupEnabled(ctx); err != nil || !enabled {
		t.Fatalf("setting na ho to signup chalu: %v %v", enabled, err)
	}
	if maintenance, err := db.MaintenanceMode(ctx); err != nil || maintenance {
		t.Fatalf("setting na ho to maintenance band: %v %v", maintenance, err)
	}
	if err := db.SetSetting(ctx, SettingSignupEnabled, "false"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(ctx, SettingMaintenanceMode, "true"); err != nil {
		t.Fatal(err)
	}
	if enabled, err := db.SignupEnabled(ctx); err != nil || enabled {
		t.Fatalf("signup band setting: %v %v", enabled, err)
	}
	if maintenance, err := db.MaintenanceMode(ctx); err != nil || !maintenance {
		t.Fatalf("maintenance chalu setting: %v %v", maintenance, err)
	}
}
