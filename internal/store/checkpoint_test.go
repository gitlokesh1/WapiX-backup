package store

// Checkpoint test: band-khulne ka chakkar bina DB ke, aur poora
// export/import asal PostgreSQL par (WAPIX_TEST_DATABASE_URL set ho tabhi,
// billing_test.go wala hi tareeka). DB test nakli whatsmeow_* table banata
// hai, isliye khali test DB par chalana hai — asal session wale DB par nahi.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestCheckpointEncryptRoundtrip(t *testing.T) {
	pass := "mera-gupt-passphrase-123"
	payload := []byte(`{"version":1,"ad_jid":"919999900001:7@s.whatsapp.net"}`)

	sealed, err := encryptCheckpoint(pass, payload)
	if err != nil {
		t.Fatalf("band nahi hua: %v", err)
	}
	// Envelope ka roop: pehchan bahar, asal cheez andar band.
	var env checkpointEnvelope
	if err := json.Unmarshal(sealed, &env); err != nil {
		t.Fatalf("envelope JSON nahi hai: %v", err)
	}
	if env.Format != "wapix-checkpoint" || env.Version != 1 ||
		env.KDF != "pbkdf2-sha256" || env.Cipher != "aes-256-gcm" {
		t.Fatalf("envelope pehchan galat: %+v", env)
	}
	if env.Iterations != 600_000 {
		t.Fatalf("PBKDF2 chakkar 600000 chahiye, mila %d", env.Iterations)
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != 16 {
		t.Fatalf("salt 16 byte base64 chahiye: %v (%d byte)", err, len(salt))
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != 12 {
		t.Fatalf("nonce 12 byte base64 chahiye: %v (%d byte)", err, len(nonce))
	}
	if strings.Contains(string(sealed), "919999900001") || strings.Contains(string(sealed), pass) {
		t.Fatal("envelope me asal number/passphrase saaf dikh raha hai")
	}

	opened, err := decryptCheckpoint(pass, sealed)
	if err != nil {
		t.Fatalf("khula nahi: %v", err)
	}
	if string(opened) != string(payload) {
		t.Fatalf("khula payload alag hai: %s", opened)
	}

	// Galat passphrase par saaf error.
	if _, err := decryptCheckpoint("galat-passphrase-456", sealed); !errors.Is(err, ErrCheckpointBadPassphrase) {
		t.Fatalf("galat passphrase par ErrCheckpointBadPassphrase chahiye, mila %v", err)
	}

	// Beech me badli file bhi nahi khulni chahiye.
	raw, _ := base64.StdEncoding.DecodeString(env.Ciphertext)
	raw[0] ^= 0xff
	env.Ciphertext = base64.StdEncoding.EncodeToString(raw)
	tampered, _ := json.Marshal(env)
	if _, err := decryptCheckpoint(pass, tampered); !errors.Is(err, ErrCheckpointBadPassphrase) {
		t.Fatalf("badli file par ErrCheckpointBadPassphrase chahiye, mila %v", err)
	}

	// Chhota passphrase dono taraf mana hai.
	if _, err := encryptCheckpoint("chhota", payload); !errors.Is(err, ErrCheckpointPassphraseShort) {
		t.Fatalf("chhote passphrase par error chahiye, mila %v", err)
	}
	if _, err := decryptCheckpoint("chhota", sealed); !errors.Is(err, ErrCheckpointPassphraseShort) {
		t.Fatalf("chhote passphrase par error chahiye, mila %v", err)
	}

	// Checkpoint hi nahi hai to BadFile.
	if _, err := decryptCheckpoint(pass, []byte("ye checkpoint nahi hai")); !errors.Is(err, ErrCheckpointBadFile) {
		t.Fatalf("kharab file par ErrCheckpointBadFile chahiye, mila %v", err)
	}
	if _, err := decryptCheckpoint(pass, []byte(`{"format":"kuch-aur","version":1}`)); !errors.Is(err, ErrCheckpointBadFile) {
		t.Fatalf("doosre format par ErrCheckpointBadFile chahiye, mila %v", err)
	}
}

func TestSplitADJID(t *testing.T) {
	user, userJID, err := splitADJID("919999900001:7@s.whatsapp.net")
	if err != nil || user != "919999900001" || userJID != "919999900001@s.whatsapp.net" {
		t.Fatalf("AD JID todna galat: %q %q %v", user, userJID, err)
	}
	// Device 0 par JID me device hissa hota hi nahi.
	user, userJID, err = splitADJID("919999900001@s.whatsapp.net")
	if err != nil || user != "919999900001" || userJID != "919999900001@s.whatsapp.net" {
		t.Fatalf("bina-device JID todna galat: %q %q %v", user, userJID, err)
	}
	if _, _, err := splitADJID("bina-at-wala"); err == nil {
		t.Fatal("galat JID par error chahiye tha")
	}
}

func TestCheckpointExportImportIntegration(t *testing.T) {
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
	pool := db.Pool()

	// Nakli whatsmeow schema — asal table ka chhota roop, FK samet.
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS whatsmeow_device (
			jid TEXT PRIMARY KEY, lid TEXT,
			registration_id BIGINT NOT NULL, noise_key bytea NOT NULL,
			platform TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_identity_keys (
			our_jid TEXT, their_id TEXT, identity bytea NOT NULL,
			PRIMARY KEY (our_jid, their_id),
			FOREIGN KEY (our_jid) REFERENCES whatsmeow_device(jid) ON DELETE CASCADE)`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_app_state_version (
			jid TEXT, name TEXT, version BIGINT NOT NULL, hash bytea NOT NULL,
			PRIMARY KEY (jid, name),
			FOREIGN KEY (jid) REFERENCES whatsmeow_device(jid) ON DELETE CASCADE)`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_app_state_mutation_macs (
			jid TEXT, name TEXT, version BIGINT, index_mac bytea, value_mac bytea NOT NULL,
			PRIMARY KEY (jid, name, version, index_mac),
			FOREIGN KEY (jid, name) REFERENCES whatsmeow_app_state_version(jid, name) ON DELETE CASCADE)`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_privacy_tokens (
			our_jid TEXT, their_jid TEXT, token bytea NOT NULL, timestamp BIGINT NOT NULL,
			PRIMARY KEY (our_jid, their_jid))`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_lid_map (
			lid TEXT PRIMARY KEY, pn TEXT UNIQUE NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_version (version INT)`,
		`CREATE TABLE IF NOT EXISTS whatsmeow_future_thing (owner TEXT, note TEXT)`,
	}
	for _, q := range ddl {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("nakli table nahi bani: %v", err)
		}
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS
			whatsmeow_future_thing, whatsmeow_version, whatsmeow_lid_map,
			whatsmeow_privacy_tokens, whatsmeow_app_state_mutation_macs,
			whatsmeow_app_state_version, whatsmeow_identity_keys,
			whatsmeow_device CASCADE`)
	}()

	const (
		ownADJID    = "919999900001:7@s.whatsapp.net"
		sameNumAD   = "919999900001:9@s.whatsapp.net" // wahi number, doosra device
		otherADJID  = "918888800002:3@s.whatsapp.net" // doosra customer
		ownUserJID  = "919999900001@s.whatsapp.net"
		otherUserID = "918888800002@s.whatsapp.net"
		pass        = "checkpoint-test-passphrase"
	)
	noiseKey := []byte("0123456789abcdef0123456789abcdef")
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO whatsmeow_device (jid, lid, registration_id, noise_key, platform)
		  VALUES ($1, '123456789012345@lid', 424242, $2, 'test')`, []any{ownADJID, noiseKey}},
		{`INSERT INTO whatsmeow_device (jid, lid, registration_id, noise_key)
		  VALUES ($1, '123456789012345@lid', 111, $2)`, []any{sameNumAD, noiseKey}},
		{`INSERT INTO whatsmeow_device (jid, lid, registration_id, noise_key)
		  VALUES ($1, '999888777666555@lid', 222, $2)`, []any{otherADJID, noiseKey}},
		{`INSERT INTO whatsmeow_identity_keys (our_jid, their_id, identity)
		  VALUES ($1, $2, $3)`, []any{ownADJID, otherUserID, noiseKey}},
		// Doosre customer ki row jisme their_id hamara number hai — export
		// me ye bilkul nahi aani chahiye.
		{`INSERT INTO whatsmeow_identity_keys (our_jid, their_id, identity)
		  VALUES ($1, $2, $3)`, []any{otherADJID, ownUserJID, noiseKey}},
		{`INSERT INTO whatsmeow_identity_keys (our_jid, their_id, identity)
		  VALUES ($1, $2, $3)`, []any{sameNumAD, otherUserID, noiseKey}},
		{`INSERT INTO whatsmeow_app_state_version (jid, name, version, hash)
		  VALUES ($1, 'critical_block', 5, $2)`, []any{ownADJID, noiseKey}},
		{`INSERT INTO whatsmeow_app_state_mutation_macs (jid, name, version, index_mac, value_mac)
		  VALUES ($1, 'critical_block', 5, $2, $2)`, []any{ownADJID, noiseKey}},
		{`INSERT INTO whatsmeow_privacy_tokens (our_jid, their_jid, token, timestamp)
		  VALUES ($1, $2, $3, 1700000000)`, []any{ownADJID, otherUserID, noiseKey}},
		{`INSERT INTO whatsmeow_privacy_tokens (our_jid, their_jid, token, timestamp)
		  VALUES ($1, $2, $3, 1700000000)`, []any{otherADJID, ownUserJID, noiseKey}},
		{`INSERT INTO whatsmeow_lid_map (lid, pn) VALUES ('123456789012345', '919999900001')`, nil},
		{`INSERT INTO whatsmeow_lid_map (lid, pn) VALUES ('999888777666555', '918888800002')`, nil},
		{`INSERT INTO whatsmeow_version (version) VALUES (16)`, nil},
		{`INSERT INTO whatsmeow_future_thing (owner, note) VALUES ($1, 'apna')`, []any{ownUserJID}},
		{`INSERT INTO whatsmeow_future_thing (owner, note) VALUES ($1, 'doosra')`, []any{otherUserID}},
	}
	for _, s := range seed {
		if _, err := pool.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed row nahi gayi: %v", err)
		}
	}

	customer, err := db.CreateCustomer(ctx, "Checkpoint Test", "starter", 5)
	if err != nil {
		t.Fatalf("customer nahi bana: %v", err)
	}
	inst1, err := db.CreateInstance(ctx, customer.ID, "Purana server")
	if err != nil {
		t.Fatalf("instance nahi bana: %v", err)
	}
	inst2, err := db.CreateInstance(ctx, customer.ID, "Naya server")
	if err != nil {
		t.Fatalf("instance nahi bana: %v", err)
	}
	defer func() {
		_ = db.DeleteInstance(ctx, inst1.ID)
		_ = db.DeleteInstance(ctx, inst2.ID)
	}()
	if err := db.UpdateInstanceState(ctx, inst1.ID, "disconnected",
		"919999900001", ownADJID, "", nil); err != nil {
		t.Fatalf("instance pehchan nahi lagi: %v", err)
	}

	// Link na hue instance ka checkpoint nahi banta; chhota passphrase bhi mana.
	if _, err := db.ExportCheckpoint(ctx, inst2.ID, pass); !errors.Is(err, ErrCheckpointNoLink) {
		t.Fatalf("bina link export par ErrCheckpointNoLink chahiye, mila %v", err)
	}
	if _, err := db.ExportCheckpoint(ctx, inst1.ID, "chhota"); !errors.Is(err, ErrCheckpointPassphraseShort) {
		t.Fatalf("chhote passphrase par error chahiye, mila %v", err)
	}

	sealed, err := db.ExportCheckpoint(ctx, inst1.ID, pass)
	if err != nil {
		t.Fatalf("export fail: %v", err)
	}

	// Band hisse ke andar jaanch: sirf apni row, whatsmeow_version nahi.
	plain, err := decryptCheckpoint(pass, sealed)
	if err != nil {
		t.Fatalf("export khula nahi: %v", err)
	}
	var payload checkpointPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatalf("payload JSON nahi hai: %v", err)
	}
	if payload.ADJID != ownADJID || payload.Phone != "919999900001" || payload.InstanceName != "Purana server" {
		t.Fatalf("payload pehchan galat: %+v", payload)
	}
	if _, ok := payload.Tables["whatsmeow_version"]; ok {
		t.Fatal("whatsmeow_version checkpoint me nahi hona chahiye")
	}
	rowCount := func(table string) int {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(payload.Tables[table], &rows); err != nil {
			t.Fatalf("%s ki row padh nahi paye: %v", table, err)
		}
		return len(rows)
	}
	for table, want := range map[string]int{
		"whatsmeow_device":                  1, // wahi number wala doosra device nahi
		"whatsmeow_identity_keys":           1, // doosre customer ki row nahi
		"whatsmeow_app_state_version":       1,
		"whatsmeow_app_state_mutation_macs": 1,
		"whatsmeow_privacy_tokens":          1,
		"whatsmeow_lid_map":                 1, // sirf apna pn/lid
		"whatsmeow_future_thing":            1, // anjaan table: user JID wala match
	} {
		if got := rowCount(table); got != want {
			t.Fatalf("%s me %d row chahiye thi, mili %d", table, want, got)
		}
	}
	// bytea ka roop: noise_key \x hex me aana chahiye, waisa ka waisa.
	var deviceRows []map[string]json.RawMessage
	_ = json.Unmarshal(payload.Tables["whatsmeow_device"], &deviceRows)
	var gotNoise string
	_ = json.Unmarshal(deviceRows[0]["noise_key"], &gotNoise)
	if gotNoise != `\x`+hex.EncodeToString(noiseKey) {
		t.Fatalf("noise_key ka roop galat: %q", gotNoise)
	}

	// Galat passphrase se import nahi hoga.
	if err := db.ImportCheckpoint(ctx, inst2.ID, "galat-passphrase-789", sealed); !errors.Is(err, ErrCheckpointBadPassphrase) {
		t.Fatalf("galat passphrase import par error chahiye, mila %v", err)
	}

	// Connected instance par import mana hai.
	if err := db.UpdateInstanceState(ctx, inst1.ID, "connected", "", "", "", nil); err != nil {
		t.Fatalf("sthiti nahi badli: %v", err)
	}
	if err := db.ImportCheckpoint(ctx, inst1.ID, pass, sealed); !errors.Is(err, ErrCheckpointInstanceBusy) {
		t.Fatalf("connected par import mana hona chahiye, mila %v", err)
	}
	if err := db.UpdateInstanceState(ctx, inst1.ID, "disconnected", "", "", "", nil); err != nil {
		t.Fatalf("sthiti nahi badli: %v", err)
	}
	// Wahi checkpoint wapas usi instance me — dobara import surakshit hai.
	if err := db.ImportCheckpoint(ctx, inst1.ID, pass, sealed); err != nil {
		t.Fatalf("dobara import fail: %v", err)
	}

	// Naya server wala haal: apni pehchan DB se gayi (device delete par
	// FK cascade se baaki row bhi), phir checkpoint inst2 me daalo.
	// Pehle inst1 se bandhan hatao, warna ek session do slot wala niyam rokega.
	if err := db.SetADJID(ctx, inst1.ID, ""); err != nil {
		t.Fatalf("bandhan nahi hata: %v", err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM whatsmeow_device WHERE jid = $1`, []any{ownADJID}},
		{`DELETE FROM whatsmeow_privacy_tokens WHERE our_jid = $1`, []any{ownADJID}},
		{`DELETE FROM whatsmeow_lid_map WHERE pn = '919999900001'`, nil},
		{`DELETE FROM whatsmeow_future_thing WHERE owner = $1`, []any{ownUserJID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("purani pehchan saaf nahi hui: %v", err)
		}
	}

	if err := db.ImportCheckpoint(ctx, inst2.ID, pass, sealed); err != nil {
		t.Fatalf("import fail: %v", err)
	}
	fresh, err := db.GetInstance(ctx, inst2.ID)
	if err != nil {
		t.Fatalf("instance nahi mila: %v", err)
	}
	if fresh.ADJID != ownADJID || fresh.Phone != "919999900001" || fresh.State != "disconnected" {
		t.Fatalf("import ke baad instance galat: %+v", fresh)
	}
	var backNoise []byte
	if err := pool.QueryRow(ctx,
		`SELECT noise_key FROM whatsmeow_device WHERE jid = $1`, ownADJID).Scan(&backNoise); err != nil {
		t.Fatalf("device row wapas nahi aayi: %v", err)
	}
	if string(backNoise) != string(noiseKey) {
		t.Fatal("noise_key wapas aakar badal gaya")
	}
	count := func(sql string, args ...any) int {
		var n int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("ginati fail: %v", err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM whatsmeow_identity_keys WHERE our_jid = $1`, ownADJID); n != 1 {
		t.Fatalf("identity row wapas 1 chahiye, mili %d", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_app_state_mutation_macs WHERE jid = $1`, ownADJID); n != 1 {
		t.Fatalf("mutation mac row wapas 1 chahiye, mili %d", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_lid_map WHERE pn = '919999900001'`); n != 1 {
		t.Fatalf("lid_map row wapas 1 chahiye, mili %d", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_future_thing WHERE owner = $1`, ownUserJID); n != 1 {
		t.Fatalf("future table row wapas 1 chahiye, mili %d", n)
	}
	// Doosre customer ki row ko haath nahi laga.
	if n := count(`SELECT count(*) FROM whatsmeow_identity_keys WHERE our_jid = $1`, otherADJID); n != 1 {
		t.Fatalf("doosre customer ki identity row badal gayi: %d", n)
	}

	// Ek baar aur import — phir bhi ek hi device row rahegi.
	if err := db.ImportCheckpoint(ctx, inst2.ID, pass, sealed); err != nil {
		t.Fatalf("dusra import fail: %v", err)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_device WHERE jid = $1`, ownADJID); n != 1 {
		t.Fatalf("device row %d ho gayi, 1 chahiye thi", n)
	}

	// --- Orphan claim band ---
	// inst2 bandha hai, device row hai. Bandhan hata do to device row
	// orphan ban jaayegi — ab koi doosra instance checkpoint se use
	// apne naam nahi kar sakta.
	inst3, err := db.CreateInstance(ctx, customer.ID, "Orphan daavedar")
	if err != nil {
		t.Fatalf("instance nahi bana: %v", err)
	}
	defer func() { _ = db.DeleteInstance(ctx, inst3.ID) }()
	if err := db.SetADJID(ctx, inst2.ID, ""); err != nil {
		t.Fatalf("bandhan nahi hata: %v", err)
	}
	if err := db.ImportCheckpoint(ctx, inst3.ID, pass, sealed); !errors.Is(err, ErrCheckpointADJIDBound) {
		t.Fatalf("orphan device row ka claim mana hona chahiye tha, mila %v", err)
	}
	// Asal malik ko bandhan wapas do — usi par dobara import chalega.
	if err := db.SetADJID(ctx, inst2.ID, ownADJID); err != nil {
		t.Fatalf("bandhan wapas nahi laga: %v", err)
	}

	// --- Phone payload par bharosa nahi ---
	// Payload me jhootha phone likhkar dobara band karo; import ke
	// baad phone AD JID wala hi hona chahiye.
	payload.Phone = "910000000000"
	plainJhootha, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	sealedJhootha, err := encryptCheckpoint(pass, plainJhootha)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ImportCheckpoint(ctx, inst2.ID, pass, sealedJhootha); err != nil {
		t.Fatalf("jhootha-phone import fail: %v", err)
	}
	fresh, err = db.GetInstance(ctx, inst2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Phone != "919999900001" {
		t.Fatalf("phone AD JID se aana chahiye tha, mila %q", fresh.Phone)
	}

	// --- Purani pehchan saaf ---
	// instOld par wahi number ka doosra device (sameNumAD) bandha hai,
	// uski device/identity row DB me hain. Pehle apni (own) pehchan
	// DB se hatao taaki checkpoint import ho sake, phir instOld me
	// import karo — sameNumAD ki row orphan nahi bachni chahiye,
	// doosre customer (otherADJID) ki row ko haath nahi lagna chahiye.
	instOld, err := db.CreateInstance(ctx, customer.ID, "Purani pehchan wala")
	if err != nil {
		t.Fatalf("instance nahi bana: %v", err)
	}
	defer func() { _ = db.DeleteInstance(ctx, instOld.ID) }()
	if err := db.UpdateInstanceState(ctx, instOld.ID, "disconnected",
		"919999900001", sameNumAD, "", nil); err != nil {
		t.Fatalf("purani pehchan nahi lagi: %v", err)
	}
	if err := db.SetADJID(ctx, inst2.ID, ""); err != nil {
		t.Fatalf("bandhan nahi hata: %v", err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM whatsmeow_device WHERE jid = $1`, []any{ownADJID}},
		{`DELETE FROM whatsmeow_privacy_tokens WHERE our_jid = $1`, []any{ownADJID}},
		{`DELETE FROM whatsmeow_lid_map WHERE pn = '919999900001'`, nil},
		{`DELETE FROM whatsmeow_future_thing WHERE owner = $1`, []any{ownUserJID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("apni pehchan saaf nahi hui: %v", err)
		}
	}
	if err := db.ImportCheckpoint(ctx, instOld.ID, pass, sealed); err != nil {
		t.Fatalf("purani pehchan wale instance me import fail: %v", err)
	}
	fresh, err = db.GetInstance(ctx, instOld.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ADJID != ownADJID || fresh.Phone != "919999900001" {
		t.Fatalf("import ke baad instance galat: %+v", fresh)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_device WHERE jid = $1`, sameNumAD); n != 0 {
		t.Fatalf("purani pehchan ki device row orphan bach gayi: %d", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_identity_keys WHERE our_jid = $1`, sameNumAD); n != 0 {
		t.Fatalf("purani pehchan ki identity row orphan bach gayi: %d", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_device WHERE jid = $1`, ownADJID); n != 1 {
		t.Fatalf("nayi pehchan ki device row %d hai, 1 chahiye thi", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_identity_keys WHERE our_jid = $1`, otherADJID); n != 1 {
		t.Fatalf("doosre customer ki identity row badal gayi: %d", n)
	}
	if n := count(`SELECT count(*) FROM whatsmeow_device WHERE jid = $1`, otherADJID); n != 1 {
		t.Fatalf("doosre customer ki device row badal gayi: %d", n)
	}
}
