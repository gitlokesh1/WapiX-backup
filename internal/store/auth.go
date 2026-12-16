package store

// Login system ke store method: customer account
// (email+password), admin account (bilkul alag), aur login session
// (DB me sirf token ka hash). Password bcrypt se bandha rehta hai —
// asal password kahin darj nahi hota.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// ErrEmailTaken tab milta hai jab signup wala email pehle se hai.
var ErrEmailTaken = errors.New("store: email pehle se darj hai")

// HashPassword password ko bcrypt hash me badalta hai.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("store: password hash nahi bana: %w", err)
	}
	return string(hash), nil
}

// CheckPassword diye gaye password ko hash se milata hai.
func CheckPassword(hash, password string) bool {
	if hash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// NormalizeEmail email ko ek roop me laata hai (chhote akshar,
// aas-paas ki khaali jagah hati hui) — milan hamesha isi roop se.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// CustomerAccount customer ke saath uska login email bhi hai.
// PasswordHash sirf jaanch ke liye hai — API jawab me kabhi nahi jayega.
type CustomerAccount struct {
	Customer
	Email        string
	PasswordHash string
}

// CreateCustomerAccount signup wala naya customer banata hai —
// starter plan, 1 instance ki seema (plan admin badlega).
func (d *DB) CreateCustomerAccount(ctx context.Context, name, email, passwordHash string) (*CustomerAccount, error) {
	row := d.pool.QueryRow(ctx, `
		INSERT INTO customers (name, plan, instance_limit, email, password_hash)
		VALUES ($1, 'starter', 1, $2, $3)
		RETURNING `+customerCols+`, COALESCE(password_hash, '')`,
		name, NormalizeEmail(email), passwordHash)
	acc, err := scanCustomerAccount(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrEmailTaken
		}
		return nil, fmt.Errorf("store: customer account nahi bana: %w", err)
	}
	return acc, nil
}

// GetCustomerByEmail login jaanch ke liye customer laata hai.
// Na mile to ErrNotFound.
func (d *DB) GetCustomerByEmail(ctx context.Context, email string) (*CustomerAccount, error) {
	row := d.pool.QueryRow(ctx, `
		SELECT `+customerCols+`, COALESCE(password_hash, '')
		FROM customers WHERE lower(email) = $1`, NormalizeEmail(email))
	acc, err := scanCustomerAccount(row)
	if err != nil {
		return nil, fmt.Errorf("store: customer email se nahi mila: %w", err)
	}
	return acc, nil
}

