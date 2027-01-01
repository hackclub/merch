package httpapi

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hackclub/merch/internal/auth"
	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
	"github.com/hackclub/merch/internal/theseus"
)

type dashboardResponse struct {
	Summary swag.SpendSummary      `json:"summary"`
	Costs   map[string]shippedCost `json:"costs"`
	Queue   struct {
		Requests   int `json:"requests"`
		TotalCents int `json:"total_cents"`
	} `json:"queue"`
}

func TestAdminDashboard(t *testing.T) {
	h := newHarness(t)
	it := h.mkItem("Sti/A", true)
	user, admin := h.client(userEmail), h.client(adminEmail)
	lines := []swag.Line{{ItemID: it.ID, Quantity: 2}}

	var us, de, waiting store.Request
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": lines}, &us)
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "customs_ok": true, "address": deAddr, "lines": lines}, &de)
	h.payByCard(userEmail, de.ID)
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": lines}, &waiting)
	for _, id := range []int64{us.ID, de.ID} {
		if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/dispatch", id), map[string]any{}, nil); code != 200 {
			t.Fatalf("dispatch %d = %d", id, code)
		}
	}

	if code := h.do(user, "GET", "/api/admin/dashboard", nil, nil); code != 403 {
		t.Fatalf("user = %d", code)
	}
	var d dashboardResponse
	if code := h.do(admin, "GET", "/api/admin/dashboard?days=7", nil, &d); code != 200 {
		t.Fatalf("dashboard = %d", code)
	}
	if len(d.Summary.Days) != 7 || d.Summary.Days[6].Requests != 2 || d.Summary.Totals.Requests != 2 || d.Summary.Month.Requests != 2 {
		t.Fatalf("summary = %+v", d.Summary)
	}
	// The warehouse said what labor cost when it took the order; items are at unit cost, postage still an estimate.
	c := d.Costs[fmt.Sprint(us.ID)]
	if c.ItemsCents != 50 || c.LaborCents != 220 || fmt.Sprint(c.Actual) != "[labor]" {
		t.Fatalf("US costs = %+v", c)
	}
	if d.Queue.Requests != 1 || d.Queue.TotalCents == 0 {
		t.Fatalf("queue = %+v", d.Queue)
	}
	in := d.Summary.International
	if in.Requests != 1 || in.CollectedCents != 1500 || in.PostageActual != 0 || len(d.Summary.ByCountry) != 1 || d.Summary.ByCountry[0].Country != "DE" {
		t.Fatalf("international = %+v %+v", in, d.Summary.ByCountry)
	}

	// Pulling from the warehouse brings in each label's postage and tracking.
	var pulled struct{ Checked, Updated, Failed int }
	if code := h.do(admin, "POST", "/api/admin/requests/refresh", map[string]any{}, &pulled); code != 200 || pulled.Checked != 2 || pulled.Updated != 2 {
		t.Fatalf("refresh = %d %+v", code, pulled)
	}
	evs := h.events("requests_refreshed")
	if len(evs) != 1 || props(t, evs[0])["updated"] != float64(2) {
		t.Fatalf("events = %+v", evs)
	}
	h.do(admin, "GET", "/api/admin/dashboard?days=7", nil, &d)
	if c := d.Costs[fmt.Sprint(de.ID)]; c.PostageCents != 471 || c.ItemsCents != 50 || fmt.Sprint(c.Actual) != "[labor postage]" {
		t.Fatalf("DE costs = %+v", c)
	}
	if in := d.Summary.International; in.PostageCents != 471 || in.PostageActual != 1 || in.NetCents != 1500-471 {
		t.Fatalf("international = %+v", in)
	}
	got, _ := h.store.GetRequest(t.Context(), us.ID)
	if got.TrackingNumber != "9400" || got.MailedAt == nil {
		t.Fatalf("us = %+v", got)
	}
	// Requests that have their postage aren't asked about again.
	before := h.wh.gets
	h.do(admin, "POST", "/api/admin/requests/refresh", map[string]any{}, &pulled)
	if pulled.Checked != 0 || h.wh.gets != before {
		t.Fatalf("second refresh = %+v, %d gets", pulled, h.wh.gets-before)
	}
}

