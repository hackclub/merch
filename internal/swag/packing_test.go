package swag

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func f(v float64) *float64 { return &v }

// shopCatalog mirrors the real shop: printed items have their real sizes, and
// weights come from past warehouse shipments (posters log 1.2 oz each, a
// magazine with its intro card about 10.5 oz).
func shopCatalog() map[int64]Item {
	return map[int64]Item{
		1: {ID: 1, SKU: "Pri/HPd/11x/1st", Name: "11x17 Hackpad Poster", Visible: true, MaxPerRequest: 20,
			WidthIn: f(11), HeightIn: f(17), ThicknessIn: f(0.008), WeightOz: f(1.2)},
		2: {ID: 2, SKU: "Pri/Wel/4x6/1st", Name: "Welcome Postcard", Visible: true, MaxPerRequest: 150, Packs: "postcard",
			WidthIn: f(6), HeightIn: f(4), ThicknessIn: f(0.016)},
		3: {ID: 3, SKU: "Sti/Sti/Kaw/1st", Name: "Kawaii Sticker", Visible: true, MaxPerRequest: 150, Packs: "sticker", WeightOz: f(0.05)},
		4: {ID: 4, SKU: "Pri/Bok/M25/1st", Name: "Magazine 2025", Visible: true, MaxPerRequest: 25,
			WidthIn: f(5.83), HeightIn: f(8.27), ThicknessIn: f(0.3), Binding: "perfect", WeightOz: f(10.3),
			ShipsWith: []string{"Pri/M25/4x6/1st"}},
		5: {ID: 5, SKU: "Pri/Bok/Mini25/1st", Name: "Mini-Magazine", Visible: true, MaxPerRequest: 100, Packs: "fives",
			WidthIn: f(6), HeightIn: f(6), ThicknessIn: f(0.04), Binding: "staple", WeightOz: f(1)},
		6: {ID: 6, SKU: "Swa/Shirt/HC", Name: "T-Shirt", Visible: true, MaxPerRequest: 1, WeightOz: f(6.5),
			Variants: []Variant{{Label: "M", SKU: "Swa/Shirt/HC/M"}}},
		7: {ID: 7, SKU: "Pri/Hac/Tea/T26", Name: "Teacher Trifold Brochure", Visible: true, MaxPerRequest: 50,
			WidthIn: f(11), HeightIn: f(8.5), ThicknessIn: f(0.005), Binding: "trifold"},
		8: {ID: 8, SKU: "Pri/M25/4x6/1st", Name: "Magazine Intro Card", MaxPerRequest: 1,
			WidthIn: f(6), HeightIn: f(4), ThicknessIn: f(0.014)},
	}
}

