package swag

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func threeTierShirtCatalog() map[int64]Item {
	t1ID := int64(603)
	t2ID := int64(1154)
	return map[int64]Item{
		603: {
			ID: 603, SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, ClubOnly: true, MaxPerRequest: 15,
			Variants: []Variant{
				{Label: "S", SKU: "Swa/Shirt/HC/S"},
				{Label: "M", SKU: "Swa/Shirt/HC/M"},
				{Label: "L", SKU: "Swa/Shirt/HC/L"},
			},
		},
		1154: {
			ID: 1154, SKU: "Swa/Shirt/HHw", Name: "Hack Club Heidi T-Shirt", Visible: true, ClubOnly: true, MaxPerRequest: 15, AllowBackorder: true, UseUpFirst: &t1ID,
			Variants: []Variant{
				{Label: "S", SKU: "Swa/Shirt/HHw/S"},
				{Label: "M", SKU: "Swa/Shirt/HHw/M"},
				{Label: "L", SKU: "Swa/Shirt/HHw/L"},
				{Label: "XXL", SKU: "Swa/Shirt/HHw/XXL"},
			},
		},
		1200: {
			ID: 1200, SKU: "Swa/Shirt/HHw/Prm", Name: "Hack Club Heidi T-Shirt Premium", Visible: true, ClubOnly: true, MaxPerRequest: 15, AllowBackorder: true, UseUpFirst: &t2ID,
			Variants: []Variant{
				{Label: "S", SKU: "Swa/Shirt/HHw/Prm/S"},
				{Label: "M", SKU: "Swa/Shirt/HHw/Prm/M"},
				{Label: "L", SKU: "Swa/Shirt/HHw/Prm/L"},
				{Label: "XXL", SKU: "Swa/Shirt/HHw/Prm/XXL"},
				{Label: "3XL", SKU: "Swa/Shirt/HHw/Prm/3XL"},
			},
		},
		10: {
			ID: 10, SKU: "Sti/Orph", Name: "Orpheus sticker", Visible: true, MaxPerRequest: 50,
		},
	}
}

func TestFallbackChains(t *testing.T) {
	cat := threeTierShirtCatalog()
	chains := FallbackChains(cat, PurposeClub)
	if len(chains) != 1 || len(chains[0]) != 3 || chains[0][0].ID != 603 || chains[0][1].ID != 1154 || chains[0][2].ID != 1200 {
		t.Fatalf("chains = %+v, want [[603, 1154, 1200]]", chains)
	}

	// Hidden tier 1 promotes tier 2 to head of active chain [1154, 1200].
	hiddenT1 := threeTierShirtCatalog()
	t1 := hiddenT1[603]
	t1.Visible = false
	hiddenT1[603] = t1
	chains = FallbackChains(hiddenT1, PurposeClub)
	if len(chains) != 1 || len(chains[0]) != 2 || chains[0][0].ID != 1154 || chains[0][1].ID != 1200 {
		t.Fatalf("hidden T1 chains = %+v, want [[1154, 1200]]", chains)
	}

	// Hidden tier 2 (middle tier) links tier 1 directly to tier 3: [603, 1200].
	hiddenT2 := threeTierShirtCatalog()
	t2 := hiddenT2[1154]
	t2.Visible = false
	hiddenT2[1154] = t2
	chains = FallbackChains(hiddenT2, PurposeClub)
	if len(chains) != 1 || len(chains[0]) != 2 || chains[0][0].ID != 603 || chains[0][1].ID != 1200 {
		t.Fatalf("hidden T2 chains = %+v, want [[603, 1200]]", chains)
	}

	// Personal purpose: club-only shirts are not offered, so no active chain.
	if got := FallbackChains(cat, PurposePersonal); len(got) != 0 {
		t.Fatalf("personal chains = %+v, want empty", got)
	}
}

