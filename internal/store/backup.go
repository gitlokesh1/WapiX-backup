package store

// Admin backup (version 2): streaming JSON + SHA-256 manifest.
//
// Pehle poora backup RAM me banta tha ([]map ki suchi) — messages
// aur webhook_deliveries badhne par ye memory kha jaata. Ab har
// section ki har pankti (row) DB se aate hi likh di jaati hai;
// ek samay par sirf ek row memory me rehti hai.
//
// File ke ant me "manifest" aata hai: har section ki row-ginti aur
// SHA-256 hash, aur un sab par bana overall hash. Hash ka niyam
// pakka hai taaki koi bhi jaanch sake:
//   - array section: har row ke compact JSON bytes ke baad "\n",
//     kram se hash me daalo;
//   - announcement/plan_prices: compact JSON (ya "null") + "\n";
//   - overall: har section ke liye "naam:rows:sha256\n" ki line,
//     neeche diye pakke kram me.
// Adhoori/kharab file me ya manifest hoga hi nahi, ya hash
// milega nahi — VerifyBackup dono pakad leta hai.
//
// Session token aur plaintext secret isme kabhi nahi: API key
// sirf hash ke saath, webhook secret ke bina (sirf has_secret),
// password sirf hash. Restore ka raasta jaan-boojhkar nahi hai
// (wajah: backup se seedha DB badalna sabse bada jokhim hai —
// purani file se naya data ud sakta hai, hash wale password/key
// wapas ghus sakte hain, aur WhatsApp session is file me hai hi
// nahi isliye aadha restore hoga; restore kabhi bane to pehle
// VerifyBackup + dry-run + typed-confirm + audit lagega).

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"
)

// BackupVersion file ke "version" field ka moolya hai. Version 1
// me manifest nahi tha; version 2 me hai.
const BackupVersion = 2

// Backup saari mukhya table ka data hai (RAM wala roop; bade
// backup ke liye WriteBackup streaming istemal karo).
type Backup struct {
	GeneratedAt       time.Time        `json:"generated_at"`
	Version           int              `json:"version"`
	Customers         []map[string]any `json:"customers"`
	Admins            []map[string]any `json:"admins"`
	Instances         []map[string]any `json:"instances"`
	APIKeys           []map[string]any `json:"api_keys"`
	Messages          []map[string]any `json:"messages"`
	Webhooks          []map[string]any `json:"webhooks"`
	DisconnectLogs    []map[string]any `json:"disconnect_logs"`
	WebhookDeliveries []map[string]any `json:"webhook_deliveries"`
	Settings          []map[string]any `json:"settings"`
	Announcement      json.RawMessage  `json:"announcement"`
	PlanPrices        json.RawMessage  `json:"plan_prices"`
	AuditLog          []map[string]any `json:"audit_log"`
	Manifest          *BackupManifest  `json:"manifest,omitempty"`
}

// BackupSectionInfo ek section ki row-ginti aur SHA-256 hash hai.
type BackupSectionInfo struct {
	Rows   int64  `json:"rows"`
	SHA256 string `json:"sha256"`
}

// BackupManifest file ke ant me aane wala hash-manifest hai.
type BackupManifest struct {
	Algorithm     string                       `json:"algorithm"`
	Sections      map[string]BackupSectionInfo `json:"sections"`
	OverallSHA256 string                       `json:"overall_sha256"`
}

// TotalRows saare section ki kul row-ginti deta hai.
func (m *BackupManifest) TotalRows() int64 {
	var total int64
	for _, info := range m.Sections {
		total += info.Rows
	}
	return total
}

// ErrBackupCorrupt: file adhoori hai ya hash nahi milta.
// Machine-code "backup_corrupt" hai; vivaran section ka naam deta
// hai taaki bhavishya ka restore raasta saaf error de sake.
var ErrBackupCorrupt = errors.New("backup_corrupt")

func corruptf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBackupCorrupt, fmt.Sprintf(format, args...))
}

// backupSectionDef ek section ki paribhasha hai: ya to query wali
// array, ya settings se aane wala ek JSON moolya (settingKey).
type backupSectionDef struct {
	name       string
	query      string
	settingKey string
}

