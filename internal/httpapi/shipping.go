package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hackclub/merch/internal/store"
	"github.com/hackclub/merch/internal/swag"
	"github.com/hackclub/merch/internal/theseus"
)

// historyTTL bounds how often estimates reload shipping history (it changes
// only when someone runs cmd/shiphistory load).
const historyTTL = time.Hour

type historyCache struct {
	mu sync.Mutex
	h  *swag.History
	at time.Time
}

// shippingHistory is past shipments, indexed once per load so each estimate
// is a lookup, not a scan of every row (the pod has a tenth of a CPU).
func (s *server) shippingHistory(ctx context.Context) (*swag.History, error) {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	if s.history.h != nil && s.Now().Sub(s.history.at) < historyTTL {
		return s.history.h, nil
	}
	rows, err := s.Store.ShippingHistory(ctx)
	if err != nil {
		return nil, err
	}
	s.history.h, s.history.at = swag.NewHistory(rows), s.Now()
	return s.history.h, nil
}

// warm loads the shipping history ahead of the first visitor; a new pod
// otherwise makes them wait 1-5 s for it.
func (s *server) warm(ctx context.Context) {
	start := time.Now()
	if _, err := s.shippingHistory(ctx); err != nil {
		s.Log.Error("warming shipping history failed", "err", err)
		return
	}
	s.Log.Info("warmed shipping history", "ms", time.Since(start).Milliseconds())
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
			st := theseus.ExactStockFor(skus, vskus...)
			out[it.SKU] = skuStock{st.InStock - totalHeld, st.Inbound}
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

// availableStock is how many of each listed SKU requests can still take
// (swag.ValidateInput.Available); nil without the warehouse.
func (s *server) availableStock(ctx context.Context, items []swag.Item) map[string]int {
	stock := s.catalogStock(ctx, items)
	if len(stock) == 0 {
		return nil
	}
	out := map[string]int{}
	for sku, st := range stock {
		out[sku] = st.InStock
	}
	return out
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
	for i, v := range views {
		if admin && v.Status == swag.StatusDispatched {
			if cost == nil {
				var err error
				if cost, err = s.coster(ctx); err != nil {
					return err
				}
			}
			c := cost(v.Request)
			views[i].Costs, views[i].CostsActual = &c.Costs, c.Actual
			continue
		}
		if v.Source != "app" || (v.Status != swag.StatusPending && v.Status != swag.StatusAwaitingPayment) {
			continue
		}
		if cat == nil {
			items, err := s.Store.ListItems(ctx, false)
			if err != nil {
				return err
			}
			cat = map[int64]swag.Item{}
			for _, it := range items {
				cat[it.ID] = it
			}
			if h, err = s.shippingHistory(ctx); err != nil {
				return err
			}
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