func TestResolveFallbackLines(t *testing.T) {
	cat := threeTierShirtCatalog()

	noBOCat := threeTierShirtCatalog()
	for _, id := range []int64{603, 1154, 1200} {
		it := noBOCat[id]
		it.AllowBackorder = false
		noBOCat[id] = it
	}

	maxUserCap := 10
	capCat := threeTierShirtCatalog()
	t2Cap := capCat[1154]
	t2Cap.MaxPerUser = &maxUserCap
	capCat[1154] = t2Cap

	hiddenT1Cat := threeTierShirtCatalog()
	t1Hidden := hiddenT1Cat[603]
	t1Hidden.Visible = false
	hiddenT1Cat[603] = t1Hidden

	hiddenT2Cat := threeTierShirtCatalog()
	t2Hidden := hiddenT2Cat[1154]
	t2Hidden.Visible = false
	hiddenT2Cat[1154] = t2Hidden

	sizelessHead := int64(20)
	sizelessCat := map[int64]Item{
		20: {ID: 20, SKU: "Sti/Old", Name: "Old sticker", Visible: true, MaxPerRequest: 10},
		21: {ID: 21, SKU: "Sti/New", Name: "New sticker", Visible: true, MaxPerRequest: 10, UseUpFirst: &sizelessHead},
	}

	cases := []struct {
		name         string
		cat          map[int64]Item
		purpose      Purpose
		lines        []Line
		stock        map[string]SKUStock
		prior        map[int64]int
		wantLines    []Line
		wantResolved bool
		wantSplits   int
		wantErr      error
		wantErrSub   string
	}{
		{
			name:    "all covered by tier 1 (no fallback)",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 5}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 10},
				"Swa/Shirt/HHw/S":     {Free: 20},
				"Swa/Shirt/HHw/Prm/S": {Free: 30},
			},
			wantLines:    []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 5}},
			wantResolved: false,
			wantSplits:   0,
		},
		{
			name:    "2-tier partial stock split (2 old S + 3 Heidi S)",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 5}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 2},
				"Swa/Shirt/HHw/S":     {Free: 10},
				"Swa/Shirt/HHw/Prm/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 3},
			},
			wantResolved: true,
			wantSplits:   1,
		},
		{
			name:    "3-tier waterfall split across all three tiers",
			cat:     cat,
			purpose: PurposeEvent,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 9}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 2},
				"Swa/Shirt/HHw/S":     {Free: 3},
				"Swa/Shirt/HHw/Prm/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 3},
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 4},
			},
			wantResolved: true,
			wantSplits:   1,
		},
		{
			name:    "in-stock tier 3 beats backordered tier 2",
			cat:     cat,
			purpose: PurposeTeacher,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/M", Quantity: 5}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/M":      {Free: 0},
				"Swa/Shirt/HHw/M":     {Free: -4, Inbound: 500},
				"Swa/Shirt/HHw/Prm/M": {Free: 12},
			},
			wantLines: []Line{
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/M", Quantity: 5},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "in-stock tier 3 partially covers then remainder backorders on tier 2 with inbound",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/M", Quantity: 8}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/M":      {Free: 0},
				"Swa/Shirt/HHw/M":     {Free: 0, Inbound: 500},
				"Swa/Shirt/HHw/Prm/M": {Free: 5, Inbound: 100},
			},
			wantLines: []Line{
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/M", Quantity: 3},
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/M", Quantity: 5},
			},
			wantResolved: true,
			wantSplits:   1,
		},
		{
			name:    "backorder tier 2 beats backorder tier 3 when both out of stock and both inbound",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/L", Quantity: 4}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/L":      {Free: 0},
				"Swa/Shirt/HHw/L":     {Free: 0, Inbound: 200},
				"Swa/Shirt/HHw/Prm/L": {Free: 0, Inbound: 200},
			},
			wantLines: []Line{
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/L", Quantity: 4},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "backorder prefers tier with inbound over earlier tier without inbound",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/L", Quantity: 4}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/L":      {Free: 0},
				"Swa/Shirt/HHw/L":     {Free: 0, Inbound: 0},
				"Swa/Shirt/HHw/Prm/L": {Free: 0, Inbound: 200},
			},
			wantLines: []Line{
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/L", Quantity: 4},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "backorder merges into Pass 1 allocation on same tier",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 6}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 0},
				"Swa/Shirt/HHw/S":     {Free: 2, Inbound: 100},
				"Swa/Shirt/HHw/Prm/S": {Free: 0, Inbound: 100},
			},
			wantLines: []Line{
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 6},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "size only in tier 3 (3XL)",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/3XL", Quantity: 2}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HHw/Prm/3XL": {Free: 5},
			},
			wantLines: []Line{
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/3XL", Quantity: 2},
			},
			wantResolved: false,
			wantSplits:   0,
		},
		{
			name:    "direct API bypass attempt (non-staff asks for tier 3 while tier 1 has stock)",
			cat:     cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 4}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 10},
				"Swa/Shirt/HHw/S":     {Free: 10},
				"Swa/Shirt/HHw/Prm/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 4},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "combined max_per_request cap across tiers",
			cat:     cat,
			purpose: PurposeClub,
			lines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 10},
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/M", Quantity: 6},
			},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":  {Free: 20},
				"Swa/Shirt/HHw/M": {Free: 20},
			},
			wantErr:    ErrItemLimit,
			wantErrSub: "at most 15 Hack Club T-Shirt per request",
		},
		{
			name:       "combined max_per_user cap across tiers including prior quantities",
			cat:        capCat,
			purpose:    PurposeClub,
			lines:      []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 5}},
			stock:      map[string]SKUStock{"Swa/Shirt/HC/S": {Free: 20}},
			prior:      map[int64]int{603: 4, 1154: 2}, // 6 prior + 5 = 11 > 10
			wantErr:    ErrItemLimit,
			wantErrSub: "at most 10 Hack Club T-Shirt per person",
		},
		{
			name:    "out of stock across all tiers when no tier allows backorder",
			cat:     noBOCat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 6}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 2},
				"Swa/Shirt/HHw/S":     {Free: 1},
				"Swa/Shirt/HHw/Prm/S": {Free: 0},
			},
			wantErr:    ErrOutOfStock,
			wantErrSub: "only 3 Hack Club T-Shirt size S left",
		},
		{
			name:    "hidden tier 1 promotes tier 2 to head",
			cat:     hiddenT1Cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 4}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 100}, // hidden, ignored
				"Swa/Shirt/HHw/S":     {Free: 3},
				"Swa/Shirt/HHw/Prm/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 3},
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 1},
			},
			wantResolved: true,
			wantSplits:   1,
		},
		{
			name:    "hidden middle tier 2 skipped on fallback from tier 1 to tier 3",
			cat:     hiddenT2Cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 5}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 2},
				"Swa/Shirt/HHw/S":     {Free: 50}, // hidden middle tier, must be skipped
				"Swa/Shirt/HHw/Prm/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 3},
			},
			wantResolved: true,
			wantSplits:   1,
		},
		{
			name:    "hidden middle tier 2 still reroutes direct tier 3 request to tier 1",
			cat:     hiddenT2Cat,
			purpose: PurposeClub,
			lines:   []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 2}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 5},
				"Swa/Shirt/HHw/S":     {Free: 50}, // hidden middle tier
				"Swa/Shirt/HHw/Prm/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "warehouse unreachable allocates to earliest tier carrying size",
			cat:     cat,
			purpose: PurposeClub,
			lines: []Line{
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 2},
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/3XL", Quantity: 1},
			},
			stock: nil,
			wantLines: []Line{
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
				{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/3XL", Quantity: 1},
			},
			wantResolved: true,
			wantSplits:   0,
		},
		{
			name:    "staff bypass returns lines unchanged",
			cat:     cat,
			purpose: PurposeStaff,
			lines:   []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 3}},
			stock: map[string]SKUStock{
				"Swa/Shirt/HC/S":      {Free: 100},
				"Swa/Shirt/HHw/Prm/S": {Free: 5},
			},
			wantLines:    []Line{{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 3}},
			wantResolved: false,
			wantSplits:   0,
		},
		{
			name:    "sizeless chain splits across tiers",
			cat:     sizelessCat,
			purpose: PurposePersonal,
			lines:   []Line{{ItemID: 21, Quantity: 5}},
			stock: map[string]SKUStock{
				"Sti/Old": {Free: 2},
				"Sti/New": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 20, SKU: "Sti/Old", Quantity: 2},
				{ItemID: 21, SKU: "Sti/New", Quantity: 3},
			},
			wantResolved: true,
			wantSplits:   1,
		},
		{
			name:    "non-chain items preserved alongside resolved chain",
			cat:     cat,
			purpose: PurposeClub,
			lines: []Line{
				{ItemID: 10, Quantity: 5},
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 3},
			},
			stock: map[string]SKUStock{
				"Sti/Orph":        {Free: 50},
				"Swa/Shirt/HC/S":  {Free: 1},
				"Swa/Shirt/HHw/S": {Free: 10},
			},
			wantLines: []Line{
				{ItemID: 10, Quantity: 5},
				{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 1},
				{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 2},
			},
			wantResolved: true,
			wantSplits:   1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ResolveFallbackLines(tc.lines, tc.cat, tc.stock, tc.purpose, tc.prior)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if tc.wantErrSub != "" && !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if !reflect.DeepEqual(res.Lines, tc.wantLines) {
				t.Errorf("Lines = %+v, want %+v", res.Lines, tc.wantLines)
			}
			if res.Resolved != tc.wantResolved {
				t.Errorf("Resolved = %v, want %v", res.Resolved, tc.wantResolved)
			}
			if res.Splits != tc.wantSplits {
				t.Errorf("Splits = %d, want %d", res.Splits, tc.wantSplits)
			}
		})
	}
}

