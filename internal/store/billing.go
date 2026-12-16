package store

// Billing/admin ke liye store ke method (docs/architecture.md,
// Section 6 aur 3.8): customer padhna, suchi usage ke saath, plan
// badalna, server health ke ankde, saare instance admin ke liye.

import (
	"context"
	"fmt"
	"time"
)

// GetCustomer ek customer deta hai; na ho to ErrNotFound.
func (d *DB) GetCustomer(ctx context.Context, id string) (*Customer, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx,
		`SELECT `+customerCols+` FROM customers WHERE id = $1`, id)
	c, err := scanCustomer(row)
	if err != nil {
		return nil, fmt.Errorf("store: customer nahi mila: %w", err)
	}
	return c, nil
}

// CustomerUsage customer ke saath uske instance ki ginati hai —
// admin panel aur plan seema dono ke kaam ki.
type CustomerUsage struct {
	Customer       Customer
	InstanceCount  int
	ConnectedCount int
}

// ListCustomersUsage saare customer usage ke saath deta hai (admin).
func (d *DB) ListCustomersUsage(ctx context.Context) ([]CustomerUsage, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT c.id::text, c.name, c.plan, c.instance_limit,
		       c.subscription_status, c.subscription_ends_at, c.grace_ends_at,
		       c.created_at, COALESCE(c.email, ''),
		       c.requests_per_minute, c.messages_per_minute, c.custom_instance_limit,
		       (c.profile_photo IS NOT NULL), c.profile_photo_updated_at,
		       count(i.id), count(i.id) FILTER (WHERE i.state = 'connected')
		FROM customers c
		LEFT JOIN instances i ON i.customer_id = c.id
		GROUP BY c.id
		ORDER BY c.created_at ASC, c.id ASC`)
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

// PlanUpdate admin ke plan badalne ka roop hai. Jo field nil hai wo
// waisa hi rahega; EndsAt/GraceEndsAt saaf karne ke liye ClearEnds /
// ClearGrace true bhejo (taarikh hatana aur na chhoona alag baatein hain).
type PlanUpdate struct {
	Plan          *string
	InstanceLimit *int
	Status        *string
	EndsAt        *time.Time
	ClearEnds     bool
	GraceEndsAt   *time.Time
	ClearGrace    bool
}

// UpdateCustomerPlan customer ka plan/seema/subscription badalta hai
// aur taaza record lautata hai. Na ho to ErrNotFound.
func (d *DB) UpdateCustomerPlan(ctx context.Context, id string, u PlanUpdate) (*Customer, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx, `
		UPDATE customers SET
			plan = COALESCE($2, plan),
			instance_limit = COALESCE($3, instance_limit),
			subscription_status = COALESCE($4, subscription_status),
			subscription_ends_at = CASE WHEN $6 THEN NULL
				WHEN $5::timestamptz IS NOT NULL THEN $5
				ELSE subscription_ends_at END,
			grace_ends_at = CASE WHEN $8 THEN NULL
				WHEN $7::timestamptz IS NOT NULL THEN $7
				ELSE grace_ends_at END
		WHERE id = $1
		RETURNING `+customerCols,
		id, u.Plan, u.InstanceLimit, u.Status, u.EndsAt, u.ClearEnds,
		u.GraceEndsAt, u.ClearGrace)
	c, err := scanCustomer(row)
	if err != nil {
		return nil, fmt.Errorf("store: plan nahi badla: %w", err)
	}
	return c, nil
}

// Overview server health ke ankde hain (admin panel, Section 3.8).
type Overview struct {
	Customers        int
	Instances        int
	InstancesByState map[string]int
	QueueQueued      int
	QueueSending     int
	MessagesSent     int
	MessagesFailed   int
	// DisconnectsLast24h pichhle 24 ghante me darj kataav ki ginati
	// hai — achanak badhe to kuch gadbad hai.
	DisconnectsLast24h int
}

// Overview ginati deta hai: customer, instance sthiti ke hisaab se,
// kataar ki lambai aur message ke nateeje.
func (d *DB) Overview(ctx context.Context) (*Overview, error) {
	o := &Overview{InstancesByState: map[string]int{}}
	if err := d.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM customers),
		       (SELECT count(*) FROM instances),
		       (SELECT count(*) FROM messages WHERE status = 'queued'),
		       (SELECT count(*) FROM messages WHERE status = 'sending'),
		       (SELECT count(*) FROM messages WHERE status = 'sent'),
		       (SELECT count(*) FROM messages WHERE status = 'failed'),
		       (SELECT count(*) FROM disconnect_logs
		        WHERE created_at >= now() - interval '24 hours')`).
		Scan(&o.Customers, &o.Instances, &o.QueueQueued, &o.QueueSending,
			&o.MessagesSent, &o.MessagesFailed, &o.DisconnectsLast24h); err != nil {
		return nil, fmt.Errorf("store: overview nahi mila: %w", err)
	}
	rows, err := d.pool.Query(ctx,
		`SELECT state, count(*) FROM instances GROUP BY state`)
	if err != nil {
		return nil, fmt.Errorf("store: instance sthiti ginati nahi mili: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return nil, fmt.Errorf("store: sthiti padh nahi paye: %w", err)
		}
		o.InstancesByState[state] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: sthiti ginati adhuri: %w", err)
	}
	return o, nil
}

// AdminInstance instance ke saath uske malik ka naam hai (admin panel).
type AdminInstance struct {
	Instance
	CustomerName string
	CustomerPlan string
}

// ListAllInstances saare customer ke instance deta hai (admin).
func (d *DB) ListAllInstances(ctx context.Context) ([]AdminInstance, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT i.id::text, i.customer_id::text, i.name,
		       COALESCE(i.phone, ''), COALESCE(i.ad_jid, ''), i.state,
		       COALESCE(i.detail, ''), i.restricted_until,
		       i.created_at, i.updated_at, c.name, c.plan
		FROM instances i
		JOIN customers c ON c.id = i.customer_id
		ORDER BY c.created_at ASC, i.created_at ASC, i.id ASC`)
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
			&in.CreatedAt, &in.UpdatedAt, &a.CustomerName, &a.CustomerPlan); err != nil {
			return nil, fmt.Errorf("store: instance padh nahi paye: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: instance suchi adhuri: %w", err)
	}
	return out, nil
}

// ListAllCustomerIDs saare customer ki ID deta hai — restart par
// saare session uthane ke liye (pehle sirf default customer uth-ta tha).
func (d *DB) ListAllCustomerIDs(ctx context.Context) ([]string, error) {
	rows, err := d.pool.Query(ctx, `SELECT id::text FROM customers ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: customer ID suchi nahi mili: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: customer ID padh nahi paye: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: customer ID suchi adhuri: %w", err)
	}
	return out, nil
}
