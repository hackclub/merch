package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
	"github.com/hackclub/merch/internal/theseus"
)

// Shipping history changes only when someone runs cmd/shiphistory load.
const (
	historyTTL         = time.Hour        // no estimate uses an older snapshot
	historyRefreshAge  = 50 * time.Minute // keepHistoryWarm replaces it at this age
	historyRetryMin    = time.Minute      // keepHistoryWarm's wait after a failure, doubling
	historyRetryMax    = 15 * time.Minute // up to this
	historyLoadTimeout = 2 * time.Minute  // a stuck database can't hold up later loads
)

// historyCache holds the indexed shipping history. mu is never held while a
// snapshot loads, so readers of a fresh one never wait for its replacement.
type historyCache struct {
	// read returns every past shipment; nil means Store.ShippingHistory.
	read func(context.Context) ([]swag.PastShipment, error)

	mu      sync.Mutex
	h       *swag.History
	at      time.Time    // when h's load started, so h is never older than it looks
	loading *historyLoad // the one load in flight, or nil
}

// historyLoad is a load that any number of callers wait for. h, err and
// stopped are set before done closes.
type historyLoad struct {
	done    chan struct{}
	h       *swag.History
	err     error
	stopped bool // failed because the context it ran under ended
}

// shippingHistory is past shipments, indexed once per load so each estimate
// is a lookup, not a scan of every row (the pod has a tenth of a CPU). With no
// snapshot under historyTTL old, it waits for a load, shared with everyone else
// waiting.
func (s *server) shippingHistory(ctx context.Context) (*swag.History, error) {
	for {
		// A load outlives the request that started it: others may be waiting on it.
		h, l := s.historyWithin(context.WithoutCancel(ctx), historyTTL)
		if l == nil {
			return h, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.done:
		}
		// Shutdown stops keepHistoryWarm's load, but requests still being
		// answered need theirs.
		if !l.stopped {
			return l.h, l.err
		}
	}
}

// historyWithin returns the snapshot if it's younger than age. Otherwise it
// returns the load to wait for: the one in flight, or a new one under ctx.
func (s *server) historyWithin(ctx context.Context, age time.Duration) (*swag.History, *historyLoad) {
	c := &s.history
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.Now()
	if c.h != nil && now.Sub(c.at) < age {
		return c.h, nil
	}
	if c.loading == nil {
		if now.Sub(c.at) >= historyTTL {
			c.h = nil // nobody may use it again; free it before building the next
		}
		c.loading = &historyLoad{done: make(chan struct{})}
		go s.loadHistory(ctx, c.loading, now)
	}
	return nil, c.loading
}

// loadHistory reads and indexes the history, then swaps it in. A failure
// leaves the snapshot and its age alone.
func (s *server) loadHistory(ctx context.Context, l *historyLoad, started time.Time) {
	read := s.history.read
	if read == nil {
		read = s.Store.ShippingHistory
	}
	readCtx, cancel := context.WithTimeout(ctx, historyLoadTimeout)
	defer cancel()
	rows, err := read(readCtx)
	if err == nil {
		err = ctx.Err() // stopped: don't start indexing
	}
	if err == nil {
		l.h = swag.NewHistory(rows)
	}
	l.err, l.stopped = err, err != nil && ctx.Err() != nil

	c := &s.history
	c.mu.Lock()
	if err == nil {
		c.h, c.at = l.h, started
	}
	c.loading = nil
	c.mu.Unlock()
	close(l.done)
}

// warm replaces a shipping history that's missing or historyRefreshAge old,
// ahead of the visitor who would otherwise wait 1-5 s for it.
func (s *server) warm(ctx context.Context) error {
	start := time.Now()
	_, l := s.historyWithin(ctx, historyRefreshAge)
	if l == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.done:
	}
	if l.err != nil {
		return l.err
	}
	s.Log.Info("warmed shipping history", "ms", time.Since(start).Milliseconds())
	return nil
}