func TestPack(t *testing.T) {
	cases := []struct {
		name    string
		lines   []Line
		intl    bool
		want    string // package name
		wantErr error
	}{
		{"stickers go in an envelope", []Line{{ItemID: 3, Quantity: 10}}, false, "Envelope", nil},
		{"stickers and a few postcards still fit an envelope", []Line{{ItemID: 3, Quantity: 3}, {ItemID: 2, Quantity: 5}}, true, "Envelope", nil},
		{"a magazine is too thick for a StayFlat", []Line{{ItemID: 4, Quantity: 1}}, false, "Bubble mailer", nil},
		{"a shirt and stickers share a mailer", []Line{{ItemID: 6, Quantity: 1, SKU: "Swa/Shirt/HC/M"}, {ItemID: 3, Quantity: 10}}, true, "Bubble mailer", nil},
		{"a poster ships flat", []Line{{ItemID: 1, Quantity: 1}}, false, "13x18 StayFlat", nil},
		{"stickers ride along with a poster", []Line{{ItemID: 1, Quantity: 2}, {ItemID: 3, Quantity: 10}}, true, "13x18 StayFlat", nil},
		{"25 stickers go as a letter", []Line{{ItemID: 3, Quantity: 25}}, false, "Envelope", nil},
		{"35 stickers go as a parcel, like AGH sends them", []Line{{ItemID: 3, Quantity: 35}}, false, "Bubble mailer", nil},
		{"a poster and postcards share a print mailer", []Line{{ItemID: 1, Quantity: 1}, {ItemID: 2, Quantity: 50}}, false, "13x18 print mailer", nil},
		{"a poster and magazine share a print mailer", []Line{{ItemID: 1, Quantity: 1}, {ItemID: 4, Quantity: 1}}, false, "13x18 print mailer", nil},
		{"50 posters go in a box", []Line{{ItemID: 1, Quantity: 50}}, false, "18x12x6 box", nil},
		{"a club's magazines go in a box", []Line{{ItemID: 4, Quantity: 25}}, false, "13x10x4 box", nil},
		{"100 magazines fill the biggest box, under 70 lb", []Line{{ItemID: 4, Quantity: 100}}, false, "18x14x10 box", nil},
		{"110 magazines are more than a box holds", []Line{{ItemID: 4, Quantity: 110}}, false, "", ErrWontPack},
		{"four magazines are under 3 lb abroad", []Line{{ItemID: 4, Quantity: 4}}, true, "Bubble mailer", nil},
		{"five magazines are over 3 lb abroad", []Line{{ItemID: 4, Quantity: 5}}, true, "", ErrTooHeavy},
		{"five magazines are fine in the US", []Line{{ItemID: 4, Quantity: 5}}, false, "Bubble mailer", nil},
		{"45 mini-magazines make 3 lb", []Line{{ItemID: 5, Quantity: 45}}, true, "Bubble mailer", nil},
		{"small prints need no rigid mailer", []Line{{ItemID: 2, Quantity: 10}, {ItemID: 3, Quantity: 3}, {ItemID: 5, Quantity: 1}}, false, "Bubble mailer", nil},
		{"three shirts share a mailer, like AGH sends them", []Line{{ItemID: 6, Quantity: 3, SKU: "Swa/Shirt/HC/M"}, {ItemID: 3, Quantity: 50}}, true, "Bubble mailer", nil},
		{"a poster and a shirt share a print mailer", []Line{{ItemID: 1, Quantity: 1}, {ItemID: 6, Quantity: 1, SKU: "Swa/Shirt/HC/M"}}, false, "13x18 print mailer", nil},
		{"a club kit with posters ships abroad in a print mailer", []Line{{ItemID: 1, Quantity: 2}, {ItemID: 5, Quantity: 25}, {ItemID: 3, Quantity: 50}}, true, "13x18 print mailer", nil},
		{"50 mini-magazines don't", []Line{{ItemID: 5, Quantity: 50}}, true, "", ErrTooHeavy},
		{"a trifold brochure ships folded, so it fits an envelope", []Line{{ItemID: 7, Quantity: 1}}, false, "Envelope", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := Pack(c.lines, shopCatalog(), c.intl)
			if c.wantErr != nil {
				if !errors.Is(err, c.wantErr) {
					t.Fatalf("Pack = %+v, %v; want %v", p, err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Pack: %v", err)
			}
			if p.Package.Name != c.want {
				t.Fatalf("package = %q (%.1f oz), want %q", p.Package.Name, p.WeightOz, c.want)
			}
		})
	}
}

func TestPackWeight(t *testing.T) {
	// 4 magazines (41.2 oz) and their intro cards (6x4x0.014 in of paper each)
	// in a bubble mailer (1 oz).
	p, err := Pack([]Line{{ItemID: 4, Quantity: 4}}, shopCatalog(), true)
	if err != nil {
		t.Fatal(err)
	}
	contents := 41.2 + 4*6*4*0.014*PaperOzPerCubicInch
	if math.Abs(p.WeightOz-contents-1) > 0.01 || math.Abs(p.ContentsOz-contents) > 0.01 || p.Package.Class != ClassParcel {
		t.Fatalf("got %+v, want %.2f oz of contents", p, contents)
	}
	// A ships-with SKU the catalog doesn't list counts as a postcard.
	cat := shopCatalog()
	delete(cat, 8)
	p, err = Pack([]Line{{ItemID: 4, Quantity: 4}}, cat, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := 41.2 + 4*4*6*0.016*PaperOzPerCubicInch; math.Abs(p.ContentsOz-want) > 0.01 {
		t.Fatalf("contents = %.2f, want %.2f", p.ContentsOz, want)
	}
	// A postcard has no weight set: it's worked out from its paper (4x6x0.016 in).
	p, err = Pack([]Line{{ItemID: 2, Quantity: 10}}, shopCatalog(), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := 10*4*6*0.016*PaperOzPerCubicInch + p.Package.TareOz; math.Abs(p.WeightOz-want) > 0.01 {
		t.Fatalf("weight = %.2f, want %.2f", p.WeightOz, want)
	}
	if p.UnknownWeight {
		t.Fatal("postcards have a known (paper) weight")
	}
	// Something with no size or weight still packs, flagged.
	cat = map[int64]Item{9: {ID: 9, SKU: "Har/X", Name: "Gadget", Visible: true, MaxPerRequest: 1}}
	p, err = Pack([]Line{{ItemID: 9, Quantity: 1}}, cat, false)
	if err != nil || !p.UnknownWeight {
		t.Fatalf("got %+v, %v", p, err)
	}
}

// A pair of Hack Club socks (Swa/Bra/Soc/1st) folded in its header card goes in
// a bubble mailer. The warehouse logged 31 socks-only orders of one pair at
// 3.0 oz and one of two pairs at 5.0 oz, mailer included: 2 oz a pair.
func TestPackSocks(t *testing.T) {
	cat := shopCatalog()
	cat[10] = Item{ID: 10, SKU: "Swa/Bra/Soc/1st", Name: "Hack Club Socks", Visible: true, MaxPerRequest: 2, Finish: "knit",
		WidthIn: f(4), HeightIn: f(9.5), ThicknessIn: f(0.5), WeightOz: f(2)}
	for n, want := range map[int]float64{1: 3, 2: 5} {
		p, err := Pack([]Line{{ItemID: 10, Quantity: n}}, cat, true)
		if err != nil {
			t.Fatal(err)
		}
		if p.Package.Name != "Bubble mailer" || math.Abs(p.WeightOz-want) > 0.01 {
			t.Errorf("%d pairs: %s at %.2f oz, want Bubble mailer at %.2f", n, p.Package.Name, p.WeightOz, want)
		}
	}
	// Socks and a shirt share the mailer, like the staff packages AGH sends.
	p, err := Pack([]Line{{ItemID: 10, Quantity: 1}, {ItemID: 6, Quantity: 1, SKU: "Swa/Shirt/HC/M"}}, cat, false)
	if err != nil || p.Package.Name != "Bubble mailer" {
		t.Fatalf("socks and a shirt: %+v, %v", p, err)
	}
}

// Each size of a shirt has its own weight: the warehouse logs a small 5.5 oz
// and a large 6.6 oz, mailer included.
func TestPackUsesASizesWeight(t *testing.T) {
	cat := shopCatalog()
	shirt := cat[6]
	shirt.Variants = []Variant{{Label: "S", SKU: "Swa/Shirt/HC/S", WeightOz: f(4.5)},
		{Label: "L", SKU: "Swa/Shirt/HC/L", WeightOz: f(5.6)}, {Label: "XXL", SKU: "Swa/Shirt/HC/XXL"}}
	cat[6] = shirt
	for sku, want := range map[string]float64{"Swa/Shirt/HC/S": 5.5, "Swa/Shirt/HC/L": 6.6, "Swa/Shirt/HC/XXL": 7.5} {
		p, err := Pack([]Line{{ItemID: 6, Quantity: 1, SKU: sku}}, cat, true)
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(p.WeightOz-want) > 0.01 {
			t.Errorf("%s: %.2f oz packed, want %.2f", sku, p.WeightOz, want)
		}
	}
}

func TestPackPrintBundlesAndCompressedStickers(t *testing.T) {
	cat := shopCatalog()
	cat[9] = Item{ID: 9, SKU: "Pri/Fly/Test", Name: "Flyer", WidthIn: f(8.5), HeightIn: f(11), ThicknessIn: f(.004), WeightOz: f(.59)}
	for _, tc := range []struct {
		name    string
		lines   []Line
		want    string
		maxTare float64
	}{
		{"poster with fifty stickers", []Line{{ItemID: 1, Quantity: 2}, {ItemID: 3, Quantity: 50}}, "13x18 StayFlat", 6},
		{"prints with clothing", []Line{{ItemID: 1, Quantity: 6}, {ItemID: 6, SKU: "Swa/Shirt/HC/M", Quantity: 1}}, "13x18 print mailer", 1},
		{"prints with books", []Line{{ItemID: 1, Quantity: 5}, {ItemID: 4, Quantity: 1}, {ItemID: 5, Quantity: 5}}, "13x18 print mailer", 1},
		{"four shirts", []Line{{ItemID: 6, SKU: "Swa/Shirt/HC/M", Quantity: 4}}, "Bubble mailer", 1},
		{"flat sheets and small stacks", []Line{{ItemID: 9, Quantity: 2}, {ItemID: 2, Quantity: 5}, {ItemID: 3, Quantity: 50}}, "9x12 StayFlat", 3.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Pack(tc.lines, cat, true)
			if err != nil {
				t.Fatal(err)
			}
			if p.Package.Name != tc.want || p.Package.TareOz > tc.maxTare {
				t.Fatalf("got %+v, want %s with tare <= %g", p, tc.want, tc.maxTare)
			}
		})
	}
}

func TestValidateRefusesWhatWontPack(t *testing.T) {
	st := settings()
	cat := shopCatalog()
	mag := cat[4]
	mag.MaxPerRequest = 200
	cat[4] = mag
	in := ValidateInput{Settings: st, Catalog: cat, Purpose: PurposeClub, Reason: "club",
		Lines: []Line{{ItemID: 4, Quantity: 110}}}
	if err := Validate(in); !errors.Is(err, ErrWontPack) {
		t.Fatalf("Validate = %v, want ErrWontPack", err)
	}
	in.Lines = []Line{{ItemID: 4, Quantity: 5}}
	if err := Validate(in); err != nil {
		t.Fatalf("5 magazines in the US: %v", err)
	}
	in.Country = "CA"
	if err := Validate(in); !errors.Is(err, ErrTooHeavy) {
		t.Fatalf("5 magazines to Canada = %v, want ErrTooHeavy", err)
	}
}

// The 3 lb limit counts the packaging, so the refusal gives the packed weight.
// From 2026-10-17 it gave the contents alone: 26 people abroad were told "at
// most 3 lb; this is about 2.2 lb" for swag in a 14.8 oz carton.
func TestTooHeavySaysThePackedWeight(t *testing.T) {
	lines := []Line{{ItemID: 1, Quantity: 1}, {ItemID: 4, Quantity: 5}, {ItemID: 2, Quantity: 10}}
	_, err := Pack(lines, shopCatalog(), true)
	if !errors.Is(err, ErrTooHeavy) {
		t.Fatalf("err = %v, want ErrTooHeavy", err)
	}
	if want := "this is about 4.4 lb packed (3.5 lb of swag in a 14.8 oz 18x12x6 box)"; !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %q, want it to say %q", err, want)
	}
}

// The refusal carries its numbers, so the shop can show how far over a request
// is and what weighs the most without packing it again.
func TestTooHeavyGivesItsWeights(t *testing.T) {
	lines := []Line{{ItemID: 1, Quantity: 1}, {ItemID: 4, Quantity: 5}, {ItemID: 2, Quantity: 10}}
	_, err := Pack(lines, shopCatalog(), true)
	var th *TooHeavyError
	if !errors.As(err, &th) {
		t.Fatalf("err = %v, want a TooHeavyError", err)
	}
	if th.LimitOz != MaxInternationalOz || th.Package != "18x12x6 box" || th.TareOz != 14.8 {
		t.Errorf("limit %v, package %q, tare %v", th.LimitOz, th.Package, th.TareOz)
	}
	if math.Abs(th.WeightOz-(th.ContentsOz+th.TareOz)) > 1e-9 || th.WeightOz <= MaxInternationalOz {
		t.Errorf("weight %v, contents %v", th.WeightOz, th.ContentsOz)
	}
	// Heaviest first; a magazine's intro card counts toward the magazine.
	if len(th.Lines) != 3 {
		t.Fatalf("lines = %+v", th.Lines)
	}
	mag := th.Lines[0]
	if mag.ItemID != 4 || mag.Name != "Magazine 2025" || mag.Quantity != 5 || math.Abs(mag.Oz-5*(10.3+6*4*0.014*PaperOzPerCubicInch)) > 0.001 {
		t.Errorf("heaviest = %+v", mag)
	}
	if th.Lines[1].ItemID != 2 || th.Lines[2].ItemID != 1 || math.Abs(th.Lines[2].Oz-1.2) > 1e-9 {
		t.Errorf("rest = %+v", th.Lines[1:])
	}
	var sum float64
	for _, l := range th.Lines {
		sum += l.Oz
	}
	if math.Abs(sum-th.ContentsOz) > 1e-9 {
		t.Errorf("lines add to %v, contents %v", sum, th.ContentsOz)
	}
}

func TestPackGivesTheLimitAbroad(t *testing.T) {
	p, err := Pack([]Line{{ItemID: 4, Quantity: 1}}, shopCatalog(), true)
	if err != nil || p.LimitOz != MaxInternationalOz {
		t.Errorf("abroad: limit %v, %v", p.LimitOz, err)
	}
	if p, _ := Pack([]Line{{ItemID: 4, Quantity: 1}}, shopCatalog(), false); p.LimitOz != 0 {
		t.Errorf("US limit = %v, want none", p.LimitOz)
	}
}
