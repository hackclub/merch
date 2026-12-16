package httpapi

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
)

// A request that hasn't paid its postage a week on is cancelled: an unpaid
// card payment is closed so it can't be paid later, and the requester is told.
// A payment that went through in time is recorded instead, and one the bank is
// still deciding (or that Stripe can't tell us about) waits for the next sweep.
func TestExpireUnpaidRequests(t *testing.T) {
	h, m := newMailHarness(t)
	fs := h.stripe
	ctx := context.Background()

	noPay := h.intlRequest("a@x.com") // never opened the card form
	open := h.intlRequest("b@x.com")  // started a payment, didn't finish
	h.pay("b@x.com", open.ID)         // pi_1
	paid := h.intlRequest("c@x.com")  // paid just in time; nobody has looked since
	h.pay("c@x.com", paid.ID)         // pi_2
	fs.set("pi_2", "succeeded", paid.ShippingFeeCents)
	processing := h.intlRequest("d@x.com")
	h.pay("d@x.com", processing.ID) // pi_3
	fs.set("pi_3", "processing", 0)
	unknown := h.intlRequest("e@x.com")
	if err := h.store.SetStripePayment(ctx, unknown.ID, "pi_missing"); err != nil {
		t.Fatal(err)
	}
	closed := h.intlRequest("f@x.com") // its payment was already cancelled on Stripe
	h.pay("f@x.com", closed.ID)        // pi_4
	fs.set("pi_4", "canceled", 0)

	worker := func(after time.Duration) *server {
		return &server{Deps: Deps{Store: h.store, Config: h.cfg, Payments: fs, Mailer: m,
			Now: func() time.Time { return time.Now().Add(after) }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	}

	// Six days on, everyone still has time.
	worker(6 * 24 * time.Hour).expireUnpaid(ctx)
	if ev := h.events("request_expired"); len(ev) != 0 {
		t.Fatalf("expired too soon: %d", len(ev))
	}

	late := worker(8 * 24 * time.Hour)
	late.expireUnpaid(ctx)
	late.expireUnpaid(ctx) // a second sweep changes nothing

	status := func(id int64) swag.Status {
		t.Helper()
		r, err := h.store.GetRequest(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r.Status
	}
	for _, c := range []struct {
		name string
		id   int64
		want swag.Status
	}{
		{"no payment", noPay.ID, swag.StatusCancelled},
		{"open payment", open.ID, swag.StatusCancelled},
		{"paid in time", paid.ID, swag.StatusPending},
		{"processing", processing.ID, swag.StatusAwaitingPayment},
		{"stripe unreachable", unknown.ID, swag.StatusAwaitingPayment},
		{"payment already cancelled", closed.ID, swag.StatusCancelled},
	} {
		if got := status(c.id); got != c.want {
			t.Errorf("%s: status = %s, want %s", c.name, got, c.want)
		}
	}
	if len(fs.cancelled) != 1 || fs.cancelled[0] != "pi_1" {
		t.Errorf("cancelled payments = %v, want just pi_1", fs.cancelled)
	}
	if len(fs.refunds) != 0 {
		t.Errorf("refunds = %v, want none", fs.refunds)
	}

	r, _ := h.store.GetRequest(ctx, noPay.ID)
	mustContain(t, "requester's note", r.AdminNote, "postage", "7 days")

	ev := h.events("request_expired")
	if len(ev) != 3 {
		t.Fatalf("request_expired = %d events, want 3", len(ev))
	}
	byID := map[float64]map[string]any{}
	for _, e := range ev {
		p := props(t, e)
		byID[p["request_id"].(float64)] = p
		if _, ok := p["admin_id"]; ok {
			t.Errorf("request_expired has admin_id: %v", p)
		}
	}
	if p := byID[float64(noPay.ID)]; p == nil || p["had_payment"] != false || p["country"] != "DE" || p["wait_h"].(float64) < 190 {
		t.Errorf("no-payment event = %v", p)
	}
	if p := byID[float64(open.ID)]; p == nil || p["had_payment"] != true {
		t.Errorf("open-payment event = %v", p)
	}
	if ev := h.events("payment_completed"); len(ev) != 1 {
		t.Errorf("payment_completed = %d, want 1 (the one paid in time)", len(ev))
	}

	var expired []string
	for _, e := range m.emails() {
		if strings.Contains(e.Subject, "cancelled") {
			expired = append(expired, e.To)
			mustContain(t, "expired email", e.Body, "postage", "7 days", h.cfg.BaseURL)
		}
	}
	if len(expired) != 3 {
		t.Errorf("expired emails to %v, want 3", expired)
	}
	if ev := h.events("email_sent"); !hasKind(t, ev, "expired") {
		t.Errorf("no email_sent with kind expired")
	}
}

func hasKind(t *testing.T, ev []store.Event, kind string) bool {
	t.Helper()
	for _, e := range ev {
		if props(t, e)["kind"] == kind {
			return true
		}
	}
	return false
}

// Requesters and admins see when an unpaid request has to pay by.
func TestPayByInRequestViews(t *testing.T) {
	h := newHarness(t)
	r := h.intlRequest(userEmail)
	var mine struct {
		Requests []struct {
			ID     int64      `json:"id"`
			PayBy  *time.Time `json:"pay_by"`
			Status string     `json:"status"`
		} `json:"requests"`
	}
	h.do(h.client(userEmail), "GET", "/api/requests", nil, &mine)
	got := mine.Requests[0]
	stored, _ := h.store.GetRequest(context.Background(), r.ID)
	if got.PayBy == nil || !got.PayBy.Equal(swag.PayBy(stored.CreatedAt)) {
		t.Fatalf("pay_by = %v, want %v", got.PayBy, swag.PayBy(stored.CreatedAt))
	}
	h.payByCard(userEmail, r.ID)
	mine.Requests = nil
	h.do(h.client(adminEmail), "GET", "/api/admin/requests?status=open", nil, &mine)
	if len(mine.Requests) != 1 || mine.Requests[0].PayBy != nil {
		t.Fatalf("paid request still has pay_by: %+v", mine.Requests)
	}
}
