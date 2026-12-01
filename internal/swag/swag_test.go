package swag

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

func settings() Settings {
	return Settings{
		RequestsOpen:                  true,
		InternationalShippingFeeCents: 1500,
	}
}

func catalog() map[int64]Item {
	return map[int64]Item{
		1: {ID: 1, SKU: "Sti/Pck/1", Name: "Sticker pack", Visible: true, MaxPerRequest: 3},
		2: {ID: 2, SKU: "Swa/Sox/1", Name: "Socks", Visible: true, MaxPerRequest: 1, MaxPerUser: intp(1)},
		3: {ID: 3, SKU: "Swa/Hid/1", Name: "Hidden hoodie", Visible: false, MaxPerRequest: 1},
		4: {ID: 4, SKU: "Swa/Shirt/HC", Name: "T-shirt", Visible: true, MaxPerRequest: 1, ClubOnly: true, Variants: []Variant{
			{Label: "S", SKU: "Swa/Shirt/HC/S"}, {Label: "M", SKU: "Swa/Shirt/HC/M"},
		}},
	}
}

func intp(i int) *int { return &i }

func TestValidateOK(t *testing.T) {
	err := Validate(ValidateInput{
		Settings: settings(),
		Catalog:  catalog(),
		Purpose:  PurposePersonal,
		Lines:    []Line{{ItemID: 1, Quantity: 3}, {ItemID: 2, Quantity: 1}},
	})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateErrors(t *testing.T) {
	closed := settings()
	closed.RequestsOpen = false

	cases := []struct {
		name string
		in   ValidateInput
		want error
	}{
		{"closed", ValidateInput{Settings: closed, Catalog: catalog(), Lines: []Line{{ItemID: 1, Quantity: 1}}}, ErrRequestsClosed},
		{"empty", ValidateInput{Settings: settings(), Catalog: catalog()}, ErrNoItems},
		{"zero qty", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 1, Quantity: 0}}}, ErrBadQuantity},
		{"unknown item", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 99, Quantity: 1}}}, ErrUnknownItem},
		{"hidden item", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 3, Quantity: 1}}}, ErrUnknownItem},
		{"duplicate line", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 1, Quantity: 1}, {ItemID: 1, Quantity: 1}}}, ErrDuplicateItem},
		{"over per-request", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 1, Quantity: 4}}}, ErrItemLimit},
		{"over per-user lifetime", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 2, Quantity: 1}}, PriorQuantities: map[int64]int{2: 1}}, ErrItemLimit},
		{"no cap on different items", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 1, Quantity: 1}, {ItemID: 2, Quantity: 1}, {ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/M"}}}, nil},
		{"size missing", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 4, Quantity: 1}}}, ErrBadVariant},
		{"size unknown", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/XXL"}}}, ErrBadVariant},
		{"size on sizeless item", ValidateInput{Settings: settings(), Catalog: catalog(), Lines: []Line{{ItemID: 1, Quantity: 1, SKU: "Swa/Shirt/HC/S"}}}, ErrBadVariant},
		{"no purpose", ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: "none", Lines: []Line{{ItemID: 1, Quantity: 1}}}, ErrBadPurpose},
		{"unknown purpose", ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: "resale", Lines: []Line{{ItemID: 1, Quantity: 1}}}, ErrBadPurpose},
		{"club request without a reason", ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: PurposeClub, Reason: "  ", Lines: []Line{{ItemID: 1, Quantity: 1}}}, ErrNoReason},
		{"event request without a reason", ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: PurposeEvent, Reason: "none", Lines: []Line{{ItemID: 1, Quantity: 1}}}, ErrNoReason},
		{"staff request without a reason", ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: PurposeStaff, Reason: "none", Lines: []Line{{ItemID: 1, Quantity: 1}}}, ErrNoReason},
		{"club-only item for personal use", ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: PurposePersonal, Lines: []Line{{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/M"}}}, ErrUnknownItem},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.in.Purpose {
			case "":
				tc.in.Purpose = PurposeClub
			case "none":
				tc.in.Purpose = ""
			}
			switch tc.in.Reason {
			case "":
				tc.in.Reason = "Our club fair on Friday."
			case "none":
				tc.in.Reason = ""
			}
			err := Validate(tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestValidateVariants(t *testing.T) {
	err := Validate(ValidateInput{
		Settings: settings(),
		Catalog:  catalog(),
		Purpose:  PurposeClub,
		Reason:   "Shirts for our club officers.",
		Lines:    []Line{{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/M"}, {ItemID: 1, Quantity: 1, SKU: "Sti/Pck/1"}},
	})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLineSKU(t *testing.T) {
	cat := catalog()
	if v, ok := cat[4].Variant("Swa/Shirt/HC/M"); !ok || v.Label != "M" {
		t.Errorf("Variant(M) = %+v, %v", v, ok)
	}
	if _, ok := cat[4].Variant("Swa/Shirt/HC"); ok {
		t.Error("the parent SKU is not a variant")
	}
	if _, ok := cat[1].Variant(""); ok {
		t.Error("sizeless items have no variants")
	}
}

func TestIsInternational(t *testing.T) {
	for country, want := range map[string]bool{"US": false, "us": false, " US ": false, "CA": true, "IN": true} {
		if got := IsInternational(country); got != want {
			t.Errorf("IsInternational(%q) = %v, want %v", country, got, want)
		}
	}
}

func TestInitialStatus(t *testing.T) {
	none := Estimate{}
	st, fee := InitialStatus(settings(), "US", none)
	if st != StatusPending || fee != 0 {
		t.Errorf("US: got %s/%d", st, fee)
	}
	// With no postage history, abroad pays the admin's fallback fee.
	st, fee = InitialStatus(settings(), "DE", none)
	if st != StatusAwaitingPayment || fee != 1500 {
		t.Errorf("DE: got %s/%d", st, fee)
	}
	// With history, it pays exactly what postage for this package typically
	// costs: the same number the cost table shows.
	est := Estimate{PostageTypicalCents: 843, PostageSamples: 40}
	if st, fee = InitialStatus(settings(), "DE", est); st != StatusAwaitingPayment || fee != 843 {
		t.Errorf("DE with history: got %s/%d, want 843", st, fee)
	}
	if _, fee = InitialStatus(settings(), "US", est); fee != 0 {
		t.Errorf("US shipping is free, got %d", fee)
	}
	free := settings()
	free.InternationalShippingFeeCents = 0
	if st, _ := InitialStatus(free, "DE", est); st != StatusPending {
		t.Errorf("free international shipping should skip payment, got %s", st)
	}
}

func TestValidAddress(t *testing.T) {
	good := Address{FirstName: "Orpheus", LastName: "Dino", Line1: "8605 Santa Monica Blvd", City: "West Hollywood", State: "CA", PostalCode: "90069", Country: "US"}
	if err := good.Validate(); err != nil {
		t.Fatalf("good address: %v", err)
	}
	bad := good
	bad.Line1 = " "
	if err := bad.Validate(); err == nil {
		t.Error("missing line1 should fail")
	}
	bad = good
	bad.Country = "USA"
	if err := bad.Validate(); err == nil {
		t.Error("country must be ISO alpha-2")
	}
	intl := good
	intl.Country = "DE"
	if err := intl.Validate(); err == nil {
		t.Error("international address without phone should fail (customs)")
	}
	intl.Phone = "+49 30 1234567"
	if err := intl.Validate(); err != nil {
		t.Errorf("international with phone: %v", err)
	}
	long := good
	long.Line2 = strings.Repeat("x", 201)
	if err := long.Validate(); err == nil {
		t.Error("a 201-character address line should fail")
	}
}

func TestCanTransition(t *testing.T) {
	ok := [][2]Status{
		{StatusAwaitingPayment, StatusPending},
		{StatusAwaitingPayment, StatusCancelled},
		{StatusPending, StatusDispatched},
		{StatusPending, StatusRejected},
		{StatusPending, StatusCancelled},
	}
	for _, p := range ok {
		if !CanTransition(p[0], p[1]) {
			t.Errorf("%s -> %s should be allowed", p[0], p[1])
		}
	}
	bad := [][2]Status{
		{StatusAwaitingPayment, StatusDispatched},
		{StatusDispatched, StatusCancelled},
		{StatusRejected, StatusPending},
	}
	for _, p := range bad {
		if CanTransition(p[0], p[1]) {
			t.Errorf("%s -> %s should be refused", p[0], p[1])
		}
	}
}

func TestPackQuantity(t *testing.T) {
	for _, c := range []struct {
		packs string
		q     int
		want  bool
	}{
		{"fives", 5, true}, {"fives", 10, true}, {"fives", 15, true}, {"fives", 30, true}, {"fives", 100, true},
		{"fives", 0, false}, {"fives", -5, false}, {"fives", 1, false}, {"fives", 3, false}, {"fives", 12, false},
		{"postcard", 5, true}, {"postcard", 10, true}, {"postcard", 25, true}, {"postcard", 50, true}, {"postcard", 150, true}, {"postcard", 1000, true},
		{"postcard", 0, false}, {"postcard", 1, false}, {"postcard", 3, false}, {"postcard", 30, false}, {"postcard", 75, false}, {"postcard", 125, false},
		{"sticker", 3, true}, {"sticker", 10, true}, {"sticker", 50, true}, {"sticker", 100, true}, {"sticker", 150, true},
		{"sticker", 0, false}, {"sticker", 1, false}, {"sticker", 5, false}, {"sticker", 20, false}, {"sticker", 25, false}, {"sticker", 60, false},
	} {
		if got := PackQuantity(c.packs, c.q); got != c.want {
			t.Errorf("PackQuantity(%q, %d) = %v, want %v", c.packs, c.q, got, c.want)
		}
	}
}

func TestPackSizes(t *testing.T) {
	if got := PackSizes("fives"); got != "multiples of 5" {
		t.Errorf("PackSizes(fives) = %q", got)
	}
	if got := PackSizes("sticker"); got != "3, 10, then multiples of 50" {
		t.Errorf("PackSizes(sticker) = %q", got)
	}
	if got := PackSizes("postcard"); got != "5, 10, 15, 20, 25, then multiples of 50" {
		t.Errorf("PackSizes(postcard) = %q", got)
	}
}

func TestValidatePacks(t *testing.T) {
	cat := catalog()
	cat[5] = Item{ID: 5, SKU: "Pri/Wel/4x6/1st", Name: "Postcard", Visible: true, MaxPerRequest: 200, Packs: "postcard"}
	cat[6] = Item{ID: 6, SKU: "Sti/Sti/Kaw/1st", Name: "Kawaii sticker", Visible: true, MaxPerRequest: 150, Packs: "sticker"}
	cat[7] = Item{ID: 7, SKU: "Pri/Bok/Mini25/1st", Name: "Mini-Magazine", Visible: true, MaxPerRequest: 100, Packs: "fives",
		WidthIn: f(6), HeightIn: f(6), ThicknessIn: f(0.04)}
	in := func(id int64, q int) ValidateInput {
		return ValidateInput{Settings: settings(), Catalog: cat, Purpose: PurposePersonal, Lines: []Line{{ItemID: id, Quantity: q}, {ItemID: 1, Quantity: 3}}}
	}
	// A pack counts as one item toward the per-request total (5 here).
	for id, qs := range map[int64][]int{5: {5, 25, 50, 150}, 6: {3, 10, 50, 150}, 7: {5, 10, 15, 30, 100}} {
		for _, q := range qs {
			if err := Validate(in(id, q)); err != nil {
				t.Errorf("item %d × %d: %v", id, q, err)
			}
		}
	}
	for id, qs := range map[int64][]int{5: {1, 3, 7, 30, 75}, 6: {1, 5, 25, 75}, 7: {1, 3, 7, 12}} {
		for _, q := range qs {
			if err := Validate(in(id, q)); !errors.Is(err, ErrBadQuantity) {
				t.Errorf("item %d × %d: err = %v, want ErrBadQuantity", id, q, err)
			}
		}
	}
}

func TestShipment(t *testing.T) {
	// The magazine always ships with its intro card, one per magazine; a card
	// requested on its own merges into the same contents line.
	shipsWith := map[int64][]string{7: {"Pri/M25/4x6/1st"}}
	got := Shipment([]Shipped{
		{ItemID: 1, SKU: "Sti/Pck/1", Quantity: 3},
		{ItemID: 7, SKU: "Pri/Bok/M25/1st", Quantity: 2},
		{ItemID: 8, SKU: "Pri/M25/4x6/1st", Quantity: 1},
	}, shipsWith)
	want := []Shipped{
		{ItemID: 1, SKU: "Sti/Pck/1", Quantity: 3},
		{ItemID: 7, SKU: "Pri/Bok/M25/1st", Quantity: 2},
		{ItemID: 7, SKU: "Pri/M25/4x6/1st", Quantity: 3},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Shipment = %+v, want %+v", got, want)
	}
	if got := Shipment([]Shipped{{ItemID: 1, SKU: "Sti/Pck/1", Quantity: 1}}, nil); len(got) != 1 {
		t.Fatalf("plain shipment = %+v", got)
	}
}

func TestBindings(t *testing.T) {
	for _, b := range []string{"", "staple", "perfect", "trifold"} {
		if !Bindings[b] {
			t.Errorf("binding %q should be valid", b)
		}
	}
	if Bindings["spiral"] {
		t.Error("spiral isn't rendered")
	}
}

func TestValidateSeveralSizes(t *testing.T) {
	cat := catalog()
	shirt := cat[4]
	shirt.MaxPerRequest, shirt.MaxPerUser = 3, intp(3)
	cat[4] = shirt
	in := func(prior int, lines ...Line) ValidateInput {
		return ValidateInput{Settings: settings(), Catalog: cat, Purpose: PurposeClub, Reason: "Shirts for our club officers.",
			Lines: lines, PriorQuantities: map[int64]int{4: prior}}
	}
	s := func(size string, q int) Line { return Line{ItemID: 4, Quantity: q, SKU: "Swa/Shirt/HC/" + size} }

	if err := Validate(in(0, s("S", 1), s("M", 2))); err != nil {
		t.Fatalf("two sizes of one item: %v", err)
	}
	if err := Validate(in(0, s("M", 1), s("M", 1))); !errors.Is(err, ErrDuplicateItem) {
		t.Fatalf("same size twice: err = %v, want ErrDuplicateItem", err)
	}
	// Limits count every size of the item together.
	if err := Validate(in(0, s("S", 2), s("M", 2))); !errors.Is(err, ErrItemLimit) {
		t.Fatalf("over the per-request max across sizes: err = %v, want ErrItemLimit", err)
	}
	if err := Validate(in(2, s("S", 1), s("M", 1))); !errors.Is(err, ErrItemLimit) {
		t.Fatalf("over the per-person max across sizes: err = %v, want ErrItemLimit", err)
	}
}

func TestValidateMinimum(t *testing.T) {
	cat := catalog()
	poster := cat[1]
	poster.MinPerRequest, poster.MaxPerRequest = 2, 20
	cat[1] = poster
	shirt := cat[4]
	shirt.MinPerRequest, shirt.MaxPerRequest = 2, 5
	cat[4] = shirt
	in := func(lines ...Line) ValidateInput {
		return ValidateInput{Settings: settings(), Catalog: cat, Purpose: PurposeClub, Reason: "For our club.", Lines: lines}
	}
	err := Validate(in(Line{ItemID: 1, Quantity: 1}))
	if !errors.Is(err, ErrBadQuantity) || !strings.Contains(err.Error(), "at least 2") {
		t.Fatalf("below the minimum: err = %v", err)
	}
	if err := Validate(in(Line{ItemID: 1, Quantity: 2})); err != nil {
		t.Fatalf("at the minimum: %v", err)
	}
	// Sizes count together toward the minimum, as they do toward the maximum.
	if err := Validate(in(Line{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/S"}, Line{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/M"})); err != nil {
		t.Fatalf("one of each size: %v", err)
	}
	if err := Validate(in(Line{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/S"})); !errors.Is(err, ErrBadQuantity) {
		t.Fatalf("one shirt with a minimum of 2: err = %v", err)
	}
}

// Abroad, the requester agrees to pay their country's customs fees.
func TestValidateCustoms(t *testing.T) {
	in := ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: PurposePersonal, Lines: []Line{{ItemID: 1, Quantity: 1}}, Country: "DE"}
	if err := Validate(in); !errors.Is(err, ErrNoCustoms) {
		t.Fatalf("DE without customs = %v, want ErrNoCustoms", err)
	}
	in.CustomsOK = true
	if err := Validate(in); err != nil {
		t.Fatalf("DE with customs = %v", err)
	}
	in.Country, in.CustomsOK = "US", false
	if err := Validate(in); err != nil {
		t.Fatalf("US = %v", err)
	}
}

// A line an admin removed (0) ships nothing, not even what it ships with.
func TestShipmentSkipsRemovedLines(t *testing.T) {
	got := Shipment([]Shipped{{ItemID: 1, SKU: "Pri/M25", Quantity: 0}, {ItemID: 2, SKU: "Sti/A", Quantity: 2}}, map[int64][]string{1: {"Pri/M25/4x6"}})
	if len(got) != 1 || got[0].SKU != "Sti/A" || got[0].Quantity != 2 {
		t.Fatalf("Shipment = %+v", got)
	}
}

// Requests can't take more than the warehouse can send, except of items an
// admin lets be backordered (they ship when the restock arrives).
func TestValidateStock(t *testing.T) {
	cat := catalog()
	backorder := cat[1]
	backorder.AllowBackorder = true
	avail := map[string]int{"Sti/Pck/1": 2, "Swa/Sox/1": 0, "Swa/Shirt/HC/S": 0, "Swa/Shirt/HC/M": 5}
	cases := []struct {
		name  string
		cat   map[int64]Item
		lines []Line
		avail map[string]int
		want  string // "" = ok
	}{
		{"enough", cat, []Line{{ItemID: 1, Quantity: 2}}, avail, ""},
		{"short", cat, []Line{{ItemID: 1, Quantity: 3}}, avail, "out of stock: only 2 Sticker pack left"},
		{"none", cat, []Line{{ItemID: 2, Quantity: 1}}, avail, "out of stock: Socks"},
		{"size out", cat, []Line{{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/S"}}, avail, "out of stock: T-shirt size S"},
		{"size in", cat, []Line{{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/M"}}, avail, ""},
		{"backorder allowed", map[int64]Item{1: backorder}, []Line{{ItemID: 1, Quantity: 3}}, avail, ""},
		{"unknown stock", cat, []Line{{ItemID: 2, Quantity: 1}}, nil, ""},
	}
	for _, tc := range cases {
		err := Validate(ValidateInput{Settings: settings(), Catalog: tc.cat, Purpose: PurposeClub, Reason: "club", Lines: tc.lines, Available: tc.avail})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (!errors.Is(err, ErrOutOfStock) || err.Error() != tc.want):
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// An item that names an older item to use up first (the Heidi T-shirt after the
// Hack Club T-shirt) takes a size only once the older item is out of it.
func TestValidateUseUpFirst(t *testing.T) {
	old := Item{ID: 4, SKU: "Swa/Shirt/HC", Name: "Hack Club T-Shirt", Visible: true, MaxPerRequest: 15, ClubOnly: true, Variants: []Variant{
		{Label: "S", SKU: "Swa/Shirt/HC/S"}, {Label: "M", SKU: "Swa/Shirt/HC/M"},
	}}
	pred := int64(4)
	heidi := Item{ID: 5, SKU: "Swa/Shirt/HHw", Name: "Heidi T-Shirt", Visible: true, MaxPerRequest: 15, ClubOnly: true, AllowBackorder: true, UseUpFirst: &pred, Variants: []Variant{
		{Label: "S", SKU: "Swa/Shirt/HHw/S"}, {Label: "M", SKU: "Swa/Shirt/HHw/M"}, {Label: "XXL", SKU: "Swa/Shirt/HHw/XXL"},
	}}
	cat := map[int64]Item{4: old, 5: heidi}
	hiddenOld := old
	hiddenOld.Visible = false
	personalOld := old
	personalOld.ClubOnly = false
	heidiPersonal := heidi
	heidiPersonal.ClubOnly = false
	sizeless := Item{ID: 6, SKU: "Sti/New", Name: "New sticker", Visible: true, MaxPerRequest: 5, UseUpFirst: intp64(7)}
	sizelessOld := Item{ID: 7, SKU: "Sti/Old", Name: "Old sticker", Visible: true, MaxPerRequest: 5}
	// The old shirt has 38 small left (less what open requests hold) and no mediums.
	avail := map[string]int{"Swa/Shirt/HC/S": 38, "Swa/Shirt/HC/M": 0, "Swa/Shirt/HHw/S": 0, "Swa/Shirt/HHw/M": -3}
	line := func(id int64, sku string) []Line { return []Line{{ItemID: id, Quantity: 1, SKU: sku}} }
	cases := []struct {
		name    string
		cat     map[int64]Item
		purpose Purpose
		lines   []Line
		avail   map[string]int
		want    string // "" = ok
	}{
		{"old shirt out of M: Heidi M ok (backordered)", cat, PurposeClub, line(5, "Swa/Shirt/HHw/M"), avail, ""},
		{"old shirt has S: Heidi S refused", cat, PurposeClub, line(5, "Swa/Shirt/HHw/S"), avail,
			"use up older stock first: Hack Club T-Shirt still has size S, so request that instead"},
		{"old shirt never came in XXL", cat, PurposeClub, line(5, "Swa/Shirt/HHw/XXL"), avail, ""},
		{"old shirt S held by open requests", cat, PurposeClub, line(5, "Swa/Shirt/HHw/S"), map[string]int{"Swa/Shirt/HC/S": 0}, ""},
		{"old shirt S over-held", cat, PurposeClub, line(5, "Swa/Shirt/HHw/S"), map[string]int{"Swa/Shirt/HC/S": -2}, ""},
		{"warehouse unknown: not checked", cat, PurposeClub, line(5, "Swa/Shirt/HHw/S"), nil, ""},
		{"old shirt hidden", map[int64]Item{4: hiddenOld, 5: heidi}, PurposeClub, line(5, "Swa/Shirt/HHw/S"), avail, ""},
		{"old shirt not listed", map[int64]Item{5: heidi}, PurposeClub, line(5, "Swa/Shirt/HHw/S"), avail, ""},
		{"old shirt not offered to them", map[int64]Item{4: old, 5: heidiPersonal}, PurposePersonal, line(5, "Swa/Shirt/HHw/S"), avail, ""},
		{"old shirt offered to them", map[int64]Item{4: personalOld, 5: heidiPersonal}, PurposePersonal, line(5, "Swa/Shirt/HHw/S"), avail,
			"use up older stock first: Hack Club T-Shirt still has size S, so request that instead"},
		{"staff: Heidi S while the old shirt has S", cat, PurposeStaff, line(5, "Swa/Shirt/HHw/S"), avail, ""},
		{"teacher: old shirt has S", cat, PurposeTeacher, line(5, "Swa/Shirt/HHw/S"), avail,
			"use up older stock first: Hack Club T-Shirt still has size S, so request that instead"},
		{"event: old shirt has S", cat, PurposeEvent, line(5, "Swa/Shirt/HHw/S"), avail,
			"use up older stock first: Hack Club T-Shirt still has size S, so request that instead"},
		{"staff: no sizes, old in stock", map[int64]Item{6: sizeless, 7: sizelessOld}, PurposeStaff, line(6, ""), map[string]int{"Sti/Old": 3, "Sti/New": 9}, ""},
		{"old shirt itself", cat, PurposeClub, line(4, "Swa/Shirt/HC/S"), avail, ""},
		{"no sizes: old in stock", map[int64]Item{6: sizeless, 7: sizelessOld}, PurposeClub, line(6, ""), map[string]int{"Sti/Old": 3, "Sti/New": 9}, "use up older stock first: Old sticker is still in stock, so request that instead"},
		{"no sizes: old gone", map[int64]Item{6: sizeless, 7: sizelessOld}, PurposeClub, line(6, ""), map[string]int{"Sti/Old": 0, "Sti/New": 9}, ""},
	}
	for _, tc := range cases {
		err := Validate(ValidateInput{Settings: settings(), Catalog: tc.cat, Purpose: tc.purpose, Reason: "club", Classroom: &Classroom{School: "Test High", Grades: "9-12", Students: 30}, Lines: tc.lines, Available: tc.avail})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (!errors.Is(err, ErrUseUpFirst) || err.Error() != tc.want):
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func intp64(i int64) *int64 { return &i }

// Hack Club staff get everything clubs and events get.
func TestStaffRequests(t *testing.T) {
	if !Purposes[PurposeStaff] || PurposeStaff != "staff" {
		t.Fatal("staff is a purpose")
	}
	if !(Item{ClubOnly: true}).Offered(PurposeStaff) {
		t.Error("staff can request club-only items")
	}
	in := ValidateInput{Settings: settings(), Catalog: catalog(), Purpose: PurposeStaff, Reason: "Booth at a maker faire.",
		Lines: []Line{{ItemID: 4, Quantity: 1, SKU: "Swa/Shirt/HC/M"}}}
	if err := Validate(in); err != nil {
		t.Errorf("staff shirt request: %v", err)
	}
}

// Staff-only items (the Orpheus plushie) are only for Hack Club staff requests.
func TestStaffOnlyItems(t *testing.T) {
	plush := Item{ID: 9, SKU: "Swa/HC/Plu/Orp", Name: "Orpheus Plushie", Visible: true, MaxPerRequest: 5, StaffOnly: true}
	for p, want := range map[Purpose]bool{PurposeStaff: true, PurposeClub: false, PurposeEvent: false, PurposePersonal: false} {
		if got := plush.Offered(p); got != want {
			t.Errorf("Offered(%s) = %v, want %v", p, got, want)
		}
	}
	cat := catalog()
	cat[9] = plush
	in := ValidateInput{Settings: settings(), Catalog: cat, Purpose: PurposeClub, Reason: "Club fair.", Lines: []Line{{ItemID: 9, Quantity: 1}}}
	if err := Validate(in); !errors.Is(err, ErrUnknownItem) || !strings.Contains(err.Error(), "only for Hack Club staff") {
		t.Errorf("club plushie = %v", err)
	}
	in.Purpose = PurposeStaff
	if err := Validate(in); err != nil {
		t.Errorf("staff plushie = %v", err)
	}
}

// Staff can ask for more of an item than anyone else when it has a staff limit
// (the Mini-Magazine: 200 a request, 400 for staff).
func TestStaffMaxPerRequest(t *testing.T) {
	mag := Item{ID: 9, SKU: "Pri/Bok/Mini25/1st", Name: "Mini-Magazine", Visible: true, MaxPerRequest: 200, StaffMaxPerRequest: intp(400), Packs: "fives",
		WidthIn: f(6), HeightIn: f(6), ThicknessIn: f(0.04), Binding: "staple", WeightOz: f(0.96)}
	for p, want := range map[Purpose]int{PurposeStaff: 400, PurposeClub: 200, PurposeEvent: 200, PurposeTeacher: 200, PurposePersonal: 200} {
		if got := mag.MaxFor(p); got != want {
			t.Errorf("MaxFor(%s) = %d, want %d", p, got, want)
		}
	}
	if got := (Item{MaxPerRequest: 3}).MaxFor(PurposeStaff); got != 3 {
		t.Errorf("no staff limit: MaxFor(staff) = %d, want 3", got)
	}
	cat := catalog()
	cat[9] = mag
	in := ValidateInput{Settings: settings(), Catalog: cat, Purpose: PurposeEvent, Reason: "Hackathon.", Lines: []Line{{ItemID: 9, Quantity: 400}}, Country: "US"}
	if err := Validate(in); !errors.Is(err, ErrItemLimit) || !strings.Contains(err.Error(), "at most 200") {
		t.Errorf("event 400 = %v", err)
	}
	in.Purpose = PurposeStaff
	if err := Validate(in); err != nil {
		t.Errorf("staff 400 = %v", err)
	}
	in.Lines[0].Quantity = 405
	if err := Validate(in); !errors.Is(err, ErrItemLimit) || !strings.Contains(err.Error(), "at most 400") {
		t.Errorf("staff 405 = %v", err)
	}
}
