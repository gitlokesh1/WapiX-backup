package store

// Asal whatsmeow schema (third_party ki 00-latest-schema.sql) par
// checkpoint chakkar — uuid/bytea/bool/FK kram sab asal roop me.

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestCheckpointRealSchemaIntegration(t *testing.T) {
	url := os.Getenv("WAPIX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WAPIX_TEST_DATABASE_URL set nahi hai")
	}
	ctx := context.Background()
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool := db.Pool()
	schema, err := os.ReadFile("../../third_party/whatsmeow/store/sqlstore/upgrades/00-latest-schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(schema)); err != nil {
		t.Fatalf("asal schema nahi laga: %v", err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS
			whatsmeow_retry_buffer, whatsmeow_event_buffer, whatsmeow_lid_map,
			whatsmeow_nct_salt, whatsmeow_privacy_tokens, whatsmeow_message_secrets,
			whatsmeow_chat_settings, whatsmeow_contacts,
			whatsmeow_app_state_mutation_macs, whatsmeow_app_state_version,
			whatsmeow_app_state_sync_keys, whatsmeow_sender_keys, whatsmeow_sessions,
			whatsmeow_pre_keys, whatsmeow_identity_keys, whatsmeow_device CASCADE`)
	}()

	const adJID = "917777700003:12@s.whatsapp.net"
	b32 := []byte(strings.Repeat("a", 32))
	b64 := []byte(strings.Repeat("b", 64))
	b128 := []byte(strings.Repeat("c", 128))
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO whatsmeow_device (jid, lid, facebook_uuid, registration_id,
			noise_key, identity_key, signed_pre_key, signed_pre_key_id, signed_pre_key_sig,
			adv_key, adv_details, adv_account_sig, adv_account_sig_key, adv_device_sig,
			platform, business_name, push_name, lid_migration_ts, companion_meta_nonce)
		  VALUES ($1,'111222333444555@lid','123e4567-e89b-12d3-a456-426614174000',987654321,
			$2,$2,$2,77,$3,$2,$2,$3,$2,$3,'android','Dukaan','Lokesh',1700000000,'nonce-x')`,
			[]any{adJID, b32, b64}},
		{`INSERT INTO whatsmeow_identity_keys VALUES ($1,'916666600004@s.whatsapp.net',$2)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_pre_keys VALUES ($1,5,$2,true)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_sessions VALUES ($1,'916666600004:2@s.whatsapp.net',$2)`, []any{adJID, b64}},
		{`INSERT INTO whatsmeow_sender_keys VALUES ($1,'120363@g.us','916666600004:2@s.whatsapp.net',$2)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_app_state_sync_keys VALUES ($1,$2,$2,1700000000,$2)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_app_state_version VALUES ($1,'critical_block',9,$2)`, []any{adJID, b128}},
		{`INSERT INTO whatsmeow_app_state_mutation_macs VALUES ($1,'critical_block',9,$2,$2)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_contacts VALUES ($1,'916666600004@s.whatsapp.net','A','A B','push','biz',NULL)`, []any{adJID}},
		{`INSERT INTO whatsmeow_chat_settings VALUES ($1,'916666600004@s.whatsapp.net',0,true,false,'')`, []any{adJID}},
		{`INSERT INTO whatsmeow_message_secrets VALUES ($1,'916666600004@s.whatsapp.net','916666600004@s.whatsapp.net','MSG1',$2)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_privacy_tokens VALUES ($1,'916666600004@s.whatsapp.net',$2,1700000000,NULL)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_nct_salt VALUES ($1,$2)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_lid_map VALUES ('111222333444555','917777700003')`, nil},
		{`INSERT INTO whatsmeow_event_buffer VALUES ($1,$2,$2,1700000000,1700000001)`, []any{adJID, b32}},
		{`INSERT INTO whatsmeow_retry_buffer VALUES ($1,'916666600004@s.whatsapp.net','MSG1','fmt',$2,1700000000)`, []any{adJID, b32}},
	}
	for _, s := range seed {
		if _, err := pool.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed fail: %v", err)
		}
	}

	customer, err := db.CreateCustomer(ctx, "Real Schema Test", "starter", 5)
	if err != nil {
		t.Fatal(err)
	}
	inst1, _ := db.CreateInstance(ctx, customer.ID, "ek")
	inst2, _ := db.CreateInstance(ctx, customer.ID, "do")
	defer func() { _ = db.DeleteInstance(ctx, inst1.ID); _ = db.DeleteInstance(ctx, inst2.ID) }()
	if err := db.UpdateInstanceState(ctx, inst1.ID, "disconnected", "917777700003", adJID, "", nil); err != nil {
		t.Fatal(err)
	}
	sealed, err := db.ExportCheckpoint(ctx, inst1.ID, "real-schema-passphrase")
	if err != nil {
		t.Fatalf("export fail: %v", err)
	}
	t.Logf("checkpoint size: %d byte", len(sealed))

	if err := db.SetADJID(ctx, inst1.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DELETE FROM whatsmeow_device WHERE jid='` + adJID + `'`,
		`DELETE FROM whatsmeow_privacy_tokens WHERE our_jid='` + adJID + `'`,
		`DELETE FROM whatsmeow_lid_map WHERE pn='917777700003'`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ImportCheckpoint(ctx, inst2.ID, "real-schema-passphrase", sealed); err != nil {
		t.Fatalf("import fail: %v", err)
	}
	for _, table := range []string{
		"whatsmeow_device", "whatsmeow_identity_keys", "whatsmeow_pre_keys",
		"whatsmeow_sessions", "whatsmeow_sender_keys", "whatsmeow_app_state_sync_keys",
		"whatsmeow_app_state_version", "whatsmeow_app_state_mutation_macs",
		"whatsmeow_contacts", "whatsmeow_chat_settings", "whatsmeow_message_secrets",
		"whatsmeow_privacy_tokens", "whatsmeow_nct_salt", "whatsmeow_lid_map",
		"whatsmeow_event_buffer", "whatsmeow_retry_buffer",
	} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%s me %d row, 1 chahiye thi", table, n)
		}
	}
	var uuid string
	var uploaded bool
	if err := pool.QueryRow(ctx, `SELECT facebook_uuid::text FROM whatsmeow_device WHERE jid=$1`, adJID).Scan(&uuid); err != nil || uuid != "123e4567-e89b-12d3-a456-426614174000" {
		t.Fatalf("uuid wapas galat: %q %v", uuid, err)
	}
	if err := pool.QueryRow(ctx, `SELECT uploaded FROM whatsmeow_pre_keys WHERE jid=$1`, adJID).Scan(&uploaded); err != nil || !uploaded {
		t.Fatalf("bool wapas galat: %v %v", uploaded, err)
	}
}
