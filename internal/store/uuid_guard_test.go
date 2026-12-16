package store

import (
	"context"
	"errors"
	"testing"
)

// Galat roop ki ID par store DB tak jaye bina ErrNotFound de —
// API par 404 mile, PostgreSQL ke 22P02 se 500 nahi. Pool nil
// rakha hai: guard na ho to test panic se fail hoga.
func TestBadUUIDReturnsNotFoundWithoutDB(t *testing.T) {
	db := &DB{}
	ctx := context.Background()
	if _, err := db.GetCustomer(ctx, "galat-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetCustomer: %v", err)
	}
	if _, err := db.GetInstance(ctx, "123"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetInstance: %v", err)
	}
	if _, err := db.GetMessage(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMessage: %v", err)
	}
	if err := db.RevokeAPIKey(ctx, "galat", "bhi-galat"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if err := db.DeleteCustomer(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteCustomer: %v", err)
	}
	if _, err := db.CountConnectedInstances(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CountConnectedInstances: %v", err)
	}
}
