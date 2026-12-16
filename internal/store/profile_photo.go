package store

// Profile photo, database layer. Photo ke bytes sirf
// yahin se aate-jaate hain — instance/customer ki aam suchi me
// sirf "photo hai ya nahi + kab badli" jaata hai, bytes nahi,
// taaki suchi bhaari na ho.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ProfilePhoto ek rakhi hui photo hai.
type ProfilePhoto struct {
	Data      []byte
	Mime      string
	UpdatedAt time.Time
}

func scanProfilePhoto(row pgx.Row) (*ProfilePhoto, error) {
	var p ProfilePhoto
	var mime *string
	var updated *time.Time
	err := row.Scan(&p.Data, &mime, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(p.Data) == 0 {
		return nil, ErrNotFound
	}
	if mime != nil {
		p.Mime = *mime
	}
	if p.Mime == "" {
		p.Mime = "image/jpeg"
	}
	if updated != nil {
		p.UpdatedAt = *updated
	}
	return &p, nil
}

// SetInstanceProfilePhoto instance ki photo rakhta/badalt hai.
// Malik ki jaanch upar wali parat (ownedInstance) karti hai;
// yahan customer_id bhi shart me hai taaki galti se bhi doosre
// ke instance par photo na lage.
func (d *DB) SetInstanceProfilePhoto(ctx context.Context, id, customerID string, data []byte, mime string) (time.Time, error) {
	if !isUUID(id) || !isUUID(customerID) {
		return time.Time{}, ErrNotFound
	}
	var updated time.Time
	err := d.pool.QueryRow(ctx, `
		UPDATE instances
		SET profile_photo = $3, profile_photo_mime = $4,
		    profile_photo_updated_at = now(), updated_at = now()
		WHERE id = $1 AND customer_id = $2
		RETURNING profile_photo_updated_at`, id, customerID, data, mime).Scan(&updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("store: instance photo nahi rakhi gayi: %w", err)
	}
	return updated, nil
}

// GetInstanceProfilePhoto instance ki photo deta hai; photo na
// ho ya instance kisi aur ka ho to ErrNotFound.
func (d *DB) GetInstanceProfilePhoto(ctx context.Context, id, customerID string) (*ProfilePhoto, error) {
	if !isUUID(id) || !isUUID(customerID) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx, `
		SELECT profile_photo, profile_photo_mime, profile_photo_updated_at
		FROM instances WHERE id = $1 AND customer_id = $2`, id, customerID)
	p, err := scanProfilePhoto(row)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("store: instance photo nahi mili: %w", err)
	}
	return p, err
}

// DeleteInstanceProfilePhoto instance ki photo hatata hai.
// Photo pehle se na ho to bhi safal — hatana dohra ho sakta hai.
func (d *DB) DeleteInstanceProfilePhoto(ctx context.Context, id, customerID string) error {
	if !isUUID(id) || !isUUID(customerID) {
		return ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE instances
		SET profile_photo = NULL, profile_photo_mime = NULL,
		    profile_photo_updated_at = NULL, updated_at = now()
		WHERE id = $1 AND customer_id = $2`, id, customerID)
	if err != nil {
		return fmt.Errorf("store: instance photo nahi hati: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetCustomerProfilePhoto grahak ki apni photo rakhta/badalt hai.
func (d *DB) SetCustomerProfilePhoto(ctx context.Context, customerID string, data []byte, mime string) (time.Time, error) {
	if !isUUID(customerID) {
		return time.Time{}, ErrNotFound
	}
	var updated time.Time
	err := d.pool.QueryRow(ctx, `
		UPDATE customers
		SET profile_photo = $2, profile_photo_mime = $3,
		    profile_photo_updated_at = now()
		WHERE id = $1
		RETURNING profile_photo_updated_at`, customerID, data, mime).Scan(&updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("store: customer photo nahi rakhi gayi: %w", err)
	}
	return updated, nil
}

// GetCustomerProfilePhoto grahak ki apni photo deta hai.
func (d *DB) GetCustomerProfilePhoto(ctx context.Context, customerID string) (*ProfilePhoto, error) {
	if !isUUID(customerID) {
		return nil, ErrNotFound
	}
	row := d.pool.QueryRow(ctx, `
		SELECT profile_photo, profile_photo_mime, profile_photo_updated_at
		FROM customers WHERE id = $1`, customerID)
	p, err := scanProfilePhoto(row)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("store: customer photo nahi mili: %w", err)
	}
	return p, err
}

// DeleteCustomerProfilePhoto grahak ki apni photo hatata hai.
func (d *DB) DeleteCustomerProfilePhoto(ctx context.Context, customerID string) error {
	if !isUUID(customerID) {
		return ErrNotFound
	}
	tag, err := d.pool.Exec(ctx, `
		UPDATE customers
		SET profile_photo = NULL, profile_photo_mime = NULL,
		    profile_photo_updated_at = NULL
		WHERE id = $1`, customerID)
	if err != nil {
		return fmt.Errorf("store: customer photo nahi hati: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