// keepHistoryWarm loads the shipping history at start and again before each
// snapshot expires, until ctx ends. After a failure it waits longer each time;
// past historyTTL, requests load it themselves.
func (s *server) keepHistoryWarm(ctx context.Context) {
	retry := historyRetryMin
	for ctx.Err() == nil {
		var wait time.Duration
		if err := s.warm(ctx); ctx.Err() != nil {
			return
		} else if err != nil {
			s.Log.Error("warming shipping history failed", "err", err, "retry_in", retry.String())
			wait, retry = retry, min(2*retry, historyRetryMax)
		} else {
			s.history.mu.Lock()
			wait = historyRefreshAge - s.Now().Sub(s.history.at)
			s.history.mu.Unlock()
			retry = historyRetryMin
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// forViewer hides the postage figures from everyone but admins; requesters see
// only FeeCents, what they'll pay.
func forViewer(e swag.Estimate, admin bool) swag.Estimate {
	if !admin {
		e.PostageCents, e.PostageTypicalCents, e.PostageBasis, e.PostageSamples = [2]int{}, 0, "", 0
	}
	return e
}

// quote packs lines and estimates their shipping to country, with the fee the
// requester owes. A request that won't pack gets a zero estimate (Validate
// refuses it anyway).
func (s *server) quote(ctx context.Context, st swag.Settings, country string, lines []swag.Line, cat map[int64]swag.Item) (swag.Packing, swag.Estimate, error) {
	h, err := s.shippingHistory(ctx)
	if err != nil {
		return swag.Packing{}, swag.Estimate{}, err
	}
	p, err := swag.Pack(lines, cat, swag.IsInternational(country))
	if err != nil {
		return p, swag.Estimate{}, err
	}
	e := h.Estimate(country, p, s.Now())
	_, e.FeeCents = swag.InitialStatus(st, country, e)
	return p, e, nil
}

func (s *server) isAdmin(r *http.Request) bool {
	return s.rolesFor(r.Context(), s.currentUser(r)).Admin
}

// shippingEstimate packs a would-be request and estimates its delivery, for the
// request form. 422 means it can't ship as one package, or is over 3 lb abroad
// (then with the packed weight, the limit and each line's weight).
func (s *server) shippingEstimate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Country string       `json:"country"`
		Purpose swag.Purpose `json:"purpose"`
		Lines   []swag.Line  `json:"lines"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	country := strings.ToUpper(strings.TrimSpace(body.Country))
	if country == "" {
		country = "US"
	}
	// Load all items (including hidden ones) so FallbackChains can walk
	// use_up_first ancestor links through hidden middle tiers; hidden items
	// requested directly are still rejected below.
	items, err := s.Store.ListItems(r.Context(), false)
	if err != nil {
		s.serverErr(w, err)
		return
	}
	cat := map[int64]swag.Item{}
	for _, it := range items {
		cat[it.ID] = it
	}
	var lines []swag.Line
	for _, l := range body.Lines {
		if it, ok := cat[l.ItemID]; !ok || !it.Visible || l.Quantity < 1 {
			s.track(r, s.currentUser(r), "shipping_estimate", map[string]any{"country": country, "lines": body.Lines, "error": swag.ErrUnknownItem.Error()})
			writeErr(w, http.StatusUnprocessableEntity, swag.ErrUnknownItem.Error())
			return
		}
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		writeErr(w, http.StatusUnprocessableEntity, swag.ErrNoItems.Error())
		return
	}
	if body.Purpose != "" && body.Purpose != swag.PurposeStaff {
		var stock map[string]swag.SKUStock
		if skus, err := s.cachedSKUs(r.Context()); err == nil {
			held, err := s.Store.HeldQuantities(r.Context())
			if err != nil {
				s.Log.Error("held quantities lookup failed", "err", err)
			}
			stock, _ = skuStockMap(skus, held, items)
		} else {
			s.Log.Error("warehouse sku lookup failed", "err", err)
		}
		res, err := swag.ResolveFallbackLines(lines, cat, stock, body.Purpose, nil)
		if err != nil {
			if isRuleErr(err) {
				s.track(r, s.currentUser(r), "shipping_estimate", map[string]any{"country": country, "lines": lines, "items": itemCount(lines), "error": err.Error()})
				writeErr(w, http.StatusUnprocessableEntity, err.Error())
				return
			}
			s.serverErr(w, err)
			return
		}
		lines = res.Lines
	}
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.serverErr(w, err)
		return
	}
	p, e, err := s.quote(r.Context(), st, country, lines, cat)
	if err == nil && s.waitsForRestock(r.Context(), lines, cat) {
		e = e.AfterRestock()
	}
	u := s.currentUser(r)
	var heavy *swag.TooHeavyError
	if errors.As(err, &heavy) {
		// The numbers too, so the shop can show how far over it is and what weighs the most.
		s.track(r, u, "shipping_estimate", map[string]any{"country": country, "lines": lines, "items": itemCount(lines), "error": err.Error(),
			"package": heavy.Package, "weight_oz": heavy.WeightOz, "over_oz": heavy.WeightOz - heavy.LimitOz})
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "weight_oz": heavy.WeightOz, "limit_oz": heavy.LimitOz,
			"tare_oz": heavy.TareOz, "contents_oz": heavy.ContentsOz, "package": heavy.Package, "lines": heavy.Lines})
		return
	} else if errors.Is(err, swag.ErrWontPack) {
		s.track(r, u, "shipping_estimate", map[string]any{"country": country, "lines": lines, "items": itemCount(lines), "error": err.Error()})
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	} else if err != nil {
		s.serverErr(w, err)
		return
	}
	props := estimateProps(country, lines, p, e)
	props["items"] = itemCount(lines)
	s.track(r, u, "shipping_estimate", props)
	admin := s.rolesFor(r.Context(), u).Admin
	out := map[string]any{"estimate": forViewer(e, admin), "packing": p}
	if out["costs"], err = s.costs(r.Context(), st, country, lines, cat); err != nil {
		s.serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// costs is what lines cost Hack Club to send in the US and abroad (to country
// if it's abroad, else anywhere abroad), for admins. A side that can't ship
// as one package (over 3 lb abroad) is nil.
func (s *server) costs(ctx context.Context, st swag.Settings, country string, lines []swag.Line, cat map[int64]swag.Item) (map[string]*swag.Costs, error) {
	contents := shipment(lines, cat)
	unit := s.unitCosts(ctx)
	abroad := country
	if !swag.IsInternational(abroad) {
		abroad = ""
	}
	out := map[string]*swag.Costs{}
	for key, to := range map[string]string{"us": "US", "international": abroad} {
		p, e, err := s.quote(ctx, st, to, lines, cat)
		if errors.Is(err, swag.ErrWontPack) || errors.Is(err, swag.ErrTooHeavy) {
			out[key] = nil
			continue
		} else if err != nil {
			return nil, err
		}
		c := swag.CostToShip(contents, unit, p, e)
		out[key] = &c
	}
	return out, nil
}

// shipment is what goes in the box for lines, ships-with SKUs included.
func shipment(lines []swag.Line, cat map[int64]swag.Item) []swag.Shipped {
	var shipped []swag.Shipped
	shipsWith := map[int64][]string{}
	for _, l := range lines {
		sku := l.SKU
		if sku == "" {
			sku = cat[l.ItemID].SKU
		}
		shipped = append(shipped, swag.Shipped{ItemID: l.ItemID, SKU: sku, Quantity: l.Quantity})
		shipsWith[l.ItemID] = cat[l.ItemID].ShipsWith
	}
	return swag.Shipment(shipped, shipsWith)
}

// waitsForRestock says whether any line is backordered: the warehouse is short
// of it but has more on order (swag.Backordered). Without the warehouse,
// nothing is.
func (s *server) waitsForRestock(ctx context.Context, lines []swag.Line, cat map[int64]swag.Item) bool {
	skus, err := s.cachedSKUs(ctx)
	if err != nil {
		s.Log.Error("warehouse sku lookup failed", "err", err)
		return false
	}
	return anyBackordered(skus, lines, cat)
}

// anyBackordered is waitsForRestock on a SKU list already in hand.
func anyBackordered(skus []theseus.SKU, lines []swag.Line, cat map[int64]swag.Item) bool {
	for _, l := range lines {
		sku := l.SKU
		if sku == "" {
			sku = cat[l.ItemID].SKU
		}
		if st := theseus.ExactStockFor(skus, sku); swag.Backordered(l.Quantity, st.InStock, st.Inbound) {
			return true
		}
	}
	return false
}

// backorderedSKUs lists the shipped SKUs the warehouse is short of but has
// more on order for (swag.Backordered), checked before the order is placed so
// it doesn't count against itself. Without the warehouse, none are.
func (s *server) backorderedSKUs(ctx context.Context, lines []swag.Shipped) map[string]bool {
	skus, err := s.cachedSKUs(ctx)
	if err != nil {
		s.Log.Error("warehouse sku lookup failed", "err", err)
		return nil
	}
	out := map[string]bool{}
	for _, l := range lines {
		if st := theseus.ExactStockFor(skus, l.SKU); l.Quantity > 0 && swag.Backordered(l.Quantity, st.InStock, st.Inbound) {
			out[l.SKU] = true
		}
	}
	return out
}

// skuStock is one SKU's warehouse stock, for the shop's item list. InStock is
// what's left once open requests ship.
type skuStock struct {
	InStock int `json:"in_stock"`
	Inbound int `json:"inbound"`
}

// catalogStock is the stock of every listed item's SKU and size SKUs, less what
// open requests hold, so the shop can say when one is backordered or sold out.
// Without the warehouse it's empty.
func (s *server) catalogStock(ctx context.Context, items []swag.Item) map[string]skuStock {
	out := map[string]skuStock{}
	skus, err := s.cachedSKUs(ctx)
	if err != nil {
		s.Log.Error("warehouse sku lookup failed", "err", err)
		return out
	}
	held, err := s.Store.HeldQuantities(ctx)
	if err != nil {
		s.Log.Error("held quantities lookup failed", "err", err)
	}
	for _, it := range items {
		if !it.Visible {
			continue
		}
		if len(it.Variants) > 0 {
			vskus := variantSKUs(it)
			totalHeld := 0
			for _, v := range it.Variants {
				st := theseus.ExactStockFor(skus, v.SKU)
				out[v.SKU] = skuStock{st.InStock - held[v.SKU], st.Inbound}
				totalHeld += held[v.SKU]
			}
			if !slices.Contains(vskus, it.SKU) {
				st := theseus.ExactStockFor(skus, vskus...)
				out[it.SKU] = skuStock{st.InStock - totalHeld, st.Inbound}
			}
		} else {
			st := theseus.StockFor(skus, it.SKU)
			out[it.SKU] = skuStock{st.InStock - held[it.SKU], st.Inbound}
		}
	}
	return out
}

// skuStockMap converts warehouse SKUs minus open holds into the per-SKU stock
// maps used by swag.ResolveFallbackLines and swag.Validate. Variant lookups
// always match exact SKUs so parent prefixes like Swa/Shirt/HHw never include
// Swa/Shirt/HHw/Prm/*.
func skuStockMap(skus []theseus.SKU, held map[string]int, items []swag.Item) (map[string]swag.SKUStock, map[string]int) {
	stock := map[string]swag.SKUStock{}
	avail := map[string]int{}
	for _, it := range items {
		if !it.Visible {
			continue
		}
		if len(it.Variants) > 0 {
			for _, v := range it.Variants {
				st := theseus.ExactStockFor(skus, v.SKU)
				free := st.InStock - held[v.SKU]
				stock[v.SKU] = swag.SKUStock{Free: free, Inbound: st.Inbound}
				avail[v.SKU] = free
			}
		} else {
			st := theseus.StockFor(skus, it.SKU)
			free := st.InStock - held[it.SKU]
			stock[it.SKU] = swag.SKUStock{Free: free, Inbound: st.Inbound}
			avail[it.SKU] = free
		}
	}
	return stock, avail
}

func variantSKUs(it swag.Item) []string {
	var out []string
	for _, v := range it.Variants {
		out = append(out, v.SKU)
	}
	return out
}

// unitCosts is the warehouse's unit cost of each SKU, in dollars. Without the
// warehouse it's empty, so every SKU just shows as unpriced.
func (s *server) unitCosts(ctx context.Context) map[string]float64 {
	unit := map[string]float64{}
	skus, err := s.cachedSKUs(ctx)
	if err != nil {
		s.Log.Error("warehouse sku lookup failed", "err", err)
		return unit
	}
	for _, k := range skus {
		if c, err := strconv.ParseFloat(k.UnitCost, 64); err == nil {
			unit[k.SKU] = c
		}
	}
	return unit
}

// shippingSummary is the typical delivery time in the US and abroad, and the
// typical international fee, for the shop's intro. "Typical" is a half-pound
// parcel, about what Asendia usually carries for us.
func (s *server) shippingSummary(w http.ResponseWriter, r *http.Request) {
	h, err := s.shippingHistory(r.Context())
	if err != nil {
		s.serverErr(w, err)
		return
	}
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.serverErr(w, err)
		return
	}
	parcel := swag.Packing{Package: swag.Package{Name: "Bubble mailer", Class: swag.ClassParcel}, ContentsOz: 8, WeightOz: 9}
	us := h.Estimate("US", parcel, s.Now())
	intl := h.Estimate("", parcel, s.Now())
	_, intl.FeeCents = swag.InitialStatus(st, "", intl)
	admin := s.isAdmin(r)
	writeJSON(w, http.StatusOK, map[string]any{"us": forViewer(us, admin), "international": forViewer(intl, admin)})
}

// withEstimates adds delivery estimates to requests still waiting to ship, and
// for admins what each costs Hack Club to send. Shipped requests get their
// cost too, from the warehouse's charges where it has given them (coster).
func (s *server) withEstimates(ctx context.Context, views []requestView, admin bool) error {
	var cat map[int64]swag.Item
	var h *swag.History
	var unit map[string]float64
	var cost func(*store.Request) shippedCost
	loadBase := func() error {
		if cat != nil {
			return nil
		}
		items, err := s.Store.ListItems(ctx, false)
		if err != nil {
			return err
		}
		cat = map[int64]swag.Item{}
		for _, it := range items {
			cat[it.ID] = it
		}
		h, err = s.shippingHistory(ctx)
		return err
	}
	for i, v := range views {
		if admin && v.Status == swag.StatusDispatched {
			if cost == nil {
				if err := loadBase(); err != nil {
					return err
				}
				if unit == nil {
					unit = s.unitCosts(ctx)
				}
				cost = costerFrom(cat, h, unit)
			}
			c := cost(v.Request)
			views[i].Costs, views[i].CostsActual = &c.Costs, c.Actual
			continue
		}
		if v.Source != "app" || (v.Status != swag.StatusPending && v.Status != swag.StatusAwaitingPayment) {
			continue
		}
		if err := loadBase(); err != nil {
			return err
		}
		lines := make([]swag.Line, len(v.Lines))
		for j, l := range v.Lines {
			lines[j] = swag.Line{ItemID: l.ItemID, Quantity: l.Quantity, SKU: l.SKU}
		}
		// Requests made before the packing rules may not pack; skip those.
		p, err := swag.Pack(lines, cat, swag.IsInternational(v.Address.Country))
		if err != nil {
			continue
		}
		full := h.Estimate(v.Address.Country, p, s.Now())
		if s.waitsForRestock(ctx, lines, cat) {
			full = full.AfterRestock()
		}
		e := forViewer(full, admin)
		views[i].Estimate = &e
		if admin {
			if unit == nil {
				unit = s.unitCosts(ctx)
			}
			c := swag.CostToShip(shipment(lines, cat), unit, p, full)
			views[i].Costs = &c
		}
	}
	return nil
}
