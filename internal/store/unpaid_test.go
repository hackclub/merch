package store

import (
	"testing"
	"time"

	"github.com/hackclub/merch/internal/swag"
)

// UnpaidBefore finds app requests still waiting on their shipping payment that
// were made before the cutoff, oldest first, and nothing else.
func TestUnpaidBefore(t *testing.T) {
	s := newStore(t)
	u := mkUser(t, s, "ident!1", "a@x.com")
	it := mkItem(t, s, "Sti/A", true)
	mk := func(status swag.Status, age time.Duration) *Request {
		t.Helper()
		r, err := s.CreateRequest(ctx, NewRequest{UserID: u.ID, Address: addr, Status: status, ShippingFeeCents: 900,
			Lines: []swag.Line{{ItemID: it.ID, Quantity: 1}}}, noCheck)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE swag_requests SET created_at = now() - $2::interval WHERE id = $1`, r.ID, age.String()); err != nil {
			t.Fatal(err)
		}
		return r
	}
	old := mk(swag.StatusAwaitingPayment, 9*24*time.Hour)
	older := mk(swag.StatusAwaitingPayment, 30*24*time.Hour)
	mk(swag.StatusAwaitingPayment, 2*24*time.Hour) // still has time to pay
	mk(swag.StatusPending, 30*24*time.Hour)        // paid
	imported := mk(swag.StatusAwaitingPayment, 30*24*time.Hour)
	if _, err := s.pool.Exec(ctx, `UPDATE swag_requests SET source = 'fillout' WHERE id = $1`, imported.ID); err != nil {
		t.Fatal(err)
	}

	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	got, err := s.UnpaidBefore(ctx, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != older.ID || got[1].ID != old.ID {
		t.Fatalf("got %d requests, want #%d then #%d", len(got), older.ID, old.ID)
	}
	if len(got[0].Lines) != 1 {
		t.Errorf("lines not attached: %+v", got[0].Lines)
	}
	if got, err := s.UnpaidBefore(ctx, cutoff, 1); err != nil || len(got) != 1 || got[0].ID != older.ID {
		t.Fatalf("limit 1: %v %v", got, err)
	}
}
