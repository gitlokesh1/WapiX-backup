package store

// Store methods for the customer's own views:
// usage ankde (samay-khidki ke hisaab se), ek instance ki webhook
// delivery suchi, aur instance ka naam badalna. Message suchi
// ListAdminMessages se hi aati hai (CustomerID bandh kar) — yahan
// dohra code nahi hai.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// UsageWindow ek samay-khidki ke message ankde hain.
type UsageWindow struct {
	Total     int
	Queued    int
	Sending   int
	Sent      int
	Failed    int
	Cancelled int
}

// jodo ek status ki ginati khidki me jodta hai.
func (u *UsageWindow) jodo(status string, n int) {
	u.Total += n
	switch status {
	case "queued":
		u.Queued += n
	case "sending":
		u.Sending += n
	case "sent":
		u.Sent += n
	case "failed":
		u.Failed += n
	case "cancelled":
		u.Cancelled += n
	}
}

// InstanceUsage ek instance ke pichhle 30 din ke ankde hain.
type InstanceUsage struct {
	InstanceID   string
	InstanceName string
	Last30Days   UsageWindow
}

// UsageSummary customer ke usage ankde hain — chaar chalti
// khidkiyaan (created_at par) aur har instance ke 30 din.
type UsageSummary struct {
	Last24Hours UsageWindow
	Last7Days   UsageWindow
	Last30Days  UsageWindow
	AllTime     UsageWindow
	Instances   []InstanceUsage
}

// CustomerUsage customer ke message ankde deta hai. instanceID
// khali ho to customer ke saare instance; bhara ho to sirf wahi
// (instance-scoped key ke liye). Khidkiyaan chalti hain: pichhle
// 24 ghante / 7 din / 30 din / hamesha se — taarikh ki seema
// (aadhi raat) ka jhanjhat nahi, ankde hamesha taaza matlab ke.
// Do query hain, N+1 nahi; bina message wala instance bhi
// suchi me aata hai (LEFT JOIN).
func (d *DB) CustomerUsage(ctx context.Context, customerID, instanceID string) (*UsageSummary, error) {
	out := &UsageSummary{Instances: []InstanceUsage{}}
	// Khidkiyaan: status ke hisaab se ek-ek pankti, har khidki
	// ki ginati FILTER se. Go me jodkar kul banta hai.
	rows, err := d.pool.Query(ctx, `
		SELECT m.status,
		       count(*) FILTER (WHERE m.created_at >= now() - interval '24 hours'),
		       count(*) FILTER (WHERE m.created_at >= now() - interval '7 days'),
		       count(*) FILTER (WHERE m.created_at >= now() - interval '30 days'),
		       count(*)
		FROM messages m
		JOIN instances i ON i.id = m.instance_id
		WHERE i.customer_id = $1
		  AND ($2 = '' OR m.instance_id::text = $2)
		GROUP BY m.status`, customerID, instanceID)
	if err != nil {
		return nil, fmt.Errorf("store: usage ankde nahi mile: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var h24, d7, d30, all int
		if err := rows.Scan(&status, &h24, &d7, &d30, &all); err != nil {
			return nil, fmt.Errorf("store: usage ankde padh nahi paye: %w", err)
		}
		out.Last24Hours.jodo(status, h24)
		out.Last7Days.jodo(status, d7)
		out.Last30Days.jodo(status, d30)
		out.AllTime.jodo(status, all)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: usage ankde adhure: %w", err)
	}
	rows.Close()

	// Har instance ke 30 din. Samay ki shart JOIN me hai, isliye
	// bina message wala instance bhi shunya ke saath aata hai.
	irows, err := d.pool.Query(ctx, `
		SELECT i.id::text, i.name, COALESCE(m.status, ''), count(m.id)
		FROM instances i
		LEFT JOIN messages m
		       ON m.instance_id = i.id
		      AND m.created_at >= now() - interval '30 days'
		WHERE i.customer_id = $1
		  AND ($2 = '' OR i.id::text = $2)
		GROUP BY i.id, i.name, i.created_at, m.status
		ORDER BY i.created_at ASC, i.id ASC`, customerID, instanceID)
	if err != nil {
		return nil, fmt.Errorf("store: instance usage nahi mila: %w", err)
	}
	defer irows.Close()
	byID := map[string]int{}
	for irows.Next() {
		var id, name, status string
		var n int
		if err := irows.Scan(&id, &name, &status, &n); err != nil {
			return nil, fmt.Errorf("store: instance usage padh nahi paye: %w", err)
		}
		idx, ok := byID[id]
		if !ok {
			out.Instances = append(out.Instances, InstanceUsage{
				InstanceID: id, InstanceName: name,
			})
			idx = len(out.Instances) - 1
			byID[id] = idx
		}
		if status != "" {
			out.Instances[idx].Last30Days.jodo(status, n)
		}
	}
	if err := irows.Err(); err != nil {
		return nil, fmt.Errorf("store: instance usage adhura: %w", err)
	}
	return out, nil
}

// ListInstanceWebhookDeliveries ek instance ke delivery record
// (naye pehle) aur kul ginati deta hai; status khali ho to sab.
// 'dropped'/'failed' ki chhantni admin suchi wali hi hai
// (webhookDeliveryFilter) — gire event failed me nahi ghuste.
func (d *DB) ListInstanceWebhookDeliveries(ctx context.Context, instanceID, status string, limit, offset int) ([]WebhookDelivery, int, error) {
	// Chhantni ka $1 status ke liye bandha hai (jab status aam
	// ho); instance ka sthan uske baad aata hai, phir
	// limit/offset — isliye kram args ki lambai se banta hai.
	where, args := webhookDeliveryFilter(status)
	args = append(args, instanceID)
	fullWhere := fmt.Sprintf("(%s) AND instance_id = $%d", where, len(args))
	var total int
	if err := d.pool.QueryRow(ctx, `
		SELECT count(*) FROM webhook_deliveries
		WHERE `+fullWhere, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: webhook delivery gin nahi paye: %w", err)
	}
	limitArg := len(args) + 1
	rows, err := d.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, COALESCE(instance_id::text, ''), instance_name,
		       event, COALESCE(event_id, ''), url, status, attempts,
		       last_error, created_at, updated_at
		FROM webhook_deliveries
		WHERE %s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d OFFSET $%d`, fullWhere, limitArg, limitArg+1),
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

// RenameInstance instance ka naam badalta hai — sirf malik ka
// instance (customer_id shart me bandha hai, doosre ka instance
// ErrNotFound dikhega). Taaza record lautata hai.
func (d *DB) RenameInstance(ctx context.Context, id, customerID, name string) (*Instance, error) {
	if !isUUID(id) || !isUUID(customerID) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx, `
		UPDATE instances SET name = $3, updated_at = now()
		WHERE id = $1 AND customer_id = $2
		RETURNING `+instanceCols, id, customerID, name)
	in, err := scanInstance(row)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: instance ka naam nahi badla: %w", err)
	}
	return in, nil
}
