// Package store database wali parat hai — ek hi PostgreSQL me sab kuch:
// customer, plan, instance (slot), API key (hash), queue, disconnect log,
// webhook. Session store (whatsmeow sqlstore) bhi isi DB me rahega; uske
// liye DB.Pool() diya hai.
//
// Siddhant: instance ki pehchan pakka slot hai, number nahi (Section 3.2).
// Session ek cryptographic pehchan hai, login nahi — asthayi gadbad par
// pehchan hamesha ke liye mat mitao (Section 3.3). Is parat me delete sirf
// DeleteInstance hai, jo customer ke spasht band karne par hi chalega.
// (docs/architecture.md, Section 3.2-3.3, 3.5, 4.3)
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound tab milta hai jab manga gaya record DB me hai hi nahi.
// ClaimNextMessage iska apvaad hai: kataar khali ho to (nil, nil) milta hai.
var ErrNotFound = errors.New("store: record not found")

// DB PostgreSQL pool ka ghiraav hai. Saare method isi par hain.
type DB struct {
	pool *pgxpool.Pool
}

// Open databaseURL (postgres://...) se pool kholta hai aur ping karke
// pushti karta hai ki DB asal me jawab de raha hai.
func Open(ctx context.Context, databaseURL string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("store: database URL galat hai: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: pool nahi bana: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: DB jawab nahi de raha: %w", err)
	}
	db := &DB{pool: pool}
	// Purane DB par message retry wale column yahin jud jayein, taaki
	// Migrate se pehle bhi queue ke raaste na atkein. Naye DB par
	// messages table hi nahi hogi — ensure chup-chaap kuch nahi
	// karega, Migrate ke baad wahi kaam dobara hoga.
	if err := db.ensureMessageRetryColumns(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return db, nil
}

// Ping DB ke jawab ki jaanch hai — /health isse asal sthiti
// batata hai, DB mare to platform ko pata chale.
func (d *DB) Ping(ctx context.Context) error {
	return d.pool.Ping(ctx)
}

// ensureMessageRetryColumns messages table me retry/lease wale column
// (attempts, claimed_at, next_attempt_at) jodta hai, agar table maujood
// ho aur column na hon. Ye queue ke transient-retry aur atke hue
// 'sending' message sweep.
// Idempotent hai — har boot par chal sakta hai.
func (d *DB) ensureMessageRetryColumns(ctx context.Context) error {
	_, err := d.pool.Exec(ctx, `
		DO $$
		BEGIN
			IF EXISTS (SELECT 1 FROM pg_tables
			           WHERE schemaname = current_schema()
			             AND tablename = 'messages') THEN
				ALTER TABLE messages
					ADD COLUMN IF NOT EXISTS attempts INT NOT NULL DEFAULT 0,
					ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ,
					ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ;
			END IF;
		END $$`)
	if err != nil {
		return fmt.Errorf("store: message retry column nahi jude: %w", err)
	}
	return nil
}

// Pool asal pgx pool deta hai — whatsmeow sqlstore jaise hisso ke liye,
// jo isi DB me apni table khud sambhalte hain.
func (d *DB) Pool() *pgxpool.Pool { return d.pool }

