package httpapi

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hackclub/merch/internal/importer"
	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
)

func TestAdminAndAgentEditAddress(t *testing.T) {
	h := newHarness(t)
	item := h.mkItem("Sti/A", true)
	admin := h.client(adminEmail)
	user := h.client(userEmail)
	k := h.mkKey("Review agent")
	agent := h.keyClient(k.Token)

	mkReq := func(addr swag.Address) store.Request {
		t.Helper()
		var r store.Request
		body := map[string]any{
			"purpose":    "personal",
			"address":    addr,
			"customs_ok": swag.IsInternational(addr.Country),
			"lines":      []swag.Line{{ItemID: item.ID, Quantity: 1}},
		}
		if code := h.do(user, "POST", "/api/requests", body, &r); code != 201 {
			t.Fatalf("create request = %d", code)
		}
		return r
	}

	intlAddr := swag.Address{
		FirstName: "Orpheus", LastName: "Dino", Line1: "10 Maple Ave",
		City: "Toronto", State: "ON", PostalCode: "M5V 2T6", Country: "CA", Phone: "+1 416 555 0100",
	}

	// 1. Pending US request: admin edits street + postal code, preserving existing internal_note.
	usReq := mkReq(usAddr)
	if _, err := h.store.SetInternalNote(context.Background(), usReq.ID, "Existing admin note."); err != nil {
		t.Fatal(err)
	}
	adminPath := fmt.Sprintf("/api/admin/requests/%d/address", usReq.ID)
	agentPath := fmt.Sprintf("/api/agent/requests/%d/address", usReq.ID)

	edited := usAddr
	edited.Line1 = "456 Oak St"
	edited.Line2 = "Apt 2B"
	edited.PostalCode = "05482"

	var got store.Request
	if code := h.do(admin, "PUT", adminPath, edited, &got); code != 200 {
		t.Fatalf("admin edit pending = %d", code)
	}
	if got.Address != edited {
		t.Fatalf("address = %+v, want %+v", got.Address, edited)
	}
	if !strings.HasPrefix(got.InternalNote, "Existing admin note.\n\n") {
		t.Fatalf("existing internal_note not preserved: %q", got.InternalNote)
	}
	if !strings.Contains(got.InternalNote, adminEmail) || !strings.Contains(got.InternalNote, "line_1") || !strings.Contains(got.InternalNote, "line_2") || !strings.Contains(got.InternalNote, "postal_code") {
		t.Fatalf("internal_note missing audit details: %q", got.InternalNote)
	}

	// Analytics event recorded with field names only (no PII values).
	evs := h.events("request_address_updated")
	if len(evs) != 1 {
		t.Fatalf("request_address_updated events = %d, want 1", len(evs))
	}
	if evs[0].UserID == nil || *evs[0].UserID != usReq.UserID {
		t.Fatalf("event user_id = %v, want requester %d", evs[0].UserID, usReq.UserID)
	}
	rawProps := string(evs[0].Props)
	for _, pii := range []string{"456 Oak St", "Apt 2B", "05482", "Orpheus", "Dino"} {
		if strings.Contains(rawProps, pii) {
			t.Fatalf("request_address_updated leaked PII %q in props: %s", pii, rawProps)
		}
	}
	p := props(t, evs[0])
	if p["admin_id"] == nil || p["request_id"] != float64(usReq.ID) {
		t.Fatalf("unexpected event props: %v", p)
	}

	// No-op edit returns 200 and does NOT append a stray audit line.
	noteBeforeNoop := got.InternalNote
	var noopGot store.Request
	if code := h.do(admin, "PUT", adminPath, edited, &noopGot); code != 200 {
		t.Fatalf("no-op edit = %d, want 200", code)
	}
	if noopGot.InternalNote != noteBeforeNoop {
		t.Fatalf("no-op edit modified internal_note: %q -> %q", noteBeforeNoop, noopGot.InternalNote)
	}

	// Agent edits the same pending US request -> attributed to key name, tracks api_key_id.
	agentEdited := edited
	agentEdited.City = "Shelburne"
	if code := h.do(agent, "PUT", agentPath, agentEdited, &got); code != 200 {
		t.Fatalf("agent edit pending = %d", code)
	}
	if got.Address.City != "Shelburne" {
		t.Fatalf("agent city = %q, want Shelburne", got.Address.City)
	}
	if !strings.Contains(got.InternalNote, "Review agent") || !strings.Contains(got.InternalNote, "city") {
		t.Fatalf("agent internal_note = %q", got.InternalNote)
	}
	evs = h.events("request_address_updated")
	if len(evs) != 2 {
		t.Fatalf("request_address_updated events = %d, want 2", len(evs))
	}
	if p := props(t, evs[1]); p["api_key_id"] != float64(k.Key.ID) {
		t.Fatalf("agent event props = %v, want api_key_id=%d", p, k.Key.ID)
	}

	// Dispatching uses the edited address.
	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/dispatch", usReq.ID), map[string]any{}, nil); code != 200 {
		t.Fatalf("dispatch = %d", code)
	}
	if len(h.wh.orders) != 1 || h.wh.orders[0].Address.Line1 != "456 Oak St" || h.wh.orders[0].Address.City != "Shelburne" {
		t.Fatalf("warehouse order address = %+v", h.wh.orders)
	}

	// 2. Dispatched request -> 409 Conflict (both admin and agent).
	if code := h.do(admin, "PUT", adminPath, usAddr, nil); code != 409 {
		t.Fatalf("edit dispatched (admin) = %d, want 409", code)
	}
	if code := h.do(agent, "PUT", agentPath, usAddr, nil); code != 409 {
		t.Fatalf("edit dispatched (agent) = %d, want 409", code)
	}

	// 3. Awaiting payment (international) request: same-country edit works for both admin & agent.
	intlReq := mkReq(intlAddr)
	if intlReq.Status != swag.StatusAwaitingPayment {
		t.Fatalf("intl status = %s, want awaiting_payment", intlReq.Status)
	}
	intlEdited := intlAddr
	intlEdited.Line1 = "20 Maple Ave"
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), intlEdited, &got); code != 200 {
		t.Fatalf("admin edit awaiting_payment = %d", code)
	}
	if got.Address.Line1 != "20 Maple Ave" || got.Status != swag.StatusAwaitingPayment {
		t.Fatalf("awaiting_payment after edit = %+v", got)
	}
	intlEdited2 := intlEdited
	intlEdited2.PostalCode = "M5V 3A8"
	if code := h.do(agent, "PUT", fmt.Sprintf("/api/agent/requests/%d/address", intlReq.ID), intlEdited2, &got); code != 200 {
		t.Fatalf("agent edit awaiting_payment = %d", code)
	}
	if got.Address.PostalCode != "M5V 3A8" {
		t.Fatalf("awaiting_payment agent edit = %+v", got.Address)
	}

	// 4. Country / postage safety checks -> 409 Conflict.
	// 4a. awaiting_payment CA -> US
	toUS := intlEdited2
	toUS.Country = "US"
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), toUS, nil); code != 409 {
		t.Fatalf("awaiting_payment CA->US = %d, want 409", code)
	}
	// 4b. awaiting_payment CA -> GB
	toGB := intlEdited2
	toGB.Country = "GB"
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), toGB, nil); code != 409 {
		t.Fatalf("awaiting_payment CA->GB = %d, want 409", code)
	}
	// 4c. Paid international (pending) -> country change refused, same-country typo fix allowed.
	if _, err := h.store.MarkPaidByStripe(context.Background(), intlReq.ID, "pi_test_1"); err != nil {
		t.Fatal(err)
	}
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), toUS, nil); code != 409 {
		t.Fatalf("paid intl CA->US = %d, want 409", code)
	}
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), toGB, nil); code != 409 {
		t.Fatalf("paid intl CA->GB = %d, want 409", code)
	}
	intlSameCountry := intlEdited2
	intlSameCountry.Line2 = "Unit 4"
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), intlSameCountry, &got); code != 200 {
		t.Fatalf("paid intl same-country edit = %d, want 200", code)
	}
	if got.Address.Line2 != "Unit 4" {
		t.Fatalf("paid intl same-country line2 = %q", got.Address.Line2)
	}

	// 4d. Pending US -> CA refused with 409.
	usReq2 := mkReq(usAddr)
	usToCA := usAddr
	usToCA.Country = "CA"
	usToCA.Phone = "+1 416 555 0100"
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", usReq2.ID), usToCA, nil); code != 409 {
		t.Fatalf("pending US->CA = %d, want 409", code)
	}

	// 5. Validation errors -> 422, like request creation.
	badCases := map[string]swag.Address{
		"missing first_name": {LastName: "Dino", Line1: "15 Falls Rd", City: "Shelburne", State: "VT", PostalCode: "05482", Country: "US"},
		"missing line_1":     {FirstName: "Orpheus", LastName: "Dino", City: "Shelburne", State: "VT", PostalCode: "05482", Country: "US"},
		"bad country":        {FirstName: "Orpheus", LastName: "Dino", Line1: "15 Falls Rd", City: "Shelburne", State: "VT", PostalCode: "05482", Country: "USA"},
		"too long":           {FirstName: strings.Repeat("a", 201), LastName: "Dino", Line1: "15 Falls Rd", City: "Shelburne", State: "VT", PostalCode: "05482", Country: "US"},
	}
	for name, bad := range badCases {
		if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", usReq2.ID), bad, nil); code != 422 {
			t.Errorf("validation %s = %d, want 422", name, code)
		}
	}
	// International missing phone -> 422.
	noPhone := intlSameCountry
	noPhone.Phone = ""
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", intlReq.ID), noPhone, nil); code != 422 {
		t.Errorf("intl missing phone = %d, want 422", code)
	}

	// 6. Rejected and cancelled requests -> 409 Conflict.
	rejReq := mkReq(usAddr)
	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/reject", rejReq.ID), map[string]any{"note": "no"}, nil); code != 200 {
		t.Fatalf("reject = %d", code)
	}
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", rejReq.ID), edited, nil); code != 409 {
		t.Fatalf("edit rejected = %d, want 409", code)
	}
	canReq := mkReq(usAddr)
	if code := h.do(user, "POST", fmt.Sprintf("/api/requests/%d/cancel", canReq.ID), map[string]any{}, nil); code != 200 {
		t.Fatalf("cancel = %d", code)
	}
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", canReq.ID), edited, nil); code != 409 {
		t.Fatalf("edit cancelled = %d, want 409", code)
	}

	// 7. Imported Fillout request -> 409 Conflict.
	if _, err := h.store.ImportRequest(context.Background(), importer.Request{
		Source: "fillout", ExternalID: "sub-addr-1", Email: userEmail, Address: usAddr,
		Lines: []importer.SKULine{{SKU: "Sti/A", Quantity: 1}}, Status: swag.StatusPending,
		AirtableRecordID: "recAddr1", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	allReqs, err := h.store.ListRequests(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var impID int64
	for _, r := range allReqs {
		if r.Source == "fillout" {
			impID = r.ID
			break
		}
	}
	if impID == 0 {
		t.Fatal("imported request not found")
	}
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/requests/%d/address", impID), edited, nil); code != 409 {
		t.Fatalf("edit fillout request = %d, want 409", code)
	}

	// 8. Auth & role checks + 404.
	usReq3 := mkReq(usAddr)
	p3Admin := fmt.Sprintf("/api/admin/requests/%d/address", usReq3.ID)
	p3Agent := fmt.Sprintf("/api/agent/requests/%d/address", usReq3.ID)
	if code := h.do(h.srv.Client(), "PUT", p3Admin, edited, nil); code != 401 {
		t.Errorf("anon on admin = %d, want 401", code)
	}
	if code := h.do(user, "PUT", p3Admin, edited, nil); code != 403 {
		t.Errorf("non-admin on admin = %d, want 403", code)
	}
	if code := h.do(agent, "PUT", p3Admin, edited, nil); code != 401 {
		t.Errorf("agent key on admin = %d, want 401", code)
	}
	if code := h.do(admin, "PUT", p3Agent, edited, nil); code != 401 {
		t.Errorf("admin cookie on agent = %d, want 401", code)
	}
	if code := h.do(h.keyClient("merch_invalid"), "PUT", p3Agent, edited, nil); code != 401 {
		t.Errorf("invalid key on agent = %d, want 401", code)
	}
	if code := h.do(admin, "PUT", "/api/admin/requests/999999/address", edited, nil); code != 404 {
		t.Errorf("missing request = %d, want 404", code)
	}
}
