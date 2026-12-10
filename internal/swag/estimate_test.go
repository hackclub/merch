package swag

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func days(d float64) *float64 { return &d }

// past makes n shipments to country, with handling, transit and postage
// spread evenly from lo to hi.
func past(n int, country, class string, oz float64, handling, transit, postage [2]float64) []PastShipment {
	var out []PastShipment
	for i := range n {
		at := func(r [2]float64) float64 { return r[0] + (r[1]-r[0])*float64(i)/float64(max(n-1, 1)) }
		out = append(out, PastShipment{
			Country: country, Class: class, WeightOz: oz, PostageCents: int(at(postage)),
			HandlingDays: days(at(handling)), TransitDays: days(at(transit)),
		})
	}
	return out
}

var parcel = Packing{Package: Package{Name: "Mailer", Class: ClassParcel}, WeightOz: 10, ContentsOz: 8}
var letter = Packing{Package: Package{Name: "Envelope", Class: ClassLetter}, WeightOz: 1.3, ContentsOz: 1}

func TestEstimateUsesTheCountry(t *testing.T) {
	var h []PastShipment
	h = append(h, past(50, "GB", ClassParcel, 8, [2]float64{1, 1}, [2]float64{6, 10}, [2]float64{600, 700})...)
	h = append(h, past(50, "IN", ClassParcel, 8, [2]float64{1, 1}, [2]float64{15, 25}, [2]float64{800, 900})...)
	e := EstimateShipping(h, "GB", parcel, now)
	if e.Service != "Asendia" || e.TransitBasis != "GB" || e.PostageBasis != "GB" {
		t.Fatalf("got %+v", e)
	}
	// p20..p80 of 6..10 days is 6.8..9.2, rounded out to 6..10.
	if e.TransitDays != [2]int{6, 10} {
		t.Fatalf("transit = %v", e.TransitDays)
	}
	if e.HandlingDays != [2]int{1, 1} {
		t.Fatalf("handling = %v", e.HandlingDays)
	}
	// now is Tuesday 2026-09-29: + 1 handling + 6..10 transit, in business days.
	if e.ArriveFrom != "2026-10-08" || e.ArriveBy != "2026-10-14" {
		t.Fatalf("arrive %s..%s", e.ArriveFrom, e.ArriveBy)
	}
	if e.PostageCents[0] < 600 || e.PostageCents[1] > 700 || e.PostageTypicalCents != 650 {
		t.Fatalf("postage = %v, typical %d", e.PostageCents, e.PostageTypicalCents)
	}
}

func TestEstimateFallsBackToAllInternational(t *testing.T) {
	var h []PastShipment
	h = append(h, past(50, "GB", ClassParcel, 8, [2]float64{1, 1}, [2]float64{6, 10}, [2]float64{600, 700})...)
	h = append(h, past(3, "NZ", ClassParcel, 8, [2]float64{1, 1}, [2]float64{30, 30}, [2]float64{900, 900})...)
	e := EstimateShipping(h, "NZ", parcel, now)
	if e.TransitBasis != "international" || e.TransitSamples != 53 {
		t.Fatalf("got %+v", e)
	}
}

func TestEstimatePostageMatchesWeight(t *testing.T) {
	var h []PastShipment
	h = append(h, past(30, "CA", ClassParcel, 8, [2]float64{1, 1}, [2]float64{7, 9}, [2]float64{700, 800})...)
	h = append(h, past(30, "CA", ClassParcel, 40, [2]float64{1, 1}, [2]float64{7, 9}, [2]float64{2400, 2600})...)
	heavy := parcel
	heavy.WeightOz, heavy.ContentsOz = 44, 42
	if e := EstimateShipping(h, "CA", heavy, now); e.PostageCents[0] < 2400 {
		t.Fatalf("heavy postage = %v", e.PostageCents)
	}
	light := parcel
	light.WeightOz, light.ContentsOz = 7.5, 6.5
	if e := EstimateShipping(h, "CA", light, now); e.PostageCents[1] > 800 {
		t.Fatalf("light postage = %v", e.PostageCents)
	}
}

func TestEstimateServices(t *testing.T) {
	h := past(20, "US", ClassLetter, 1, [2]float64{0, 2}, [2]float64{3, 6}, [2]float64{70, 80})
	h = append(h, past(20, "US", ClassParcel, 8, [2]float64{0, 2}, [2]float64{3, 6}, [2]float64{500, 600})...)
	for _, c := range []struct {
		country string
		p       Packing
		want    string
	}{
		{"US", letter, "USPS First Class Mail"},
		{"US", parcel, "USPS Ground Advantage or UPS"},
		{"DE", letter, "USPS First Class Mail International"},
		{"DE", parcel, "Asendia"},
	} {
		if e := EstimateShipping(h, c.country, c.p, now); e.Service != c.want {
			t.Errorf("%s %s: service = %q, want %q", c.country, c.p.Package.Class, e.Service, c.want)
		}
	}
}

