package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hackclub/merch/internal/db/dbtest"
	"github.com/hackclub/merch/internal/importer"
	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
	"github.com/hackclub/merch/internal/theseus"
)

func fp(v float64) *float64 { return &v }

// shippingFixture lists a poster, postcards and a magazine, and 12 past
// parcels to Germany that took 10-14 days.
func shippingFixture(t *testing.T, h *harness) (poster, postcard, magazine swag.Item) {
	t.Helper()
	ctx := context.Background()
	mk := func(it swag.Item) swag.Item {
		it.Visible, it.MaxPerRequest = true, 150
		saved, err := h.store.CreateItem(ctx, it)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	poster = mk(swag.Item{SKU: "Pri/HPd/11x/1st", Name: "Poster", WidthIn: fp(11), HeightIn: fp(17), ThicknessIn: fp(0.008)})
	postcard = mk(swag.Item{SKU: "Pri/Wel/4x6/1st", Name: "Postcard", WidthIn: fp(6), HeightIn: fp(4), ThicknessIn: fp(0.016)})
	magazine = mk(swag.Item{SKU: "Pri/Bok/M25/1st", Name: "Magazine", WidthIn: fp(5.83), HeightIn: fp(8.27), ThicknessIn: fp(0.3), WeightOz: fp(10.8)})
	var csv strings.Builder
	for i := range 12 {
		csv.WriteString("zenventory,DE,parcel,13,900,2026-09-01,2026-09-02,2026-09-" + []string{"12", "13", "14", "15", "16"}[i%5] + ",\n")
	}
	ships, err := importer.ParseShipments(strings.NewReader(csv.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.ReplaceShippingHistory(ctx, ships); err != nil {
		t.Fatal(err)
	}
	return
}

func TestShippingEstimate(t *testing.T) {
	h := newHarness(t)
	_, _, magazine := shippingFixture(t, h)
	body := map[string]any{"country": "de", "lines": []swag.Line{{ItemID: magazine.ID, Quantity: 1}}}

	var out struct {
		Estimate swag.Estimate
		Packing  swag.Packing
	}
	if code := h.do(h.client(userEmail), "POST", "/api/shipping/estimate", body, &out); code != 200 {
		t.Fatalf("estimate = %d", code)
	}
	e := out.Estimate
	if e.Service != "Asendia" || e.TransitBasis != "DE" || e.ArriveBy == "" || out.Packing.Package.Name != "Bubble mailer" {
		t.Fatalf("got %+v / %+v", e, out.Packing)
	}
	if out.Packing.LimitOz != 48 || out.Packing.WeightOz <= 0 {
		t.Errorf("abroad, the quote gives the 3 lb limit: %+v", out.Packing)
	}
	if e.PostageCents != [2]int{} || e.PostageTypicalCents != 0 {
		t.Fatalf("postage is for admins only, got %v", e.PostageCents)
	}
	// Abroad, the requester pays the typical postage for this package.
	if e.FeeCents != 900 {
		t.Fatalf("fee = %d, want 900", e.FeeCents)
	}
	if h.do(h.client(adminEmail), "POST", "/api/shipping/estimate", body, &out); out.Estimate.PostageCents[0] != 900 {
		t.Fatalf("admin postage = %v", out.Estimate.PostageCents)
	}
}

func TestShippingEstimateRefusesWhatWontShip(t *testing.T) {
	h := newHarness(t)
	poster, _, magazine := shippingFixture(t, h)
	var errBody map[string]string
	code := h.do(h.client(userEmail), "POST", "/api/shipping/estimate", map[string]any{"country": "US",
		"lines": []swag.Line{{ItemID: poster.ID, Quantity: 1}, {ItemID: magazine.ID, Quantity: 150}}}, &errBody)
	if code != 422 || !strings.Contains(errBody["error"], "StayFlat") {
		t.Fatalf("poster + 150 magazines = %d %v", code, errBody)
	}
	var heavy struct{ Error string }
	code = h.do(h.client(userEmail), "POST", "/api/shipping/estimate", map[string]any{"country": "DE",
		"lines": []swag.Line{{ItemID: magazine.ID, Quantity: 5}}}, &heavy)
	if code != 422 || !strings.Contains(heavy.Error, "3 lb") {
		t.Fatalf("5 magazines abroad = %d %v", code, heavy)
	}
}

// Over 3 lb abroad, the 422 gives the numbers, so the shop shows how far over
// it is and what weighs the most without packing it again.
func TestShippingEstimateSaysHowHeavy(t *testing.T) {
	h := newHarness(t)
	poster, _, magazine := shippingFixture(t, h)
	var heavy struct {
		Error    string
		WeightOz float64 `json:"weight_oz"`
		LimitOz  float64 `json:"limit_oz"`
		TareOz   float64 `json:"tare_oz"`
		Package  string
		Lines    []swag.LineWeight
	}
	code := h.do(h.client(userEmail), "POST", "/api/shipping/estimate", map[string]any{"country": "DE",
		"lines": []swag.Line{{ItemID: poster.ID, Quantity: 1}, {ItemID: magazine.ID, Quantity: 5}}}, &heavy)
	if code != 422 || !strings.HasPrefix(heavy.Error, swag.ErrTooHeavy.Error()) {
		t.Fatalf("too heavy = %d %+v", code, heavy)
	}
	if heavy.LimitOz != 48 || heavy.WeightOz <= 48 || heavy.TareOz <= 0 || heavy.Package == "" {
		t.Errorf("weights = %+v", heavy)
	}
	if len(heavy.Lines) != 2 || heavy.Lines[0].ItemID != magazine.ID || heavy.Lines[0].Name != "Magazine" ||
		heavy.Lines[0].Quantity != 5 || heavy.Lines[0].Oz != 54 || heavy.Lines[1].ItemID != poster.ID {
		t.Errorf("lines = %+v", heavy.Lines)
	}
	// In the US there's no limit to show.
	var out struct{ Packing map[string]any }
	h.do(h.client(userEmail), "POST", "/api/shipping/estimate", map[string]any{"country": "US",
		"lines": []swag.Line{{ItemID: magazine.ID, Quantity: 1}}}, &out)
	if _, ok := out.Packing["limit_oz"]; ok {
		t.Errorf("US packing = %v", out.Packing)
	}
}

func TestRequestsOver3lbAbroadAreRefused(t *testing.T) {
	h := newHarness(t)
	_, _, magazine := shippingFixture(t, h)
	user := h.client(userEmail)
	var errBody map[string]string
	code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "club", "note": "for our club", "customs_ok": true, "address": deAddr,
		"lines": []swag.Line{{ItemID: magazine.ID, Quantity: 5}}}, &errBody)
	if code != 422 || !strings.Contains(errBody["error"], "3 lb") {
		t.Fatalf("5 magazines to Germany = %d %v", code, errBody)
	}
	var r store.Request
	if code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "club", "note": "for our club", "customs_ok": true, "address": deAddr,
		"lines": []swag.Line{{ItemID: magazine.ID, Quantity: 2}}}, &r); code != 201 {
		t.Fatalf("2 magazines to Germany = %d", code)
	}
	// While it waits to ship, the requester sees when it should arrive.
	var mine struct {
		Requests []struct {
			ID       int64
			Estimate *swag.Estimate
		}
	}
	h.do(user, "GET", "/api/requests", nil, &mine)
	if len(mine.Requests) != 1 || mine.Requests[0].Estimate == nil || mine.Requests[0].Estimate.ArriveBy == "" {
		t.Fatalf("got %+v", mine.Requests)
	}
}

