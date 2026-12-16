package store

// Admin-control store methods: customer
// suspend/delete/password/rate-limit, app settings (queue pause,
// send interval, announcement, plan prices), audit log, admin
// message/webhook-delivery suchi. Backup backup.go me hai.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Setting ki chaabiyaan (app_settings table).
const (
	SettingQueuePaused    = "queue_paused"
	SettingSendIntervalMs = "send_interval_ms"
	SettingAnnouncement   = "announcement"
	SettingPlanPrices     = "plan_prices"
	// SettingSignupEnabled / SettingMaintenanceMode "true"/"false"
	// rakhte hain. Setting na ho to signup chalu aur maintenance
	// band maana jaata hai (admin_access.go ke helper dekhein).
	SettingSignupEnabled   = "signup_enabled"
	SettingMaintenanceMode = "maintenance_mode"
)

// GetSetting ek setting ka moolya deta hai; na ho to ok=false.
func (d *DB) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := d.pool.QueryRow(ctx,
		`SELECT value FROM app_settings WHERE key = $1`, key).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: setting nahi mili: %w", err)
	}
	return value, true, nil
}

// SetSetting setting lagata ya badalta hai (upsert).
func (d *DB) SetSetting(ctx context.Context, key, value string) error {
	_, err := d.pool.Exec(ctx, `
		INSERT INTO app_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE
		SET value = EXCLUDED.value, updated_at = now()`, key, value)
	if err != nil {
		return fmt.Errorf("store: setting nahi lagi: %w", err)
	}
	return nil
}

// DeleteSetting setting hatata hai; na ho to bhi theek hai.
func (d *DB) DeleteSetting(ctx context.Context, key string) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, key)
	if err != nil {
		return fmt.Errorf("store: setting nahi hati: %w", err)
	}
	return nil
}

// QueuePaused batata hai ki admin ne message kataar roki hai ya
// nahi (restart ke baad bhi DB se yaad rehta hai).
func (d *DB) QueuePaused(ctx context.Context) (bool, error) {
	value, ok, err := d.GetSetting(ctx, SettingQueuePaused)
	if err != nil || !ok {
		return false, err
	}
	return value == "true", nil
}

