package store

// Admin-access store methods:
// kisi customer ki API key aur login session ki suchi/band karna
// , signup/maintenance switch ke helper , aur
// customer ka naam/email badalna .
//
// Suraksha ke niyam:
//   - API key ka hash aur session token ka hash yahan se kabhi
//     bahar nahi jaata — suchi me sirf pehchan wale column hain.
//   - Session wale saare kaam kind='customer' AND customer_id par
//     bandhe hain. Admin session usi auth_sessions table me hai
//     par kind='admin' aur customer_id NULL hai, isliye customer
//     ke session band karne se admin ka session kabhi nahi band
//     hota.
//   - Key/session doosre customer ka ho to ErrNotFound milega —
//     hai ya nahi, ye bhi pata nahi chalega.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// --- Signup / maintenance switch ---

// SignupEnabled batata hai ki naye signup khule hain ya nahi.
// Setting na ho to true (purana vyavhaar); sirf pakka "false"
// band karta hai. DB galti par error wapas jaata hai — fail-open
// ya fail-closed, ye caller tay karega.
func (d *DB) SignupEnabled(ctx context.Context) (bool, error) {
	value, ok, err := d.GetSetting(ctx, SettingSignupEnabled)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	return strings.TrimSpace(value) != "false", nil
}

// MaintenanceMode batata hai ki maintenance chalu hai ya nahi.
// Setting na ho to false; sirf pakka "true" chalu karta hai.
// DB galti par error wapas jaata hai — caller tay karega.
func (d *DB) MaintenanceMode(ctx context.Context) (bool, error) {
	value, ok, err := d.GetSetting(ctx, SettingMaintenanceMode)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	return strings.TrimSpace(value) == "true", nil
}

// customerExists batata hai ki customer hai ya nahi. Galat roop
// ki ID par false (ErrNotFound wala vyavhaar caller dega).
func (d *DB) customerExists(ctx context.Context, id string) (bool, error) {
	if !isUUID(id) {
		return false, nil
	}
	var exists bool
	err := d.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM customers WHERE id = $1)`, id).
		Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("store: customer jaanch nahi ho payi: %w", err)
	}
	return exists, nil
}

// --- Admin: customer ki API key ---

// ListCustomerAPIKeys customer ki saari API key (band wali samet,
// nayi pehle) deta hai — admin panel ke liye. Customer na ho to
// ErrNotFound. Hash/prefix isme kabhi nahi aata (APIKey.Prefix
// khali rehta hai; caller use jawab me na de).
func (d *DB) ListCustomerAPIKeys(ctx context.Context, customerID string) ([]APIKey, error) {
	exists, err := d.customerExists(ctx, customerID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := d.pool.Query(ctx, `
		SELECT id::text, customer_id::text, instance_id::text, name,
		       created_at, revoked_at, last_used_at
		FROM api_keys
		WHERE customer_id = $1
		ORDER BY created_at DESC, id DESC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("store: customer ki API key suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.CustomerID, &k.InstanceID, &k.Name,
			&k.CreatedAt, &k.RevokedAt, &k.LastUsedAt); err != nil {
			return nil, fmt.Errorf("store: API key padh nahi paye: %w", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: API key suchi adhuri: %w", err)
	}
	return out, nil
}

// RevokeCustomerAPIKey admin ke kehne par customer ki ek API key
// band karta hai. Key us customer ki na ho (ya ho hi na) to
// ErrNotFound. Pehle se band ho to bhi safal hai (idempotent) —
// alreadyRevoked=true milega, taaki audit me saaf rahe ki is baar
// asal me kuch band nahi hua.
func (d *DB) RevokeCustomerAPIKey(ctx context.Context, customerID, keyID string) (alreadyRevoked bool, err error) {
	if !isUUID(customerID) || !isUUID(keyID) {
		return false, ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE api_keys SET revoked_at = now()
		WHERE id = $1 AND customer_id = $2 AND revoked_at IS NULL`,
		keyID, customerID)
	if err != nil {
		return false, fmt.Errorf("store: API key band nahi hui: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return false, nil
	}
	// Kuch band nahi hua — ya key hai hi nahi / doosre customer
	// ki hai (404), ya pehle se band hai (safal, idempotent).
	var exists bool
	err = d.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM api_keys
		               WHERE id = $1 AND customer_id = $2)`,
		keyID, customerID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("store: API key jaanch nahi ho payi: %w", err)
	}
	if !exists {
		return false, ErrNotFound
	}
	return true, nil
}