func TestShippingSummary(t *testing.T) {
	h := newHarness(t)
	shippingFixture(t, h)
	var out struct{ US, International swag.Estimate }
	if code := h.do(h.client(""), "GET", "/api/shipping", nil, &out); code != 200 {
		t.Fatalf("summary = %d", code)
	}
	// Wed 09-02 to Sat 09-12 at the quickest: 7 business days.
	if out.International.TransitDays[0] != 7 || out.US.ArriveBy != "" {
		t.Fatalf("got %+v", out)
	}
}

func TestInternationalFeeIsEstimatedPostage(t *testing.T) {
	h := newHarness(t)
	_, _, magazine := shippingFixture(t, h)
	var r store.Request
	code := h.do(h.client(userEmail), "POST", "/api/requests", map[string]any{"purpose": "club", "note": "for our club", "customs_ok": true, "address": deAddr,
		"lines": []swag.Line{{ItemID: magazine.ID, Quantity: 1}}}, &r)
	if code != 201 || r.Status != swag.StatusAwaitingPayment || r.ShippingFeeCents != 900 {
		t.Fatalf("create = %d %+v", code, r)
	}
}

func TestShippingEstimateCostsForEveryone(t *testing.T) {
	h := newHarness(t)
	_, _, magazine := shippingFixture(t, h)
	sticker, err := h.store.CreateItem(context.Background(), swag.Item{SKU: "Sti/A", Name: "Sticker A", Packs: "sticker", Visible: true, MaxPerRequest: 50})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"country": "US", "lines": []swag.Line{{ItemID: magazine.ID, Quantity: 1}, {ItemID: sticker.ID, Quantity: 2}}}
	var out struct {
		Costs *struct{ US, International *swag.Costs }
	}
	// Hack Club is financially transparent: requesters see what their request costs it, too.
	if code := h.do(h.client(userEmail), "POST", "/api/shipping/estimate", body, &out); code != 200 || out.Costs == nil {
		t.Fatalf("requester = %d %+v", code, out.Costs)
	}
	us, intl := out.Costs.US, out.Costs.International
	// Stickers at $0.25 from the warehouse; it has no cost for the magazine.
	// AGH: $1.80 + $0.20 for each of the 2 SKUs, and a bubble mailer.
	if us.ItemsCents != 50 || len(us.UnpricedSKUs) != 1 || us.LaborCents != 220 || us.PackingCents != 50 {
		t.Fatalf("us = %+v", us)
	}
	// Postage comes from history: none in the US, $9 parcels abroad.
	if us.PostageCents != 0 || intl.PostageCents != 900 || intl.TotalCents != 50+220+50+900 {
		t.Fatalf("us = %+v, intl = %+v", us, intl)
	}
}

// A new pod loads shipping history before anyone asks, so the first visitor
// after a deploy doesn't wait on 47k rows over a tenth of a CPU.
func TestWarmLoadsShippingHistory(t *testing.T) {
	h := newHarness(t)
	shippingFixture(t, h)
	s := &server{Deps: Deps{Config: h.cfg, Store: h.store, Now: time.Now, Log: slog.Default()}}
	if err := s.warm(context.Background()); err != nil {
		t.Fatal(err)
	}
	warm := s.history.h
	if warm == nil {
		t.Fatal("warm didn't load shipping history")
	}
	parcel := swag.Packing{Package: swag.Package{Class: swag.ClassParcel}, ContentsOz: 13}
	if e := warm.Estimate("DE", parcel, time.Now()); e.TransitSamples != 12 {
		t.Fatalf("warm history has %d German parcels, want 12", e.TransitSamples)
	}
	if got, err := s.shippingHistory(context.Background()); err != nil || got != warm {
		t.Fatalf("estimates reloaded the history instead of using the warm copy (err %v)", err)
	}
}

