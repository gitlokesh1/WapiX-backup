package store

// Session checkpoint — ek instance ki poori WhatsApp pehchan (whatsmeow
// session store ki uski saari row) ko passphrase se band karke ek file me
// nikaalna, aur wahi file kisi (khali/band) instance me wapas daalna.
// Isse customer server badal sakta hai bina dobara QR scan kiye.
//
// Suraksha ke niyam:
//   - File ke andar ki cheez passphrase ke bina nahi khulti: PBKDF2-SHA256
//     (600k chakkar) se AES-256-GCM ki chaabi banti hai. Passphrase kabhi
//     DB/log me nahi jaata, aur kam se kam 12 akshar ka hona chahiye.
//   - Export me sirf usi device ki row jaati hai. Malik wala column
//     (our_jid/jid) poore AD JID se milaya jaata hai — sirf number ya
//     user JID (number@s.whatsapp.net) row ke kisi bhi hisse me dhoondhne
//     se doosre customer ki row bhi aa jaati (unke their_id/their_jid me
//     hamara number hota hai jab wo humse baat karte hain), jo doosre ki
//     cryptographic pehchan leak karta aur import par FK bhi todta.
//   - Import me table ke naam payload par bharosa karke nahi liye jaate:
//     sirf wahi whatsmeow_* table chalegi jo DB me asal me hai
//     (information_schema se jaanch), aur har row ka malik wahi AD JID
//     hona chahiye jo checkpoint ka hai — haath se banayi file se doosre
//     ki row ghusana band hai.
//   - Orphan claim band hai: us AD JID ki device row DB me pehle se ho
//     aur ye instance usi AD JID par bandha na ho, to import mana hai —
//     bina bandhan wali bachi hui pehchan koi checkpoint se apne naam
//     nahi kar sakta. Import par instance ki purani pehchan (doosra
//     AD JID) ki row saaf ho jaati hai, taaki orphan bane hi na.
//     Phone payload se nahi, AD JID se nikalta hai.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Checkpoint ke saaf error — API parat inhe sahi HTTP code me badalti hai.
var (
	// ErrCheckpointPassphraseShort: passphrase 12 akshar se chhota hai.
	ErrCheckpointPassphraseShort = errors.New("passphrase kam se kam 12 akshar ka hona chahiye")
	// ErrCheckpointNoLink: instance kabhi link hi nahi hua (AD JID nahi hai).
	ErrCheckpointNoLink = errors.New("link nahi hai — checkpoint ke liye pehle WhatsApp link karein")
	// ErrCheckpointNoSession: AD JID bandha hai par session store me device
	// row hi nahi hai (pehchan pehle hi saaf ho chuki hai).
	ErrCheckpointNoSession = errors.New("session DB me nahi mila — pehchan pehle hi saaf ho chuki lagti hai, dobara link karein")
	// ErrCheckpointBadFile: file checkpoint ke roop ki hi nahi hai
	// (format/version/table galat, ya file kharab hai).
	ErrCheckpointBadFile = errors.New("checkpoint file sahi nahi hai")
	// ErrCheckpointBadPassphrase: passphrase galat hai (ya file beech me
	// badli gayi hai — GCM dono me ek hi jawab deta hai).
	ErrCheckpointBadPassphrase = errors.New("passphrase galat hai ya checkpoint file kharab hai")
	// ErrCheckpointInstanceBusy: import wala instance abhi connected ya
	// link-pending hai — chalti pehchan ke upar doosri pehchan nahi chadhegi.
	ErrCheckpointInstanceBusy = errors.New("instance connected/link-pending hai — checkpoint import se pehle use disconnect karein")
	// ErrCheckpointADJIDBound: checkpoint wala AD JID pehle se kisi doosre
	// instance par bandha hai (ek session do slot ko kabhi nahi, 3.2).
	ErrCheckpointADJIDBound = errors.New("ye session pehle se kisi doosre instance par bandha hai")
)