// SendIntervalMs DB me lagi send-interval setting deta hai (ms);
// setting na ho to ok=false (env default chalega).
func (d *DB) SendIntervalMs(ctx context.Context) (int, bool, error) {
	value, ok, err := d.GetSetting(ctx, SettingSendIntervalMs)
	if err != nil || !ok {
		return 0, false, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < 0 {
		return 0, false, nil
	}
	return n, true, nil
}

// --- Customer admin kaam ---

// GetCustomerUsage ek customer usage ke saath deta hai (admin).
func (d *DB) GetCustomerUsage(ctx context.Context, id string) (*CustomerUsage, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	var u CustomerUsage
	c := &u.Customer
	err := d.pool.QueryRow(ctx, `
		SELECT c.id::text, c.name, c.plan, c.instance_limit,
		       c.subscription_status, c.subscription_ends_at, c.grace_ends_at,
		       c.created_at, COALESCE(c.email, ''),
		       c.requests_per_minute, c.messages_per_minute, c.custom_instance_limit,
		       (c.profile_photo IS NOT NULL), c.profile_photo_updated_at,
		       count(i.id), count(i.id) FILTER (WHERE i.state = 'connected')
		FROM customers c
		LEFT JOIN instances i ON i.customer_id = c.id
		WHERE c.id = $1
		GROUP BY c.id`, id).
		Scan(&c.ID, &c.Name, &c.Plan, &c.InstanceLimit,
			&c.SubscriptionStatus, &c.SubscriptionEndsAt, &c.GraceEndsAt,
			&c.CreatedAt, &c.Email, &c.RequestsPerMinute, &c.MessagesPerMinute, &c.CustomInstanceLimit,
			&c.HasProfilePhoto, &c.ProfilePhotoUpdatedAt,
			&u.InstanceCount, &u.ConnectedCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: customer usage nahi mila: %w", err)
	}
	return &u, nil
}

// CustomerFilter admin customer suchi ke SQL filter hain; khali
// field = wo filter nahi. Asal (effective) subscription sthiti
// aur expiry-window ki chhantni api parat Go me karti hai
// (billing ke niyam wahi hain jo panel dikhata hai), isliye yahan
// sirf khoj-shabd aur plan hai.
type CustomerFilter struct {
	Query string // naam ya email me khoj (case-insensitive)
	Plan  string // starter / growth / business
}

// ListCustomersUsageFiltered filter ke hisaab se customer usage
// ke saath deta hai (admin), purani suchi wale kram me hi.
// Khoj-shabd ke LIKE vishesh akshar (%, _, \) aam akshar maane
// jaate hain — "50%" khojne par sirf wahi naam/email milega.
func (d *DB) ListCustomersUsageFiltered(ctx context.Context, f CustomerFilter) ([]CustomerUsage, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT c.id::text, c.name, c.plan, c.instance_limit,
		       c.subscription_status, c.subscription_ends_at, c.grace_ends_at,
		       c.created_at, COALESCE(c.email, ''),
		       c.requests_per_minute, c.messages_per_minute, c.custom_instance_limit,
		       (c.profile_photo IS NOT NULL), c.profile_photo_updated_at,
		       count(i.id), count(i.id) FILTER (WHERE i.state = 'connected')
		FROM customers c
		LEFT JOIN instances i ON i.customer_id = c.id
		WHERE ($1 = '' OR c.name ILIKE '%' || $1 || '%' ESCAPE '\'
		       OR COALESCE(c.email, '') ILIKE '%' || $1 || '%' ESCAPE '\')
		  AND ($2 = '' OR c.plan = $2)
		GROUP BY c.id
		ORDER BY c.created_at ASC, c.id ASC`,
		likeEscape.Replace(f.Query), f.Plan)
	if err != nil {
		return nil, fmt.Errorf("store: customer suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []CustomerUsage{}
	for rows.Next() {
		var u CustomerUsage
		c := &u.Customer
		if err := rows.Scan(&c.ID, &c.Name, &c.Plan, &c.InstanceLimit,
			&c.SubscriptionStatus, &c.SubscriptionEndsAt, &c.GraceEndsAt,
			&c.CreatedAt, &c.Email, &c.RequestsPerMinute, &c.MessagesPerMinute, &c.CustomInstanceLimit,
			&c.HasProfilePhoto, &c.ProfilePhotoUpdatedAt,
			&u.InstanceCount, &u.ConnectedCount); err != nil {
			return nil, fmt.Errorf("store: customer padh nahi paye: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: customer suchi adhuri: %w", err)
	}
	return out, nil
}

// DeleteCustomer customer ko hamesha ke liye hatata hai — uske
// instance, message, webhook, API key aur login session cascade
// se saaf ho jaate hain. Engine ke session saaf karna caller ka
// kaam hai (instance ek-ek karke pehle band karein).
func (d *DB) DeleteCustomer(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `DELETE FROM customers WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("store: customer delete nahi hua: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetCustomerPassword customer ka password hash badalta hai aur
// uske purane login session AUR saari API key (scoped samet) band
// kar deta hai — password reset aksar account kabze ke baad hota
// hai, key zinda rahe to reset bekaar hai. Teeno ek transaction
// me hain: aadha kaam kabhi nahi bachega.
func (d *DB) SetCustomerPassword(ctx context.Context, id, passwordHash string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: password badalne ka transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`UPDATE customers SET password_hash = $2 WHERE id = $1`, id, passwordHash)
	if err != nil {
		return fmt.Errorf("store: password nahi badla: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `
		UPDATE auth_sessions SET revoked_at = now()
		WHERE customer_id = $1 AND revoked_at IS NULL`, id); err != nil {
		return fmt.Errorf("store: purane session band nahi hue: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE api_keys SET revoked_at = now()
		WHERE customer_id = $1 AND revoked_at IS NULL`, id); err != nil {
		return fmt.Errorf("store: purani API key band nahi hui: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: password badlaav pakka nahi hua: %w", err)
	}
	return nil
}

// SetCustomerRateLimit customer ki rate limit lagata hai. nil =
// default (120 request/min, 30 message/min). Taaza record lautata hai.
func (d *DB) SetCustomerRateLimit(ctx context.Context, id string, requestsPerMinute, messagesPerMinute *int) (*Customer, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx, `
		UPDATE customers
		SET requests_per_minute = $2, messages_per_minute = $3
		WHERE id = $1
		RETURNING `+customerCols, id, requestsPerMinute, messagesPerMinute)
	c, err := scanCustomer(row)
	if err != nil {
		return nil, fmt.Errorf("store: rate limit nahi badli: %w", err)
	}
	return c, nil
}

// SetCustomerCustomInstanceLimit customer ki custom instance
// seema lagata hai. nil = plan wali seema par wapas. Taaza record
// lautata hai.
func (d *DB) SetCustomerCustomInstanceLimit(ctx context.Context, id string, limit *int) (*Customer, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx, `
		UPDATE customers
		SET custom_instance_limit = $2
		WHERE id = $1
		RETURNING `+customerCols, id, limit)
	c, err := scanCustomer(row)
	if err != nil {
		return nil, fmt.Errorf("store: custom instance seema nahi badli: %w", err)
	}
	return c, nil
}

// --- Admin instance suchi (state filter ke saath) ---

// ListAllInstancesByState saare instance deta hai; state khali ho
// to bina filter (purana vyavhaar), warna sirf usi sthiti wale.
func (d *DB) ListAllInstancesByState(ctx context.Context, state string) ([]AdminInstance, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT i.id::text, i.customer_id::text, i.name,
		       COALESCE(i.phone, ''), COALESCE(i.ad_jid, ''), i.state,
		       COALESCE(i.detail, ''), i.restricted_until,
		       i.created_at, i.updated_at,
		       (i.profile_photo IS NOT NULL), i.profile_photo_updated_at,
		       c.name, c.plan
		FROM instances i
		JOIN customers c ON c.id = i.customer_id
		WHERE $1 = '' OR i.state = $1
		ORDER BY c.created_at ASC, i.created_at ASC, i.id ASC`, state)
	if err != nil {
		return nil, fmt.Errorf("store: saare instance nahi mile: %w", err)
	}
	defer rows.Close()
	out := []AdminInstance{}
	for rows.Next() {
		var a AdminInstance
		in := &a.Instance
		if err := rows.Scan(&in.ID, &in.CustomerID, &in.Name, &in.Phone,
			&in.ADJID, &in.State, &in.Detail, &in.RestrictedUntil,
			&in.CreatedAt, &in.UpdatedAt,
			&in.HasProfilePhoto, &in.ProfilePhotoUpdatedAt,
			&a.CustomerName, &a.CustomerPlan); err != nil {
			return nil, fmt.Errorf("store: instance padh nahi paye: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: instance suchi adhuri: %w", err)
	}
	return out, nil
}

// --- Admin message suchi ---

// AdminMessage admin suchi ka ek message hai — malik ke saath.
type AdminMessage struct {
	ID           string
	CustomerID   string
	CustomerName string
	InstanceID   string
	InstanceName string
	To           string
	Kind         string
	Status       string
	Error        string
	CreatedAt    time.Time
	SentAt       *time.Time
}

// MessageFilter admin message suchi ke filter hain; khali = sab.
type MessageFilter struct {
	CustomerID string
	InstanceID string
	Status     string
	Query      string // to/text/customer/instance naam me khoj
	Limit      int
	Offset     int
}

// likeEscape khoj shabd ke LIKE vishesh akshar (%, _, \) ko
// aam akshar bana deta hai — grahak "50%" khoje to sirf wahi
// mile, har message nahi. ESCAPE '\' query me saaf likha hai.
var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// ListAdminMessages filter ke hisaab se message (naye pehle) aur
// kul ginati deta hai.
func (d *DB) ListAdminMessages(ctx context.Context, f MessageFilter) ([]AdminMessage, int, error) {
	f.Query = likeEscape.Replace(f.Query)
	const where = `
		WHERE ($1 = '' OR c.id::text = $1)
		  AND ($2 = '' OR m.instance_id::text = $2)
		  AND ($3 = '' OR m.status = $3)
		  AND ($4 = '' OR m.to_phone ILIKE '%' || $4 || '%' ESCAPE '\'
		       OR m.text ILIKE '%' || $4 || '%' ESCAPE '\'
		       OR c.name ILIKE '%' || $4 || '%' ESCAPE '\'
		       OR i.name ILIKE '%' || $4 || '%' ESCAPE '\')`
	var total int
	if err := d.pool.QueryRow(ctx, `
		SELECT count(*) FROM messages m
		JOIN instances i ON i.id = m.instance_id
		JOIN customers c ON c.id = i.customer_id`+where,
		f.CustomerID, f.InstanceID, f.Status, f.Query).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: message gin nahi paye: %w", err)
	}
	rows, err := d.pool.Query(ctx, `
		SELECT m.id::text, c.id::text, c.name, m.instance_id::text, i.name,
		       m.to_phone, m.kind, m.status, COALESCE(m.fail_reason, ''),
		       m.created_at, m.sent_at
		FROM messages m
		JOIN instances i ON i.id = m.instance_id
		JOIN customers c ON c.id = i.customer_id`+where+`
		ORDER BY m.created_at DESC, m.id DESC
		LIMIT $5 OFFSET $6`,
		f.CustomerID, f.InstanceID, f.Status, f.Query, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("store: message suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []AdminMessage{}
	for rows.Next() {
		var m AdminMessage
		if err := rows.Scan(&m.ID, &m.CustomerID, &m.CustomerName,
			&m.InstanceID, &m.InstanceName, &m.To, &m.Kind, &m.Status,
			&m.Error, &m.CreatedAt, &m.SentAt); err != nil {
			return nil, 0, fmt.Errorf("store: message padh nahi paye: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: message suchi adhuri: %w", err)
	}
	return out, total, nil
}

// QueueCounts kataar me ruke aur bheje ja rahe message ginata hai.
func (d *DB) QueueCounts(ctx context.Context) (queued, sending int, err error) {
	err = d.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM messages WHERE status = 'queued'),
		       (SELECT count(*) FROM messages WHERE status = 'sending')`).
		Scan(&queued, &sending)
	if err != nil {
		return 0, 0, fmt.Errorf("store: kataar gin nahi paye: %w", err)
	}
	return queued, sending, nil
}

// --- Webhook delivery record ---

// WebhookDelivery ek webhook event bhejne ka record hai.
type WebhookDelivery struct {
	ID           string
	InstanceID   string
	InstanceName string
	Event        string
	// EventID event ki pehchan hai — wahi jo webhook body/header
	// me customer ko jaati hai (migration 0010 ka column). Is
	// column se pehle ke record me khali rehti hai.
	EventID   string
	URL       string
	Status    string // pending / delivered / failed / dropped
	Attempts  int
	LastError string
	// Payload asal bheja gaya JSON body hai (migration 0011 ka
	// payload column), taaki failed/dropped delivery dobara
	// bheji (replay) ja sake. Seema se bada payload aur is
	// column se pehle ke record me khali rehta hai. Ye sirf
	// GetWebhookDelivery se bharta hai — suchi wale raaste
	// (ListWebhookDeliveries/ListInstanceWebhookDeliveries)
	// ise padhte hi nahi, aur suchi handler jawab map haath se
	// banata hai, isliye payload suchi jawab me kabhi nahi
	// jaata. Isme customer ke message ka text ho sakta hai —
	// ise jawab/log/backup me mat daalo.
	Payload   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// MaxWebhookPayloadBytes delivery record me rakhe jaane wale
// payload ki seema hai (64KB). Isse bada payload store nahi
// hota (column NULL rehta hai) taaki bade media/message event
// DB na phulayein; aisi delivery replay nahi ho sakti.
const MaxWebhookPayloadBytes = 64 << 10

// cappedWebhookPayload store layak payload deta hai: khali ya
// seema se bada ho to khali (SQL me NULLIF se NULL banega).
func cappedWebhookPayload(payload string) string {
	if len(payload) > MaxWebhookPayloadBytes {
		return ""
	}
	return payload
}

// Gire event ka record asal roop me banta hai (migration
// 0010): status='dropped', attempts=0, last_error me sirf karan
// (queue_full) aur event_id apne column me. Migration se pehle
// ka bandha roop (status='failed', last_error me
// "dropped: ... event_id=...") migration ne backfill kar diya
// tha; use padhne ki asthayi pehchan hata di gayi hai —
// ab sirf asal status='dropped' hi gira event maana jaata hai.
//
// droppedReason gire event ka karan ek shabd wala sanket banata
// hai (queue_full); khali ho to queue_full hi maana jaata hai.
func droppedReason(reason string) string {
	reason = strings.Join(strings.Fields(reason), "_")
	if reason == "" {
		reason = "queue_full"
	}
	return reason
}

// webhookDeliveryFilter suchi ki status chhantni ko SQL shart me
// badalta hai. Sirf asal status column dekha jaata hai:
// 'dropped' me sirf status='dropped' wale gire event, 'failed'
// me sirf status='failed' wale — purana bandha roop
// (status='failed', last_error='dropped: ...') ab dropped nahi
// maana jaata, wo failed hi rehta hai.
func webhookDeliveryFilter(status string) (string, []any) {
	if status == "" {
		return "TRUE", nil
	}
	return "status = $1", []any{status}
}

// CreateWebhookDelivery naya delivery record (pending) banata hai
// aur uski ID deta hai. url bina query/userinfo ke rakhein.
// event_id wala roop CreateWebhookDeliveryWithEventID hai; ye
// bina event_id wala purana raasta hai.
func (d *DB) CreateWebhookDelivery(ctx context.Context, instanceID, instanceName, event, url string) (string, error) {
	return d.CreateWebhookDeliveryWithEventID(ctx, instanceID, instanceName, event, url, "")
}

// CreateWebhookDeliveryWithEventID CreateWebhookDelivery jaisa hi
// hai, bas event ki pehchan (jo customer ko body/header me
// jaati hai) record me bhi darj hoti hai. eventID khali ho to
// column NULL rehta hai.
func (d *DB) CreateWebhookDeliveryWithEventID(ctx context.Context, instanceID, instanceName, event, url, eventID string) (string, error) {
	return d.CreateWebhookDeliveryWithPayload(ctx, instanceID,
		instanceName, event, url, eventID, "")
}

// CreateWebhookDeliveryWithPayload CreateWebhookDeliveryWithEventID
// jaisa hi hai, bas asal bheja gaya JSON body (payload) bhi
// record me darj hota hai taaki failed delivery replay ho sake.
// Payload khali ya MaxWebhookPayloadBytes se bada ho to column
// NULL rehta hai.
func (d *DB) CreateWebhookDeliveryWithPayload(ctx context.Context, instanceID, instanceName, event, url, eventID, payload string) (string, error) {
	var id string
	err := d.pool.QueryRow(ctx, `
		INSERT INTO webhook_deliveries
			(instance_id, instance_name, event, url, event_id, payload)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''))
		RETURNING id::text`,
		instanceID, instanceName, event, url,
		strings.TrimSpace(eventID),
		cappedWebhookPayload(payload)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("store: webhook delivery darj nahi hui: %w", err)
	}
	return id, nil
}

// CreateDroppedWebhookDelivery kataar bhari hone par gire event
// ka record banata hai — koi koshish hui hi nahi, isliye
// status='dropped', attempts=0, last_error me sirf karan aur
// event_id apne column me. url bina query/userinfo ke rakhein.
func (d *DB) CreateDroppedWebhookDelivery(ctx context.Context, instanceID, instanceName, event, url, eventID, reason string) (string, error) {
	return d.CreateDroppedWebhookDeliveryWithPayload(ctx, instanceID,
		instanceName, event, url, eventID, reason, "")
}

// CreateDroppedWebhookDeliveryWithPayload
// CreateDroppedWebhookDelivery jaisa hi hai, bas bheja jaane
// wala JSON body (payload) bhi darj hota hai — gira event
// replay ke liye sabse zaroori yahi hai, kyunki wo kabhi gaya
// hi nahi. Payload khali ya seema se bada ho to NULL rehta hai.
func (d *DB) CreateDroppedWebhookDeliveryWithPayload(ctx context.Context, instanceID, instanceName, event, url, eventID, reason, payload string) (string, error) {
	var id string
	err := d.pool.QueryRow(ctx, `
		INSERT INTO webhook_deliveries
			(instance_id, instance_name, event, url, event_id,
			 status, attempts, last_error, payload)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), 'dropped', 0, $6,
			NULLIF($7, ''))
		RETURNING id::text`,
		instanceID, instanceName, event, url,
		strings.TrimSpace(eventID), droppedReason(reason),
		cappedWebhookPayload(payload)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("store: gira webhook event darj nahi hua: %w", err)
	}
	return id, nil
}

// UpdateWebhookDelivery koshish ka nateeja darj karta hai.
func (d *DB) UpdateWebhookDelivery(ctx context.Context, id, status string, attempts int, lastError string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE webhook_deliveries
		SET status = $2, attempts = $3, last_error = $4, updated_at = now()
		WHERE id = $1`, id, status, attempts, lastError)
	if err != nil {
		return fmt.Errorf("store: webhook delivery taaza nahi hui: %w", err)
	}
	return nil
}