// pastParcels is n made-up parcels to Germany. With n >= swag.MinSamples, an
// estimate's TransitSamples is n, which tells one snapshot from another.
func pastParcels(n int) []importer.Shipment {
	day := func(d int) *time.Time {
		t := time.Date(2026, 9, d, 0, 0, 0, 0, time.UTC)
		return &t
	}
	out := make([]importer.Shipment, n)
	for i := range out {
		oz, cents := 13.0, 900
		out[i] = importer.Shipment{Source: "zenventory", Country: "DE", Class: "parcel", WeightOz: &oz, PostageCents: &cents,
			OrderedOn: day(1), ShippedOn: *day(2), DeliveredOn: day(14)}
	}
	return out
}

// samples says which snapshot h is: how many parcels it was built from.
func samples(h *swag.History) int {
	if h == nil {
		return -1
	}
	return h.Estimate("DE", swag.Packing{Package: swag.Package{Class: swag.ClassParcel}, ContentsOz: 13}, time.Now()).TransitSamples
}

type historyResult struct {
	n   int
	err error
}

// askHistory reads the history on its own goroutine, as a request does.
func askHistory(ctx context.Context, s *server) <-chan historyResult {
	c := make(chan historyResult, 1)
	go func() {
		h, err := s.shippingHistory(ctx)
		c <- historyResult{samples(h), err}
	}()
	return c
}

// testClock is a clock tests move by hand.
type testClock struct{ ns atomic.Int64 }

func newTestClock() *testClock {
	c := &testClock{}
	c.ns.Store(time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC).UnixNano())
	return c
}
func (c *testClock) now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *testClock) advance(d time.Duration) { c.ns.Add(int64(d)) }

// lockHistory makes every read of shipping_history in pool's database block
// until the returned func runs.
func lockHistory(t *testing.T, pool *pgxpool.Pool) (unlock func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE shipping_history IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	unlock = sync.OnceFunc(func() { tx.Rollback(ctx) })
	t.Cleanup(unlock)
	return unlock
}