// backupSections pakka kram hai — manifest ka overall hash isi
// kram par banta hai, isliye kram badalna version badalna hai.
var backupSections = []backupSectionDef{
	{name: "customers", query: `SELECT id::text AS id, name, COALESCE(email, '') AS email,
		plan, instance_limit, subscription_status, subscription_ends_at,
		grace_ends_at, requests_per_minute, messages_per_minute, custom_instance_limit,
		COALESCE(password_hash, '') AS password_hash, created_at
		FROM customers ORDER BY created_at ASC, id ASC`},
	{name: "admins", query: `SELECT id::text AS id, email, password_hash, created_at
		FROM admins ORDER BY created_at ASC, id ASC`},
	{name: "instances", query: `SELECT id::text AS id, customer_id::text AS customer_id,
		name, COALESCE(phone, '') AS phone, COALESCE(ad_jid, '') AS ad_jid,
		state, COALESCE(detail, '') AS detail, restricted_until,
		created_at, updated_at
		FROM instances ORDER BY created_at ASC, id ASC`},
	{name: "api_keys", query: `SELECT id::text AS id, customer_id::text AS customer_id,
		instance_id::text AS instance_id, name, key_hash, prefix,
		created_at, revoked_at, last_used_at
		FROM api_keys ORDER BY created_at ASC, id ASC`},
	{name: "messages", query: `SELECT id::text AS id, instance_id::text AS instance_id,
		to_phone AS "to", text, kind, media_type, media_url, file_name,
		mime_type, status, COALESCE(wa_message_id, '') AS wa_message_id,
		COALESCE(fail_reason, '') AS error, attempts, created_at, sent_at
		FROM messages ORDER BY created_at ASC, id ASC`},
	{name: "webhooks", query: `SELECT instance_id::text AS instance_id, url,
		(secret <> '') AS has_secret, created_at, updated_at
		FROM webhooks ORDER BY instance_id ASC`},
	{name: "disconnect_logs", query: `SELECT id::text AS id, instance_id::text AS instance_id,
		reason_code, COALESCE(detail, '') AS detail, created_at
		FROM disconnect_logs ORDER BY created_at ASC, id ASC`},
	{name: "webhook_deliveries", query: `SELECT id::text AS id,
		instance_id::text AS instance_id, instance_name, event, event_id,
		url, status, attempts, last_error, created_at, updated_at
		FROM webhook_deliveries ORDER BY created_at ASC, id ASC`},
	{name: "settings", query: `SELECT key, value, updated_at
		FROM app_settings ORDER BY key ASC`},
	{name: "announcement", settingKey: SettingAnnouncement},
	{name: "plan_prices", settingKey: SettingPlanPrices},
	{name: "audit_log", query: `SELECT id::text AS id, actor, action, target, detail,
		created_at FROM audit_log ORDER BY created_at ASC, id ASC`},
}

// backupRowSource ek array section ki row ek-ek karke deta hai;
// yield ko har row ka compact JSON milta hai.
type backupRowSource func(yield func(rowJSON []byte) error) error

// backupSectionSource likhne ke liye taiyaar ek section hai:
// array (rows) ya ek JSON moolya (raw; nil matlab null).
type backupSectionSource struct {
	name string
	rows backupRowSource
	raw  []byte
}

