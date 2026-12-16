package store

// Batch message options, store layer: preset, audit,
// link click, poll vote, followup, PATCH (pending badlav),
// recipient seema ginati, jawab (reply) darj karna.
//
// Siddhant wahi hai: har kaam ka record DB me, restart ke baad
// bhi sach bacha rahe. Click/vote/followup ginati yahin se aati
// hai — dashboard ko andaza nahi, asal ginati milti hai.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func auditDetailJSON(detail map[string]any) []byte {
	if detail == nil {
		detail = map[string]any{}
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// BatchPreset customer ka save kiya settings preset hai.
type BatchPreset struct {
	ID         string
	CustomerID string
	Name       string
	Settings   BatchSettings
	Messages   []string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// BatchAuditEntry batch par hue ek kaam ka record hai.
type BatchAuditEntry struct {
	ID        string
	BatchID   string
	Action    string
	Detail    map[string]any
	CreatedAt time.Time
}

// BatchLink {{link}} redirect ka token record hai.
type BatchLink struct {
	Token        string
	BatchID      string
	RecipientID  string
	Phone        string
	TargetURL    string
	Clicks       int
	FirstClickAt *time.Time
	LastClickAt  *time.Time
	CreatedAt    time.Time
}

// BatchPollVote ek voter ka taaza poll vote hai.
type BatchPollVote struct {
	ID              string
	BatchID         string
	RecipientID     string
	VoterPhone      string
	PollWAMessageID string
	Options         []string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// BatchFollowup jawab na aane par bhejne wala followup hai.
// RecipientName/Vars render ke liye join se aate hain.
type BatchFollowupRow struct {
	ID             string
	BatchID        string
	RecipientID    string
	CustomerID     string
	InstanceID     string
	Phone          string
	Step           int
	Template       string
	DueAt          time.Time
	Status         string
	QueueMessageID *string
	Error          string
	SentAt         *time.Time
	RecipientName  string
	Vars           map[string]any
	Links          []string // batch settings ke links ({{link}} ke liye)
}

// --- Audit ---

// AddBatchAudit batch audit me ek entry jodta hai. Galti par
// error milega — caller tay karega kaam rokna hai ya log karna.
func (d *DB) AddBatchAudit(ctx context.Context, batchID, customerID, action string, detail map[string]any) error {
	if !isUUID(batchID) || !isUUID(customerID) {
		return ErrNotFound
	}
	_, err := d.pool.Exec(ctx, `
		INSERT INTO batch_audit (batch_id, customer_id, action, detail)
		VALUES ($1, $2, $3, $4)`,
		batchID, customerID, action, auditDetailJSON(detail))
	if err != nil {
		return fmt.Errorf("store: batch audit nahi bana: %w", err)
	}
	return nil
}

// ListBatchAudit batch ka audit purane pehle deta hai.
func (d *DB) ListBatchAudit(ctx context.Context, batchID string) ([]BatchAuditEntry, error) {
	if !isUUID(batchID) {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx, `
		SELECT id::text, batch_id::text, action, detail, created_at
		FROM batch_audit WHERE batch_id = $1
		ORDER BY created_at ASC, id ASC LIMIT 500`, batchID)
	if err != nil {
		return nil, fmt.Errorf("store: batch audit nahi mila: %w", err)
	}
	defer rows.Close()
	out := []BatchAuditEntry{}
	for rows.Next() {
		var e BatchAuditEntry
		var detailJSON []byte
		if err := rows.Scan(&e.ID, &e.BatchID, &e.Action, &detailJSON, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: batch audit padh nahi paye: %w", err)
		}
		e.Detail = map[string]any{}
		if len(detailJSON) > 0 {
			_ = json.Unmarshal(detailJSON, &e.Detail)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: batch audit adhura: %w", err)
	}
	return out, nil
}

// --- Preset ---

func scanBatchPreset(row pgx.Row) (*BatchPreset, error) {
	var p BatchPreset
	var settingsJSON, messagesJSON []byte
	err := row.Scan(&p.ID, &p.CustomerID, &p.Name, &settingsJSON,
		&messagesJSON, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(settingsJSON) > 0 {
		if err := json.Unmarshal(settingsJSON, &p.Settings); err != nil {
			return nil, fmt.Errorf("store: preset settings padhna fail: %w", err)
		}
	}
	p.Messages = []string{}
	if len(messagesJSON) > 0 {
		if err := json.Unmarshal(messagesJSON, &p.Messages); err != nil {
			return nil, fmt.Errorf("store: preset messages padhna fail: %w", err)
		}
	}
	NormalizeBatchSettings(&p.Settings, "")
	return &p, nil
}

const batchPresetCols = `id::text, customer_id::text, name, settings,
	messages, created_at, updated_at`

// SaveBatchPreset preset naam se save/taaza karta hai (upsert).
func (d *DB) SaveBatchPreset(ctx context.Context, customerID, name string, settings BatchSettings, messages []string) (*BatchPreset, bool, error) {
	if !isUUID(customerID) {
		return nil, false, ErrNotFound
	}
	// Preset me instance/schedule nahi bachta — preset doosre
	// number par load ho to purane number par message na jaye.
	settings.InstanceIDs = []string{}
	settings.ScheduledAt = ""
	NormalizeBatchSettings(&settings, "")
	settings.InstanceIDs = []string{}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return nil, false, fmt.Errorf("store: preset settings likhna fail: %w", err)
	}
	if messages == nil {
		messages = []string{}
	}
	messagesJSON, err := json.Marshal(messages)
	if err != nil {
		return nil, false, fmt.Errorf("store: preset messages likhna fail: %w", err)
	}
	return d.saveBatchPresetPlain(ctx, customerID, name, settingsJSON, messagesJSON)
}

func (d *DB) saveBatchPresetPlain(ctx context.Context, customerID, name string, settingsJSON, messagesJSON []byte) (*BatchPreset, bool, error) {
	var existed bool
	err := d.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM batch_presets
			WHERE customer_id = $1 AND name = $2)`,
		customerID, name).Scan(&existed)
	if err != nil {
		return nil, false, fmt.Errorf("store: preset jaanch fail: %w", err)
	}
	p, err := scanBatchPreset(d.pool.QueryRow(ctx, `
		INSERT INTO batch_presets (customer_id, name, settings, messages)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (customer_id, name) DO UPDATE
			SET settings = EXCLUDED.settings,
				messages = EXCLUDED.messages,
				updated_at = now()
		RETURNING `+batchPresetCols, customerID, name, settingsJSON, messagesJSON))
	if err != nil {
		return nil, false, fmt.Errorf("store: preset save nahi hua: %w", err)
	}
	return p, !existed, nil
}

// ListBatchPresets customer ke preset naam ke kram me deta hai.
func (d *DB) ListBatchPresets(ctx context.Context, customerID string) ([]BatchPreset, error) {
	if !isUUID(customerID) {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx,
		`SELECT `+batchPresetCols+` FROM batch_presets
		 WHERE customer_id = $1 ORDER BY name ASC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("store: preset suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []BatchPreset{}
	for rows.Next() {
		p, err := scanBatchPreset(rows)
		if err != nil {
			return nil, fmt.Errorf("store: preset padh nahi paye: %w", err)
		}
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: preset suchi adhuri: %w", err)
	}
	return out, nil
}

// GetBatchPreset naam se ek preset deta hai; na ho to ErrNotFound.
func (d *DB) GetBatchPreset(ctx context.Context, customerID, name string) (*BatchPreset, error) {
	if !isUUID(customerID) {
		return nil, ErrNotFound
	}
	p, err := scanBatchPreset(d.pool.QueryRow(ctx,
		`SELECT `+batchPresetCols+` FROM batch_presets
		 WHERE customer_id = $1 AND name = $2`, customerID, name))
	if err != nil {
		return nil, fmt.Errorf("store: preset nahi mila: %w", err)
	}
	return p, nil
}

// DeleteBatchPreset preset hatata hai; hata to true.
func (d *DB) DeleteBatchPreset(ctx context.Context, customerID, name string) (bool, error) {
	if !isUUID(customerID) {
		return false, ErrNotFound
	}
	tag, err := d.pool.Exec(ctx,
		`DELETE FROM batch_presets WHERE customer_id = $1 AND name = $2`,
		customerID, name)
	if err != nil {
		return false, fmt.Errorf("store: preset nahi hata: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// --- PATCH: chalte batch me badlav ---

// UpdateBatch batch ka naam/messages/settings badalta hai (PATCH).
// scheduledAt nil na ho to schedule bhi badlega. Sirf caller ki
// jaanchi sthiti me bulaya jayega.
func (d *DB) UpdateBatch(ctx context.Context, id, name string, messages []string, settings BatchSettings, scheduledAt *time.Time, setSchedule bool) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	messagesJSON, err := json.Marshal(messages)
	if err != nil {
		return fmt.Errorf("store: batch messages likhna fail: %w", err)
	}
	NormalizeBatchSettings(&settings, settings.InstanceIDsFirst())
	extraJSON, err := json.Marshal(settings.extra())
	if err != nil {
		return fmt.Errorf("store: batch settings likhna fail: %w", err)
	}
	if setSchedule {
		_, err = d.pool.Exec(ctx, `
			UPDATE batches SET name = $2, messages = $3,
				typing_seconds = $4, delay_min_seconds = $5,
				delay_max_seconds = $6, batch_size = $7,
				rest_seconds = $8, check_numbers = $9, dedupe = $10,
				extra_settings = $11, scheduled_at = $12,
				updated_at = now()
			WHERE id = $1`,
			id, name, messagesJSON, settings.TypingSeconds,
			settings.DelayMinSeconds, settings.DelayMaxSeconds,
			settings.BatchSize, settings.RestSeconds,
			settings.CheckNumbers, settings.Dedupe, extraJSON, scheduledAt)
	} else {
		_, err = d.pool.Exec(ctx, `
			UPDATE batches SET name = $2, messages = $3,
				typing_seconds = $4, delay_min_seconds = $5,
				delay_max_seconds = $6, batch_size = $7,
				rest_seconds = $8, check_numbers = $9, dedupe = $10,
				extra_settings = $11, updated_at = now()
			WHERE id = $1`,
			id, name, messagesJSON, settings.TypingSeconds,
			settings.DelayMinSeconds, settings.DelayMaxSeconds,
			settings.BatchSize, settings.RestSeconds,
			settings.CheckNumbers, settings.Dedupe, extraJSON)
	}
	if err != nil {
		return fmt.Errorf("store: batch badlav nahi hua: %w", err)
	}
	return nil
}

// InstanceIDsFirst rotation ka pehla instance deta hai (khali ho
// to khali string).
func (s BatchSettings) InstanceIDsFirst() string {
	if len(s.InstanceIDs) > 0 {
		return s.InstanceIDs[0]
	}
	return ""
}

// AddBatchRecipients chalte batch me naye recipient jodta hai
// (stithi caller tay karke deta hai).
func (d *DB) AddBatchRecipients(ctx context.Context, batchID string, recipients []BatchRecipient) error {
	if !isUUID(batchID) {
		return ErrNotFound
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: recipient jodne ka transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	for _, r := range recipients {
		varsJSON := []byte("{}")
		if r.Vars != nil {
			var err error
			varsJSON, err = json.Marshal(r.Vars)
			if err != nil {
				return fmt.Errorf("store: recipient vars likhna fail: %w", err)
			}
		}
		status := r.Status
		if status == "" {
			status = "pending"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO batch_recipients (batch_id, phone, name, vars, status, error)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			batchID, r.Phone, r.Name, varsJSON, status, r.Error); err != nil {
			return fmt.Errorf("store: batch recipient nahi juda: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: recipient jodna commit fail: %w", err)
	}
	return nil
}

// RemovePendingBatchRecipients diye numberon ke pending recipient
// skipped (removed) karta hai — record report me bacha rehta hai,
// 'sending'/bheja hua nahi chhoota. Kitne hue wo ginati lautti hai.
func (d *DB) RemovePendingBatchRecipients(ctx context.Context, batchID string, phones []string) (int64, error) {
	if !isUUID(batchID) || len(phones) == 0 {
		return 0, nil
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients
		SET status = 'skipped', error = 'removed', updated_at = now()
		WHERE batch_id = $1 AND status = 'pending' AND phone = ANY($2)`,
		batchID, phones)
	if err != nil {
		return 0, fmt.Errorf("store: pending recipient nahi hate: %w", err)
	}
	return tag.RowsAffected(), nil
}

// SetRecipientVariant A/B variant darj karta hai (claim ke baad).
func (d *DB) SetRecipientVariant(ctx context.Context, id, variant string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients SET variant = $2, updated_at = now()
		WHERE id = $1`, id, variant)
	if err != nil {
		return fmt.Errorf("store: recipient variant darj nahi hua: %w", err)
	}
	return nil
}

// CountBatchSendsToPhone customer ke batch se is number ko since
// ke baad kitne message gaye (sent recipient ginati) —
// recipient_limit ka hisaab. excludeRecipientID apna aap hai, wo
// nahi gina jayega.
func (d *DB) CountBatchSendsToPhone(ctx context.Context, customerID, phone string, since time.Time, excludeRecipientID string) (int, error) {
	var n int
	err := d.pool.QueryRow(ctx, `
		SELECT count(*) FROM batch_recipients r
		JOIN batches b ON b.id = r.batch_id
		WHERE b.customer_id = $1 AND r.phone = $2
		  AND r.status = 'sent' AND r.sent_at > $3
		  AND r.id::text <> $4`,
		customerID, phone, since, excludeRecipientID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: recipient seema ginati nahi mili: %w", err)
	}
	return n, nil
}

// HasRepeatChild batata hai is batch ka repeat baccha pehle se
// hai ya nahi (restart par dobara repeat na bane). Copy bhi
// parent_batch_id rakhta hai, par copy me repeat setting hati
// hoti hai — sirf repeat setting wala baccha hi repeat baccha
// hai. Pehle copy bhi gin liya jaata tha, isliye batch complete
// hone se pehle copy bana lo to repeat kabhi banta hi nahi tha.
func (d *DB) HasRepeatChild(ctx context.Context, parentID string) (bool, error) {
	if !isUUID(parentID) {
		return false, nil
	}
	var ok bool
	err := d.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM batches
			WHERE parent_batch_id = $1
			  AND extra_settings -> 'repeat' ->> 'every'
			      IN ('daily', 'weekly', 'monthly'))`,
		parentID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: repeat baccha jaanch fail: %w", err)
	}
	return ok, nil
}

// ListRepeatCandidateBatches complete hue wo batch deta hai
// jinka repeat agla run abhi nahi bana: repeat setting hai,
// repeat baccha nahi hai, aur repeat_scheduled audit bhi nahi.
// Worker har chakkar me ye dekhta hai — server complete hone aur
// repeat banne ke beech band ho gaya ho, ya batch bina pending
// recipient ke seedha completed bana ho (saare skipped), tab bhi
// repeat chain nahi tootti.
func (d *DB) ListRepeatCandidateBatches(ctx context.Context, limit int) ([]Batch, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.pool.Query(ctx,
		`SELECT `+batchCols+` FROM batches b `+batchCountsJoin+`
		 WHERE b.status = 'completed'
		   AND b.extra_settings -> 'repeat' ->> 'every'
		       IN ('daily', 'weekly', 'monthly')
		   AND NOT EXISTS (
		       SELECT 1 FROM batches c
		       WHERE c.parent_batch_id = b.id
		         AND c.extra_settings -> 'repeat' ->> 'every'
		             IN ('daily', 'weekly', 'monthly'))
		   AND NOT EXISTS (
		       SELECT 1 FROM batch_audit a
		       WHERE a.batch_id = b.id AND a.action = 'repeat_scheduled')
		 ORDER BY b.completed_at ASC NULLS FIRST, b.id ASC
		 LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: repeat ummeedvaar suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []Batch{}
	for rows.Next() {
		bt, err := scanBatch(rows)
		if err != nil {
			return nil, fmt.Errorf("store: batch padh nahi paye: %w", err)
		}
		out = append(out, *bt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: repeat ummeedvaar suchi adhuri: %w", err)
	}
	return out, nil
}

// --- Link click ---

// CreateBatchLink redirect token record banata hai. Token pehle
// se ho to kuch nahi hota (idempotent).
func (d *DB) CreateBatchLink(ctx context.Context, token, batchID, recipientID, targetURL string) error {
	if !isUUID(batchID) {
		return ErrNotFound
	}
	var rec any
	if isUUID(recipientID) {
		rec = recipientID
	}
	_, err := d.pool.Exec(ctx, `
		INSERT INTO batch_links (token, batch_id, recipient_id, target_url)
		VALUES ($1, $2, $3, $4) ON CONFLICT (token) DO NOTHING`,
		token, batchID, rec, targetURL)
	if err != nil {
		return fmt.Errorf("store: link token nahi bana: %w", err)
	}
	return nil
}

// RecordLinkClick click gin kar asal target URL deta hai; token
// anjaan ho to ErrNotFound.
func (d *DB) RecordLinkClick(ctx context.Context, token string) (string, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("store: click transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	var target string
	err = tx.QueryRow(ctx, `
		UPDATE batch_links
		SET clicks = clicks + 1,
			first_click_at = COALESCE(first_click_at, now()),
			last_click_at = now()
		WHERE token = $1
		RETURNING target_url`, token).Scan(&target)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: click darj nahi hua: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO batch_link_clicks (token) VALUES ($1)`, token); err != nil {
		return "", fmt.Errorf("store: click record nahi bana: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("store: click commit fail: %w", err)
	}
	return target, nil
}

// GetBatchLinkTarget token ka asal target deta hai, click gine
// bina — link-preview fetch ke liye hai (preview laane wala GET
// grahak ka click nahi hai). Token anjaan ho to ErrNotFound.
func (d *DB) GetBatchLinkTarget(ctx context.Context, token string) (string, error) {
	var target string
	err := d.pool.QueryRow(ctx,
		`SELECT target_url FROM batch_links WHERE token = $1`,
		token).Scan(&target)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: link target nahi mila: %w", err)
	}
	return target, nil
}

// ListBatchLinks batch ke saare link token click ginati ke saath
// deta hai.
func (d *DB) ListBatchLinks(ctx context.Context, batchID string) ([]BatchLink, error) {
	if !isUUID(batchID) {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx, `
		SELECT l.token, l.batch_id::text,
			COALESCE(l.recipient_id::text, ''),
			COALESCE(r.phone, ''), l.target_url, l.clicks,
			l.first_click_at, l.last_click_at, l.created_at
		FROM batch_links l
		LEFT JOIN batch_recipients r ON r.id = l.recipient_id
		WHERE l.batch_id = $1 ORDER BY l.created_at ASC`, batchID)
	if err != nil {
		return nil, fmt.Errorf("store: batch link suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []BatchLink{}
	for rows.Next() {
		var l BatchLink
		if err := rows.Scan(&l.Token, &l.BatchID, &l.RecipientID, &l.Phone,
			&l.TargetURL, &l.Clicks, &l.FirstClickAt, &l.LastClickAt,
			&l.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: batch link padh nahi paye: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: batch link suchi adhuri: %w", err)
	}
	return out, nil
}

// --- Poll vote + jawab (reply) ---

// PollOptionHash poll option ka SHA-256 hash (hex) deta hai —
// WhatsApp vote me yahi hash aata hai.
func PollOptionHash(option string) string {
	sum := sha256.Sum256([]byte(option))
	return hex.EncodeToString(sum[:])
}

// RecordPollVoteForInstance aaya poll vote darj karta hai: poll
// creation ke WA message ID se batch recipient milta hai, hash se
// option ke naam batch settings se. Batch na mile (poll batch ka
// nahi tha) to (false, nil) — vote chup-chaap nahi ghumega,
// caller log karega. Voter ka purana vote badal jaata hai.
func (d *DB) RecordPollVoteForInstance(ctx context.Context, instanceID, pollWAMessageID, voterPhone string, optionHashes []string) (bool, error) {
	if !isUUID(instanceID) || pollWAMessageID == "" || voterPhone == "" {
		return false, nil
	}
	var batchID, recipientID string
	var extraJSON []byte
	err := d.pool.QueryRow(ctx, `
		SELECT b.id::text, r.id::text, b.extra_settings
		FROM batch_recipients r
		JOIN batches b ON b.id = r.batch_id
		JOIN messages m ON m.id = r.queue_message_id
		WHERE m.instance_id = $1 AND m.wa_message_id = $2
		ORDER BY r.seq ASC LIMIT 1`,
		instanceID, pollWAMessageID).Scan(&batchID, &recipientID, &extraJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: poll vote ka batch nahi mila: %w", err)
	}
	var extra batchExtraSettings
	_ = json.Unmarshal(extraJSON, &extra)
	hashSet := map[string]bool{}
	for _, h := range optionHashes {
		hashSet[strings.ToLower(strings.TrimSpace(h))] = true
	}
	options := []string{}
	for _, opt := range extra.Poll.Options {
		// Engine option kaatkar (trim) bhejta hai aur vote hash
		// kate hue option par banta hai — purane batch ki
		// settings me khali jagah bachi ho tab bhi milan ho.
		opt = strings.TrimSpace(opt)
		if hashSet[PollOptionHash(opt)] {
			options = append(options, opt)
		}
	}
	optionsJSON, _ := json.Marshal(options)
	_, err = d.pool.Exec(ctx, `
		INSERT INTO batch_poll_votes
			(batch_id, recipient_id, voter_phone, poll_wa_message_id, options)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (batch_id, voter_phone) DO UPDATE
			SET options = EXCLUDED.options,
				poll_wa_message_id = EXCLUDED.poll_wa_message_id,
				recipient_id = EXCLUDED.recipient_id,
				updated_at = now()`,
		batchID, recipientID, voterPhone, pollWAMessageID, optionsJSON)
	if err != nil {
		return false, fmt.Errorf("store: poll vote darj nahi hua: %w", err)
	}
	// Vote bhi jawab hai — followup rukega.
	_, _ = d.pool.Exec(ctx, `
		UPDATE batch_recipients SET replied_at = COALESCE(replied_at, now())
		WHERE id = $1`, recipientID)
	return true, nil
}

// ListBatchPollVotes batch ke saare poll vote deta hai.
func (d *DB) ListBatchPollVotes(ctx context.Context, batchID string) ([]BatchPollVote, error) {
	if !isUUID(batchID) {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx, `
		SELECT id::text, batch_id::text, COALESCE(recipient_id::text, ''),
			voter_phone, poll_wa_message_id, options, created_at, updated_at
		FROM batch_poll_votes WHERE batch_id = $1
		ORDER BY created_at ASC`, batchID)
	if err != nil {
		return nil, fmt.Errorf("store: poll vote suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []BatchPollVote{}
	for rows.Next() {
		var v BatchPollVote
		var optionsJSON []byte
		if err := rows.Scan(&v.ID, &v.BatchID, &v.RecipientID, &v.VoterPhone,
			&v.PollWAMessageID, &optionsJSON, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, fmt.Errorf("store: poll vote padh nahi paye: %w", err)
		}
		v.Options = []string{}
		if len(optionsJSON) > 0 {
			_ = json.Unmarshal(optionsJSON, &v.Options)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: poll vote suchi adhuri: %w", err)
	}
	return out, nil
}

// MarkBatchReplyForInstance aane wale message par jawab darj
// karta hai: is customer ke batch me is number ke bheje hue
// recipient par replied_at, aur unke pending followup cancelled.
// Kitne followup ruke wo ginati lautti hai.
func (d *DB) MarkBatchReplyForInstance(ctx context.Context, instanceID, phone string) (int64, error) {
	if !isUUID(instanceID) || phone == "" {
		return 0, nil
	}
	var customerID string
	err := d.pool.QueryRow(ctx,
		`SELECT customer_id::text FROM instances WHERE id = $1`,
		instanceID).Scan(&customerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: jawab ke liye customer nahi mila: %w", err)
	}
	if _, err := d.pool.Exec(ctx, `
		UPDATE batch_recipients r
		SET replied_at = COALESCE(r.replied_at, now()), updated_at = now()
		FROM batches b
		WHERE b.id = r.batch_id AND b.customer_id = $1
		  AND r.phone = $2 AND r.status = 'sent'
		  AND r.replied_at IS NULL`,
		customerID, phone); err != nil {
		return 0, fmt.Errorf("store: jawab darj nahi hua: %w", err)
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_followups
		SET status = 'cancelled', error = 'replied', updated_at = now()
		WHERE customer_id = $1 AND phone = $2 AND status = 'pending'`,
		customerID, phone)
	if err != nil {
		return 0, fmt.Errorf("store: followup jawab par nahi ruke: %w", err)
	}
	return tag.RowsAffected(), nil
}

// --- Followup ---

// ScheduleBatchFollowup ek followup record banata hai. Wahi
// recipient+step pehle se ho to kuch nahi hota (restart par
// dobara nahi banega).
func (d *DB) ScheduleBatchFollowup(ctx context.Context, f *BatchFollowupRow) error {
	if !isUUID(f.BatchID) || !isUUID(f.RecipientID) ||
		!isUUID(f.CustomerID) || !isUUID(f.InstanceID) {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		INSERT INTO batch_followups
			(batch_id, recipient_id, customer_id, instance_id, phone,
			 step, template, due_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (recipient_id, step) DO NOTHING`,
		f.BatchID, f.RecipientID, f.CustomerID, f.InstanceID, f.Phone,
		f.Step, f.Template, f.DueAt)
	if err != nil {
		return fmt.Errorf("store: followup record nahi bana: %w", err)
	}
	return nil
}

// DueBatchFollowups samay aa gaye pending aur kataar me gaye
// queued followup deta hai (queued ki asal sthiti worker
// jaanchega).
func (d *DB) DueBatchFollowups(ctx context.Context, limit int) ([]BatchFollowupRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.pool.Query(ctx, `
		SELECT f.id::text, f.batch_id::text, f.recipient_id::text,
			f.customer_id::text, f.instance_id::text, f.phone, f.step,
			f.template, f.due_at, f.status, f.queue_message_id::text,
			f.error, f.sent_at, r.name, r.vars, b.extra_settings
		FROM batch_followups f
		JOIN batch_recipients r ON r.id = f.recipient_id
		JOIN batches b ON b.id = f.batch_id
		WHERE (f.status = 'pending' AND f.due_at <= now())
		   OR f.status = 'queued'
		ORDER BY f.due_at ASC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: due followup nahi mile: %w", err)
	}
	defer rows.Close()
	out := []BatchFollowupRow{}
	for rows.Next() {
		var f BatchFollowupRow
		var varsJSON, extraJSON []byte
		if err := rows.Scan(&f.ID, &f.BatchID, &f.RecipientID, &f.CustomerID,
			&f.InstanceID, &f.Phone, &f.Step, &f.Template, &f.DueAt,
			&f.Status, &f.QueueMessageID, &f.Error, &f.SentAt,
			&f.RecipientName, &varsJSON, &extraJSON); err != nil {
			return nil, fmt.Errorf("store: followup padh nahi paye: %w", err)
		}
		f.Vars = map[string]any{}
		if len(varsJSON) > 0 {
			_ = json.Unmarshal(varsJSON, &f.Vars)
		}
		var extra batchExtraSettings
		if len(extraJSON) > 0 {
			_ = json.Unmarshal(extraJSON, &extra)
			f.Links = extra.Links
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: followup suchi adhuri: %w", err)
	}
	return out, nil
}

// MarkFollowupQueued followup ko kataar wale message se jodta hai.
func (d *DB) MarkFollowupQueued(ctx context.Context, id, messageID string) error {
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_followups
		SET status = 'queued', queue_message_id = $2, updated_at = now()
		WHERE id = $1 AND status = 'pending'`, id, messageID)
	if err != nil {
		return fmt.Errorf("store: followup kataar se nahi juda: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishBatchFollowup followup ki aakhri sthiti darj karta hai
// (sent/failed/skipped/cancelled karan ke saath).
func (d *DB) FinishBatchFollowup(ctx context.Context, id, status, errText string, sentAt *time.Time) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE batch_followups
		SET status = $2, error = $3, sent_at = $4, updated_at = now()
		WHERE id = $1 AND status IN ('pending', 'queued')`,
		id, status, errText, sentAt)
	if err != nil {
		return fmt.Errorf("store: followup sthiti darj nahi hui: %w", err)
	}
	return nil
}

// RecipientReplied batata hai recipient ne jawab diya hai ya nahi.
func (d *DB) RecipientReplied(ctx context.Context, recipientID string) (bool, error) {
	var replied bool
	err := d.pool.QueryRow(ctx, `
		SELECT replied_at IS NOT NULL FROM batch_recipients WHERE id = $1`,
		recipientID).Scan(&replied)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: jawab jaanch fail: %w", err)
	}
	return replied, nil
}

// MessagePayload kataar wale rich message ka data hai
// (messages.payload JSONB). Batch worker bharta hai, session
// parat padhkar engine ko deti hai.
type MessagePayload struct {
	GroupMentions   bool     `json:"group_mentions,omitempty"`
	LinkPreview     bool     `json:"link_preview,omitempty"`
	PollQuestion    string   `json:"poll_question,omitempty"`
	PollOptions     []string `json:"poll_options,omitempty"`
	Lat             float64  `json:"lat,omitempty"`
	Lng             float64  `json:"lng,omitempty"`
	LocationName    string   `json:"location_name,omitempty"`
	LocationAddress string   `json:"location_address,omitempty"`
	ContactName     string   `json:"contact_name,omitempty"`
	ContactPhone    string   `json:"contact_phone,omitempty"`
	// ImageB64 naam-wali photo ka PNG data hai (name_image) —
	// media_url ki jagah yahi bytes jayenge.
	ImageB64 string `json:"image_b64,omitempty"`
	// VoiceNote true ho to audio PTT voice note banega, mime jo
	// bhi ho (zaroorat par ogg/opus badlav hoga).
	VoiceNote bool `json:"voice_note,omitempty"`
}

// MarshalPayload payload ko JSON banata hai; khali payload par
// nil (DB me '{}' lagega).
func MarshalPayload(p MessagePayload) json.RawMessage {
	b, err := json.Marshal(p)
	if err != nil || string(b) == "{}" {
		return nil
	}
	return b
}

// ParsePayload message payload padhta hai; khali/galat par khali
// payload milega, error nahi — purane message waise hi chalenge.
func ParsePayload(raw json.RawMessage) MessagePayload {
	var p MessagePayload
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &p)
	}
	return p
}

// CancelBatchFollowups batch ke pending followup band karta hai
// (batch cancel par). Queued wala kataar me hai, uski sthiti
// worker darj karega.
func (d *DB) CancelBatchFollowups(ctx context.Context, batchID string) (int64, error) {
	if !isUUID(batchID) {
		return 0, nil
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE batch_followups
		SET status = 'cancelled', error = 'cancelled', updated_at = now()
		WHERE batch_id = $1 AND status = 'pending'`, batchID)
	if err != nil {
		return 0, fmt.Errorf("store: followup band nahi hue: %w", err)
	}
	return tag.RowsAffected(), nil
}
