package httpapi

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
	"github.com/hackclub/merch/internal/theseus"
)

// A 3-tier shirt fallback chain (Old -> Heidi -> Heidi Premium) automatically
// waterfalls non-staff requests across tiers by per-size stock, while staff
// bypasses the chain and admin endpoints reject cycles, forks, and
// sized/sizeless mismatches.
func TestUseUpFirst(t *testing.T) {
	h := newHarness(t)
	admin := h.client(adminEmail)
	ctx := context.Background()

	inbound := 500
	h.wh.skus = []theseus.SKU{
		{SKU: "Swa/Shirt/HC/S", Name: "Shirt S", InStock: 2, Enabled: true, UnitCost: "13.967"},
		{SKU: "Swa/Shirt/HC/M", Name: "Shirt M", InStock: 0, Enabled: true, UnitCost: "13.8166"},
		{SKU: "Swa/Shirt/HC/L", Name: "Shirt L", InStock: 0, Enabled: true, UnitCost: "14.00"},
		{SKU: "Swa/Shirt/HHw/S", Name: "Heidi S", InStock: 3, Enabled: true, UnitCost: "10.00"},
		{SKU: "Swa/Shirt/HHw/M", Name: "Heidi M", InStock: 0, Inbound: &inbound, Enabled: true, UnitCost: "10.00"},
		{SKU: "Swa/Shirt/HHw/L", Name: "Heidi L", InStock: 0, Inbound: &inbound, Enabled: true, UnitCost: "10.00"},
		{SKU: "Swa/Shirt/HHw/Prm/S", Name: "Heidi Prm S", InStock: 20, Enabled: true, UnitCost: "18.00"},
		{SKU: "Swa/Shirt/HHw/Prm/M", Name: "Heidi Prm M", InStock: 10, Enabled: true, UnitCost: "18.00"},
		{SKU: "Swa/Shirt/HHw/Prm/L", Name: "Heidi Prm L", InStock: 0, Inbound: &inbound, Enabled: true, UnitCost: "18.00"},
	}

	old, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, MaxPerRequest: 15,
		Variants: []swag.Variant{
			{Label: "S", SKU: "Swa/Shirt/HC/S"},
			{Label: "M", SKU: "Swa/Shirt/HC/M"},
			{Label: "L", SKU: "Swa/Shirt/HC/L"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	heidi, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw", Name: "Heidi T-Shirt", Visible: true, MaxPerRequest: 15, AllowBackorder: true,
		Variants: []swag.Variant{
			{Label: "S", SKU: "Swa/Shirt/HHw/S"},
			{Label: "M", SKU: "Swa/Shirt/HHw/M"},
			{Label: "L", SKU: "Swa/Shirt/HHw/L"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	prm, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw/Prm", Name: "Heidi T-Shirt Premium", Visible: true, MaxPerRequest: 15, AllowBackorder: true,
		Variants: []swag.Variant{
			{Label: "S", SKU: "Swa/Shirt/HHw/Prm/S"},
			{Label: "M", SKU: "Swa/Shirt/HHw/Prm/M"},
			{Label: "L", SKU: "Swa/Shirt/HHw/Prm/L"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Admin links chain: old -> heidi -> prm.
	heidi.UseUpFirst = &old.ID
	var upd swag.Item
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", heidi.ID), heidi, &upd); code != 200 || upd.UseUpFirst == nil || *upd.UseUpFirst != old.ID {
		t.Fatalf("set use_up_first = %d %+v", code, upd.UseUpFirst)
	}
	if e := h.events("item_updated"); len(e) != 1 || props(t, e[0])["changed"].(map[string]any)["use_up_first"] == nil {
		t.Fatalf("item_updated = %+v", e)
	}
	prm.UseUpFirst = &heidi.ID
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", prm.ID), prm, &prm); code != 200 {
		t.Fatalf("link prm -> heidi = %d", code)
	}

	// Admin validation: self-link, cycle, fork, and sized/sizeless mismatch all return 409.
	self := upd
	self.UseUpFirst = &self.ID
	var bad map[string]any
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", heidi.ID), self, &bad); code != 409 || bad["error"] != "an item can't be used up before itself" {
		t.Fatalf("use up itself first = %d %v", code, bad)
	}
	cycle := old
	cycle.UseUpFirst = &prm.ID
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", old.ID), cycle, &bad); code != 409 || !strings.Contains(fmt.Sprint(bad["error"]), "cycle") {
		t.Fatalf("cycle = %d %v", code, bad)
	}
	forkItem, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/Fork", Name: "Fork Shirt", Visible: true, MaxPerRequest: 15,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/Fork/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	forkItem.UseUpFirst = &old.ID
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", forkItem.ID), forkItem, &bad); code != 409 {
		t.Fatalf("fork = %d %v", code, bad)
	}
	sticker := h.mkItem("Sti/Plain", true)
	sticker.UseUpFirst = &prm.ID
	if code := h.do(admin, "PUT", fmt.Sprintf("/api/admin/items/%d", sticker.ID), sticker, &bad); code != 409 {
		t.Fatalf("sizeless -> sized = %d %v", code, bad)
	}

	// Exact SKU matching: catalog and itemStock for Swa/Shirt/HHw must NOT count Swa/Shirt/HHw/Prm/*.
	var cat struct {
		Items []swag.Item
		Stock map[string]struct {
			InStock int `json:"in_stock"`
			Inbound int `json:"inbound"`
		}
	}
	h.do(h.client(""), "GET", "/api/catalog", nil, &cat)
	if cat.Stock["Swa/Shirt/HHw"].InStock != 3 || cat.Stock["Swa/Shirt/HHw/S"].InStock != 3 {
		t.Fatalf("catalog HHw stock = %+v (S=%+v), want 3 (must not include HHw/Prm/*)", cat.Stock["Swa/Shirt/HHw"], cat.Stock["Swa/Shirt/HHw/S"])
	}
	var itemSt struct {
		InStock int `json:"in_stock"`
	}
	if code := h.do(h.client(""), "GET", fmt.Sprintf("/api/items/%d/stock", heidi.ID), nil, &itemSt); code != 200 || itemSt.InStock != 3 {
		t.Fatalf("itemStock HHw = %d %+v, want in_stock=3", code, itemSt)
	}

	// 1. Direct bypass attempt by non-staff asking for 1 prm S resolves to tier 1 (old S).
	var r1 store.Request
	if code := h.do(h.client(userEmail), "POST", "/api/requests", map[string]any{
		"purpose": "club", "note": "Running a club", "address": usAddr,
		"lines": []swag.Line{{ItemID: prm.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/Prm/S"}},
	}, &r1); code != 201 {
		t.Fatalf("bypass request = %d", code)
	}
	if len(r1.Lines) != 1 || r1.Lines[0].SKU != "Swa/Shirt/HC/S" || r1.Lines[0].Quantity != 1 {
		t.Fatalf("bypass resolved lines = %+v, want HC/S x1", r1.Lines)
	}
	created := h.events("request_created")
	if len(created) != 1 || props(t, created[0])["fallback_resolved"] != true {
		t.Fatalf("request_created props = %+v, want fallback_resolved=true", props(t, created[0]))
	}

	// 2. Partial-stock 3-tier waterfall split: HC/S now has 1 free left (2 - 1 held),
	// HHw/S has 3 free, HHw/Prm/S has 20 free. Asking for 6 S splits 1 + 3 + 2.
	var r2 store.Request
	if code := h.do(h.client("club2@example.com"), "POST", "/api/requests", map[string]any{
		"purpose": "club", "note": "Club kickoff", "address": usAddr,
		"lines": []swag.Line{{ItemID: old.ID, Quantity: 6, SKU: "Swa/Shirt/HC/S"}},
	}, &r2); code != 201 {
		t.Fatalf("3-tier split request = %d", code)
	}
	if len(r2.Lines) != 3 ||
		r2.Lines[0].SKU != "Swa/Shirt/HC/S" || r2.Lines[0].Quantity != 1 ||
		r2.Lines[1].SKU != "Swa/Shirt/HHw/S" || r2.Lines[1].Quantity != 3 ||
		r2.Lines[2].SKU != "Swa/Shirt/HHw/Prm/S" || r2.Lines[2].Quantity != 2 {
		t.Fatalf("3-tier split lines = %+v", r2.Lines)
	}
	created = h.events("request_created")
	p2 := props(t, created[1])
	if p2["fallback_resolved"] != true || p2["fallback_splits"].(float64) != 1 {
		t.Fatalf("split event props = %+v", p2)
	}

	// 3. In-stock tier 3 beats backordered tier 2 for size M (HC/M=0, HHw/M=0 inbound=500, Prm/M=10).
	var r3 store.Request
	if code := h.do(h.client("teacher@example.com"), "POST", "/api/requests", map[string]any{
		"purpose": "teacher", "note": "CS class", "address": usAddr,
		"teacher": map[string]any{"school": "Example High", "grades": "9-12", "students": 25},
		"lines":   []swag.Line{{ItemID: old.ID, Quantity: 4, SKU: "Swa/Shirt/HC/M"}},
	}, &r3); code != 201 {
		t.Fatalf("in-stock tier 3 request = %d", code)
	}
	if len(r3.Lines) != 1 || r3.Lines[0].SKU != "Swa/Shirt/HHw/Prm/M" || r3.Lines[0].Quantity != 4 {
		t.Fatalf("in-stock tier 3 lines = %+v, want HHw/Prm/M x4", r3.Lines)
	}

	// 4. Staff bypasses the chain and gets exact tier requested even when earlier tiers have stock.
	var rStaff store.Request
	if code := h.do(h.client("staffer@hackclub.com"), "POST", "/api/requests", map[string]any{
		"purpose": "staff", "note": "Hack Club table at a fair.", "address": usAddr,
		"lines": []swag.Line{{ItemID: prm.ID, Quantity: 2, SKU: "Swa/Shirt/HHw/Prm/S"}},
	}, &rStaff); code != 201 {
		t.Fatalf("staff request = %d", code)
	}
	if len(rStaff.Lines) != 1 || rStaff.Lines[0].SKU != "Swa/Shirt/HHw/Prm/S" || rStaff.Lines[0].Quantity != 2 {
		t.Fatalf("staff lines = %+v, want HHw/Prm/S x2", rStaff.Lines)
	}
	created = h.events("request_created")
	if _, has := props(t, created[len(created)-1])["fallback_resolved"]; has {
		t.Fatalf("staff request should not set fallback_resolved: %+v", props(t, created[len(created)-1]))
	}

	// 5. Combined max_per_request (15) across tiers is refused (422) and logged.
	var refused map[string]any
	if code := h.do(h.client("club3@example.com"), "POST", "/api/requests", map[string]any{
		"purpose": "club", "note": "Too many shirts", "address": usAddr,
		"lines": []swag.Line{
			{ItemID: old.ID, Quantity: 10, SKU: "Swa/Shirt/HC/M"},
			{ItemID: prm.ID, Quantity: 6, SKU: "Swa/Shirt/HHw/Prm/S"},
		},
	}, &refused); code != 422 {
		t.Fatalf("over chain cap = %d %v", code, refused)
	}
	if e := h.events("request_refused"); len(e) != 1 {
		t.Fatalf("request_refused = %+v", e)
	}
}

func TestShippingEstimateWithPurposeFallback(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	inbound := 500
	h.wh.skus = []theseus.SKU{
		{SKU: "Swa/Shirt/HC/M", Name: "Old M", InStock: 0, Enabled: true, UnitCost: "12.00"},
		{SKU: "Swa/Shirt/HHw/M", Name: "Heidi M", InStock: 0, Inbound: &inbound, Enabled: true, UnitCost: "10.00"},
		{SKU: "Swa/Shirt/HHw/Prm/M", Name: "Heidi Prm M", InStock: 10, Enabled: true, UnitCost: "18.00"},
	}

	old, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, MaxPerRequest: 15,
		Variants: []swag.Variant{{Label: "M", SKU: "Swa/Shirt/HC/M"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	heidi, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw", Name: "Heidi T-Shirt", Visible: true, MaxPerRequest: 15, AllowBackorder: true, UseUpFirst: &old.ID,
		Variants: []swag.Variant{{Label: "M", SKU: "Swa/Shirt/HHw/M"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw/Prm", Name: "Heidi T-Shirt Premium", Visible: true, MaxPerRequest: 15, AllowBackorder: true, UseUpFirst: &heidi.ID,
		Variants: []swag.Variant{{Label: "M", SKU: "Swa/Shirt/HHw/Prm/M"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	type estResp struct {
		Estimate swag.Estimate          `json:"estimate"`
		Costs    map[string]*swag.Costs `json:"costs"`
	}

	// Non-staff purpose ("club") asking for Heidi M (backordered, $10) resolves to
	// in-stock Premium M ($18), so AfterRestock is false and items cost is $18.
	var club estResp
	if code := h.do(h.client(""), "POST", "/api/shipping/estimate", map[string]any{
		"country": "US",
		"purpose": "club",
		"lines":   []swag.Line{{ItemID: heidi.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/M"}},
	}, &club); code != 200 {
		t.Fatalf("club estimate = %d", code)
	}
	if club.Estimate.Restock {
		t.Errorf("club estimate should not wait for restock when tier 3 is in stock")
	}
	if club.Costs["us"] == nil || club.Costs["us"].ItemsCents != 1800 {
		t.Errorf("club US items cost = %+v, want 1800 (resolved to tier 3)", club.Costs["us"])
	}

	// Staff purpose asking for Heidi M stays on Heidi M (backordered, $10).
	var staff estResp
	if code := h.do(h.client(""), "POST", "/api/shipping/estimate", map[string]any{
		"country": "US",
		"purpose": "staff",
		"lines":   []swag.Line{{ItemID: heidi.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/M"}},
	}, &staff); code != 200 {
		t.Fatalf("staff estimate = %d", code)
	}
	if !staff.Estimate.Restock {
		t.Errorf("staff estimate should wait for restock on backordered Heidi M")
	}
	if staff.Costs["us"] == nil || staff.Costs["us"].ItemsCents != 1000 {
		t.Errorf("staff US items cost = %+v, want 1000", staff.Costs["us"])
	}

	// Omitted purpose keeps backward-compatible behavior (no rerouting).
	var legacy estResp
	if code := h.do(h.client(""), "POST", "/api/shipping/estimate", map[string]any{
		"country": "US",
		"lines":   []swag.Line{{ItemID: heidi.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/M"}},
	}, &legacy); code != 200 {
		t.Fatalf("legacy estimate = %d", code)
	}
	if !legacy.Estimate.Restock {
		t.Errorf("omitted purpose should keep backward-compatible behavior")
	}
}

func TestHiddenMiddleTierFallback(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	h.wh.skus = []theseus.SKU{
		{SKU: "Swa/Shirt/HC/S", Name: "Old S", InStock: 3, Enabled: true, UnitCost: "12.00"},
		{SKU: "Swa/Shirt/HHw/S", Name: "Heidi S", InStock: 50, Enabled: true, UnitCost: "10.00"},
		{SKU: "Swa/Shirt/HHw/Prm/S", Name: "Heidi Prm S", InStock: 20, Enabled: true, UnitCost: "18.00"},
	}

	t1, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, MaxPerRequest: 15,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/HC/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Hidden middle tier T2 linked to T1.
	t2, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw", Name: "Heidi T-Shirt", Visible: false, MaxPerRequest: 15, UseUpFirst: &t1.ID,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/HHw/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Visible T3 linked to hidden T2.
	t3, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw/Prm", Name: "Heidi T-Shirt Premium", Visible: true, MaxPerRequest: 15, UseUpFirst: &t2.ID,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/HHw/Prm/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct non-staff request for T3 while T1 still has stock is rerouted to T1.
	var r1 store.Request
	if code := h.do(h.client("club1@example.com"), "POST", "/api/requests", map[string]any{
		"purpose": "club", "note": "Club meeting", "address": usAddr,
		"lines": []swag.Line{{ItemID: t3.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/Prm/S"}},
	}, &r1); code != 201 {
		t.Fatalf("direct T3 request = %d", code)
	}
	if len(r1.Lines) != 1 || r1.Lines[0].SKU != "Swa/Shirt/HC/S" || r1.Lines[0].Quantity != 1 {
		t.Fatalf("direct T3 resolved = %+v, want HC/S x1", r1.Lines)
	}

	// 2. Request for T1 qty 5 (T1 now has 2 free left) falls back directly to T3, skipping hidden T2.
	var r2 store.Request
	if code := h.do(h.client("club2@example.com"), "POST", "/api/requests", map[string]any{
		"purpose": "club", "note": "Club hackathon", "address": usAddr,
		"lines": []swag.Line{{ItemID: t1.ID, Quantity: 5, SKU: "Swa/Shirt/HC/S"}},
	}, &r2); code != 201 {
		t.Fatalf("T1 -> T3 fallback request = %d", code)
	}
	if len(r2.Lines) != 2 ||
		r2.Lines[0].SKU != "Swa/Shirt/HC/S" || r2.Lines[0].Quantity != 2 ||
		r2.Lines[1].SKU != "Swa/Shirt/HHw/Prm/S" || r2.Lines[1].Quantity != 3 {
		t.Fatalf("T1 -> T3 fallback lines = %+v, want HC/S x2 + HHw/Prm/S x3", r2.Lines)
	}

	// 3. Requesting hidden T2 directly still fails as unavailable (422).
	var bad map[string]any
	if code := h.do(h.client("club3@example.com"), "POST", "/api/requests", map[string]any{
		"purpose": "club", "note": "Hidden tier", "address": usAddr,
		"lines": []swag.Line{{ItemID: t2.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/S"}},
	}, &bad); code != 422 || bad["error"] != swag.ErrUnknownItem.Error() {
		t.Fatalf("hidden T2 request = %d %v, want 422 %q", code, bad, swag.ErrUnknownItem.Error())
	}

	// 4. shippingEstimate with purpose resolves through hidden T2 (T1 now has 0 free, so T1 -> T3 at $18)
	//    and still rejects hidden T2 directly.
	var est struct {
		Costs map[string]*swag.Costs `json:"costs"`
	}
	if code := h.do(h.client(""), "POST", "/api/shipping/estimate", map[string]any{
		"country": "US", "purpose": "club",
		"lines": []swag.Line{{ItemID: t1.ID, Quantity: 1, SKU: "Swa/Shirt/HC/S"}},
	}, &est); code != 200 {
		t.Fatalf("estimate through hidden T2 = %d", code)
	}
	if est.Costs["us"] == nil || est.Costs["us"].ItemsCents != 1800 {
		t.Fatalf("estimate US items cost = %+v, want 1800 (T3)", est.Costs["us"])
	}
	if code := h.do(h.client(""), "POST", "/api/shipping/estimate", map[string]any{
		"country": "US", "purpose": "club",
		"lines": []swag.Line{{ItemID: t2.ID, Quantity: 1, SKU: "Swa/Shirt/HHw/S"}},
	}, &bad); code != 422 {
		t.Fatalf("estimate hidden T2 = %d %v, want 422", code, bad)
	}
}

func TestCatalogResolvesHiddenUseUpFirst(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.client(adminEmail)

	// Chain A: T1 (visible) -> T2 (hidden) -> T3 (visible)
	t1, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, MaxPerRequest: 15,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/HC/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw", Name: "Heidi T-Shirt", Visible: false, MaxPerRequest: 15, UseUpFirst: &t1.ID,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/HHw/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw/Prm", Name: "Heidi T-Shirt Premium", Visible: true, MaxPerRequest: 15, UseUpFirst: &t2.ID,
		Variants: []swag.Variant{{Label: "S", SKU: "Swa/Shirt/HHw/Prm/S"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Chain B: H1 (hidden) -> H2 (visible)
	h1, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Sti/Old", Name: "Old Sticker", Visible: false, MaxPerRequest: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Sti/New", Name: "New Sticker", Visible: true, MaxPerRequest: 50, UseUpFirst: &h1.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Public /api/catalog returns only visible items with use_up_first resolved to the nearest visible ancestor (or nil).
	var cat struct {
		Items []swag.Item `json:"items"`
	}
	if code := h.do(h.client(""), "GET", "/api/catalog", nil, &cat); code != 200 {
		t.Fatalf("GET /api/catalog = %d", code)
	}
	byID := map[int64]swag.Item{}
	for _, it := range cat.Items {
		byID[it.ID] = it
	}
	if len(cat.Items) != 3 {
		t.Fatalf("catalog items = %d, want 3 visible items (T1, T3, H2)", len(cat.Items))
	}
	if _, ok := byID[t2.ID]; ok {
		t.Fatalf("hidden T2 should not appear in /api/catalog")
	}
	if _, ok := byID[h1.ID]; ok {
		t.Fatalf("hidden H1 should not appear in /api/catalog")
	}
	if got := byID[t3.ID].UseUpFirst; got == nil || *got != t1.ID {
		t.Fatalf("catalog T3.UseUpFirst = %v, want %d (T1)", got, t1.ID)
	}
	if got := byID[h2.ID].UseUpFirst; got != nil {
		t.Fatalf("catalog H2.UseUpFirst = %v, want nil (H1 is hidden)", *got)
	}

	// Admin /api/admin/items still returns raw use_up_first links.
	var adminResp struct {
		Items []swag.Item `json:"items"`
	}
	if code := h.do(admin, "GET", "/api/admin/items", nil, &adminResp); code != 200 {
		t.Fatalf("GET /api/admin/items = %d", code)
	}
	adminByID := map[int64]swag.Item{}
	for _, it := range adminResp.Items {
		adminByID[it.ID] = it
	}
	if got := adminByID[t3.ID].UseUpFirst; got == nil || *got != t2.ID {
		t.Fatalf("admin T3.UseUpFirst = %v, want raw %d (T2)", got, t2.ID)
	}
	if got := adminByID[h2.ID].UseUpFirst; got == nil || *got != h1.ID {
		t.Fatalf("admin H2.UseUpFirst = %v, want raw %d (H1)", got, h1.ID)
	}
}

func TestCatalogStockPreservesVariantWhenItemSKUMatchesVariant(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	inbS, inbM, inbL := 94, 217, 138
	h.wh.skus = []theseus.SKU{
		{SKU: "Swa/Shirt/HC/S", Name: "HC S", InStock: 10, Enabled: true},
		{SKU: "Swa/Shirt/HC/M", Name: "HC M", InStock: 0, Enabled: true},
		{SKU: "Swa/Shirt/HHw/S", Name: "Heidi S", InStock: 18, Inbound: &inbS, Enabled: true},
		{SKU: "Swa/Shirt/HHw/M", Name: "Heidi M", InStock: -4, Inbound: &inbM, Enabled: true},
		{SKU: "Swa/Shirt/HHw/L", Name: "Heidi L", InStock: 15, Inbound: &inbL, Enabled: true},
		{SKU: "Swa/Shirt/HHw/Prm/S", Name: "Heidi Prm S", InStock: 50, Enabled: true},
		{SKU: "Swa/Shirt/HHw/Prm/M", Name: "Heidi Prm M", InStock: 0, Enabled: true},
	}

	// Parent-prefix item (Swa/Shirt/HC) still aggregates into stock[it.SKU].
	if _, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, MaxPerRequest: 15,
		Variants: []swag.Variant{
			{Label: "S", SKU: "Swa/Shirt/HC/S"},
			{Label: "M", SKU: "Swa/Shirt/HC/M"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Items listed via /admin from a variant SKU (e.g. Swa/Shirt/HHw/M and Swa/Shirt/HHw/Prm/M)
	// must NOT overwrite stock[v.SKU] with the sum of all variants.
	if _, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw/M", Name: "Hack Club Heidi T-Shirt", Visible: true, MaxPerRequest: 15, AllowBackorder: true,
		Variants: []swag.Variant{
			{Label: "S", SKU: "Swa/Shirt/HHw/S"},
			{Label: "M", SKU: "Swa/Shirt/HHw/M"},
			{Label: "L", SKU: "Swa/Shirt/HHw/L"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.CreateItem(ctx, swag.Item{
		SKU: "Swa/Shirt/HHw/Prm/M", Name: "Hack Club Heidi T-Shirt (Premium)", Visible: true, MaxPerRequest: 15, AllowBackorder: true,
		Variants: []swag.Variant{
			{Label: "S", SKU: "Swa/Shirt/HHw/Prm/S"},
			{Label: "M", SKU: "Swa/Shirt/HHw/Prm/M"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var cat struct {
		Stock map[string]struct {
			InStock int `json:"in_stock"`
			Inbound int `json:"inbound"`
		} `json:"stock"`
	}
	if code := h.do(h.client(""), "GET", "/api/catalog", nil, &cat); code != 200 {
		t.Fatalf("GET /api/catalog = %d", code)
	}
	if got := cat.Stock["Swa/Shirt/HC"]; got.InStock != 10 {
		t.Fatalf("stock[Swa/Shirt/HC] = %+v, want in_stock=10", got)
	}
	if got := cat.Stock["Swa/Shirt/HHw/M"]; got.InStock != -4 || got.Inbound != 217 {
		t.Fatalf("stock[Swa/Shirt/HHw/M] = %+v, want in_stock=-4 inbound=217 (not sum of all sizes)", got)
	}
	if got := cat.Stock["Swa/Shirt/HHw/Prm/M"]; got.InStock != 0 || got.Inbound != 0 {
		t.Fatalf("stock[Swa/Shirt/HHw/Prm/M] = %+v, want in_stock=0 inbound=0 (not sum of all sizes)", got)
	}
}