// overallHash manifest ka overall SHA-256 banata hai.
func overallHash(sections map[string]BackupSectionInfo) string {
	h := sha256.New()
	for _, def := range backupSections {
		info := sections[def.name]
		fmt.Fprintf(h, "%s:%d:%s\n", def.name, info.Rows, info.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashLine(h hash.Hash, line []byte) {
	h.Write(line)
	h.Write([]byte("\n"))
}

// writeBackup streaming lekhak hai: header, har section ek-ek row,
// ant me manifest. Memory ek row + chhota buffer jitni.
func writeBackup(w io.Writer, generatedAt time.Time,
	sources []backupSectionSource) (*BackupManifest, error) {
	bw := bufio.NewWriterSize(w, 32*1024)
	manifest := &BackupManifest{
		Algorithm: "sha256",
		Sections:  make(map[string]BackupSectionInfo, len(sources)),
	}
	write := func(s string) error {
		_, err := bw.WriteString(s)
		return err
	}
	header := fmt.Sprintf("{\n  \"generated_at\": %q,\n  \"version\": %d",
		generatedAt.UTC().Format(time.RFC3339), BackupVersion)
	if err := write(header); err != nil {
		return nil, err
	}
	for _, src := range sources {
		h := sha256.New()
		var rows int64
		if src.rows == nil {
			// Ek JSON moolya wala section (announcement/plan_prices).
			value := src.raw
			if len(value) == 0 {
				value = []byte("null")
			} else {
				rows = 1
			}
			hashLine(h, value)
			if err := write(",\n  \"" + src.name + "\": " + string(value)); err != nil {
				return nil, err
			}
		} else {
			if err := write(",\n  \"" + src.name + "\": ["); err != nil {
				return nil, err
			}
			first := true
			err := src.rows(func(rowJSON []byte) error {
				hashLine(h, rowJSON)
				rows++
				sep := ",\n    "
				if first {
					sep = "\n    "
					first = false
				}
				if err := write(sep); err != nil {
					return err
				}
				_, err := bw.Write(rowJSON)
				return err
			})
			if err != nil {
				return nil, fmt.Errorf("store: backup section %s: %w", src.name, err)
			}
			closing := "]"
			if rows > 0 {
				closing = "\n  ]"
			}
			if err := write(closing); err != nil {
				return nil, err
			}
		}
		manifest.Sections[src.name] = BackupSectionInfo{
			Rows:   rows,
			SHA256: hex.EncodeToString(h.Sum(nil)),
		}
	}
	manifest.OverallSHA256 = overallHash(manifest.Sections)
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	if err := write(",\n  \"manifest\": " + string(encoded) + "\n}\n"); err != nil {
		return nil, err
	}
	if err := bw.Flush(); err != nil {
		return nil, err
	}
	return manifest, nil
}

// streamSection ek query ki row ek-ek karke yield karta hai.
// Column ke naam hi JSON chaabi bante hain; samay RFC3339 me
// badal jaata hai, NULL nil rehta hai.
func (d *DB) streamSection(ctx context.Context, query string) backupRowSource {
	return func(yield func(rowJSON []byte) error) error {
		rows, err := d.pool.Query(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		fields := rows.FieldDescriptions()
		for rows.Next() {
			values, err := rows.Values()
			if err != nil {
				return err
			}
			row := make(map[string]any, len(fields))
			for i, f := range fields {
				v := values[i]
				if t, ok := v.(time.Time); ok {
					v = t.UTC().Format(time.RFC3339)
				}
				row[string(f.Name)] = v
			}
			encoded, err := json.Marshal(row)
			if err != nil {
				return err
			}
			if err := yield(encoded); err != nil {
				return err
			}
		}
		return rows.Err()
	}
}

// WriteBackup poora backup w par streaming me likhta hai aur
// manifest lautata hai. Beech me galti ho to file adhoori reh
// jaati hai — manifest na hone se VerifyBackup use pakad lega,
// isliye adhoori file kabhi sahi backup nahi samjhi jaayegi.
func (d *DB) WriteBackup(ctx context.Context, w io.Writer) (*BackupManifest, error) {
	sources := make([]backupSectionSource, 0, len(backupSections))
	for _, def := range backupSections {
		if def.settingKey != "" {
			src := backupSectionSource{name: def.name}
			value, ok, err := d.GetSetting(ctx, def.settingKey)
			if err != nil {
				return nil, fmt.Errorf("store: backup setting %s: %w", def.name, err)
			}
			if ok && json.Valid([]byte(value)) {
				var compact bytes.Buffer
				if err := json.Compact(&compact, []byte(value)); err == nil {
					src.raw = compact.Bytes()
				}
			}
			sources = append(sources, src)
			continue
		}
		sources = append(sources, backupSectionSource{
			name: def.name,
			rows: d.streamSection(ctx, def.query),
		})
	}
	return writeBackup(w, time.Now().UTC(), sources)
}

// BackupData backup ka RAM wala roop deta hai (purana raasta).
// Bade data par WriteBackup istemal karo — ye poora backup
// memory me laata hai.
func (d *DB) BackupData(ctx context.Context) (*Backup, error) {
	var buf bytes.Buffer
	if _, err := d.WriteBackup(ctx, &buf); err != nil {
		return nil, fmt.Errorf("store: backup data nahi mila: %w", err)
	}
	var b Backup
	if err := json.Unmarshal(buf.Bytes(), &b); err != nil {
		return nil, fmt.Errorf("store: backup data nahi mila: %w", err)
	}
	return &b, nil
}

// VerifyBackup backup file ko streaming me jaanchta hai: har
// section ki row-ginti aur SHA-256 manifest se milna chahiye,
// overall hash bhi. Sahi ho to manifest lautata hai; adhoori,
// badli hui ya bina-manifest (version 1) file par
// ErrBackupCorrupt deta hai. Memory ek row jitni rehti hai.
func VerifyBackup(r io.Reader) (*BackupManifest, error) {
	dec := json.NewDecoder(r)
	known := make(map[string]backupSectionDef, len(backupSections))
	for _, def := range backupSections {
		known[def.name] = def
	}
	seen := make(map[string]bool)
	computed := make(map[string]BackupSectionInfo, len(backupSections))
	var manifest *BackupManifest
	version := 0

	tok, err := dec.Token()
	if err != nil {
		return nil, corruptf("file JSON nahi hai: %v", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, corruptf("file ka mool object nahi hai")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, corruptf("chaabi padh nahi paye: %v", err)
		}
		key, _ := keyTok.(string)
		if seen[key] {
			return nil, corruptf("chaabi %q do baar hai", key)
		}
		seen[key] = true
		switch {
		case key == "generated_at":
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, corruptf("generated_at galat hai")
			}
		case key == "version":
			if err := dec.Decode(&version); err != nil {
				return nil, corruptf("version galat hai")
			}
		case key == "manifest":
			var m BackupManifest
			if err := dec.Decode(&m); err != nil {
				return nil, corruptf("manifest padh nahi paye: %v", err)
			}
			manifest = &m
		default:
			def, ok := known[key]
			if !ok {
				return nil, corruptf("anjaan section %q hai", key)
			}
			info, err := verifySection(dec, def)
			if err != nil {
				return nil, err
			}
			computed[key] = info
		}
	}
	if _, err := dec.Token(); err != nil { // band hone wala '}'
		return nil, corruptf("file adhoori hai: %v", err)
	}
	// File ke baad kuch aur nahi hona chahiye.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, corruptf("file ke ant me extra data hai")
	}
	if version != BackupVersion {
		return nil, corruptf("version %d hai, %d chahiye (bina-manifest wali purani file jaanchi nahi ja sakti)",
			version, BackupVersion)
	}
	if manifest == nil {
		return nil, corruptf("manifest nahi hai — file adhoori hai")
	}
	if manifest.Algorithm != "sha256" {
		return nil, corruptf("manifest algorithm %q hai, sha256 chahiye", manifest.Algorithm)
	}
	for _, def := range backupSections {
		got, ok := computed[def.name]
		if !ok {
			return nil, corruptf("section %q file me nahi hai", def.name)
		}
		want, ok := manifest.Sections[def.name]
		if !ok {
			return nil, corruptf("section %q manifest me nahi hai", def.name)
		}
		if got.Rows != want.Rows {
			return nil, corruptf("section %q ki row-ginti %d hai, manifest me %d",
				def.name, got.Rows, want.Rows)
		}
		if got.SHA256 != want.SHA256 {
			return nil, corruptf("section %q ka hash nahi milta — file badli/kharab hai", def.name)
		}
	}
	if len(manifest.Sections) != len(backupSections) {
		return nil, corruptf("manifest me section ki ginti galat hai")
	}
	if overall := overallHash(computed); overall != manifest.OverallSHA256 {
		return nil, corruptf("overall hash nahi milta — file badli/kharab hai")
	}
	return manifest, nil
}

// verifySection ek section padhkar uski ginti aur hash banata hai.
func verifySection(dec *json.Decoder, def backupSectionDef) (BackupSectionInfo, error) {
	h := sha256.New()
	if def.settingKey != "" {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return BackupSectionInfo{}, corruptf("section %q padh nahi paye: %v", def.name, err)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return BackupSectionInfo{}, corruptf("section %q ka JSON galat hai", def.name)
		}
		hashLine(h, compact.Bytes())
		rows := int64(1)
		if compact.String() == "null" {
			rows = 0
		}
		return BackupSectionInfo{Rows: rows, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
	}
	tok, err := dec.Token()
	if err != nil {
		return BackupSectionInfo{}, corruptf("section %q adhoora hai: %v", def.name, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return BackupSectionInfo{}, corruptf("section %q array nahi hai", def.name)
	}
	var rows int64
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return BackupSectionInfo{}, corruptf("section %q ki row %d galat hai: %v",
				def.name, rows+1, err)
		}
		// Hash compact roop par hai, taaki file ki sajawat
		// (indent) badalne se hash na toote, par data badalne
		// se zaroor toote.
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return BackupSectionInfo{}, corruptf("section %q ki row %d ka JSON galat hai",
				def.name, rows+1)
		}
		hashLine(h, compact.Bytes())
		rows++
	}
	if _, err := dec.Token(); err != nil { // band hone wala ']'
		return BackupSectionInfo{}, corruptf("section %q adhoora hai: %v", def.name, err)
	}
	return BackupSectionInfo{Rows: rows, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