// Close pool band karta hai.
func (d *DB) Close() { d.pool.Close() }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate embedded migrations/*.sql ko kram se chalata hai. Kaunsi migration
// lag chuki hai ye schema_migrations table me darj rehta hai; lagi hui
// migration dobara nahi chalti. Poora kaam ek transaction me hota hai aur
// advisory lock do process ko ek saath migrate karne se rokta hai.
func (d *DB) Migrate(ctx context.Context) error {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("store: migrations padh nahi paye: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: migrate transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('wapix_migrations'))`); err != nil {
		return fmt.Errorf("store: migration lock nahi mila: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`); err != nil {
		return fmt.Errorf("store: schema_migrations nahi bani: %w", err)
	}

	for _, name := range names {
		var applied bool
		err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, name).
			Scan(&applied)
		if err != nil {
			return fmt.Errorf("store: migration %s ki sthiti nahi mili: %w", name, err)
		}
		if applied {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("store: migration %s padh nahi paye: %w", name, err)
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			return fmt.Errorf("store: migration %s fail: %w", name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			return fmt.Errorf("store: migration %s darj nahi hui: %w", name, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: migrate commit fail: %w", err)
	}
	// Naye DB par messages table ab bani hai — retry/lease column
	// yahin pakke kar do (purane DB par Open me hi jud chuke honge).
	return d.ensureMessageRetryColumns(ctx)
}

// Customer ek grahak hai — plan aur instance seema usi ke saath bandhi hai.
type Customer struct {
	ID            string
	Name          string
	Plan          string
	InstanceLimit int
	// SubscriptionStatus admin ki lagayi sthiti hai (active/suspended/
	// cancelled); asal sthiti billing parat taarikhon se tay karti hai.
	SubscriptionStatus string
	SubscriptionEndsAt *time.Time
	GraceEndsAt        *time.Time
	CreatedAt          time.Time
	// Email login wala pata hai; purane customer ka khali
	// ho sakta hai — wo API key se chalte hain.
	Email string
	// RequestsPerMinute / MessagesPerMinute admin ki lagayi rate
	// limit hain; nil = default (120 request/min per customer,
	// 30 message/min per instance).
	RequestsPerMinute *int
	MessagesPerMinute *int
	// CustomInstanceLimit admin ki lagayi alag instance seema hai;
	// nil = plan wali InstanceLimit chalegi.
	CustomInstanceLimit *int
	// Profile photo hai ya nahi + kab badli (bytes suchi me nahi
	// aate — GetCustomerProfilePhoto se milte hain).
	HasProfilePhoto       bool
	ProfilePhotoUpdatedAt *time.Time
}

// EffectiveInstanceLimit asal lagu instance seema deta hai —
// custom lagi ho to wahi, warna plan wali.
func (c *Customer) EffectiveInstanceLimit() int {
	if c.CustomInstanceLimit != nil && *c.CustomInstanceLimit > 0 {
		return *c.CustomInstanceLimit
	}
	return c.InstanceLimit
}

// Instance ek pakka slot hai (Section 3.2). Phone/ADJID link hone par
// bharte hain; State/Detail/RestrictedUntil panel me imaandaari se dikhte
// hain (Section 3.7) — rok lagi ho to khulne ka samay bhi.
type Instance struct {
	ID              string
	CustomerID      string
	Name            string
	Phone           string
	ADJID           string
	State           string
	Detail          string
	RestrictedUntil *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// Profile photo hai ya nahi + kab badli (bytes suchi me nahi
	// aate — GetInstanceProfilePhoto se milte hain).
	HasProfilePhoto       bool
	ProfilePhotoUpdatedAt *time.Time
}

// APIKey ek API key ka record hai. Asal key isme kabhi nahi hoti — sirf
// Prefix pehchan ke liye. InstanceID nil ho to ye customer ki saajha key hai.
type APIKey struct {
	ID         string
	CustomerID string
	InstanceID *string
	Name       string
	Prefix     string
	CreatedAt  time.Time
	RevokedAt  *time.Time
	// LastUsedAt aakhri safal API-key istemal ka samay hai
	// (5 minute ki throttle ke saath darj hota hai); nil matlab
	// key kabhi istemal nahi hui.
	LastUsedAt *time.Time
}

// Message kataar me pada (ya ja chuka) ek message hai (Section 3.5).
// Status: queued, sending, sent, failed.
// Kind: text, media, group, status, poll, voice, location, contact,
// sticker. Media/group/status me Text caption
// hai; MediaType image/video/document/audio me se ek hai. Media ka asal
// data ya MediaURL se download hoga ya MediaPath wali upload file se
// padha jayega — dono ek saath kabhi nahi. Group message me ToPhone me
// group JID (…@g.us) hai; status me 'status@broadcast'.
type Message struct {
	ID          string
	InstanceID  string
	ToPhone     string
	Text        string
	Kind        string
	MediaType   string
	MediaURL    string
	MediaPath   string
	FileName    string
	MimeType    string
	Status      string
	WAMessageID string
	FailReason  string
	CreatedAt   time.Time
	SentAt      *time.Time
	// Attempts kitni baar bhejne ki koshish ho chuki hai (claim par
	// badhta hai). ClaimedAt 'sending' uthane ka samay hai — lease
	// sweep isi se atka hua message pehchanta hai. NextAttemptAt
	// transient fail ke baad agli koshish ka sabse pehla samay hai.
	Attempts      int
	ClaimedAt     *time.Time
	NextAttemptAt *time.Time
	// IdempotencyKey customer ki di hui idempotency key hai
	// (migration 0012) — nil matlab key nahi di gayi. Ek
	// instance par ek key ka ek hi message banta hai; wahi key
	// dobara aaye to EnqueueIdempotent purana message replay
	// me wapas deta hai, naya row nahi banta.
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
	// FromJID aur ChatMediaPath messages table ke column nahi hain —
	// ye sirf Enqueue ke samay chat mirror (chat_messages) ke liye
	// aate hain: FromJID bhejne wale instance ka JID, ChatMediaPath
	// upload file ki chat wali copy ka raasta (mediaDir ke saapeksh,
	// chat/<file>) jo bhejne ke baad bhi chat ke liye bachi rehti hai.
	FromJID       string
	ChatMediaPath string
	// Payload is the data for a rich message (poll/location/
	// contact/mention/link-preview/naam-photo) — messages.payload
	// JSONB me rehta hai, restart ke baad bhi kataar poora message
	// bhej sakegi. Khali ho to '{}'.
	Payload json.RawMessage
}

// Webhook ek instance ka webhook pata hai (Section 4.2).
type Webhook struct {
	InstanceID string
	URL        string
	Secret     string
}

const customerCols = `id::text, name, plan, instance_limit, subscription_status, subscription_ends_at, grace_ends_at, created_at, COALESCE(email, ''), requests_per_minute, messages_per_minute, custom_instance_limit, (profile_photo IS NOT NULL), profile_photo_updated_at`

func scanCustomer(row pgx.Row) (*Customer, error) {
	var c Customer
	err := row.Scan(&c.ID, &c.Name, &c.Plan, &c.InstanceLimit, &c.SubscriptionStatus, &c.SubscriptionEndsAt, &c.GraceEndsAt, &c.CreatedAt, &c.Email, &c.RequestsPerMinute, &c.MessagesPerMinute, &c.CustomInstanceLimit, &c.HasProfilePhoto, &c.ProfilePhotoUpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateCustomer naya customer banata hai.
func (d *DB) CreateCustomer(ctx context.Context, name, plan string, limit int) (*Customer, error) {
	row := d.pool.QueryRow(ctx, `
		INSERT INTO customers (name, plan, instance_limit)
		VALUES ($1, $2, $3)
		RETURNING `+customerCols, name, plan, limit)
	c, err := scanCustomer(row)
	if err != nil {
		return nil, fmt.Errorf("store: customer nahi bana: %w", err)
	}
	return c, nil
}

// CountCustomers kul customer ginata hai (admin panel ke liye).
func (d *DB) CountCustomers(ctx context.Context) (int, error) {
	var n int
	err := d.pool.QueryRow(ctx, `SELECT count(*) FROM customers`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: customer gin nahi paye: %w", err)
	}
	return n, nil
}

const instanceCols = `id::text, customer_id::text, name,
	COALESCE(phone, ''), COALESCE(ad_jid, ''), state, COALESCE(detail, ''),
	restricted_until, created_at, updated_at,
	(profile_photo IS NOT NULL), profile_photo_updated_at`

func scanInstance(row pgx.Row) (*Instance, error) {
	var in Instance
	err := row.Scan(&in.ID, &in.CustomerID, &in.Name, &in.Phone, &in.ADJID,
		&in.State, &in.Detail, &in.RestrictedUntil, &in.CreatedAt, &in.UpdatedAt,
		&in.HasProfilePhoto, &in.ProfilePhotoUpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// CreateInstance customer ke liye naya slot banata hai, sthiti 'created'.
// Plan ki seema jaanchna upar wali parat ka kaam hai (CountInstances se).
func (d *DB) CreateInstance(ctx context.Context, customerID, name string) (*Instance, error) {
	row := d.pool.QueryRow(ctx, `
		INSERT INTO instances (customer_id, name)
		VALUES ($1, $2)
		RETURNING `+instanceCols, customerID, name)
	in, err := scanInstance(row)
	if err != nil {
		return nil, fmt.Errorf("store: instance nahi bana: %w", err)
	}
	return in, nil
}

// ListInstances customer ke saare slot banne ke kram me deta hai.
func (d *DB) ListInstances(ctx context.Context, customerID string) ([]Instance, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT `+instanceCols+` FROM instances
		WHERE customer_id = $1 ORDER BY created_at ASC, id ASC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("store: instance suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []Instance{}
	for rows.Next() {
		in, err := scanInstance(rows)
		if err != nil {
			return nil, fmt.Errorf("store: instance padh nahi paye: %w", err)
		}
		out = append(out, *in)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: instance suchi adhuri: %w", err)
	}
	return out, nil
}

// GetInstance ek slot deta hai; na ho to ErrNotFound.
func (d *DB) GetInstance(ctx context.Context, id string) (*Instance, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx,
		`SELECT `+instanceCols+` FROM instances WHERE id = $1`, id)
	in, err := scanInstance(row)
	if err != nil {
		return nil, fmt.Errorf("store: instance nahi mila: %w", err)
	}
	return in, nil
}

// CountInstances customer ke slot ginata hai (plan seema jaanch ke liye).
func (d *DB) CountInstances(ctx context.Context, customerID string) (int, error) {
	var n int
	err := d.pool.QueryRow(ctx,
		`SELECT count(*) FROM instances WHERE customer_id = $1`, customerID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: instance gin nahi paye: %w", err)
	}
	return n, nil
}

// CountConnectedInstances customer ke connected instance ginata
// hai — billing/login jawab me instances_connected asal ankde
// ke saath jaye, hamesha 0 nahi.
func (d *DB) CountConnectedInstances(ctx context.Context, customerID string) (int, error) {
	if !isUUID(customerID) {
		return 0, ErrNotFound
	}
	var n int
	err := d.pool.QueryRow(ctx,
		`SELECT count(*) FROM instances WHERE customer_id = $1 AND state = 'connected'`, customerID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: connected instance gin nahi paye: %w", err)
	}
	return n, nil
}

// UpdateInstanceState slot ki sthiti badalta hai. phone/adJID khali diye
// jayein to purane bache rehte hain (disconnect par pehchan nahi udti);
// detail aur restrictedUntil jaise diye jayein waise lagte hain —
// restrictedUntil nil dene se rok ka samay saaf ho jata hai.
func (d *DB) UpdateInstanceState(ctx context.Context, id, state, phone, adJID, detail string, restrictedUntil *time.Time) error {
	tag, err := d.pool.Exec(ctx, `
		UPDATE instances SET
			state = $2,
			phone = COALESCE(NULLIF($3, ''), phone),
			ad_jid = COALESCE(NULLIF($4, ''), ad_jid),
			detail = NULLIF($5, ''),
			restricted_until = $6,
			updated_at = now()
		WHERE id = $1`, id, state, phone, adJID, detail, restrictedUntil)
	if err != nil {
		return fmt.Errorf("store: instance sthiti nahi badli: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateInstanceStateIf UpdateInstanceState ka CAS roop hai: sthiti
// sirf tab badlegi jab DB me maujooda sthiti expectedState hi ho.
// Doosri goroutine/event beech me sthiti badal gaya ho to (false, nil)
// milega aur caller apna purana faisla chhod dega — event kram ki
// daud me purani khabar nayi sthiti ko nahi kuchlegi.
func (d *DB) UpdateInstanceStateIf(ctx context.Context, id, expectedState, state, phone, adJID, detail string, restrictedUntil *time.Time) (bool, error) {
	tag, err := d.pool.Exec(ctx, `
		UPDATE instances SET
			state = $3,
			phone = COALESCE(NULLIF($4, ''), phone),
			ad_jid = COALESCE(NULLIF($5, ''), ad_jid),
			detail = NULLIF($6, ''),
			restricted_until = $7,
			updated_at = now()
		WHERE id = $1 AND state = $2`,
		id, expectedState, state, phone, adJID, detail, restrictedUntil)
	if err != nil {
		return false, fmt.Errorf("store: instance sthiti (CAS) nahi badli: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// DeleteInstance slot ko hamesha ke liye hatata hai — uske message, webhook
// aur instance-bandhi API key bhi cascade se jaate hain. Ye sirf customer
// ke spasht band karne (ya admin ke jaan-boojhkar action) par chale;
// logged-out par slot bacha rehna chahiye (Section 3.1-3.2).
func (d *DB) DeleteInstance(ctx context.Context, id string) error {
	tag, err := d.pool.Exec(ctx, `DELETE FROM instances WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("store: instance delete nahi hua: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetADJID slot se bandha poora AD JID deta hai; link na hua ho to "".
// Slot hi na ho to ErrNotFound.
func (d *DB) GetADJID(ctx context.Context, instanceID string) (string, error) {
	var adJID string
	err := d.pool.QueryRow(ctx,
		`SELECT COALESCE(ad_jid, '') FROM instances WHERE id = $1`, instanceID).Scan(&adJID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: AD JID nahi mila: %w", err)
	}
	return adJID, nil
}

// SetADJID slot ko ek companion session (poora AD JID) se baandhta hai.
// Wahi AD JID kisi doosre slot par pehle se bandha ho to unique index
// rok dega — ek session do slot ko kabhi nahi (Section 3.2).
func (d *DB) SetADJID(ctx context.Context, instanceID, adJID string) error {
	tag, err := d.pool.Exec(ctx, `
		UPDATE instances SET ad_jid = NULLIF($2, ''), updated_at = now()
		WHERE id = $1`, instanceID, adJID)
	if err != nil {
		return fmt.Errorf("store: AD JID nahi bandha: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const apiKeyCols = `id::text, customer_id::text, instance_id::text, name, prefix, created_at, revoked_at, last_used_at`

func scanAPIKey(row pgx.Row) (*APIKey, error) {
	var k APIKey
	err := row.Scan(&k.ID, &k.CustomerID, &k.InstanceID, &k.Name, &k.Prefix,
		&k.CreatedAt, &k.RevokedAt, &k.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func hashAPIKey(plainKey string) string {
	sum := sha256.Sum256([]byte(plainKey))
	return hex.EncodeToString(sum[:])
}

// CreateAPIKey nayi key banata hai. Asal key ("wapix_" + 32 byte hex) sirf
// yahin ek baar lautti hai; DB me uska sha256 hash aur pehchan wala prefix
// rehta hai (Section 4.3). instanceID nil ho to key customer ki saajha hai.
func (d *DB) CreateAPIKey(ctx context.Context, customerID string, instanceID *string, name string) (string, *APIKey, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("store: key ke liye randomness nahi mili: %w", err)
	}
	plainKey := "wapix_" + hex.EncodeToString(raw)
	prefix := plainKey[:len("wapix_")+8]

	row := d.pool.QueryRow(ctx, `
		INSERT INTO api_keys (customer_id, instance_id, name, key_hash, prefix)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+apiKeyCols,
		customerID, instanceID, name, hashAPIKey(plainKey), prefix)
	key, err := scanAPIKey(row)
	if err != nil {
		return "", nil, fmt.Errorf("store: API key nahi bani: %w", err)
	}
	return plainKey, key, nil
}

// LookupAPIKey asal key se uska record deta hai — sirf tab jab key band
// (revoked) na ho. Na mile ya band ho to ErrNotFound.
func (d *DB) LookupAPIKey(ctx context.Context, plainKey string) (*APIKey, error) {
	row := d.pool.QueryRow(ctx, `
		SELECT `+apiKeyCols+` FROM api_keys
		WHERE key_hash = $1 AND revoked_at IS NULL`, hashAPIKey(plainKey))
	key, err := scanAPIKey(row)
	if err != nil {
		return nil, fmt.Errorf("store: API key nahi mili: %w", err)
	}
	return key, nil
}

// ListAPIKeys customer ki saari key (band wali samet) nayi pehle deta hai.
func (d *DB) ListAPIKeys(ctx context.Context, customerID string) ([]APIKey, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT `+apiKeyCols+` FROM api_keys
		WHERE customer_id = $1 ORDER BY created_at DESC, id DESC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("store: API key suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		key, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("store: API key padh nahi paye: %w", err)
		}
		out = append(out, *key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: API key suchi adhuri: %w", err)
	}
	return out, nil
}

// RevokeAPIKey key ko turant band karta hai (rotate ka purana hissa).
// Key customer ki na ho, na ho, ya pehle se band ho to ErrNotFound.
func (d *DB) RevokeAPIKey(ctx context.Context, customerID, keyID string) error {
	if !isUUID(keyID) || !isUUID(customerID) {
		return ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE api_keys SET revoked_at = now()
		WHERE id = $1 AND customer_id = $2 AND revoked_at IS NULL`, keyID, customerID)
	if err != nil {
		return fmt.Errorf("store: API key band nahi hui: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchAPIKeyLastUsed safal API-key istemal par last_used_at
// darj karta hai — par 5 minute ki throttle ke saath: pichhla
// samay 5 minute se purana (ya khali) ho tabhi likha jaata hai,
// warna har request ek UPDATE ban jaati. Band (revoked) key par
// kuch nahi hota. Throttle/band ki wajah se row na badle to bhi
// nil milta hai — ye auth ke raaste par hai, iski nakami request
// kabhi nahi rokni chahiye; caller error par sirf log karta hai.
// Galat roop ki ID par RevokeAPIKey ki tarah ErrNotFound.
func (d *DB) TouchAPIKeyLastUsed(ctx context.Context, keyID string) error {
	if !isUUID(keyID) {
		return ErrNotFound
	}
	_, err := d.pool.Exec(ctx, `
		UPDATE api_keys SET last_used_at = now()
		WHERE id = $1 AND revoked_at IS NULL
		  AND (last_used_at IS NULL
		       OR last_used_at < now() - interval '5 minutes')`, keyID)
	if err != nil {
		return fmt.Errorf("store: API key last_used_at darj nahi hua: %w", err)
	}
	return nil
}

const messageCols = `id::text, instance_id::text, to_phone, text, kind,
	media_type, media_url, media_path, file_name, mime_type, status,
	COALESCE(wa_message_id, ''), COALESCE(fail_reason, ''), created_at, sent_at,
	attempts, claimed_at, next_attempt_at, idempotency_key, payload`

func scanMessage(row pgx.Row) (*Message, error) {
	var m Message
	err := row.Scan(&m.ID, &m.InstanceID, &m.ToPhone, &m.Text, &m.Kind,
		&m.MediaType, &m.MediaURL, &m.MediaPath, &m.FileName, &m.MimeType,
		&m.Status, &m.WAMessageID, &m.FailReason, &m.CreatedAt, &m.SentAt,
		&m.Attempts, &m.ClaimedAt, &m.NextAttemptAt, &m.IdempotencyKey, &m.Payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// EnqueueMessage text message ko instance ki kataar me daalta hai
// (Section 3.5). Jawab me message ID milta hai jisse customer sthiti
// pooch sakega.
func (d *DB) EnqueueMessage(ctx context.Context, instanceID, toPhone, text string) (*Message, error) {
	return d.Enqueue(ctx, &Message{
		InstanceID: instanceID,
		ToPhone:    toPhone,
		Text:       text,
		Kind:       "text",
	})
}

// Enqueue kisi bhi prakar ka message (text/media/group/status) kataar me
// daalta hai. Kind khali ho to 'text' maana jaata hai. IdempotencyKey
// yahan nahi lagti — key wala raasta EnqueueIdempotent hai; Enqueue
// hamesha naya message banata hai, jaise pehle banta tha.
//
// Status (story) chhodkar har message ka chat mirror (chat_messages,
// direction 'out', status 'queued') usi transaction me banta hai —
// message kataar me gaya to chat me dikhega hi, aadha kaam nahi hoga.
// Mirror ka status aage Claim/Mark*/Requeue/Sweep ke saath badalta hai.
func (d *DB) Enqueue(ctx context.Context, msg *Message) (*Message, error) {
	m, _, err := d.enqueue(ctx, msg, false)
	return m, err
}

