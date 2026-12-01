package store

import (
	"os"
	"strings"
	"testing"

	"github.com/hackclub/merch/internal/swag"
)

// Migration 00039 lets staff ask for 400 Mini-Magazines; nothing else gets a staff limit.
func TestStaffMaxMigrationStartsWithTheMiniMagazine(t *testing.T) {
	s := newStore(t)
	mini, err := s.CreateItem(ctx, swag.Item{SKU: "Pri/Bok/Mini25/1st", Name: "Mini-Magazine", Visible: true, MaxPerRequest: 200})
	if err != nil {
		t.Fatal(err)
	}
	other := mkItem(t, s, "Sti/A", true)
	migration, err := os.ReadFile("../db/migrations/00039_item_staff_max.sql")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(migration), "-- +goose Down")
	if _, err := s.pool.Exec(ctx, parts[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, parts[0]); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetItem(ctx, mini.ID); got.StaffMaxPerRequest == nil || *got.StaffMaxPerRequest != 400 {
		t.Errorf("Mini-Magazine staff limit = %v, want 400", got.StaffMaxPerRequest)
	}
	if got, _ := s.GetItem(ctx, other.ID); got.StaffMaxPerRequest != nil {
		t.Errorf("other item staff limit = %d, want none", *got.StaffMaxPerRequest)
	}
}
