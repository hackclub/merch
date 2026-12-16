package swag

import (
	"testing"
	"time"
)

// An international request has a week to pay its postage.
func TestPayBy(t *testing.T) {
	made := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)
	if got, want := PayBy(made), time.Date(2026, 12, 8, 15, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("PayBy = %v, want %v", got, want)
	}
}