// EnqueueIdempotent Enqueue jaisa hi hai, bas msg.IdempotencyKey
// bhari ho to ek instance par us key ka message ek hi baar banta
// hai (migration 0012 ka partial unique index). Wahi key dobara
// aaye to naya row NAHI banta — purana message wapas milta hai
// aur replay=true aata hai (chat mirror bhi dobara nahi banta,
// pehli baar wala hi hai). Key khali ho to aam Enqueue jaisa
// vyavhaar, replay=false.
//
// Race-surakshit hai: INSERT ... ON CONFLICT DO NOTHING ek-saath
// aayi do requeston me se ek ko row banane deta hai, doosri ko
// purani row SELECT karke mil jaati hai — dono ko ek hi message
// ID milega, kataar me message ek hi jayega.
func (d *DB) EnqueueIdempotent(ctx context.Context, msg *Message) (*Message, bool, error) {
	return d.enqueue(ctx, msg, true)
}

// GetMessageByIdempotencyKey ek instance par us idempotency key
// se bana purana message deta hai; na mile (ya key/instance khali
// ya galat roop ka ho) to (nil, nil) — "replay nahi hai, naya
// send aam raaste se jaye". Ye sirf padhna hai, kuch likhta nahi.
//
// Kaam: send handler naye send ki jaanchon (subscription band hai
// to 403, message rate-limit) se PEHLE replay pehchan sake —
// replay naya message nahi hai, isliye suspended customer ko bhi
// uske purane message ka wahi 202 jawab milna chahiye, 403 nahi,
// aur rate-limit ka token bhi nahi katna chahiye. Key instance
// ke saath bandhi hai, isliye doosre customer/instance ka message
// is raaste se kabhi nahi dikhega.
func (d *DB) GetMessageByIdempotencyKey(ctx context.Context, instanceID, key string) (*Message, error) {
	if key == "" || !isUUID(instanceID) {
		return nil, nil
	}
	row := d.pool.QueryRow(ctx, `
		SELECT `+messageCols+` FROM messages
		WHERE instance_id = $1 AND idempotency_key = $2`,
		instanceID, key)
	m, err := scanMessage(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: idempotency key wala message padhna fail: %w", err)
	}
	return m, nil
}