// RevokeAllCustomerAPIKeys customer ki saari chalu API key band
// karke ginati deta hai. Customer na ho to ErrNotFound.
func (d *DB) RevokeAllCustomerAPIKeys(ctx context.Context, customerID string) (int64, error) {
	exists, err := d.customerExists(ctx, customerID)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE api_keys SET revoked_at = now()
		WHERE customer_id = $1 AND revoked_at IS NULL`, customerID)
	if err != nil {
		return 0, fmt.Errorf("store: saari API key band nahi hui: %w", err)
	}
	return tag.RowsAffected(), nil
}

// --- Admin: customer ke login session ---

// CustomerSession admin suchi ka ek login session hai. Token ka
// hash isme kabhi nahi hai. ReadOnly true matlab admin ka banaya
// view-as (sirf dekhne wala) session hai.
type CustomerSession struct {
	ID        string
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
	ReadOnly  bool
}

// ListCustomerSessions customer ke login session deta hai — chalu
// (na band, na samay-seema beeta) pehle, phir naye pehle; zyada
// se zyada limit (seema 50). Customer na ho to ErrNotFound.
// Admin session kabhi nahi aayega: kind='customer' aur
// customer_id dono bandhe hain.
func (d *DB) ListCustomerSessions(ctx context.Context, customerID string, limit int) ([]CustomerSession, error) {
	exists, err := d.customerExists(ctx, customerID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	rows, err := d.pool.Query(ctx, `
		SELECT id::text, created_at, expires_at, revoked_at, read_only
		FROM auth_sessions
		WHERE kind = 'customer' AND customer_id = $1
		ORDER BY (revoked_at IS NULL AND expires_at > now()) DESC,
		         created_at DESC, id DESC
		LIMIT $2`, customerID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: customer ke session nahi mile: %w", err)
	}
	defer rows.Close()
	out := []CustomerSession{}
	for rows.Next() {
		var s CustomerSession
		if err := rows.Scan(&s.ID, &s.CreatedAt, &s.ExpiresAt,
			&s.RevokedAt, &s.ReadOnly); err != nil {
			return nil, fmt.Errorf("store: session padh nahi paye: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: session suchi adhuri: %w", err)
	}
	return out, nil
}

// RevokeCustomerSession admin ke kehne par customer ka ek login
// session band karta hai. Session us customer ka na ho (ya ho hi
// na) to ErrNotFound. Pehle se band ho to bhi safal hai
// (idempotent) — alreadyRevoked=true milega. Admin ka apna
// session isse kabhi band nahi hoga (kind/customer_id bandhe
// hain, upar dekhein).
func (d *DB) RevokeCustomerSession(ctx context.Context, customerID, sessionID string) (alreadyRevoked bool, err error) {
	if !isUUID(customerID) || !isUUID(sessionID) {
		return false, ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE auth_sessions SET revoked_at = now()
		WHERE id = $1 AND kind = 'customer' AND customer_id = $2
		  AND revoked_at IS NULL`, sessionID, customerID)
	if err != nil {
		return false, fmt.Errorf("store: session band nahi hua: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return false, nil
	}
	var exists bool
	err = d.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM auth_sessions
		               WHERE id = $1 AND kind = 'customer'
		                 AND customer_id = $2)`,
		sessionID, customerID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("store: session jaanch nahi ho payi: %w", err)
	}
	if !exists {
		return false, ErrNotFound
	}
	return true, nil
}

// RevokeAllCustomerSessions customer ke saare chalu login session
// (view-as samet) band karke ginati deta hai. Samay-seema beete
// session ginati me nahi aate — wo waise bhi bekaar hain.
// Customer na ho to ErrNotFound. Admin session kabhi nahi band
// hoga (kind/customer_id bandhe hain).
func (d *DB) RevokeAllCustomerSessions(ctx context.Context, customerID string) (int64, error) {
	exists, err := d.customerExists(ctx, customerID)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE auth_sessions SET revoked_at = now()
		WHERE kind = 'customer' AND customer_id = $1
		  AND revoked_at IS NULL AND expires_at > now()`, customerID)
	if err != nil {
		return 0, fmt.Errorf("store: saare session band nahi hue: %w", err)
	}
	return tag.RowsAffected(), nil
}

// --- Naam / email badalna ---

// UpdateCustomerProfile customer ka naam aur/ya email badalta hai
// (nil field waisa hi rehta hai) aur taaza record deta hai.
// Email chhote akshar me normalize hokar lagta hai; doosre
// customer ke email se takraav ho to ErrEmailTaken. Email asal me
// badle to us customer ke saare chalu login session band ho
// jaate hain (purane pate par khula session na bache) — API key
// bani rehti hai, wo email se bandhi nahi hai. Wahi email dobara
// bhejne par session nahi band hote. Sab ek transaction me hai.
func (d *DB) UpdateCustomerProfile(ctx context.Context, id string, name, email *string) (customer *Customer, emailChanged bool, sessionsRevoked int64, err error) {
	if !isUUID(id) {
		return nil, false, 0, ErrNotFound
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, false, 0, fmt.Errorf("store: profile badalne ka transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)

	var currentEmail string
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(email, '') FROM customers WHERE id = $1 FOR UPDATE`,
		id).Scan(&currentEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, 0, ErrNotFound
	}
	if err != nil {
		return nil, false, 0, fmt.Errorf("store: customer padh nahi paye: %w", err)
	}

	var newEmail *string
	if email != nil {
		normalized := NormalizeEmail(*email)
		newEmail = &normalized
		emailChanged = normalized != NormalizeEmail(currentEmail)
	}
	row := tx.QueryRow(ctx, `
		UPDATE customers
		SET name = COALESCE($2, name),
		    email = COALESCE($3, email)
		WHERE id = $1
		RETURNING `+customerCols, id, name, newEmail)
	customer, err = scanCustomer(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, false, 0, ErrEmailTaken
		}
		return nil, false, 0, fmt.Errorf("store: profile nahi badla: %w", err)
	}
	if emailChanged {
		tag, err := tx.Exec(ctx, `
			UPDATE auth_sessions SET revoked_at = now()
			WHERE kind = 'customer' AND customer_id = $1
			  AND revoked_at IS NULL`, id)
		if err != nil {
			return nil, false, 0, fmt.Errorf("store: email badalne par session band nahi hue: %w", err)
		}
		sessionsRevoked = tag.RowsAffected()
	}
	if err := tx.Commit(ctx); err != nil {
		if isUniqueViolation(err) {
			return nil, false, 0, ErrEmailTaken
		}
		return nil, false, 0, fmt.Errorf("store: profile badlaav pakka nahi hua: %w", err)
	}
	return customer, emailChanged, sessionsRevoked, nil
}