const (
	checkpointFormat   = "wapix-checkpoint"
	checkpointVersion  = 1
	checkpointKDF      = "pbkdf2-sha256"
	checkpointCipher   = "aes-256-gcm"
	checkpointIter     = 600_000 // PBKDF2 chakkar (OWASP ki sifarish)
	checkpointSaltLen  = 16
	checkpointKeyLen   = 32 // AES-256
	checkpointMinPass  = 12
	checkpointMaxBytes = 64 << 20 // 64 MiB — isse badi file checkpoint nahi maani jaayegi
	// checkpointMaxIter import par PBKDF2 chakkar ki upari seema hai.
	// Apna export 600k likhta hai; 1.2M uska dugna hai — aane wale
	// chakkar-badhaav ke liye jagah bhi hai aur haath se banayi file
	// ek import me isse zyada CPU nahi kha sakti (pehle 5M tha, yani
	// asal file se ~8 guna mehenga kaam ek nakli file kara sakti thi).
	checkpointMaxIter = 1_200_000
	checkpointMinIter = 100_000
)

// checkpointEnvelope file ka bahari roop hai — bina passphrase khole bhi
// pehchana ja sakta hai ki ye WapiX checkpoint hai. Asal data ciphertext
// ke andar hai; phone/naam jaisi cheez bahar nahi rakhi jaati.
type checkpointEnvelope struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"` // base64
	Cipher     string `json:"cipher"`
	Nonce      string `json:"nonce"`      // base64
	Ciphertext string `json:"ciphertext"` // base64
	CreatedAt  string `json:"created_at"` // RFC3339, sirf pehchan ke liye
}

// checkpointPayload band (encrypted) hisse ke andar ki asal cheez hai.
type checkpointPayload struct {
	Version      int                        `json:"version"`
	InstanceName string                     `json:"instance_name"`
	Phone        string                     `json:"phone"`
	ADJID        string                     `json:"ad_jid"`
	CreatedAt    string                     `json:"created_at"`
	Tables       map[string]json.RawMessage `json:"tables"` // table -> row ka JSON array
}

// tableNameRe table naam ki sakht jaanch hai — naam SQL me seedha judta
// hai (identifier parameter nahi ban sakta), isliye roop pakka hona chahiye.
var tableNameRe = regexp.MustCompile(`^whatsmeow_[a-z0-9_]+$`)

// splitADJID poore AD JID (number:device@server) se number (user hissa),
// user JID (number@server) aur server nikaalta hai.
func splitADJID(adJID string) (user, userJID string, err error) {
	at := strings.LastIndex(adJID, "@")
	if at <= 0 || at == len(adJID)-1 {
		return "", "", fmt.Errorf("AD JID ka roop sahi nahi hai: %q", adJID)
	}
	local, server := adJID[:at], adJID[at+1:]
	user = local
	if colon := strings.Index(local, ":"); colon >= 0 {
		user = local[:colon]
	}
	if user == "" {
		return "", "", fmt.Errorf("AD JID ka roop sahi nahi hai: %q", adJID)
	}
	return user, user + "@" + server, nil
}

func checkPassphrase(passphrase string) error {
	if utf8.RuneCountInString(passphrase) < checkpointMinPass {
		return ErrCheckpointPassphraseShort
	}
	return nil
}

// checkpointAAD envelope ke format/version ko band hisse se baandhta hai —
// bahari pehchan badalne par khulna fail ho jaayega.
func checkpointAAD() []byte {
	return []byte(fmt.Sprintf("%s:v%d", checkpointFormat, checkpointVersion))
}