// idempotencyKeyParam INSERT ke liye key ka moolya deta hai:
// key lagani ho aur bhari ho tabhi asal key, warna nil (DB me
// NULL — partial index se bahar, har baar naya message).
func idempotencyKeyParam(msg *Message, useKey bool) any {
	if !useKey || msg.IdempotencyKey == nil || *msg.IdempotencyKey == "" {
		return nil
	}
	return *msg.IdempotencyKey
}

// payloadParam INSERT ke liye payload deta hai — khali/galat ho
// to '{}', taaki JSONB column kabhi na atke.
func payloadParam(p json.RawMessage) []byte {
	if len(p) == 0 || !json.Valid(p) {
		return []byte("{}")
	}
	return p
}

// enqueue Enqueue aur EnqueueIdempotent ka saajha raasta hai —
// column-list ek hi jagah rehti hai taaki media/group aadi ke
// column dono raaston me ek jaise jayein. useKey=true aur key
// bhari ho tabhi ON CONFLICT wala raasta chalta hai.
func (d *DB) enqueue(ctx context.Context, msg *Message, useKey bool) (*Message, bool, error) {
	kind := msg.Kind
	if kind == "" {
		kind = "text"
	}
	keyParam := idempotencyKeyParam(msg, useKey)
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("store: message kataar transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	query := `
		INSERT INTO messages (instance_id, to_phone, text, kind, media_type,
			media_url, media_path, file_name, mime_type, idempotency_key,
			payload)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`
	if keyParam != nil {
		// Partial index se milan ke liye WHERE wahi likhna
		// padta hai jo index me hai, warna PostgreSQL conflict
		// ka nishaana pehchan nahi pata.
		query += `
		ON CONFLICT (instance_id, idempotency_key)
			WHERE idempotency_key IS NOT NULL
		DO NOTHING`
	}
	row := tx.QueryRow(ctx, query+`
		RETURNING `+messageCols,
		msg.InstanceID, msg.ToPhone, msg.Text, kind, msg.MediaType,
		msg.MediaURL, msg.MediaPath, msg.FileName, msg.MimeType, keyParam,
		payloadParam(msg.Payload))
	m, err := scanMessage(row)
	if errors.Is(err, ErrNotFound) && keyParam != nil {
		// Row nahi bani matlab is key ka message pehle se hai
		// (ya ek-saath aayi request ne bana liya) — wahi purana
		// message replay me wapas karo. Kuch likha nahi gaya,
		// isliye commit ki zaroorat nahi; deferred rollback
		// transaction saaf kar dega.
		row := tx.QueryRow(ctx, `
			SELECT `+messageCols+` FROM messages
			WHERE instance_id = $1 AND idempotency_key = $2`,
			msg.InstanceID, keyParam)
		old, err := scanMessage(row)
		if err != nil {
			return nil, false, fmt.Errorf("store: idempotency replay wala message nahi mila: %w", err)
		}
		return old, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: message kataar me nahi gaya: %w", err)
	}
	if kind != "status" {
		chatJID := ChatJIDFor(msg.ToPhone)
		mirror := &ChatMessage{
			InstanceID:     msg.InstanceID,
			ChatJID:        chatJID,
			Direction:      "out",
			FromJID:        msg.FromJID,
			ToJID:          chatJID,
			Type:           "text",
			Text:           msg.Text,
			FileName:       msg.FileName,
			MimeType:       msg.MimeType,
			MediaPath:      msg.ChatMediaPath,
			Status:         "queued",
			QueueMessageID: &m.ID,
		}
		if msg.MediaType != "" {
			// Media par kataar wala text caption hai, text nahi.
			mirror.Type = msg.MediaType
			mirror.Text = ""
			mirror.Caption = msg.Text
		}
		switch kind {
		case "poll", "location", "contact", "sticker", "voice":
			// Rich message chat me apne prakar se dikhega; text
			// uska saransh (sawal/naam) hai.
			mirror.Type = kind
			mirror.Text = msg.Text
			mirror.Caption = ""
		}
		if _, _, err := insertChatMessageTx(ctx, tx, mirror); err != nil {
			return nil, false, err
		}
		if err := upsertChatTx(ctx, tx, msg.InstanceID, chatJID, "", IsGroupJID(chatJID)); err != nil {
			return nil, false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("store: message kataar commit fail: %w", err)
	}
	return m, false, nil
}

// ClaimNextMessage instance ka sabse purana queued message uthakar use
// 'sending' kar deta hai, claimed_at par lease ki mohar aur attempts
// ek badhakar. FOR UPDATE SKIP LOCKED ki wajah se do worker ek hi
// message kabhi nahi uthayenge. Kataar khali ho to (nil, nil).
//
// Kram pakka hai: sirf sabse purana (head) message hi uth sakta hai,
// aur wo bhi tab jab uski agli koshish ka samay (next_attempt_at) aa
// gaya ho — transient fail par ruka head peeche walon ko aage nahi
// badhne dega, warna message ulta-pulta kram me jayenge.
func (d *DB) ClaimNextMessage(ctx context.Context, instanceID string) (*Message, error) {
	// Chat mirror ka status bhi usi statement me 'sending' hota hai.
	row := d.pool.QueryRow(ctx, `
		WITH claimed AS (
			UPDATE messages
			SET status = 'sending', claimed_at = now(), attempts = attempts + 1
			WHERE id = (
				SELECT id FROM messages
				WHERE instance_id = $1 AND status = 'queued'
				  AND (next_attempt_at IS NULL OR next_attempt_at <= now())
				ORDER BY seq ASC
				LIMIT 1
				FOR UPDATE SKIP LOCKED
			)
			AND NOT EXISTS (
				SELECT 1 FROM messages older
				WHERE older.instance_id = $1 AND older.status = 'queued'
				  AND older.seq < messages.seq
			)
			RETURNING *
		), mirror AS (
			UPDATE chat_messages SET status = 'sending'
			WHERE queue_message_id IN (SELECT id FROM claimed)
		)
		SELECT `+messageCols+` FROM claimed`, instanceID)
	m, err := scanMessage(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: agla message nahi utha: %w", err)
	}
	return m, nil
}

// MarkMessageSent message ko bheja hua darj karta hai, WhatsApp wali ID
// ke saath. Sirf 'sending' wala message hi sent hoga — sweep use pehle
// hi kataar me wapas daal chuka ho to purani koshish ka nateeja nayi
// sthiti ko nahi kuchlega (ErrNotFound milega).
func (d *DB) MarkMessageSent(ctx context.Context, id, waMessageID string) error {
	// Chat mirror par bhi status + WhatsApp ID usi statement me.
	// Ginati QueryRow se aati hai — CTE ke aakhir me SELECT ho to
	// Exec ka RowsAffected hamesha 1 deta hai, asal ginati nahi.
	var n int64
	err := d.pool.QueryRow(ctx, `
		WITH marked AS (
			UPDATE messages
			SET status = 'sent', wa_message_id = NULLIF($2, ''), sent_at = now(),
				claimed_at = NULL, next_attempt_at = NULL
			WHERE id = $1 AND status = 'sending'
			RETURNING id
		), mirror AS (
			UPDATE chat_messages
			SET status = 'sent', wa_message_id = $2
			WHERE queue_message_id IN (SELECT id FROM marked)
		)
		SELECT count(*) FROM marked`, id, waMessageID).Scan(&n)
	if err != nil {
		return fmt.Errorf("store: message sent darj nahi hua: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkMessageFailed message ko pakka fail darj karta hai, karan ke
// saath. Sirf 'sending' wala hi failed hoga (MarkMessageSent wali hi
// wajah). Transient karan par ye nahi, RequeueMessage chalega.
func (d *DB) MarkMessageFailed(ctx context.Context, id, reason string) error {
	var n int64
	err := d.pool.QueryRow(ctx, `
		WITH marked AS (
			UPDATE messages
			SET status = 'failed', fail_reason = NULLIF($2, ''),
				claimed_at = NULL, next_attempt_at = NULL
			WHERE id = $1 AND status = 'sending'
			RETURNING id
		), mirror AS (
			UPDATE chat_messages SET status = 'failed'
			WHERE queue_message_id IN (SELECT id FROM marked)
		)
		SELECT count(*) FROM marked`, id, reason).Scan(&n)
	if err != nil {
		return fmt.Errorf("store: message failed darj nahi hua: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// RequeueMessage transient fail (disconnect, network, timeout) par
// message ko kataar me wapas daalta hai — fail nahi karta. Agli koshish
// nextAttemptAt se pehle nahi hogi (backoff queue parat tay karti hai);
// karan fail_reason me dikhta rahega taaki customer ko pata chale
// message kyun ruka hai. Sirf 'sending' wala hi wapas jayega.
func (d *DB) RequeueMessage(ctx context.Context, id, reason string, nextAttemptAt time.Time) error {
	var n int64
	err := d.pool.QueryRow(ctx, `
		WITH marked AS (
			UPDATE messages
			SET status = 'queued', fail_reason = NULLIF($2, ''),
				claimed_at = NULL, next_attempt_at = $3
			WHERE id = $1 AND status = 'sending'
			RETURNING id
		), mirror AS (
			UPDATE chat_messages SET status = 'queued'
			WHERE queue_message_id IN (SELECT id FROM marked)
		)
		SELECT count(*) FROM marked`, id, reason, nextAttemptAt).Scan(&n)
	if err != nil {
		return fmt.Errorf("store: message kataar me wapas nahi gaya: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SweepStuckSending lease se purane atke hue 'sending' message kataar
// me wapas daalta hai aur kitne hue wo ginati lautata hai. Server
// crash/restart beech me ho jaye to message 'sending' me hamesha ke
// liye atka na rahe — boot par aur samay-samay par queue worker ye
// chalata hai. claimed_at khali wala 'sending' purane zamane ka atka
// record hai (lease column se pehle ka), wo bhi wapas jayega. Lease
// bhejne ke timeout se lamba rakho, warna chalti koshish ka message
// do baar ja sakta hai.
func (d *DB) SweepStuckSending(ctx context.Context, lease time.Duration) (int64, error) {
	var n int64
	err := d.pool.QueryRow(ctx, `
		WITH swept AS (
			UPDATE messages
			SET status = 'queued', claimed_at = NULL, next_attempt_at = now(),
				fail_reason = 'bhejte samay server ruk gaya tha, dobara koshish hogi'
			WHERE status = 'sending'
			  AND (claimed_at IS NULL
			       OR claimed_at < now() - make_interval(secs => $1))
			RETURNING id
		), mirror AS (
			UPDATE chat_messages SET status = 'queued'
			WHERE queue_message_id IN (SELECT id FROM swept)
			  AND status = 'sending'
		)
		SELECT count(*) FROM swept`, lease.Seconds()).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: atke message sweep nahi hue: %w", err)
	}
	return n, nil
}

// GetMessage ek message ki sthiti deta hai; na ho to ErrNotFound.
func (d *DB) GetMessage(ctx context.Context, id string) (*Message, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx,
		`SELECT `+messageCols+` FROM messages WHERE id = $1`, id)
	m, err := scanMessage(row)
	if err != nil {
		return nil, fmt.Errorf("store: message nahi mila: %w", err)
	}
	return m, nil
}

// ListQueuedInstanceIDs un instance ki suchi deta hai jinki kataar ka
// sabse purana message abhi uthne layak hai (backoff ka samay aa gaya
// hai) — queue worker har chakkar me yahi poochta hai. Ruka hua head
// wala instance suchi me nahi aayega, warna worker har second khali
// chakkar lagata rahega.
func (d *DB) ListQueuedInstanceIDs(ctx context.Context) ([]string, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT instance_id::text FROM messages
		WHERE status = 'queued'
		GROUP BY instance_id
		HAVING (array_agg(next_attempt_at ORDER BY seq ASC))[1] IS NULL
		    OR (array_agg(next_attempt_at ORDER BY seq ASC))[1] <= now()`)
	if err != nil {
		return nil, fmt.Errorf("store: kataar wale instance nahi mile: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: instance ID padh nahi paye: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: kataar suchi adhuri: %w", err)
	}
	return out, nil
}