func TestValidateChainAware(t *testing.T) {
	cat := threeTierShirtCatalog()
	avail := map[string]int{
		"Swa/Shirt/HC/S":      2,
		"Swa/Shirt/HHw/S":     10,
		"Swa/Shirt/HHw/Prm/S": 10,
	}

	// Resolved split (2 old S + 3 Heidi S) passes Validate.
	err := Validate(ValidateInput{
		Settings: settings(), Catalog: cat, Purpose: PurposeClub, Reason: "club",
		Lines: []Line{
			{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
			{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 3},
		},
		Available: avail,
	})
	if err != nil {
		t.Fatalf("resolved split should pass Validate, got: %v", err)
	}

	// Combined max_per_request (15) across tiers is enforced by Validate.
	err = Validate(ValidateInput{
		Settings: settings(), Catalog: cat, Purpose: PurposeClub, Reason: "club",
		Lines: []Line{
			{ItemID: 603, SKU: "Swa/Shirt/HC/S", Quantity: 2},
			{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 10},
			{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 4},
		},
		Available: avail,
	})
	if !errors.Is(err, ErrItemLimit) {
		t.Fatalf("combined chain > 15 err = %v, want ErrItemLimit", err)
	}

	// Direct bypass (asking for tier 3 when tier 1 still has unconsumed stock) fails Validate.
	err = Validate(ValidateInput{
		Settings: settings(), Catalog: cat, Purpose: PurposeClub, Reason: "club",
		Lines: []Line{
			{ItemID: 1200, SKU: "Swa/Shirt/HHw/Prm/S", Quantity: 2},
		},
		Available: avail,
	})
	if !errors.Is(err, ErrUseUpFirst) {
		t.Fatalf("direct bypass err = %v, want ErrUseUpFirst", err)
	}

	// Requesting a hidden middle tier directly is still rejected as ErrUnknownItem.
	hiddenT2 := threeTierShirtCatalog()
	t2 := hiddenT2[1154]
	t2.Visible = false
	hiddenT2[1154] = t2
	err = Validate(ValidateInput{
		Settings: settings(), Catalog: hiddenT2, Purpose: PurposeClub, Reason: "club",
		Lines:     []Line{{ItemID: 1154, SKU: "Swa/Shirt/HHw/S", Quantity: 1}},
		Available: avail,
	})
	if !errors.Is(err, ErrUnknownItem) {
		t.Fatalf("hidden middle tier err = %v, want ErrUnknownItem", err)
	}
}