// GetWebhookDelivery ek instance ka ek delivery record deta
// hai, payload samet (replay ke liye). Record doosre instance
// ka ho, ho hi na, ya koi ID UUID na ho — teeno me ErrNotFound,
// taaki doosre ke record ka pata na chale. Status jaisa DB me
// hai waisa hi lautata hai (koi bandha-roop pehchan nahi).
func (d *DB) GetWebhookDelivery(ctx context.Context, instanceID, deliveryID string) (*WebhookDelivery, error) {
	if !isUUID(instanceID) || !isUUID(deliveryID) {
		return nil, ErrNotFound
	}
	var w WebhookDelivery
	err := d.pool.QueryRow(ctx, `
		SELECT id::text, COALESCE(instance_id::text, ''), instance_name,
		       event, COALESCE(event_id, ''), url, status, attempts,
		       last_error, COALESCE(payload, ''), created_at, updated_at
		FROM webhook_deliveries
		WHERE id = $1 AND instance_id = $2`,
		deliveryID, instanceID).Scan(&w.ID, &w.InstanceID,
		&w.InstanceName, &w.Event, &w.EventID, &w.URL, &w.Status,
		&w.Attempts, &w.LastError, &w.Payload, &w.CreatedAt,
		&w.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: webhook delivery nahi mili: %w", err)
	}
	return &w, nil
}