// SetWebhook instance ka webhook URL/secret lagata ya badalta hai (upsert).
func (d *DB) SetWebhook(ctx context.Context, instanceID, url, secret string) error {
	_, err := d.pool.Exec(ctx, `
		INSERT INTO webhooks (instance_id, url, secret)
		VALUES ($1, $2, $3)
		ON CONFLICT (instance_id) DO UPDATE
		SET url = EXCLUDED.url, secret = EXCLUDED.secret, updated_at = now()`,
		instanceID, url, secret)
	if err != nil {
		return fmt.Errorf("store: webhook nahi laga: %w", err)
	}
	return nil
}

// GetWebhook instance ka webhook deta hai; set na ho to ErrNotFound.
func (d *DB) GetWebhook(ctx context.Context, instanceID string) (*Webhook, error) {
	var wh Webhook
	err := d.pool.QueryRow(ctx, `
		SELECT instance_id::text, url, secret FROM webhooks WHERE instance_id = $1`,
		instanceID).Scan(&wh.InstanceID, &wh.URL, &wh.Secret)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: webhook nahi mila: %w", err)
	}
	return &wh, nil
}

// DeleteWebhook instance ka webhook hatata hai; na ho to bhi theek hai.
func (d *DB) DeleteWebhook(ctx context.Context, instanceID string) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM webhooks WHERE instance_id = $1`, instanceID)
	if err != nil {
		return fmt.Errorf("store: webhook nahi hata: %w", err)
	}
	return nil
}

// LogDisconnect kataav ka karan record me daalta hai (Section 3.7) —
// code ke saath saral matlab bhi, taaki panel imaandaari se dikha sake.
func (d *DB) LogDisconnect(ctx context.Context, instanceID string, reasonCode int, detail string) error {
	_, err := d.pool.Exec(ctx, `
		INSERT INTO disconnect_logs (instance_id, reason_code, detail)
		VALUES ($1, $2, NULLIF($3, ''))`, instanceID, reasonCode, detail)
	if err != nil {
		return fmt.Errorf("store: disconnect darj nahi hua: %w", err)
	}
	return nil
}

// DisconnectLog ek kataav ka record hai — karan code, saral matlab
// aur samay (Section 3.7).
type DisconnectLog struct {
	InstanceID string
	ReasonCode int
	Detail     string
	CreatedAt  time.Time
}

// LastDisconnects diye gaye har instance ka sabse taaza disconnect
// record deta hai, instance ID se bandha map me. Jis instance ka
// kabhi kataav darj hi nahi hua, wo map me nahi hoga. Ek hi query
// hai — suchi ke liye N+1 nahi hoga. Har instance ke liye LATERAL
// sirf aakhri ek row uthata hai (disconnect_logs_instance_created_idx
// par seek + LIMIT 1); pehle DISTINCT ON in instance ka poora
// kataav itihaas padhta tha.
func (d *DB) LastDisconnects(ctx context.Context, instanceIDs []string) (map[string]DisconnectLog, error) {
	out := make(map[string]DisconnectLog, len(instanceIDs))
	if len(instanceIDs) == 0 {
		return out, nil
	}
	rows, err := d.pool.Query(ctx, `
		SELECT l.instance_id::text, l.reason_code,
		       COALESCE(l.detail, ''), l.created_at
		FROM unnest($1::uuid[]) AS want(instance_id)
		JOIN LATERAL (
			SELECT instance_id, reason_code, detail, created_at
			FROM disconnect_logs
			WHERE instance_id = want.instance_id
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		) l ON true`, instanceIDs)
	if err != nil {
		return nil, fmt.Errorf("store: aakhri disconnect nahi mile: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var rec DisconnectLog
		if err := rows.Scan(&rec.InstanceID, &rec.ReasonCode, &rec.Detail, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: disconnect record padh nahi paye: %w", err)
		}
		out[rec.InstanceID] = rec
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: disconnect suchi adhuri: %w", err)
	}
	return out, nil
}