// encryptCheckpoint payload ko passphrase se band karke envelope JSON deta hai.
func encryptCheckpoint(passphrase string, payload []byte) ([]byte, error) {
	if err := checkPassphrase(passphrase); err != nil {
		return nil, err
	}
	salt := make([]byte, checkpointSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("store: checkpoint ke liye randomness nahi mili: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, checkpointIter, checkpointKeyLen)
	if err != nil {
		return nil, fmt.Errorf("store: checkpoint chaabi nahi bani: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("store: checkpoint cipher nahi bana: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("store: checkpoint GCM nahi bana: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("store: checkpoint ke liye randomness nahi mili: %w", err)
	}
	sealed := gcm.Seal(nil, nonce, payload, checkpointAAD())
	env := checkpointEnvelope{
		Format:     checkpointFormat,
		Version:    checkpointVersion,
		KDF:        checkpointKDF,
		Iterations: checkpointIter,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Cipher:     checkpointCipher,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(sealed),
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("store: checkpoint envelope nahi bana: %w", err)
	}
	return out, nil
}

// decryptCheckpoint envelope kholkar payload deta hai. Roop galat ho to
// ErrCheckpointBadFile, passphrase galat ho to ErrCheckpointBadPassphrase.
func decryptCheckpoint(passphrase string, data []byte) ([]byte, error) {
	if err := checkPassphrase(passphrase); err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > checkpointMaxBytes {
		return nil, ErrCheckpointBadFile
	}
	var env checkpointEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, ErrCheckpointBadFile
	}
	if env.Format != checkpointFormat || env.Version != checkpointVersion ||
		env.KDF != checkpointKDF || env.Cipher != checkpointCipher {
		return nil, ErrCheckpointBadFile
	}
	// Chakkar ki seema: haath se banayi file server ko PBKDF2 me fasa na de,
	// aur kamzor (kam chakkar wali) file bhi na chale.
	if env.Iterations < checkpointMinIter || env.Iterations > checkpointMaxIter {
		return nil, ErrCheckpointBadFile
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return nil, ErrCheckpointBadFile
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, ErrCheckpointBadFile
	}
	sealed, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(sealed) == 0 {
		return nil, ErrCheckpointBadFile
	}
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, env.Iterations, checkpointKeyLen)
	if err != nil {
		return nil, ErrCheckpointBadFile
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrCheckpointBadFile
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(nonce) != gcm.NonceSize() {
		return nil, ErrCheckpointBadFile
	}
	plain, err := gcm.Open(nil, nonce, sealed, checkpointAAD())
	if err != nil {
		return nil, ErrCheckpointBadPassphrase
	}
	return plain, nil
}

// querier pool aur transaction dono ke liye ek sa hai.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// whatsmeowTables DB me asal me maujood whatsmeow_* table aur unke column
// deta hai (whatsmeow_version chhodkar — wo schema ka version hai, session
// ka hissa nahi; naye server par wo wahan ke schema se aayega).
func whatsmeowTables(ctx context.Context, q querier) (map[string]map[string]bool, error) {
	rows, err := q.Query(ctx, `
		SELECT c.table_name, c.column_name
		FROM information_schema.columns c
		JOIN information_schema.tables t
		  ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = current_schema()
		  AND t.table_type = 'BASE TABLE'
		  AND c.table_name LIKE 'whatsmeow\_%' ESCAPE '\'
		  AND c.table_name <> 'whatsmeow_version'
		ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		return nil, fmt.Errorf("store: whatsmeow table suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			return nil, fmt.Errorf("store: whatsmeow table suchi padh nahi paye: %w", err)
		}
		if !tableNameRe.MatchString(table) {
			continue // ajeeb naam wali table ko haath hi nahi lagana
		}
		if out[table] == nil {
			out[table] = map[string]bool{}
		}
		out[table][column] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: whatsmeow table suchi adhuri: %w", err)
	}
	return out, nil
}

// ownerClause table ke liye "ye row is device ki hai" wali shart banata hai.
//   - our_jid/jid column ho to wahi poore AD JID ke barabar (sabse pakka).
//   - whatsmeow_lid_map me malik column nahi hai; wahan pn (sirf number)
//     ya lid (device row wala LID number) milaya jaata hai.
//   - Anjaan (bhavishya ki) table me row ke JSON roop me poora AD JID ya
//     user JID band string ke roop me dhoondha jaata hai.
func ownerClause(table string, cols map[string]bool, adJID, user, userJID, lidUser string) (string, []any) {
	switch {
	case cols["our_jid"]:
		return `t."our_jid" = $1`, []any{adJID}
	case cols["jid"]:
		return `t."jid" = $1`, []any{adJID}
	case table == "whatsmeow_lid_map" && cols["pn"] && cols["lid"]:
		return `(t."pn" = $1 OR ($2 <> '' AND t."lid" = $2))`, []any{user, lidUser}
	default:
		return `(position($1 in to_jsonb(t)::text) > 0 OR position($2 in to_jsonb(t)::text) > 0)`,
			[]any{`"` + adJID + `"`, `"` + userJID + `"`}
	}
}

// ExportCheckpoint instance ki session pehchan ko passphrase se band karke
// envelope JSON (file me rakhne layak) deta hai. Instance link na hua ho
// to ErrCheckpointNoLink. Poora padhna ek read-only snapshot me hota hai,
// taaki connected session ke beech me badalti row aadhi-adhuri na aaye.
func (d *DB) ExportCheckpoint(ctx context.Context, instanceID, passphrase string) ([]byte, error) {
	if err := checkPassphrase(passphrase); err != nil {
		return nil, err
	}
	inst, err := d.GetInstance(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if inst.ADJID == "" {
		return nil, ErrCheckpointNoLink
	}
	user, userJID, err := splitADJID(inst.ADJID)
	if err != nil {
		return nil, err
	}

	tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("store: checkpoint transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)

	tables, err := whatsmeowTables(ctx, tx)
	if err != nil {
		return nil, err
	}
	if _, ok := tables["whatsmeow_device"]; !ok {
		return nil, ErrCheckpointNoSession
	}
	// Device row hi pehchan ki jad hai — wo na ho to checkpoint khali hoga,
	// isliye yahin saaf mana karo. Saath me LID bhi le lo (lid_map ke liye).
	var lid string
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(lid, '') FROM whatsmeow_device WHERE jid = $1`, inst.ADJID).Scan(&lid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCheckpointNoSession
	}
	if err != nil {
		return nil, fmt.Errorf("store: device row nahi mili: %w", err)
	}
	lidUser := lid
	if at := strings.Index(lid, "@"); at >= 0 {
		lidUser = lid[:at]
	}

	payload := checkpointPayload{
		Version:      checkpointVersion,
		InstanceName: inst.Name,
		Phone:        inst.Phone,
		ADJID:        inst.ADJID,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		Tables:       map[string]json.RawMessage{},
	}
	if payload.Phone == "" {
		payload.Phone = user
	}
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		where, args := ownerClause(name, tables[name], inst.ADJID, user, userJID, lidUser)
		// Table naam upar regex se jaancha hua hai; identifier parameter
		// nahi ban sakta, isliye seedha judta hai.
		var rowsJSON []byte
		err := tx.QueryRow(ctx,
			`SELECT COALESCE(jsonb_agg(to_jsonb(t)), '[]'::jsonb) FROM "`+name+`" t WHERE `+where,
			args...).Scan(&rowsJSON)
		if err != nil {
			return nil, fmt.Errorf("store: checkpoint me %s padhna fail: %w", name, err)
		}
		payload.Tables[name] = json.RawMessage(rowsJSON)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("store: checkpoint snapshot band nahi hua: %w", err)
	}

	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("store: checkpoint payload nahi bana: %w", err)
	}
	return encryptCheckpoint(passphrase, plain)
}

// importOrder FK ke hisaab se table ka kram tay karta hai: device sabse
// pehle (baaki sab usi ki taraf ishara karte hain), phir app_state_version
// (mutation_macs usi par bandha hai), baaki varnamala kram me.
func importOrder(names []string) []string {
	priority := map[string]int{
		"whatsmeow_device":            0,
		"whatsmeow_app_state_version": 1,
	}
	out := append([]string(nil), names...)
	sort.Slice(out, func(i, j int) bool {
		pi, oki := priority[out[i]]
		pj, okj := priority[out[j]]
		if !oki {
			pi = 2
		}
		if !okj {
			pj = 2
		}
		if pi != pj {
			return pi < pj
		}
		return out[i] < out[j]
	})
	return out
}

// rowOwnerOK jaanchta hai ki payload ki ek row asal me isi device ki hai —
// export wale niyam ka ulta. Haath se banayi file se doosre ki row ghusana
// yahin rukta hai.
func rowOwnerOK(table string, cols map[string]bool, row map[string]json.RawMessage,
	adJID, user, userJID, lidUser string) bool {
	strField := func(name string) (string, bool) {
		raw, ok := row[name]
		if !ok {
			return "", false
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false
		}
		return s, true
	}
	switch {
	case cols["our_jid"]:
		v, ok := strField("our_jid")
		return ok && v == adJID
	case cols["jid"]:
		v, ok := strField("jid")
		return ok && v == adJID
	case table == "whatsmeow_lid_map" && cols["pn"] && cols["lid"]:
		pn, _ := strField("pn")
		lid, _ := strField("lid")
		return pn == user || (lidUser != "" && lid == lidUser)
	default:
		raw, err := json.Marshal(row)
		if err != nil {
			return false
		}
		text := string(raw)
		return strings.Contains(text, `"`+adJID+`"`) || strings.Contains(text, `"`+userJID+`"`)
	}
}

// ImportCheckpoint band checkpoint file ko instance me wapas daalta hai.
// Instance connected/link-pending ho to mana hai (ErrCheckpointInstanceBusy);
// safal hone par instance ka phone/AD JID checkpoint se lag jaata hai aur
// sthiti 'disconnected' reh jaati hai, taaki health/restart use connect
// kare. Poora kaam ek transaction me hai — beech me kuch fail ho to kuch
// bhi nahi lagta. Pehle se maujood wahi row ON CONFLICT DO NOTHING se
// chhod di jaati hai (dobara import surakshit hai).
func (d *DB) ImportCheckpoint(ctx context.Context, instanceID, passphrase string, data []byte) error {
	plain, err := decryptCheckpoint(passphrase, data)
	if err != nil {
		return err
	}
	var payload checkpointPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return ErrCheckpointBadFile
	}
	if payload.Version != checkpointVersion || payload.ADJID == "" || len(payload.Tables) == 0 {
		return ErrCheckpointBadFile
	}
	user, userJID, err := splitADJID(payload.ADJID)
	if err != nil {
		return ErrCheckpointBadFile
	}

	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: checkpoint import transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)

	// Instance ko band karke (FOR UPDATE) sthiti aur maujooda bandhan
	// jaancho — jaanch aur badlav ke beech koi aur sthiti na badal de.
	var state, currentADJID string
	err = tx.QueryRow(ctx,
		`SELECT state, COALESCE(ad_jid, '') FROM instances WHERE id = $1 FOR UPDATE`,
		instanceID).Scan(&state, &currentADJID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: instance nahi mila: %w", err)
	}
	// Sthiti ke naam session parat ke hain (StateConnected/StateLinkPending).
	if state == "connected" || state == "link-pending" {
		return fmt.Errorf("%w (sthiti: %s)", ErrCheckpointInstanceBusy, state)
	}
	// Isi AD JID ka doosra import saath-saath chal raha ho to use
	// yahin roko — jaanch aur daalna ek ke baad ek hi hoga.
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext($1))`, payload.ADJID); err != nil {
		return fmt.Errorf("store: checkpoint import lock fail: %w", err)
	}
	// Ek session do slot ko kabhi nahi (3.2) — unique index se pehle saaf
	// error do.
	var boundElsewhere bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM instances WHERE ad_jid = $1 AND id <> $2)`,
		payload.ADJID, instanceID).Scan(&boundElsewhere)
	if err != nil {
		return fmt.Errorf("store: AD JID bandhan jaanch fail: %w", err)
	}
	if boundElsewhere {
		return ErrCheckpointADJIDBound
	}

	tables, err := whatsmeowTables(ctx, tx)
	if err != nil {
		return err
	}

	// Payload ki har table DB me asal me honi chahiye, har row array of
	// object honi chahiye, aur har row ka malik yahi device hona chahiye.
	// Device row se LID bhi nikaalo (lid_map ki jaanch ke liye).
	lidUser := ""
	parsed := map[string][]map[string]json.RawMessage{}
	for name, raw := range payload.Tables {
		if _, ok := tables[name]; !ok || !tableNameRe.MatchString(name) {
			return fmt.Errorf("%w: table %s is server par nahi hai", ErrCheckpointBadFile, name)
		}
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return fmt.Errorf("%w: table %s ki row sahi roop me nahi hain", ErrCheckpointBadFile, name)
		}
		parsed[name] = rows
	}
	deviceRows, ok := parsed["whatsmeow_device"]
	if !ok || len(deviceRows) == 0 {
		return fmt.Errorf("%w: device row hi nahi hai", ErrCheckpointBadFile)
	}
	deviceFound := false
	for _, row := range deviceRows {
		var jid, lid string
		_ = json.Unmarshal(row["jid"], &jid)
		_ = json.Unmarshal(row["lid"], &lid)
		if jid == payload.ADJID {
			deviceFound = true
			lidUser = lid
			if at := strings.Index(lid, "@"); at >= 0 {
				lidUser = lid[:at]
			}
		}
	}
	if !deviceFound {
		return fmt.Errorf("%w: device row checkpoint ke AD JID se mel nahi khaati", ErrCheckpointBadFile)
	}
	for name, rows := range parsed {
		for _, row := range rows {
			if !rowOwnerOK(name, tables[name], row, payload.ADJID, user, userJID, lidUser) {
				return fmt.Errorf("%w: table %s me doosre device ki row hai", ErrCheckpointBadFile, name)
			}
		}
	}

	// Orphan claim band: is AD JID ki device row DB me pehle se hai
	// aur ye instance usi AD JID par bandha nahi hai, to import mana
	// hai. Aisi row kisi purane/bina-bandhan wale session ki bachi
	// pehchan hai — checkpoint file haath me hone se wo is instance
	// ki nahi ban jaayegi. Wahi instance, wahi AD JID ho to dobara
	// import surakshit hai (row jaisi hai waisi rahegi).
	var deviceExists bool
	err = tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM whatsmeow_device WHERE jid = $1)`,
		payload.ADJID).Scan(&deviceExists)
	if err != nil {
		return fmt.Errorf("store: device row jaanch fail: %w", err)
	}
	if deviceExists && currentADJID != payload.ADJID {
		return fmt.Errorf("%w: is session ki device row server par pehle se hai, par ye instance us par bandha nahi hai",
			ErrCheckpointADJIDBound)
	}

	// Purani pehchan saaf karo: instance par doosra AD JID bandha tha
	// to bandhan badalte hi uski row orphan ban jaati. Isi transaction
	// me uski saari row hata do — import fail ho to purani pehchan
	// bhi jaisi thi waisi rahegi (rollback).
	if currentADJID != "" && currentADJID != payload.ADJID {
		if err := deleteIdentityRows(ctx, tx, tables, currentADJID); err != nil {
			return err
		}
	}

	names := make([]string, 0, len(parsed))
	for name := range parsed {
		names = append(names, name)
	}
	for _, name := range importOrder(names) {
		if len(parsed[name]) == 0 {
			continue
		}
		// Table naam whitelist (DB me maujood) + regex se jaancha hua hai.
		// jsonb_populate_recordset row ko table ke roop me dhaal deta hai;
		// bytea ka \x wala roop wapas bytea ban jaata hai. Jo column
		// checkpoint me nahi hai wo NULL rahega (default nahi lagta) —
		// schema badal gaya ho to NOT NULL par import saaf fail hoga.
		if _, err := tx.Exec(ctx,
			`INSERT INTO "`+name+`" SELECT * FROM jsonb_populate_recordset(null::"`+name+`", $1::jsonb) ON CONFLICT DO NOTHING`,
			string(payload.Tables[name])); err != nil {
			return fmt.Errorf("store: checkpoint import me %s daalna fail: %w", name, err)
		}
	}

	// Phone payload par bharosa karke nahi — AD JID se nikaalo,
	// haath se badli file galat number nahi laga sakti.
	phone := user
	// Phone/AD JID/sthiti ek hi update me (SetADJID wala kaam, par isi
	// transaction ke andar taaki aadha import kabhi na dikhe). Sthiti
	// disconnected: health/restart connect karega, yahan seedha connect
	// nahi hota. Purani rok (restricted_until) saaf — nayi pehchan ke
	// saath purani rok ka matlab nahi banta.
	tag, err := tx.Exec(ctx, `
		UPDATE instances SET
			phone = $2,
			ad_jid = $3,
			state = 'disconnected',
			detail = 'checkpoint import ho gaya hai — connect ka intezaar hai',
			restricted_until = NULL,
			updated_at = now()
		WHERE id = $1`, instanceID, phone, payload.ADJID)
	if err != nil {
		return fmt.Errorf("store: checkpoint ke baad instance nahi badla: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: checkpoint import commit fail: %w", err)
	}
	return nil
}

// deleteIdentityRows ek AD JID ki saari whatsmeow row hata deta hai
// (import par purani pehchan saaf karne ke liye, taaki orphan na
// bane). Kram import ka ulta hai: pehle baccha table, device sabse
// baad me (FK). Anjaan table me sirf poora AD JID wali row hategi —
// sirf user JID milne par nahi, kyunki doosre customer ki row me bhi
// hamara user JID (their_id/their_jid) ho sakta hai, wo nahi udna
// chahiye.
func deleteIdentityRows(ctx context.Context, tx pgx.Tx,
	tables map[string]map[string]bool, adJID string) error {
	user, userJID, err := splitADJID(adJID)
	if err != nil {
		return fmt.Errorf("store: purani pehchan ka AD JID sahi nahi hai: %w", err)
	}
	lidUser := ""
	if _, ok := tables["whatsmeow_device"]; ok {
		var lid string
		err := tx.QueryRow(ctx,
			`SELECT COALESCE(lid, '') FROM whatsmeow_device WHERE jid = $1`,
			adJID).Scan(&lid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("store: purani pehchan ki device row nahi mili: %w", err)
		}
		lidUser = lid
		if at := strings.Index(lid, "@"); at >= 0 {
			lidUser = lid[:at]
		}
	}
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	ordered := importOrder(names)
	for i := len(ordered) - 1; i >= 0; i-- {
		name := ordered[i]
		cols := tables[name]
		var where string
		var args []any
		if cols["our_jid"] || cols["jid"] ||
			(name == "whatsmeow_lid_map" && cols["pn"] && cols["lid"]) {
			where, args = ownerClause(name, cols, adJID, user, userJID, lidUser)
		} else {
			// Anjaan table: sirf poora AD JID band string ke roop me.
			where = `position($1 in to_jsonb(t)::text) > 0`
			args = []any{`"` + adJID + `"`}
		}
		// Table naam whitelist (DB me maujood) + regex se jaancha hua hai.
		if _, err := tx.Exec(ctx,
			`DELETE FROM "`+name+`" t WHERE `+where, args...); err != nil {
			return fmt.Errorf("store: purani pehchan ki %s row saaf nahi hui: %w", name, err)
		}
	}
	return nil
}