func TestEstimateWithoutHistory(t *testing.T) {
	e := EstimateShipping(nil, "US", parcel, now)
	if e.ArriveBy != "" || e.PostageCents != [2]int{} {
		t.Fatalf("no history should mean no estimate, got %+v", e)
	}
}

func TestBusinessDays(t *testing.T) {
	d := func(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }
	for _, c := range []struct {
		from, to string
		want     int
	}{
		{"2026-09-11", "2026-09-11", 0}, // Fri, same day
		{"2026-09-11", "2026-09-14", 1}, // Fri -> Mon
		{"2026-09-14", "2026-09-26", 9}, // Mon -> Sat
		{"2026-08-03", "2026-08-08", 4}, // Mon -> Sat
		{"2026-09-12", "2026-09-13", 0}, // Sat -> Sun
	} {
		if got := BusinessDays(d(c.from), d(c.to)); got != c.want {
			t.Errorf("BusinessDays(%s, %s) = %d, want %d", c.from, c.to, got, c.want)
		}
	}
	for _, c := range []struct {
		from string
		n    int
		want string
	}{
		{"2026-09-29", 0, "2026-09-29"},
		{"2026-09-29", 7, "2026-10-08"}, // Tue + 7 -> Thu next week
		{"2026-09-25", 1, "2026-09-28"}, // Fri + 1 -> Mon
		{"2026-09-26", 1, "2026-09-28"}, // Sat + 1 -> Mon
	} {
		if got := AddBusinessDays(d(c.from), c.n).Format(time.DateOnly); got != c.want {
			t.Errorf("AddBusinessDays(%s, %d) = %s, want %s", c.from, c.n, got, c.want)
		}
	}
}

func TestEstimateFromMailed(t *testing.T) {
	h := past(30, "US", ClassParcel, 8, [2]float64{1, 1}, [2]float64{3, 5}, [2]float64{500, 600})
	mailed := time.Date(2026, 9, 20, 15, 0, 0, 0, time.UTC)
	e := EstimateShipping(h, "US", parcel, now).From(mailed)
	if e.ArriveFrom != "2026-09-23" || e.ArriveBy != "2026-09-25" {
		t.Fatalf("arrive %s..%s", e.ArriveFrom, e.ArriveBy)
	}
}

// The warehouse weighs packages with their packaging (a poster logs 7.2 oz:
// 1.2 oz of paper in a 6 oz StayFlat), and labels are bought at that weight,
// so postage is matched on the packed weight.
func TestEstimatePostageMatchesPackedWeight(t *testing.T) {
	var h []PastShipment
	h = append(h, past(30, "CA", ClassParcel, 8, [2]float64{1, 1}, [2]float64{7, 9}, [2]float64{700, 800})...)
	h = append(h, past(30, "CA", ClassParcel, 16, [2]float64{1, 1}, [2]float64{7, 9}, [2]float64{1200, 1300})...)
	boxed := Packing{Package: Package{Name: "Box", Class: ClassParcel, TareOz: 8}, ContentsOz: 8, WeightOz: 16}
	if e := EstimateShipping(h, "CA", boxed, now); e.PostageCents[0] < 1200 {
		t.Fatalf("postage = %v, want the 16 oz shipments' (1200-1300)", e.PostageCents)
	}
}

// US postage goes up every year, so it comes from the last RecentPostageDays
// of history when there's enough of it. (Abroad, see TestEstimateCarriesRateIncreases.)
func TestEstimatePostageUsesRecentPrices(t *testing.T) {
	old := past(40, "US", ClassParcel, 10, [2]float64{1, 1}, [2]float64{7, 9}, [2]float64{700, 750})
	recent := past(15, "US", ClassParcel, 10, [2]float64{1, 1}, [2]float64{7, 9}, [2]float64{1000, 1050})
	last := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	for i := range old {
		old[i].ShippedOn = last.AddDate(-1, 0, 0)
	}
	for i := range recent {
		recent[i].ShippedOn = last.AddDate(0, 0, -i)
	}
	e := EstimateShipping(append(old, recent...), "US", parcel, now)
	if e.PostageTypicalCents < 1000 || e.PostageSamples != 15 {
		t.Fatalf("postage = %d (%d samples), want the recent 1000-1050", e.PostageTypicalCents, e.PostageSamples)
	}
	// Too few recent shipments to go on: all of the country's history.
	e = EstimateShipping(append(old, recent[:5]...), "US", parcel, now)
	if e.PostageSamples != 45 || e.PostageBasis != "US" {
		t.Fatalf("got %d samples (%s), want all 45 CA", e.PostageSamples, e.PostageBasis)
	}
}