// waitBlockedReads waits until exactly n reads of shipping_history are blocked
// by lockHistory.
func waitBlockedReads(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	var got int
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_locks WHERE NOT granted
			AND relation = 'shipping_history'::regclass`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got == n {
			return
		}
	}
	t.Fatalf("%d reads of shipping_history are blocked, want %d", got, n)
}

// result waits for c, failing the test instead of hanging when nothing comes.
func result(t *testing.T, c <-chan historyResult, what string) historyResult {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(20 * time.Second):
		t.Fatalf("%s is still waiting", what)
		return historyResult{}
	}
}

// What an expired snapshot costs: the whole table is read and indexed again,
// where a warm read only returns a pointer.
func TestShippingHistoryReloadCost(t *testing.T) {
	const rows = 20_000
	st := store.New(dbtest.New(t))
	ctx := context.Background()
	if err := st.ReplaceShippingHistory(ctx, pastParcels(rows)); err != nil {
		t.Fatal(err)
	}
	clock := newTestClock()
	s := &server{Deps: Deps{Store: st, Now: clock.now, Log: slog.Default()}}
	read := func() {
		if h, err := s.shippingHistory(ctx); err != nil || samples(h) != rows {
			t.Errorf("history = %d, %v", samples(h), err)
		}
	}
	timed := func(f func()) time.Duration {
		start := time.Now()
		f()
		return time.Since(start)
	}
	read()
	warmFor := timed(read)
	warm := testing.AllocsPerRun(3, read)
	expired := testing.AllocsPerRun(3, func() { clock.advance(historyTTL); read() })
	expiredFor := timed(func() { clock.advance(historyTTL); read() })
	t.Logf("%d rows: warm %v, %.0f allocations; expired %v, %.0f allocations", rows, warmFor, warm, expiredFor, expired)
	if warm > 100 || expired < rows {
		t.Errorf("allocations: warm %.0f, expired %.0f; want a warm read to skip the %d-row reload", warm, expired, rows)
	}
}

// An hour-old snapshot is never served: readers wait for one shared reload,
// and one who gives up waiting neither hangs nor stops it for the others.
func TestExpiredShippingHistoryWaitsForReload(t *testing.T) {
	pool := dbtest.New(t)
	st, ctx, clock := store.New(pool), context.Background(), newTestClock()
	if err := st.ReplaceShippingHistory(ctx, pastParcels(12)); err != nil {
		t.Fatal(err)
	}
	s := &server{Deps: Deps{Store: st, Now: clock.now, Log: slog.Default()}}
	if r := result(t, askHistory(ctx, s), "the cold read"); r.err != nil || r.n != 12 {
		t.Fatalf("cold = %+v", r)
	}
	if err := st.ReplaceShippingHistory(ctx, pastParcels(15)); err != nil {
		t.Fatal(err)
	}
	unlock := lockHistory(t, pool)
	clock.advance(historyTTL - time.Nanosecond)
	if r := result(t, askHistory(ctx, s), "a read just inside the hour"); r.err != nil || r.n != 12 {
		t.Fatalf("just inside the hour = %+v, want the cached 12", r)
	}
	clock.advance(time.Nanosecond)
	impatient, giveUp := context.WithCancel(ctx)
	defer giveUp()
	first := askHistory(impatient, s)
	waitBlockedReads(t, pool, 1)
	second := askHistory(ctx, s)
	quitter, quit := context.WithCancel(ctx)
	third := askHistory(quitter, s)
	quit()
	if r := result(t, third, "a canceled reader queued behind the reload"); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("canceled reader = %+v", r)
	}
	giveUp()
	if r := result(t, first, "the canceled reader that started the reload"); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("canceled first reader = %+v", r)
	}
	waitBlockedReads(t, pool, 1)
	select {
	case r := <-second:
		t.Fatalf("an expired read returned before the reload: %+v", r)
	default:
	}
	unlock()
	if r := result(t, second, "the reader that kept waiting"); r.err != nil || r.n != 15 {
		t.Fatalf("after the reload = %+v, want the new 15", r)
	}
}

// fakeHistory stands in for the shipping_history read. Used inside synctest
// bubbles, where time moves only when every goroutine is waiting.
type fakeHistory struct {
	mu             sync.Mutex
	n              int           // parcels in the "table"
	err            error         // what reads fail with
	gate           chan struct{} // reads wait for it to close; nil doesn't block
	calls          int
	active, atOnce int
}

func (f *fakeHistory) read(ctx context.Context) ([]swag.PastShipment, error) {
	f.mu.Lock()
	f.calls++
	f.active++
	f.atOnce = max(f.atOnce, f.active)
	gate := f.gate
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	days := 8.0
	rows := make([]swag.PastShipment, f.n)
	for i := range rows {
		rows[i] = swag.PastShipment{Country: "DE", Class: "parcel", WeightOz: 13, PostageCents: 900, TransitDays: &days,
			ShippedOn: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)}
	}
	return rows, nil
}

func (f *fakeHistory) set(n int, err error, gate chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n, f.err, f.gate = n, err, gate
}

func (f *fakeHistory) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeHistoryServer is a server whose history comes from a fakeHistory of n parcels.
func fakeHistoryServer(n int) (*server, *fakeHistory) {
	f := &fakeHistory{n: n}
	s := &server{Deps: Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)}}
	s.history.read = f.read
	return s, f
}

// wantHistory reads the history and checks it was ready at once: that no
// (synctest) time passed and no reload started.
func wantHistory(t *testing.T, s *server, f *fakeHistory, n int) {
	t.Helper()
	calls, start := f.count(), time.Now()
	h, err := s.shippingHistory(t.Context())
	if err != nil || samples(h) != n || time.Since(start) != 0 || f.count() != calls {
		t.Fatalf("history = %d, %v after %v and %d reloads; want %d at once", samples(h), err, time.Since(start), f.count()-calls, n)
	}
}

// running is how many reads are going now, and the most there ever were at once.
func (f *fakeHistory) running() (now, atOnce int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active, f.atOnce
}

// cached is the snapshot s holds and its age's start.
func cached(s *server) (*swag.History, time.Time) {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	return s.history.h, s.history.at
}

// pending checks that c has nothing yet, once everything else is waiting.
func pending(t *testing.T, c <-chan historyResult) {
	t.Helper()
	synctest.Wait()
	select {
	case r := <-c:
		t.Fatalf("returned %+v before the reload finished", r)
	default:
	}
}

// The worker reloads before the hour is up, so no reader ever meets an expired
// snapshot, and new rows show up within the hour.
func TestShippingHistoryRefreshesBeforeExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(12)
		ctx, stop := context.WithCancel(t.Context())
		go s.keepHistoryWarm(ctx)
		synctest.Wait()
		wantHistory(t, s, f, 12)
		f.set(15, nil, nil)
		time.Sleep(historyTTL)
		synctest.Wait()
		wantHistory(t, s, f, 15)
		for range 24 * 60 {
			time.Sleep(time.Minute)
			synctest.Wait()
			wantHistory(t, s, f, 15)
		}
		if n := f.count(); n < 25 || n > 31 {
			t.Errorf("%d reloads in 25 hours, want about one an hour", n)
		}
		stop()
	})
}

// While a refresh runs, readers keep the snapshot they have until it's an hour
// old. Then they wait for that same refresh instead of starting another.
func TestShippingHistoryReadersDuringRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(12)
		if err := s.warm(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(historyTTL - time.Minute)
		gate := make(chan struct{})
		f.set(15, nil, gate)
		go s.warm(t.Context())
		synctest.Wait()
		if f.count() != 2 {
			t.Fatalf("%d loads, want the refresh in flight", f.count())
		}
		wantHistory(t, s, f, 12)
		time.Sleep(time.Minute - time.Nanosecond)
		wantHistory(t, s, f, 12)
		time.Sleep(time.Nanosecond)
		var readers []<-chan historyResult
		for range 20 {
			readers = append(readers, askHistory(t.Context(), s))
		}
		for _, c := range readers {
			pending(t, c)
		}
		close(gate)
		for _, c := range readers {
			if r := <-c; r.err != nil || r.n != 15 {
				t.Fatalf("expired reader = %+v, want the new 15", r)
			}
		}
		if _, atOnce := f.running(); f.count() != 2 || atOnce != 1 {
			t.Errorf("%d loads, %d at once; want the readers to share the refresh", f.count(), atOnce)
		}
		// The snapshot is as old as its read, not as its arrival.
		time.Sleep(historyTTL - time.Minute - time.Nanosecond)
		wantHistory(t, s, f, 15)
		time.Sleep(time.Nanosecond)
		if r := <-askHistory(t.Context(), s); r.err != nil || f.count() != 3 {
			t.Errorf("an hour after the read = %+v with %d loads, want a third", r, f.count())
		}
	})
}

// Cold readers and the startup warmup share one load, and someone closing the
// page doesn't stop it for the rest, or waste it.
func TestShippingHistoryColdReadersShareALoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(12)
		gate := make(chan struct{})
		f.set(12, nil, gate)
		leaving, leave := context.WithCancel(t.Context())
		first := askHistory(leaving, s)
		synctest.Wait()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go s.keepHistoryWarm(ctx)
		rest := []<-chan historyResult{askHistory(t.Context(), s), askHistory(t.Context(), s)}
		leave()
		if r := <-first; !errors.Is(r.err, context.Canceled) {
			t.Fatalf("the reader who left = %+v", r)
		}
		for _, c := range rest {
			pending(t, c)
		}
		close(gate)
		for _, c := range rest {
			if r := <-c; r.err != nil || r.n != 12 {
				t.Fatalf("cold reader = %+v", r)
			}
		}
		if f.count() != 1 {
			t.Errorf("%d loads, want 1", f.count())
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(12)
		gate := make(chan struct{})
		f.set(12, nil, gate)
		leaving, leave := context.WithCancel(t.Context())
		only := askHistory(leaving, s)
		synctest.Wait()
		leave()
		<-only
		close(gate)
		synctest.Wait()
		wantHistory(t, s, f, 12)
	})
}

// A refresh that fails leaves the snapshot and its age alone, and retries a few
// times an hour, not in a loop. Past the hour, readers get the error, never
// the old numbers, until a load works.
func TestShippingHistoryRefreshFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(12)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go s.keepHistoryWarm(ctx)
		synctest.Wait()
		_, loaded := cached(s)
		down := errors.New("db down")
		f.set(15, down, nil)
		time.Sleep(historyTTL - time.Nanosecond)
		synctest.Wait()
		if n := f.count(); n != 5 { // the first load, then tries at 50, 51, 53 and 57 minutes
			t.Errorf("%d loads in the first hour, want 5", n)
		}
		wantHistory(t, s, f, 12)
		if _, at := cached(s); !at.Equal(loaded) {
			t.Errorf("a failed refresh moved the snapshot's time from %v to %v", loaded, at)
		}
		time.Sleep(time.Nanosecond)
		for range 2 {
			if r := <-askHistory(t.Context(), s); !errors.Is(r.err, down) {
				t.Fatalf("expired reader = %+v, want the load's error", r)
			}
		}
		h, at := cached(s)
		if !at.Equal(loaded) {
			t.Errorf("a failed expired load moved the snapshot's time to %v", at)
		}
		if h != nil {
			t.Error("an expired snapshot nobody may use is still in memory")
		}
		before := f.count()
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if n := f.count() - before; n < 90 || n > 98 {
			t.Errorf("%d retries in a day without the database, want one every 15 minutes", n)
		}
		f.set(18, nil, nil)
		time.Sleep(historyRetryMax)
		synctest.Wait()
		wantHistory(t, s, f, 18)
		// Back to normal: the next failure is retried a minute later again.
		f.set(20, down, nil)
		before = f.count()
		time.Sleep(historyRefreshAge)
		synctest.Wait()
		if n := f.count() - before; n < 1 {
			t.Fatalf("no refresh after recovering")
		}
		f.set(20, nil, nil)
		time.Sleep(8 * time.Minute)
		synctest.Wait()
		wantHistory(t, s, f, 20)
	})
}

// When the startup warmup fails, the first reader loads the history, and the
// worker's retry leaves that fresh snapshot alone.
func TestShippingHistoryColdAfterFailedWarmup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(0)
		down := errors.New("db down")
		f.set(0, down, nil)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go s.keepHistoryWarm(ctx)
		synctest.Wait()
		if r := <-askHistory(t.Context(), s); !errors.Is(r.err, down) {
			t.Fatalf("cold failure = %+v", r)
		}
		if h, at := cached(s); h != nil || !at.IsZero() {
			t.Fatalf("a failed cold load left a snapshot from %v", at)
		}
		// No rows yet is an answer, not a missing one.
		f.set(0, nil, nil)
		if r := <-askHistory(t.Context(), s); r.err != nil || r.n != 0 {
			t.Fatalf("cold read = %+v", r)
		}
		f.set(12, nil, nil)
		time.Sleep(historyRefreshAge - time.Nanosecond)
		synctest.Wait()
		wantHistory(t, s, f, 0)
		if f.count() != 3 {
			t.Errorf("%d loads, want none after the reader's until it's due", f.count())
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		wantHistory(t, s, f, 12)
	})
}

// A database that never answers fails the load after a while, so later ones
// get their turn.
func TestShippingHistoryLoadTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fakeHistoryServer(12)
		f.set(12, nil, make(chan struct{}))
		start := time.Now()
		r := <-askHistory(t.Context(), s)
		if !errors.Is(r.err, context.DeadlineExceeded) || time.Since(start) != historyLoadTimeout {
			t.Fatalf("stuck load = %+v after %v", r, time.Since(start))
		}
		f.set(12, nil, nil)
		if r := <-askHistory(t.Context(), s); r.err != nil || r.n != 12 {
			t.Fatalf("next load = %+v", r)
		}
	})
}

// Shutdown ends the worker whatever it's doing (synctest fails a test that
// leaves a goroutine behind), and a request still being answered gets its load.
func TestShippingHistoryWorkerStops(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, s *server, f *fakeHistory, stop func()){
		"before it starts": func(t *testing.T, s *server, f *fakeHistory, stop func()) { stop() },
		"idle": func(t *testing.T, s *server, f *fakeHistory, stop func()) {
			synctest.Wait()
			stop()
		},
		"waiting to retry": func(t *testing.T, s *server, f *fakeHistory, stop func()) {
			f.set(12, errors.New("db down"), nil)
			time.Sleep(historyRefreshAge + 30*time.Second)
			stop()
		},
		"in a refresh": func(t *testing.T, s *server, f *fakeHistory, stop func()) {
			synctest.Wait()
			f.set(15, nil, make(chan struct{}))
			time.Sleep(historyRefreshAge)
			synctest.Wait()
			if n, _ := f.running(); n != 1 {
				t.Fatalf("%d reads running, want the refresh", n)
			}
			stop()
			synctest.Wait()
			if n, _ := f.running(); n != 0 {
				t.Error("the refresh outlived the worker")
			}
			wantHistory(t, s, f, 12)
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := fakeHistoryServer(12)
				ctx, stop := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { s.keepHistoryWarm(ctx); close(done) }()
				run(t, s, f, stop)
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("the worker is still running")
				}
				calls := f.count()
				time.Sleep(3 * time.Hour)
				if f.count() != calls {
					t.Errorf("%d loads after shutdown", f.count()-calls)
				}
			})
		})
	}
	t.Run("with a request waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, f := fakeHistoryServer(12)
			f.set(12, nil, make(chan struct{}))
			ctx, stop := context.WithCancel(t.Context())
			go s.keepHistoryWarm(ctx)
			synctest.Wait()
			reader := askHistory(t.Context(), s)
			pending(t, reader)
			f.set(12, nil, nil)
			stop()
			if r := <-reader; r.err != nil || r.n != 12 || f.count() != 2 {
				t.Fatalf("request during shutdown = %+v after %d loads", r, f.count())
			}
		})
	})
}

// New runs the warmup under the worker context: it reads the history with no
// request asking, serves it, and stops with the context.
func TestServerKeepsShippingHistoryWarm(t *testing.T) {
	pool, clock := dbtest.New(t), newTestClock()
	st := store.New(pool)
	if err := st.ReplaceShippingHistory(context.Background(), pastParcels(12)); err != nil {
		t.Fatal(err)
	}
	unlock := lockHistory(t, pool)
	start := func() (*harness, context.CancelFunc) {
		ctx, stop := context.WithCancel(context.Background())
		t.Cleanup(stop)
		return newHarness(t, func(d *Deps) { d.Store, d.Now, d.Warm, d.WorkerContext = st, clock.now, true, ctx }), stop
	}
	_, stop := start()
	waitBlockedReads(t, pool, 1)
	stop()
	waitBlockedReads(t, pool, 0)

	h, _ := start()
	waitBlockedReads(t, pool, 1)
	unlock()
	var out struct{ International swag.Estimate }
	if code := h.do(h.client(""), "GET", "/api/shipping", nil, &out); code != 200 || out.International.TransitSamples != 12 {
		t.Fatalf("summary = %d %+v", code, out.International)
	}
}

// Admins reviewing a request see what it costs Hack Club to send: items at the
// warehouse's unit costs, AGH's labor, the package and typical postage.
func TestAdminRequestListShowsCosts(t *testing.T) {
	h := newHarness(t)
	it := h.mkItem("Sti/A", true)
	user := h.client(userEmail)
	if code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "personal", "address": usAddr, "lines": []swag.Line{{ItemID: it.ID, Quantity: 3}}}, nil); code != 201 {
		t.Fatalf("create = %d", code)
	}
	var all struct{ Requests []struct{ Costs *swag.Costs } }
	h.do(h.client(adminEmail), "GET", "/api/admin/requests", nil, &all)
	c := all.Requests[0].Costs
	if c == nil {
		t.Fatal("admin list has no costs")
	}
	if c.ItemsCents != 75 || c.LaborCents != swag.OrderLaborCents+swag.SKULaborCents ||
		c.TotalCents != c.ItemsCents+c.LaborCents+c.PackingCents+c.PostageCents {
		t.Errorf("costs = %+v", c)
	}
	var mine struct{ Requests []map[string]any }
	h.do(user, "GET", "/api/requests", nil, &mine)
	if _, ok := mine.Requests[0]["costs"]; ok {
		t.Errorf("requester sees costs: %v", mine.Requests[0])
	}
}

// A backordered item ships once its restock reaches the warehouse: the
// catalog says what's inbound, and the estimate counts from the restock.
func TestBackorderedItemsWaitForRestock(t *testing.T) {
	h := newHarness(t)
	_, postcard, _ := shippingFixture(t, h)
	haven, err := h.store.CreateItem(context.Background(), swag.Item{SKU: "Pri/Hav/4x6/1st", Name: "Haven Postcard",
		Visible: true, MaxPerRequest: 150, WidthIn: fp(6), HeightIn: fp(4), ThicknessIn: fp(0.016)})
	if err != nil {
		t.Fatal(err)
	}

	var cat struct {
		Stock map[string]struct {
			InStock int `json:"in_stock"`
			Inbound int `json:"inbound"`
		} `json:"stock"`
	}
	if code := h.do(h.client(""), "GET", "/api/catalog", nil, &cat); code != 200 {
		t.Fatalf("catalog = %d", code)
	}
	if st := cat.Stock["Pri/Hav/4x6/1st"]; st.InStock != -503 || st.Inbound != 15000 {
		t.Fatalf("haven stock = %+v (all %+v)", st, cat.Stock)
	}
	if _, ok := cat.Stock["Pri/Wel/4x6/1st"]; !ok {
		t.Fatalf("every listed sku has stock (out of stock when the warehouse omits it): %+v", cat.Stock)
	}

	estimate := func(lines ...swag.Line) swag.Estimate {
		t.Helper()
		var out struct{ Estimate swag.Estimate }
		if code := h.do(h.client(userEmail), "POST", "/api/shipping/estimate", map[string]any{"country": "DE", "lines": lines}, &out); code != 200 {
			t.Fatalf("estimate = %d", code)
		}
		return out.Estimate
	}
	if e := estimate(swag.Line{ItemID: postcard.ID, Quantity: 25}); e.Restock || e.ArriveBy == "" {
		t.Fatalf("in stock: %+v", e)
	}
	e := estimate(swag.Line{ItemID: postcard.ID, Quantity: 25}, swag.Line{ItemID: haven.ID, Quantity: 25})
	if !e.Restock || e.ArriveBy != "" || e.TransitDays == [2]int{} {
		t.Fatalf("backordered: %+v", e)
	}
	evs := h.events("shipping_estimate")
	if p := props(t, evs[len(evs)-1]); p["restock"] != true {
		t.Fatalf("shipping_estimate props = %v", p)
	}
}

// requestEvents estimates lines, requests the same ones, and returns what
// request_created logged. It must agree with the estimate on everything both
// log, keep the fee, and list the warehouse's SKUs only lookups times.
func requestEvents(t *testing.T, h *harness, addr swag.Address, lines []swag.Line, lookups int) map[string]any {
	t.Helper()
	user := h.client(userEmail)
	if code := h.do(user, "POST", "/api/shipping/estimate", map[string]any{"country": addr.Country, "purpose": "club", "lines": lines}, nil); code != 200 {
		t.Fatalf("estimate = %d", code)
	}
	before := h.wh.skuCalls
	var r store.Request
	if code := h.do(user, "POST", "/api/requests", map[string]any{"purpose": "club", "note": "for our secret club", "customs_ok": true,
		"address": addr, "lines": lines}, &r); code != 201 {
		t.Fatalf("create = %d", code)
	}
	if n := h.wh.skuCalls - before; n != lookups {
		t.Errorf("creating the request listed warehouse SKUs %d times, want %d", n, lookups)
	}
	ests, reqs := h.events("shipping_estimate"), h.events("request_created")
	last := reqs[len(reqs)-1]
	est, created := props(t, ests[len(ests)-1]), props(t, last)
	for _, k := range []string{"country", "lines", "items", "package", "fee_cents", "restock", "arrive_from", "arrive_by"} {
		if _, ok := created[k]; !ok || !reflect.DeepEqual(est[k], created[k]) {
			t.Errorf("%s: estimate logged %v, request_created %v", k, est[k], created[k])
		}
	}
	// The restock changes what's logged, never what they owe.
	wantStatus, wantFee := swag.StatusAwaitingPayment, 900
	if addr.Country == "US" {
		wantStatus, wantFee = swag.StatusPending, 0
	}
	if r.Status != wantStatus || r.ShippingFeeCents != wantFee || created["status"] != string(wantStatus) || created["fee_cents"] != float64(wantFee) {
		t.Errorf("request = %s %d, logged %v %v, want %s %d", r.Status, r.ShippingFeeCents, created["status"], created["fee_cents"], wantStatus, wantFee)
	}
	for _, private := range []string{addr.Line1, addr.City, addr.PostalCode, "secret"} {
		if strings.Contains(string(last.Props), private) {
			t.Errorf("request_created leaked %q: %s", private, last.Props)
		}
	}
	return created
}

// request_created logs the same restock and arrival dates the estimate for the
// same lines did, by the exact SKUs that ship.
func TestRequestCreatedLogsRestock(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var csv strings.Builder
	for range 12 {
		csv.WriteString("zenventory,DE,parcel,13,900,2026-09-01,2026-09-02,2026-09-14,\n")
		csv.WriteString("zenventory,US,parcel,13,500,2026-09-01,2026-09-02,2026-09-08,\n")
	}
	ships, err := importer.ParseShipments(strings.NewReader(csv.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.ReplaceShippingHistory(ctx, ships); err != nil {
		t.Fatal(err)
	}
	inbound := 500
	h.wh.skus = []theseus.SKU{
		{SKU: "Pri/Enough", InStock: 10, Inbound: &inbound, Enabled: true},
		{SKU: "Pri/Held", InStock: 10, Inbound: &inbound, Enabled: true},
		{SKU: "Pri/Short", InStock: 9, Inbound: &inbound, Enabled: true},
		{SKU: "Pri/Owed", InStock: -5, Inbound: &inbound, Enabled: true},
		{SKU: "Pri/NoInbound", InStock: 0, Enabled: true},
		// The sized item's own SKU is short; only its sizes' SKUs count.
		{SKU: "Swa/Tee", InStock: 0, Inbound: &inbound, Enabled: true},
		{SKU: "Swa/Tee/M", InStock: 0, Inbound: &inbound, Enabled: true},
		{SKU: "Swa/Tee/L", InStock: 10, Enabled: true},
		// A chain: old shirts go first, then new ones.
		{SKU: "Swa/Old/M", InStock: 0, Inbound: &inbound, Enabled: true},
		{SKU: "Swa/New/M", InStock: 10, Enabled: true},
		{SKU: "Swa/Old/L", InStock: 1, Enabled: true},
		{SKU: "Swa/New/L", InStock: 0, Inbound: &inbound, Enabled: true},
	}
	mk := func(it swag.Item) swag.Item {
		t.Helper()
		it.Name, it.Visible, it.MaxPerRequest, it.AllowBackorder = it.SKU, true, 15, true
		if it.Variants == nil {
			it.WidthIn, it.HeightIn, it.ThicknessIn = fp(6), fp(4), fp(0.016)
		} else {
			it.WeightOz = fp(5)
		}
		saved, err := h.store.CreateItem(ctx, it)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	sizes := func(sku string) []swag.Variant {
		return []swag.Variant{{Label: "M", SKU: sku + "/M"}, {Label: "L", SKU: sku + "/L"}}
	}
	enough, held, short := mk(swag.Item{SKU: "Pri/Enough"}), mk(swag.Item{SKU: "Pri/Held"}), mk(swag.Item{SKU: "Pri/Short"})
	owed, noInbound, unlisted := mk(swag.Item{SKU: "Pri/Owed"}), mk(swag.Item{SKU: "Pri/NoInbound"}), mk(swag.Item{SKU: "Pri/Unlisted"})
	tee := mk(swag.Item{SKU: "Swa/Tee", Variants: sizes("Swa/Tee")})
	old := mk(swag.Item{SKU: "Swa/Old", Variants: sizes("Swa/Old")})
	newer := mk(swag.Item{SKU: "Swa/New", Variants: sizes("Swa/New"), UseUpFirst: &old.ID})
	id := func(it swag.Item) any { return float64(it.ID) }

	for _, c := range []struct {
		name    string
		addr    swag.Address
		lines   []swag.Line
		restock bool
		tiers   []any // fallback_tiers; nil when nothing was resolved
		splits  float64
	}{
		{"stock exactly covers it", deAddr, []swag.Line{{ItemID: enough.ID, Quantity: 10}}, false, nil, 0},
		{"nobody else waiting", deAddr, []swag.Line{{ItemID: held.ID, Quantity: 10}}, false, nil, 0},
		// The estimate's rule: what other open requests hold doesn't count.
		{"held by an open request", deAddr, []swag.Line{{ItemID: held.ID, Quantity: 10}}, false, nil, 0},
		{"one short", deAddr, []swag.Line{{ItemID: short.ID, Quantity: 10}}, true, nil, 0},
		{"one short in the US", usAddr, []swag.Line{{ItemID: short.ID, Quantity: 10}}, true, nil, 0},
		{"in stock in the US", usAddr, []swag.Line{{ItemID: short.ID, Quantity: 9}}, false, nil, 0},
		{"orders already waiting", deAddr, []swag.Line{{ItemID: owed.ID, Quantity: 10}}, true, nil, 0},
		{"one line of two short", deAddr, []swag.Line{{ItemID: enough.ID, Quantity: 1}, {ItemID: short.ID, Quantity: 10}}, true, nil, 0},
		{"short with none inbound", deAddr, []swag.Line{{ItemID: noInbound.ID, Quantity: 10}}, false, nil, 0},
		{"not listed by the warehouse", deAddr, []swag.Line{{ItemID: unlisted.ID, Quantity: 10}}, false, nil, 0},
		{"size short", deAddr, []swag.Line{{ItemID: tee.ID, Quantity: 1, SKU: "Swa/Tee/M"}}, true, nil, 0},
		{"size in stock", deAddr, []swag.Line{{ItemID: tee.ID, Quantity: 1, SKU: "Swa/Tee/L"}}, false, nil, 0},
		{"in-stock substitute", deAddr, []swag.Line{{ItemID: old.ID, Quantity: 1, SKU: "Swa/Old/M"}}, false, []any{id(newer)}, 0},
		{"split onto a backordered substitute", deAddr, []swag.Line{{ItemID: old.ID, Quantity: 3, SKU: "Swa/Old/L"}}, true, []any{id(old), id(newer)}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := requestEvents(t, h, c.addr, c.lines, 0)
			if p["restock"] != c.restock || (p["arrive_from"] == "") != c.restock || (p["arrive_by"] == "") != c.restock {
				t.Errorf("restock = %v, arrives %v to %v, want restock %v", p["restock"], p["arrive_from"], p["arrive_by"], c.restock)
			}
			if c.tiers == nil {
				if _, ok := p["fallback_tiers"]; ok {
					t.Errorf("fallback logged for an ordinary request: %v", p)
				}
			} else if p["fallback_resolved"] != true || p["fallback_splits"] != c.splits || !reflect.DeepEqual(p["fallback_tiers"], c.tiers) {
				t.Errorf("fallback = %v %v %v, want %v splits over %v", p["fallback_resolved"], p["fallback_splits"], p["fallback_tiers"], c.splits, c.tiers)
			}
		})
	}
}

// Without the warehouse nothing is known to be backordered, so both events keep
// their dates, and creating a request still asks for the SKUs only once.
func TestRequestCreatedWithoutWarehouseKeepsDates(t *testing.T) {
	h := newHarness(t)
	shippingFixture(t, h)
	haven, err := h.store.CreateItem(context.Background(), swag.Item{SKU: "Pri/Hav/4x6/1st", Name: "Haven Postcard",
		Visible: true, MaxPerRequest: 150, AllowBackorder: true, WidthIn: fp(6), HeightIn: fp(4), ThicknessIn: fp(0.016)})
	if err != nil {
		t.Fatal(err)
	}
	h.wh.skuFail = errors.New("warehouse down")
	p := requestEvents(t, h, deAddr, []swag.Line{{ItemID: haven.ID, Quantity: 25}}, 1)
	if p["restock"] != false || p["arrive_from"] == "" || p["arrive_by"] == "" {
		t.Errorf("restock = %v, arrives %v to %v", p["restock"], p["arrive_from"], p["arrive_by"])
	}
}
