package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/hackclub/merch/internal/swag"
)

// adminUpdateAddress updates the shipping address on an unshipped app request
// (pending or awaiting_payment). Country changes are refused (409) because
// destination country governs international postage, Stripe payment state,
// customs confirmation, and the 3 lb international weight cap.
func (s *server) adminUpdateAddress(w http.ResponseWriter, r *http.Request, v viewer) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var addr swag.Address
	if !readJSON(w, r, &addr) {
		return
	}
	addr = normalizeAddress(addr)
	if err := addr.Validate(); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	req, err := s.Store.GetRequest(r.Context(), id)
	if err != nil {
		s.respondRequest(w, nil, err)
		return
	}
	if req.Status == swag.StatusAwaitingPayment {
		req = s.syncPayment(r, req)
	}
	switch {
	case req.Source != "app":
		writeErr(w, http.StatusConflict, "imported requests ship through the Airtable warehouse base, not from here")
		return
	case req.Status != swag.StatusPending && req.Status != swag.StatusAwaitingPayment:
		writeErr(w, http.StatusConflict, "request is "+string(req.Status)+"; only pending or awaiting_payment requests can have their address edited")
		return
	case addr.Country != req.Address.Country:
		writeErr(w, http.StatusConflict, "destination country cannot be changed on an existing request because it affects postage, customs, and payment; cancel and submit a new request instead")
		return
	}
	fields, diffs := addressDiff(req.Address, addr)
	if len(fields) == 0 {
		s.respondRequest(w, req, nil)
		return
	}
	by := v.user.Email
	if v.key != nil {
		by = v.key.Name
	}
	auditLine := fmt.Sprintf("Address edited by %s (%s UTC): %s.", by, s.Now().UTC().Format("2006-01-02 15:04"), strings.Join(diffs, ", "))
	updated, err := s.Store.UpdateRequestAddress(r.Context(), id, addr, auditLine)
	if err != nil {
		s.respondRequest(w, nil, err)
		return
	}
	s.trackRequest(r, v, "request_address_updated", updated, map[string]any{"fields": fields})
	s.respondRequest(w, updated, nil)
}

func normalizeAddress(a swag.Address) swag.Address {
	return swag.Address{
		FirstName:  strings.TrimSpace(a.FirstName),
		LastName:   strings.TrimSpace(a.LastName),
		Line1:      strings.TrimSpace(a.Line1),
		Line2:      strings.TrimSpace(a.Line2),
		City:       strings.TrimSpace(a.City),
		State:      strings.TrimSpace(a.State),
		PostalCode: strings.TrimSpace(a.PostalCode),
		Country:    strings.ToUpper(strings.TrimSpace(a.Country)),
		Phone:      strings.TrimSpace(a.Phone),
	}
}

func addressDiff(before, after swag.Address) (fields, diffs []string) {
	pairs := []struct {
		name      string
		old, next string
	}{
		{"first_name", before.FirstName, after.FirstName},
		{"last_name", before.LastName, after.LastName},
		{"line_1", before.Line1, after.Line1},
		{"line_2", before.Line2, after.Line2},
		{"city", before.City, after.City},
		{"state", before.State, after.State},
		{"postal_code", before.PostalCode, after.PostalCode},
		{"country", before.Country, after.Country},
		{"phone_number", before.Phone, after.Phone},
	}
	for _, p := range pairs {
		if p.old != p.next {
			fields = append(fields, p.name)
			diffs = append(diffs, fmt.Sprintf("%s (%q → %q)", p.name, p.old, p.next))
		}
	}
	return fields, diffs
}