func TestBackordered(t *testing.T) {
	for _, c := range []struct {
		qty, inStock, inbound int
		want                  bool
	}{
		{25, 100, 0, false},     // in stock
		{25, -503, 15000, true}, // the Haven postcard on 2026-10-17
		{25, 10, 500, true},     // some in stock, not enough
		{25, 0, 0, false},       // out with nothing coming: not a backorder
	} {
		if got := Backordered(c.qty, c.inStock, c.inbound); got != c.want {
			t.Errorf("Backordered(%d, %d, %d) = %v, want %v", c.qty, c.inStock, c.inbound, got, c.want)
		}
	}
}

// A backordered request ships once the restock reaches the warehouse, which
// takes it a day or two to receive. There's no arrival date for the restock,
// so there's no date for the request either.
func TestEstimateAfterRestock(t *testing.T) {
	h := past(30, "US", ClassParcel, 8, [2]float64{1, 1}, [2]float64{3, 5}, [2]float64{500, 600})
	e := EstimateShipping(h, "US", parcel, now)
	r := e.AfterRestock()
	if !r.Restock || r.ArriveFrom != "" || r.ArriveBy != "" {
		t.Fatalf("got %+v", r)
	}
	if r.HandlingDays != [2]int{e.HandlingDays[0] + 1, e.HandlingDays[1] + 2} || r.TransitDays != e.TransitDays {
		t.Fatalf("handling %v -> %v, transit %v", e.HandlingDays, r.HandlingDays, r.TransitDays)
	}
}

// Big US boxes are rare: on 2026-10-18 production had fewer than 10 parcels
// within a quarter of 12 lb or more, so boxes like requests #468, #478 and
// #480 got no postage at all and cost $0. Without enough packages of about
// the same weight, postage comes from the MinSamples nearest in weight.
func TestEstimatePostageForBigUSBoxes(t *testing.T) {
	var h []PastShipment
	h = append(h, past(40, "US", ClassParcel, 10, [2]float64{1, 1}, [2]float64{3, 5}, [2]float64{500, 600})...)
	h = append(h, past(4, "US", ClassParcel, 160, [2]float64{1, 1}, [2]float64{3, 5}, [2]float64{900, 1000})...)
	h = append(h, past(4, "US", ClassParcel, 240, [2]float64{1, 1}, [2]float64{3, 5}, [2]float64{1500, 1700})...)
	h = append(h, past(2, "US", ClassParcel, 320, [2]float64{1, 1}, [2]float64{3, 5}, [2]float64{1800, 1800})...)
	box := Packing{Package: Package{Name: "18x12x6 box", Class: ClassParcel}, WeightOz: 400, ContentsOz: 380}
	e := EstimateShipping(h, "US", box, now)
	if e.PostageSamples != MinSamples || e.PostageBasis != "US, nearest weights" {
		t.Fatalf("got %d samples (%q), want the %d nearest in weight", e.PostageSamples, e.PostageBasis, MinSamples)
	}
	// The 10 nearest are the 320, 240 and 160 oz boxes, not the 10 oz mailers.
	if e.PostageTypicalCents < 1500 || e.PostageCents[0] < 900 {
		t.Fatalf("postage = %v (typical %d), want the heavy boxes' 900-1800", e.PostageCents, e.PostageTypicalCents)
	}
}

func TestEstimatePostageMatchesEstimate(t *testing.T) {
	var ships []PastShipment
	ships = append(ships, past(40, "US", ClassLetter, 1.3, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{70, 80})...)
	ships = append(ships, past(40, "US", ClassParcel, 10, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{450, 750})...)
	ships = append(ships, past(40, "GB", ClassParcel, 8, [2]float64{1, 1}, [2]float64{6, 10}, [2]float64{600, 700})...)
	ships = append(ships, past(3, "NZ", ClassParcel, 8, [2]float64{1, 1}, [2]float64{15, 20}, [2]float64{900, 950})...)
	h := NewHistory(ships)

	cases := []struct {
		country string
		p       Packing
	}{
		{"US", letter},
		{"US", parcel},
		{"GB", parcel},
		{"NZ", parcel},
	}
	var wg sync.WaitGroup
	for _, tc := range cases {
		full := h.Estimate(tc.country, tc.p, now)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got := h.EstimatePostage(tc.country, tc.p)
				if got.PostageCents != full.PostageCents ||
					got.PostageTypicalCents != full.PostageTypicalCents ||
					got.PostageBasis != full.PostageBasis ||
					got.PostageSamples != full.PostageSamples {
					t.Errorf("%s %s: EstimatePostage = %+v, want postage from %+v", tc.country, tc.p.Package.Class, got, full)
				}
			}()
		}
	}
	wg.Wait()
}

