package theseus

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListSKUs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/warehouse/skus" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer k" {
			t.Errorf("auth header = %q", got)
		}
		if r.URL.Query().Get("all") != "" {
			t.Errorf("unexpected all param")
		}
		w.Write([]byte(`{"skus":[{"sku":"Sti/A","name":"A","category":"sticker","enabled":true,"in_stock":10,"inbound":null,"unit_cost":"0.25"}]}`))
	}))
	defer srv.Close()

	skus, err := New(srv.URL, "k", nil).ListSKUs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(skus) != 1 || skus[0].SKU != "Sti/A" || skus[0].InStock != 10 || skus[0].UnitCost != "0.25" {
		t.Fatalf("skus = %+v", skus)
	}
}

func TestCreateOrder(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/warehouse_orders" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		// Theseus wraps one order in "warehouse_order" (show.json.jb), on create and on get.
		w.Write([]byte(`{"warehouse_order":{"id":"pkg!abc","status":"dispatched","tags":["merch"]}}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "k", nil)
	c.BillingProfileID = "bp!test"
	o, err := c.CreateOrder(context.Background(), OrderInput{
		RecipientEmail: "orpheus@hackclub.com",
		Title:          "Hack Club swag",
		IdempotencyKey: "zmr-request-7",
		Tags:           []string{"merch"},
		Address:        Address{FirstName: "O", LastName: "D", Line1: "1 St", City: "C", State: "VT", PostalCode: "05401", Country: "US"},
		Contents:       []Content{{SKU: "Sti/A", Quantity: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if o.ID != "pkg!abc" || o.Status != "dispatched" {
		t.Fatalf("order = %+v", o)
	}
	wo := body["warehouse_order"].(map[string]any)
	if wo["recipient_email"] != "orpheus@hackclub.com" || wo["idempotency_key"] != "zmr-request-7" || wo["user_facing_title"] != "Hack Club swag" {
		t.Errorf("warehouse_order = %v", wo)
	}
	// Top level, not inside warehouse_order: Theseus reads params[:billing_profile_id].
	if body["billing_profile_id"] != "bp!test" {
		t.Errorf("billing_profile_id = %v", body["billing_profile_id"])
	}
	if body["address"].(map[string]any)["line_1"] != "1 St" {
		t.Errorf("address = %v", body["address"])
	}
	line := body["contents"].([]any)[0].(map[string]any)
	if line["sku"] != "Sti/A" || line["quantity"].(float64) != 2 {
		t.Errorf("contents = %v", body["contents"])
	}
}

func TestErrorsIncludeAPIMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"error":"SKU not found: Nope"}`))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "k", nil).CreateOrder(context.Background(), OrderInput{})
	if err == nil || !strings.Contains(err.Error(), "SKU not found") || !strings.Contains(err.Error(), "422") {
		t.Fatalf("err = %v", err)
	}
}

func TestGetOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/warehouse_orders/pkg!abc" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(`{"warehouse_order":{"id":"pkg!abc","status":"mailed","tracking_number":"9400","carrier":"USPS",
			"mailed_at":"2026-10-17T20:01:02.000Z","contents_cost":"12.15","labor_cost":5.6000000000000005,"postage_cost":"4.71"}}`))
	}))
	defer srv.Close()
	o, err := New(srv.URL, "k", nil).GetOrder(context.Background(), "pkg!abc")
	if err != nil {
		t.Fatal(err)
	}
	if o.TrackingNumber != "9400" || o.Carrier != "USPS" || o.Status != "mailed" || o.MailedAt == nil || o.MailedAt.Day() != 17 {
		t.Fatalf("order = %+v", o)
	}
	// Rails sends decimals as strings or floats; costs are in cents.
	c := o.Costs()
	if c.ContentsCents == nil || *c.ContentsCents != 1215 || c.LaborCents == nil || *c.LaborCents != 560 || c.PostageCents == nil || *c.PostageCents != 471 {
		t.Fatalf("costs = %+v", c)
	}
	// Before it's mailed, there's no postage yet.
	if c := (&Order{LaborCost: 3.0}).Costs(); c.PostageCents != nil || c.ContentsCents != nil || *c.LaborCents != 300 {
		t.Fatalf("unmailed costs = %+v", c)
	}
}

func TestStockFor(t *testing.T) {
	inbound := 15000
	skus := []SKU{
		{SKU: "Sti/A", InStock: 100, UnitCost: "0.25"},
		{SKU: "Sti/AB", InStock: 7, UnitCost: "9"},
		{SKU: "Swa/Shirt/HC/S", InStock: 92, UnitCost: "13.967"},
		{SKU: "Swa/Shirt/HC/M", InStock: 95, UnitCost: "13.8166"},
		{SKU: "Swa/Shirt/HC/XL", InStock: 122, UnitCost: "14.2682"},
		{SKU: "Swa/Cap/L", InStock: 3, UnitCost: "5"},
		{SKU: "Swa/Cap/S", InStock: 4, UnitCost: "5.00"},
		{SKU: "Pri/Hav/4x6/1st", InStock: -503, Inbound: &inbound},
	}
	for _, tc := range []struct {
		skus []string
		want Stock
	}{
		{[]string{"Sti/A"}, Stock{InStock: 100, MinCost: "0.25", MaxCost: "0.25"}},
		// explicit variant SKUs
		{[]string{"Swa/Shirt/HC/S", "Swa/Shirt/HC/XL", "Swa/Shirt/HC/XXL"}, Stock{InStock: 214, MinCost: "13.967", MaxCost: "14.2682"}},
		// a parent SKU with no variants listed: its "<sku>/…" children
		{[]string{"Swa/Shirt/HC"}, Stock{InStock: 309, MinCost: "13.8166", MaxCost: "14.2682"}},
		{[]string{"Swa/Cap"}, Stock{InStock: 7, MinCost: "5", MaxCost: "5"}},
		{[]string{"Sti/Gone"}, Stock{}},
		// backordered: below zero, with more on the way
		{[]string{"Pri/Hav/4x6/1st"}, Stock{InStock: -503, Inbound: 15000}},
		{[]string{"Swa/Shirt/H"}, Stock{}}, // only the SKU itself and "<sku>/…" children count
		{nil, Stock{}},
	} {
		if got := StockFor(skus, tc.skus...); got != tc.want {
			t.Errorf("StockFor(%q) = %+v, want %+v", tc.skus, got, tc.want)
		}
	}
}

func TestExactStockFor(t *testing.T) {
	inbound := 50
	skus := []SKU{
		{SKU: "Swa/Shirt/HHw/S", InStock: 4, UnitCost: "10.00"},
		{SKU: "Swa/Shirt/HHw/M", InStock: 6, UnitCost: "10.50"},
		{SKU: "Swa/Shirt/HHw/Prm/S", InStock: 100, Inbound: &inbound, UnitCost: "18.00"},
		{SKU: "Swa/Shirt/HHw/Prm/M", InStock: 200, UnitCost: "18.50"},
	}
	// ExactStockFor on Heidi's variant SKUs never counts Swa/Shirt/HHw/Prm/*.
	if got, want := ExactStockFor(skus, "Swa/Shirt/HHw/S", "Swa/Shirt/HHw/M"), (Stock{InStock: 10, MinCost: "10.00", MaxCost: "10.50"}); got != want {
		t.Fatalf("ExactStockFor(HHw variants) = %+v, want %+v", got, want)
	}
	// ExactStockFor on parent prefix "Swa/Shirt/HHw" does not match children.
	if got := ExactStockFor(skus, "Swa/Shirt/HHw"); got != (Stock{}) {
		t.Fatalf("ExactStockFor(parent prefix) = %+v, want zero Stock", got)
	}
	// ExactStockFor on a single premium variant matches only that exact SKU.
	if got, want := ExactStockFor(skus, "Swa/Shirt/HHw/Prm/S"), (Stock{InStock: 100, Inbound: 50, MinCost: "18.00", MaxCost: "18.00"}); got != want {
		t.Fatalf("ExactStockFor(HHw/Prm/S) = %+v, want %+v", got, want)
	}
}