// GoogleCustomer Google login wala customer laata ya banata hai.
// Pehle Google pehchan (sub) se dhoondta hai; na mile to wahi
// email wala purana account mil jaye to usi se jod deta hai (ek
// email = ek hi account); dono na milein to naya starter account
// banta hai (password khali). created batata hai naya bana ya
// purana khula — signup band ho to caller naye ko rok sakta hai,
// isliye allowCreate false ho to naya account nahi banega aur
// ErrNotFound milega.
func (d *DB) GoogleCustomer(ctx context.Context, name, email, sub string, allowCreate bool) (acc *CustomerAccount, created bool, err error) {
	email = NormalizeEmail(email)
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("store: google login transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	// Ek hi samay par do Google login takrayein to email par
	// advisory lock unhe kram me rakhta hai.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "google:"+email); err != nil {
		return nil, false, fmt.Errorf("store: google login lock nahi laga: %w", err)
	}
	scan := func(row pgx.Row) (*CustomerAccount, error) { return scanCustomerAccount(row) }
	acc, err = scan(tx.QueryRow(ctx, `
		SELECT `+customerCols+`, COALESCE(password_hash, '')
		FROM customers WHERE google_sub = $1`, sub))
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return nil, false, err
		}
		return acc, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, false, fmt.Errorf("store: google customer nahi mila: %w", err)
	}
	// Wahi email wala purana account — Google pehchan usi se jodo.
	acc, err = scan(tx.QueryRow(ctx, `
		UPDATE customers SET google_sub = $2
		WHERE lower(email) = $1 AND (google_sub IS NULL OR google_sub = '')
		RETURNING `+customerCols+`, COALESCE(password_hash, '')`, email, sub))
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return nil, false, err
		}
		return acc, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, false, fmt.Errorf("store: google pehchan nahi judi: %w", err)
	}
	// Email kisi aur Google pehchan se juda ho sakta hai — tab
	// upar wala UPDATE khaali raha. Aisa account Google se nahi
	// khulega; email+password wala raasta waisa hi hai.
	var taken bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM customers WHERE lower(email) = $1)`, email).Scan(&taken); err != nil {
		return nil, false, fmt.Errorf("store: email jaanch nahi hui: %w", err)
	}
	if taken {
		return nil, false, ErrEmailTaken
	}
	if !allowCreate {
		return nil, false, ErrNotFound
	}
	if name == "" {
		name = email
	}
	acc, err = scan(tx.QueryRow(ctx, `
		INSERT INTO customers (name, plan, instance_limit, email, google_sub)
		VALUES ($1, 'starter', 1, $2, $3)
		RETURNING `+customerCols+`, COALESCE(password_hash, '')`, name, email, sub))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, false, ErrEmailTaken
		}
		return nil, false, fmt.Errorf("store: google account nahi bana: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	return acc, true, nil
}

func scanCustomerAccount(row pgx.Row) (*CustomerAccount, error) {
	var acc CustomerAccount
	c := &acc.Customer
	err := row.Scan(&c.ID, &c.Name, &c.Plan, &c.InstanceLimit,
		&c.SubscriptionStatus, &c.SubscriptionEndsAt, &c.GraceEndsAt,
		&c.CreatedAt, &c.Email, &c.RequestsPerMinute, &c.MessagesPerMinute,
		&c.CustomInstanceLimit, &c.HasProfilePhoto, &c.ProfilePhotoUpdatedAt, &acc.PasswordHash)
	acc.Email = c.Email
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &acc, nil
}

// GetCustomerPasswordHash customer ka password hash deta hai
// (khud password badalne ki jaanch ke liye). Password set na ho
// to khaali string milegi.
func (d *DB) GetCustomerPasswordHash(ctx context.Context, id string) (string, error) {
	if !isUUID(id) {
		return "", ErrNotFound
	}
	var hash string
	err := d.pool.QueryRow(ctx,
		`SELECT COALESCE(password_hash, '') FROM customers WHERE id = $1`, id).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: password hash nahi mila: %w", err)
	}
	return hash, nil
}

// ChangeCustomerPassword customer ke khud password badalne par:
// naya hash, baaki saare login session band (chal raha session
// bacha rehta hai), aur API key sirf tab band jab customer khud
// kahe — warna uske chalte integration bina kahe nahi toot-te.
// Sab ek transaction me; band hue session/key ki gin-ti milti hai.
func (d *DB) ChangeCustomerPassword(ctx context.Context, id, passwordHash, keepTokenHash string, revokeKeys bool) (sessionsRevoked, keysRevoked int64, err error) {
	if !isUUID(id) {
		return 0, 0, ErrNotFound
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("store: password badalne ka transaction nahi khula: %w", err)
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`UPDATE customers SET password_hash = $2 WHERE id = $1`, id, passwordHash)
	if err != nil {
		return 0, 0, fmt.Errorf("store: password nahi badla: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, 0, ErrNotFound
	}
	tag, err = tx.Exec(ctx, `
		UPDATE auth_sessions SET revoked_at = now()
		WHERE customer_id = $1 AND revoked_at IS NULL AND token_hash <> $2`,
		id, keepTokenHash)
	if err != nil {
		return 0, 0, fmt.Errorf("store: purane session band nahi hue: %w", err)
	}
	sessionsRevoked = tag.RowsAffected()
	if revokeKeys {
		tag, err = tx.Exec(ctx, `
			UPDATE api_keys SET revoked_at = now()
			WHERE customer_id = $1 AND revoked_at IS NULL`, id)
		if err != nil {
			return 0, 0, fmt.Errorf("store: purani API key band nahi hui: %w", err)
		}
		keysRevoked = tag.RowsAffected()
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("store: password badlaav pakka nahi hua: %w", err)
	}
	return sessionsRevoked, keysRevoked, nil
}

// Admin ek prashasak hai — customer se bilkul alag pehchan.
type Admin struct {
	ID           string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

// UpsertAdmin env se pehla admin banata hai; email pehle se ho to
// password taaza kar deta hai (env badla to naya password lagega).
func (d *DB) UpsertAdmin(ctx context.Context, email, passwordHash string) (*Admin, error) {
	var a Admin
	err := d.pool.QueryRow(ctx, `
		INSERT INTO admins (email, password_hash) VALUES ($1, $2)
		ON CONFLICT (lower(email)) DO UPDATE
		SET password_hash = EXCLUDED.password_hash
		RETURNING id::text, email, password_hash, created_at`,
		NormalizeEmail(email), passwordHash).
		Scan(&a.ID, &a.Email, &a.PasswordHash, &a.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("store: admin nahi bana: %w", err)
	}
	return &a, nil
}

// GetAdminByEmail admin login jaanch ke liye admin laata hai.
func (d *DB) GetAdminByEmail(ctx context.Context, email string) (*Admin, error) {
	var a Admin
	err := d.pool.QueryRow(ctx, `
		SELECT id::text, email, password_hash, created_at
		FROM admins WHERE lower(email) = $1`, NormalizeEmail(email)).
		Scan(&a.ID, &a.Email, &a.PasswordHash, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: admin email se nahi mila: %w", err)
	}
	return &a, nil
}

// AuthSession ek login session hai. Kind 'customer' ya 'admin';
// usi ke hisaab se CustomerID ya AdminID bhara hoga. ReadOnly
// admin ke view-as session par true hota hai (sirf GET chalega).
// AdminEmail audit log ke actor ke liye hai (admin session par).
type AuthSession struct {
	Kind       string
	CustomerID string
	AdminID    string
	AdminEmail string
	ReadOnly   bool
	ExpiresAt  time.Time
}

// CreateAuthSession naya session darj karta hai. tokenHash asal
// token ka sha256 hai — asal token sirf customer ke paas rehta hai.
// Saath me beete hue session bhi saaf ho jate hain, table na phoole.
func (d *DB) CreateAuthSession(ctx context.Context, kind, customerID, adminID, tokenHash string, expiresAt time.Time) error {
	var custArg, adminArg any
	if customerID != "" {
		custArg = customerID
	}
	if adminID != "" {
		adminArg = adminID
	}
	if _, err := d.pool.Exec(ctx, `
		INSERT INTO auth_sessions (token_hash, kind, customer_id, admin_id, expires_at)
		VALUES ($1, $2, $3, $4, $5)`, tokenHash, kind, custArg, adminArg, expiresAt); err != nil {
		return fmt.Errorf("store: session nahi bana: %w", err)
	}
	_, _ = d.pool.Exec(ctx,
		`DELETE FROM auth_sessions WHERE expires_at < now() OR revoked_at IS NOT NULL`)
	return nil
}

// CreateViewAsSession admin ke liye customer ka sirf-dekhne-wala
// (read-only) session banata hai. Samay-seema caller chhoti rakhe
// (1 ghanta) — ye token badlav kabhi nahi kar sakta.
func (d *DB) CreateViewAsSession(ctx context.Context, customerID, tokenHash string, expiresAt time.Time) error {
	if _, err := d.pool.Exec(ctx, `
		INSERT INTO auth_sessions (token_hash, kind, customer_id, expires_at, read_only)
		VALUES ($1, 'customer', $2, $3, true)`, tokenHash, customerID, expiresAt); err != nil {
		return fmt.Errorf("store: view-as session nahi bana: %w", err)
	}
	return nil
}

// LookupAuthSession token hash se chalu session deta hai — band
// (revoked) ya samay-seema beeta session nahi milega.
func (d *DB) LookupAuthSession(ctx context.Context, tokenHash string) (*AuthSession, error) {
	var s AuthSession
	var customerID, adminID *string
	err := d.pool.QueryRow(ctx, `
		SELECT s.kind, s.customer_id::text, s.admin_id::text,
		       COALESCE(a.email, ''), s.read_only, s.expires_at
		FROM auth_sessions s
		LEFT JOIN admins a ON a.id = s.admin_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()`,
		tokenHash).Scan(&s.Kind, &customerID, &adminID, &s.AdminEmail,
		&s.ReadOnly, &s.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: session nahi mila: %w", err)
	}
	if customerID != nil {
		s.CustomerID = *customerID
	}
	if adminID != nil {
		s.AdminID = *adminID
	}
	return &s, nil
}

// RevokeAuthSession logout par session band karta hai. Session na
// ho ya pehle se band ho to bhi theek hai (logout hamesha safal).
func (d *DB) RevokeAuthSession(ctx context.Context, tokenHash string) error {
	_, err := d.pool.Exec(ctx, `
		UPDATE auth_sessions SET revoked_at = now()
		WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash)
	if err != nil {
		return fmt.Errorf("store: session band nahi hua: %w", err)
	}
	return nil
}

// isUniqueViolation PostgreSQL ke 23505 (unique_violation) ko pehchanta hai.
func isUniqueViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	return errors.As(err, &pgErr) && pgErr.SQLState() == "23505"
}