// Imports shipped abroad over the 3 lb limit (50 magazines) are still priced.
func TestDashboardPricesOverweightImports(t *testing.T) {
	h := newHarness(t)
	heavy := 20.0
	it, err := h.store.CreateItem(t.Context(), swag.Item{SKU: "Sti/A", Name: "Heavy", Visible: true, MaxPerRequest: 10, WeightOz: &heavy})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := h.store.UpsertUser(t.Context(), auth.Identity{ID: "ident!u", Email: userEmail})
	r, err := h.store.CreateRequest(t.Context(), store.NewRequest{UserID: u.ID, Address: deAddr, Status: swag.StatusPending,
		Lines: []swag.Line{{ItemID: it.ID, Quantity: 5}}}, func(map[int64]int) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	h.store.MarkDispatched(t.Context(), r.ID, "pkg!old", store.ShipChanges{})
	var d dashboardResponse
	h.do(h.client(adminEmail), "GET", "/api/admin/dashboard?days=7", nil, &d)
	if c := d.Costs[fmt.Sprint(r.ID)]; c.PackingCents == 0 || c.ItemsCents != 125 {
		t.Fatalf("costs = %+v", c)
	}
}

// A letter can be mailed with no tracking number: the refresh saves the date
// alone, the requester sees it with an empty number, and a number that turns up
// later is saved too. None of it sends an email or logs the number.
func TestRefreshMailedWithoutTracking(t *testing.T) {
	h, m := newMailHarness(t)
	it := h.mkItem("Sti/A", true)
	user, admin := h.client(userEmail), h.client(adminEmail)
	var r store.Request
	if code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": []swag.Line{{ItemID: it.ID, Quantity: 1}}}, &r); code != 201 {
		t.Fatalf("create = %d", code)
	}
	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/dispatch", r.ID), map[string]any{}, nil); code != 200 {
		t.Fatalf("dispatch = %d", code)
	}
	emails := len(m.emails())

	// mine is the request as My requests gets it: the JSON fields themselves.
	mine := func() map[string]any {
		t.Helper()
		var got struct{ Requests []map[string]any }
		if code := h.do(user, "GET", "/api/requests", nil, &got); code != 200 || len(got.Requests) != 1 {
			t.Fatalf("my requests = %d %+v", code, got)
		}
		return got.Requests[0]
	}
	date := time.Date(2026, 10, 17, 20, 0, 0, 0, time.UTC)
	check := func(when string, mailed bool, tracking, carrier string) {
		t.Helper()
		got := mine()
		dated := got["mailed_at"] == nil
		if mailed {
			at, _ := got["mailed_at"].(string)
			on, err := time.Parse(time.RFC3339, at)
			dated = err == nil && on.Equal(date)
		}
		if got["status"] != "dispatched" || !dated || got["tracking_number"] != tracking || got["carrier"] != carrier || got["theseus_order_id"] == "" {
			t.Fatalf("%s: status %v, mailed_at %v, tracking %q, carrier %q, order %q", when, got["status"], got["mailed_at"], got["tracking_number"], got["carrier"], got["theseus_order_id"])
		}
	}
	check("dispatched", false, "", "")

	order := theseus.Order{Status: "mailed", MailedAt: &date, LaborCost: 2.2, PostageCost: "0.78"}
	h.wh.getOrder = func(string) (*theseus.Order, error) { o := order; return &o, nil }
	var pulled struct {
		Checked, Updated, Mailed int
		TrackingIDs              []int64 `json:"tracking_ids"`
		MailedIDs                []int64 `json:"mailed_ids"`
	}
	if code := h.do(admin, "POST", "/api/admin/requests/refresh", map[string]any{}, &pulled); code != 200 || pulled.Updated != 1 || len(pulled.TrackingIDs) != 0 || len(pulled.MailedIDs) != 1 {
		t.Fatalf("bulk refresh = %d %+v", code, pulled)
	}
	check("mailed without tracking", true, "", "")
	saved, err := h.store.GetRequest(context.Background(), r.ID)
	if err != nil || saved.MailedAt == nil || !saved.MailedAt.Equal(date) || saved.TrackingNumber != "" {
		t.Fatalf("saved = %+v, %v", saved, err)
	}

	refresh := fmt.Sprintf("/api/admin/requests/%d/refresh", r.ID)
	if code := h.do(admin, "POST", refresh, map[string]any{}, nil); code != 200 {
		t.Fatalf("refresh = %d", code)
	}
	check("refreshed again", true, "", "")

	// The number turns up later, and a reply without the date keeps the one saved.
	const number = "94001118992233"
	order.TrackingNumber, order.Carrier, order.MailedAt = number, "USPS", nil
	if code := h.do(admin, "POST", refresh, map[string]any{}, nil); code != 200 {
		t.Fatalf("late refresh = %d", code)
	}
	check("late tracking", true, number, "USPS")

	if n := len(m.emails()); n != emails {
		t.Errorf("refreshing sent %d emails", n-emails)
	}
	ev := h.events("tracking_updated")
	if len(ev) != 2 || props(t, ev[0])["has_tracking"] != false || props(t, ev[1])["has_tracking"] != true {
		t.Fatalf("tracking_updated = %+v", ev)
	}
	for _, name := range []string{"tracking_updated", "requests_refreshed", "email_sent", "api"} {
		evs := h.events(name)
		if len(evs) == 0 {
			t.Errorf("no %s events", name)
		}
		for _, e := range evs {
			if p := string(e.Props); strings.Contains(p, number) || strings.Contains(p, "Tracking:") || strings.Contains(p, "packages/") {
				t.Errorf("%s logs the tracking number or the email's text: %s", name, p)
			}
		}
	}
}