func TestPostageCacheBounded(t *testing.T) {
	var ships []PastShipment
	ships = append(ships, past(30, "US", ClassParcel, 10, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{500, 600})...)
	ships = append(ships, past(30, "GB", ClassParcel, 8, [2]float64{1, 1}, [2]float64{6, 10}, [2]float64{600, 700})...)
	h := NewHistory(ships)

	cacheLen := func() int {
		n := 0
		h.postageCache.Range(func(_, _ any) bool {
			n++
			return true
		})
		return n
	}

	// Arbitrary, invalid, or long country strings must never be cached,
	// while Estimate and EstimatePostage still return accurate fallback results.
	wantIntl := h.EstimatePostage("ZZ", parcel)
	wantUS := h.EstimatePostage("US", parcel)
	// Reset cache to test invalid countries from empty.
	h = NewHistory(ships)
	badCountries := []string{"X", "USA", "gb", "12", strings.Repeat("A", 1024)}
	for i := range 20 {
		badCountries = append(badCountries, fmt.Sprintf("ATTACKER-%04d", i))
	}
	for _, c := range badCountries {
		got := h.Estimate(c, parcel, now)
		gotP := h.EstimatePostage(c, parcel)
		if got.PostageTypicalCents != wantIntl.PostageTypicalCents || gotP.PostageTypicalCents != wantIntl.PostageTypicalCents {
			t.Fatalf("bad country %q: got %d / %d, want %d", c, got.PostageTypicalCents, gotP.PostageTypicalCents, wantIntl.PostageTypicalCents)
		}
	}
	if got := h.EstimatePostage("us", parcel); got.PostageTypicalCents != wantUS.PostageTypicalCents {
		t.Fatalf("lowercase us: got %d, want %d", got.PostageTypicalCents, wantUS.PostageTypicalCents)
	}
	if n := cacheLen(); n != 0 {
		t.Fatalf("invalid countries cached %d entries, want 0", n)
	}

	// Valid 2-letter ASCII country codes and "" (generic international) are cached.
	_ = h.EstimatePostage("US", parcel)
	_ = h.EstimatePostage("GB", parcel)
	_ = h.EstimatePostage("", parcel)
	if n := cacheLen(); n != 3 {
		t.Fatalf("valid countries cached %d entries, want 3", n)
	}

	// Even with valid 2-letter country codes and many distinct weights, the cache
	// is strictly capped at maxPostageCacheEntries and still returns accurate results.
	for i := range maxPostageCacheEntries + 50 {
		p := parcel
		p.WeightOz = 5 + float64(i)*0.001
		got := h.EstimatePostage("US", p)
		if got.PostageTypicalCents == 0 {
			t.Fatalf("weight %v: got 0 postage past cache cap", p.WeightOz)
		}
	}
	if n := cacheLen(); n > maxPostageCacheEntries {
		t.Fatalf("cache grew to %d entries, want <= %d", n, maxPostageCacheEntries)
	}
}

func BenchmarkHistoryEstimateUS1000(b *testing.B) {
	// Production-like history: 14,000 US letters + 3,600 US parcels.
	var ships []PastShipment
	ships = append(ships, past(14000, "US", ClassLetter, 1.3, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{70, 80})...)
	ships = append(ships, past(3600, "US", ClassParcel, 10, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{450, 750})...)
	h := NewHistory(ships)
	packs := []Packing{letter, parcel}
	b.ResetTimer()
	for range b.N {
		for i := range 1000 {
			_ = h.Estimate("US", packs[i%len(packs)], now)
		}
	}
}

func BenchmarkHistoryEstimatePostageUS1000(b *testing.B) {
	var ships []PastShipment
	ships = append(ships, past(14000, "US", ClassLetter, 1.3, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{70, 80})...)
	ships = append(ships, past(3600, "US", ClassParcel, 10, [2]float64{1, 2}, [2]float64{3, 6}, [2]float64{450, 750})...)
	h := NewHistory(ships)
	packs := []Packing{letter, parcel}
	b.ResetTimer()
	for range b.N {
		for i := range 1000 {
			_ = h.EstimatePostage("US", packs[i%len(packs)])
		}
	}
}
