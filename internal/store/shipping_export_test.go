package store_test

import (
	"context"
	"encoding/csv"
	"os"
	"strings"
	"testing"

	"github.com/hackclub/merch/internal/db/dbtest"
)

func TestShippingExportAsendiaReportingGap(t *testing.T) {
	p := dbtest.New(t)
	ctx := context.Background()
	_, err := p.Exec(ctx, `create schema base_zenventory;
create table base_zenventory.customer_orders (order_number text, ordered_date timestamptz);
create table base_zenventory.shipments (
order_number text, country text, service text, carrier text, weight float8,
shipping_handling float8, shipped_date date, tracking_number text);
insert into base_zenventory.customer_orders values ('synthetic', '2025-01-01');
insert into base_zenventory.shipments
select 'synthetic', 'IN', 'Asendia ePAQ', 'Asendia', 1, 14.64, d::date, ''
from unnest(array['2026-09-30','2026-10-01','2026-10-20','2026-10-21','2026-11-05']) d;
insert into base_zenventory.shipments values
('synthetic','US','USPS Ground Advantage','USPS',1,8,'2026-10-10','');`)
	if err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../scripts/shipping-history/zenventory.sql")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := p.Query(ctx, string(sql))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]string{"2026-09-30": "1464", "2026-10-01": "", "2026-10-20": "", "2026-10-21": "1464", "2026-11-05": "1464", "2026-10-10": "800"}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		r, err := csv.NewReader(strings.NewReader(line)).Read()
		if err != nil {
			t.Fatal(err)
		}
		if value, ok := want[r[6]]; !ok || r[4] != value {
			t.Errorf("%s postage = %q, want %q", r[6], r[4], value)
		}
		delete(want, r[6])
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(want) > 0 {
		t.Fatalf("missing shipments: %v", want)
	}
}

func TestShippingExportTheseusSchemas(t *testing.T) {
	p := dbtest.New(t)
	ctx := context.Background()
	_, err := p.Exec(ctx, `create schema base_orchard_theseus;
create table base_orchard_theseus.addresses (id bigint, country int);
create table base_orchard_theseus.letters (
	id bigint, address_id bigint, weight float8, postage numeric,
	mailed_at timestamptz, received_at timestamptz);
create table base_orchard_theseus.usps_iv_mtr_events (
	letter_id bigint, happened_at timestamptz);
create table base_orchard_theseus.warehouse_orders (
	address_id bigint, service text, created_at timestamptz, mailed_at timestamptz);
insert into base_orchard_theseus.addresses values (1, 215), (2, 104);
insert into base_orchard_theseus.letters values
	(10, 1, 1.0, 0.73, '2026-05-01T12:00:00Z', null),
	(11, 2, 1.0, 1.65, '2026-05-02T12:00:00Z', '2026-05-12T12:00:00Z');
insert into base_orchard_theseus.usps_iv_mtr_events values
	(10, '2026-05-05T15:00:00Z');
insert into base_orchard_theseus.warehouse_orders values
	(1, 'USPS Ground Advantage', '2026-05-01T16:00:00Z', '2026-05-03T16:00:00Z'),
	(2, 'USPS First Class Mail International', '2026-05-02T16:00:00Z', '2026-05-04T16:00:00Z');`)
	if err != nil {
		t.Fatal(err)
	}

	lettersSQL, err := os.ReadFile("../../scripts/shipping-history/theseus-letters.sql")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := p.Query(ctx, string(lettersSQL))
	if err != nil {
		t.Fatalf("theseus-letters.sql: %v", err)
	}
	var gotLetters []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		gotLetters = append(gotLetters, line)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	wantLetters := []string{
		"theseus_letter,US,letter,1.00,73,,2026-05-01,2026-05-06,",
		"theseus_letter,IN,letter,1.00,165,,2026-05-02,2026-05-12,",
	}
	if len(gotLetters) != len(wantLetters) || gotLetters[0] != wantLetters[0] || gotLetters[1] != wantLetters[1] {
		t.Errorf("theseus-letters.sql got %q, want %q", gotLetters, wantLetters)
	}

	ordersSQL, err := os.ReadFile("../../scripts/shipping-history/theseus-orders.sql")
	if err != nil {
		t.Fatal(err)
	}
	rows, err = p.Query(ctx, string(ordersSQL))
	if err != nil {
		t.Fatalf("theseus-orders.sql: %v", err)
	}
	var gotOrders []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		gotOrders = append(gotOrders, line)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	wantOrders := []string{
		"theseus_order,US,parcel,,,2026-05-01,2026-05-03,,",
		"theseus_order,IN,letter,,,2026-05-02,2026-05-04,,",
	}
	if len(gotOrders) != len(wantOrders) || gotOrders[0] != wantOrders[0] || gotOrders[1] != wantOrders[1] {
		t.Errorf("theseus-orders.sql got %q, want %q", gotOrders, wantOrders)
	}
}
