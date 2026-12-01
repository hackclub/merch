package httpapi

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
)

// Staff can ask for more of an item than anyone else when it has a staff limit
// (the Mini-Magazine: 200 a request, 400 for staff), and shipping can go up to it.
func TestStaffMaxPerRequest(t *testing.T) {
	h := newHarness(t)
	admin, user := h.client(adminEmail), h.client(userEmail)
	one, four := 1, 4
	mag := swag.Item{SKU: "Pri/A", Name: "Mini-Magazine", MaxPerRequest: 2, StaffMaxPerRequest: &one, Visible: true}
	var errBody map[string]string
	if code := h.do(admin, "POST", "/api/admin/items", mag, &errBody); code != 422 || !strings.Contains(errBody["error"], "staff_max_per_request") {
		t.Fatalf("staff limit under the limit = %d %v", code, errBody)
	}
	mag.StaffMaxPerRequest, mag.QuickPicks = &four, []int{1, 2, 4}
	if code := h.do(admin, "POST", "/api/admin/items", mag, &mag); code != 201 || mag.StaffMaxPerRequest == nil || *mag.StaffMaxPerRequest != 4 {
		t.Fatalf("create = %d %+v", code, mag)
	}
	six := 6
	mag.StaffMaxPerRequest = &six
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", mag.ID), mag, &mag); code != 200 {
		t.Fatalf("raise the staff limit = %d", code)
	}
	evs := h.events("item_updated")
	changed, _ := props(t, evs[len(evs)-1])["changed"].(map[string]any)
	if ch, _ := changed["staff_max_per_request"].(map[string]any); ch["from"] != float64(4) || ch["to"] != float64(6) {
		t.Errorf("item_updated changed = %v", changed)
	}
	mag.StaffMaxPerRequest = &four
	h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", mag.ID), mag, &mag)
	var cat struct{ Items []swag.Item }
	h.do(user, "GET", "/api/catalog", nil, &cat)
	if len(cat.Items) != 1 || cat.Items[0].StaffMaxPerRequest == nil || *cat.Items[0].StaffMaxPerRequest != 4 {
		t.Fatalf("catalog = %+v", cat.Items)
	}

	lines := []swag.Line{{ItemID: mag.ID, Quantity: 4}}
	if code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "event", "note": "Hackathon.", "address": usAddr, "lines": lines}, &errBody); code != 422 || !strings.Contains(errBody["error"], "at most 2") {
		t.Fatalf("event 4 = %d %v", code, errBody)
	}
	if code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "staff", "note": "Booth at a fair.", "address": usAddr, "lines": lines}, nil); code != 201 {
		t.Fatalf("staff 4 = %d", code)
	}

	// Shipping: an admin can add up to the staff limit to a staff request, and
	// only up to the usual limit to anyone else's.
	other := h.mkItem("Sti/B", true)
	add := map[string]any{"lines": []map[string]any{{"sku": "Pri/A", "quantity": 4}}}
	var event, staff store.Request
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "event", "note": "Hackathon.", "address": usAddr, "lines": []swag.Line{{ItemID: other.ID, Quantity: 1}}}, &event)
	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/dispatch", event.ID), add, &errBody); code != 422 || !strings.Contains(errBody["error"], "at most 2") {
		t.Fatalf("add 4 to an event request = %d %v", code, errBody)
	}
	h.do(user, "POST", "/api/requests", map[string]any{"purpose": "staff", "note": "Booth.", "address": usAddr, "lines": []swag.Line{{ItemID: other.ID, Quantity: 1}}}, &staff)
	if code := h.do(admin, "POST", fmt.Sprintf("/api/admin/requests/%d/dispatch", staff.ID), add, nil); code != 200 {
		t.Fatalf("add 4 to a staff request = %d", code)
	}
}
