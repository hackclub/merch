package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/hackclub/merch/internal/loops"
	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
)

const (
	expireEvery = 15 * time.Minute
	expireBatch = 50 // per sweep; a backlog clears over the next sweeps
)

// expiredNote is what the requester reads on My requests (admin_note).
var expiredNote = fmt.Sprintf("Cancelled because the postage wasn't paid within %d days. You're welcome to request again.", int(swag.PaymentWindow.Hours()/24))

// paymentWorker cancels requests whose postage went unpaid past
// swag.PaymentWindow: at start, then every expireEvery.
func (s *server) paymentWorker(ctx context.Context) {
	tick := time.NewTicker(expireEvery)
	defer tick.Stop()
	for {
		s.expireUnpaid(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// expireUnpaid cancels requests still waiting on their postage a
// swag.PaymentWindow after they were made. Each one's card payment is checked
// first: one that went through is recorded (the request moves on to review),
// one the bank is still deciding waits, and an open one is cancelled on Stripe
// so it can't be paid afterwards. When Stripe can't be reached the request is
// left for the next sweep. Running it twice does nothing more.
func (s *server) expireUnpaid(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	rs, err := s.Store.UnpaidBefore(ctx, s.Now().Add(-swag.PaymentWindow), expireBatch)
	if err != nil {
		s.Log.Warn("expire unpaid requests", "err", err)
		return
	}
	r := (&http.Request{URL: &url.URL{Path: "/internal/expire-unpaid"}, Header: http.Header{}}).WithContext(ctx)
	for _, req := range rs {
		s.expireRequest(r, req)
	}
}

func (s *server) expireRequest(r *http.Request, req *store.Request) {
	if pi := req.StripePaymentIntent; pi != "" {
		p, err := s.Payments.GetPayment(r.Context(), pi)
		if err != nil {
			s.Log.Warn("expire: stripe: get payment", "request", req.ID, "err", err)
			return
		}
		switch {
		case p.Paid():
			s.syncPayment(r, req)
			return
		case p.Status == "processing":
			return
		case p.Status != "canceled":
			if err := s.Payments.CancelPayment(r.Context(), pi); err != nil {
				s.Log.Warn("expire: stripe: cancel payment", "request", req.ID, "err", err)
				return
			}
		}
	}
	done, err := s.Store.CloseRequest(r.Context(), req.ID, swag.StatusCancelled, expiredNote, false)
	if err != nil {
		s.Log.Warn("expire request", "request", req.ID, "err", err)
		return
	}
	s.trackRequest(r, viewer{}, "request_expired", done, map[string]any{"had_payment": req.StripePaymentIntent != ""})
	s.sendRequestEmail(r, done, "expired", "expired", expiredEmail(done, s.Config.BaseURL))
}

func expiredEmail(req *store.Request, baseURL string) loops.Email {
	days := int(swag.PaymentWindow.Hours() / 24)
	return loops.Email{
		To:      req.UserEmail,
		Subject: "Your Hack Club swag request was cancelled",
		Preview: fmt.Sprintf("Request #%d's postage wasn't paid.", req.ID),
		Body: fmt.Sprintf("%s\n\nWe cancelled request #%d because its %s postage wasn't paid within %d days:\n\n%s\n\n"+
			"Nothing was charged. If you still want it, you're welcome to request again at %s.\n\nHack Club",
			greeting(req), req.ID, dollars(req.ShippingFeeCents), days, lineList(req.Lines), baseURL),
	}
}