// ListWebhookDeliveries delivery record (naye pehle) aur kul
// ginati deta hai; status khali ho to sab. status 'dropped' ho
// to sirf kataar bhari hone par gire event milte hain.
func (d *DB) ListWebhookDeliveries(ctx context.Context, status string, limit, offset int) ([]WebhookDelivery, int, error) {
	where, args := webhookDeliveryFilter(status)
	var total int
	if err := d.pool.QueryRow(ctx, `
		SELECT count(*) FROM webhook_deliveries
		WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: webhook delivery gin nahi paye: %w", err)
	}
	// LIMIT/OFFSET ke sthan chhantni ke tarkon ke baad aate hain.
	limitArg := len(args) + 1
	rows, err := d.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, COALESCE(instance_id::text, ''), instance_name,
		       event, COALESCE(event_id, ''), url, status, attempts,
		       last_error, created_at, updated_at
		FROM webhook_deliveries
		WHERE %s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d OFFSET $%d`, where, limitArg, limitArg+1),
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: webhook delivery suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []WebhookDelivery{}
	for rows.Next() {
		var w WebhookDelivery
		if err := rows.Scan(&w.ID, &w.InstanceID, &w.InstanceName, &w.Event,
			&w.EventID, &w.URL, &w.Status, &w.Attempts, &w.LastError,
			&w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, 0, fmt.Errorf("store: webhook delivery padh nahi paye: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: webhook delivery suchi adhuri: %w", err)
	}
	return out, total, nil
}

// --- Audit log ---

// AuditEntry ek admin badlav ka record hai.
type AuditEntry struct {
	ID        string
	Actor     string
	Action    string
	Target    string
	Detail    string
	CreatedAt time.Time
}

// InsertAudit admin badlav darj karta hai. detail me secret
// (password/key/token) kabhi mat rakho.
func (d *DB) InsertAudit(ctx context.Context, actor, action, target, detail string) error {
	if actor == "" {
		actor = "admin"
	}
	_, err := d.pool.Exec(ctx, `
		INSERT INTO audit_log (actor, action, target, detail)
		VALUES ($1, $2, $3, $4)`, actor, action, target, detail)
	if err != nil {
		return fmt.Errorf("store: audit darj nahi hua: %w", err)
	}
	return nil
}

// AuditFilter audit suchi ke filter hain; khali field = wo
// filter nahi. Saare lage filter ek saath (AND) chalte hain.
type AuditFilter struct {
	Query  string // actor/action/target/detail me khoj (case-insensitive)
	Action string // pakka action, jaise customer.delete
	Actor  string // pakka actor (admin email ya admin-key)
	Limit  int
	Offset int
}

// ListAudit audit record (naye pehle) aur kul ginati deta hai.
func (d *DB) ListAudit(ctx context.Context, limit, offset int) ([]AuditEntry, int, error) {
	return d.ListAuditFiltered(ctx, AuditFilter{Limit: limit, Offset: offset})
}

// ListAuditFiltered filter ke hisaab se audit record (naye pehle)
// aur filter ke baad ki kul ginati deta hai. Khoj-shabd ke LIKE
// vishesh akshar (%, _, \) aam akshar maane jaate hain.
func (d *DB) ListAuditFiltered(ctx context.Context, f AuditFilter) ([]AuditEntry, int, error) {
	const where = `
		WHERE ($1 = '' OR actor ILIKE '%' || $1 || '%' ESCAPE '\'
		       OR action ILIKE '%' || $1 || '%' ESCAPE '\'
		       OR target ILIKE '%' || $1 || '%' ESCAPE '\'
		       OR detail ILIKE '%' || $1 || '%' ESCAPE '\')
		  AND ($2 = '' OR action = $2)
		  AND ($3 = '' OR actor = $3)`
	query := likeEscape.Replace(f.Query)
	var total int
	if err := d.pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_log`+where,
		query, f.Action, f.Actor).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: audit gin nahi paye: %w", err)
	}
	rows, err := d.pool.Query(ctx, `
		SELECT id::text, actor, action, target, detail, created_at
		FROM audit_log`+where+`
		ORDER BY created_at DESC, id DESC
		LIMIT $4 OFFSET $5`, query, f.Action, f.Actor, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("store: audit suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.Target,
			&e.Detail, &e.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("store: audit record padh nahi paye: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: audit suchi adhuri: %w", err)
	}
	return out, total, nil
}
