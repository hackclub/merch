package swag

import (
	"fmt"
	"slices"
	"strings"
)

// SKUStock is the warehouse's available stock for one SKU: Free is in_stock
// minus open holds (may be negative when backordered), and Inbound is units on
// order.
type SKUStock struct {
	Free    int
	Inbound int
}

// FallbackResolution holds the resolved concrete lines and metadata from
// ResolveFallbackLines for usage analytics.
type FallbackResolution struct {
	Lines    []Line
	Resolved bool    // true when lines were rerouted or split across a fallback chain
	Splits   int     // number of (chain, size) groups split across >= 2 tiers
	TierIDs  []int64 // distinct item IDs used in resolved chain lines, in tier order
}

// FallbackChains builds maximal ordered linear chains [T_1, T_2, ..., T_k]
// (k >= 2) from items.use_up_first among visible items offered for purpose p.
// Hidden or unoffered predecessors are skipped transparently so if T_1 is
// hidden, T_2 becomes the head of [T_2, T_3].
func FallbackChains(cat map[int64]Item, p Purpose) [][]Item {
	active := map[int64]Item{}
	var ids []int64
	for id, it := range cat {
		if it.Visible && it.Offered(p) {
			active[id] = it
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	// Map each active item to its nearest active ancestor (walking past hidden
	// or unoffered items, guarding against cycles).
	predOf := map[int64]int64{}
	nextOf := map[int64]int64{}
	for _, id := range ids {
		it := active[id]
		seen := map[int64]bool{id: true}
		cur := it.UseUpFirst
		for cur != nil {
			cid := *cur
			if seen[cid] {
				break
			}
			seen[cid] = true
			if _, ok := active[cid]; ok {
				predOf[id] = cid
				if _, taken := nextOf[cid]; !taken {
					nextOf[cid] = id
				}
				break
			}
			parent, ok := cat[cid]
			if !ok {
				break
			}
			cur = parent.UseUpFirst
		}
	}

	var chains [][]Item
	for _, id := range ids {
		if predOf[id] != 0 || nextOf[id] == 0 {
			continue
		}
		var chain []Item
		seen := map[int64]bool{}
		for cur := id; cur != 0 && !seen[cur]; cur = nextOf[cur] {
			seen[cur] = true
			chain = append(chain, active[cur])
		}
		if len(chain) >= 2 {
			chains = append(chains, chain)
		}
	}
	return chains
}

// ResolveFallbackLines resolves any request lines belonging to a multi-item
// use_up_first chain into concrete per-tier lines by per-size stock waterfall.
// Staff (PurposeStaff) bypasses the chain and returns lines unchanged.
// When stock is nil (warehouse unreachable), quantities go to the earliest tier
// carrying the requested size.
func ResolveFallbackLines(lines []Line, cat map[int64]Item, stock map[string]SKUStock, purpose Purpose, prior map[int64]int) (FallbackResolution, error) {
	if purpose == PurposeStaff || len(lines) == 0 {
		return FallbackResolution{Lines: slices.Clone(lines)}, nil
	}
	chains := FallbackChains(cat, purpose)
	if len(chains) == 0 {
		return FallbackResolution{Lines: slices.Clone(lines)}, nil
	}
	chainOf := map[int64]int{}
	for ci, chain := range chains {
		for _, it := range chain {
			chainOf[it.ID] = ci
		}
	}

	type group struct {
		firstPos int
		qty      map[string]int    // canonical lower-case size key -> total qty
		label    map[string]string // canonical lower-case size key -> display label
		total    int
	}
	groups := map[int]*group{}
	for idx, l := range lines {
		ci, inChain := chainOf[l.ItemID]
		if !inChain {
			continue
		}
		if l.Quantity < 1 {
			return FallbackResolution{}, ErrBadQuantity
		}
		chain := chains[ci]
		it := cat[l.ItemID]
		sizeKey, sizeLabel, err := resolveChainSize(chain, it, l.SKU)
		if err != nil {
			return FallbackResolution{}, err
		}
		g := groups[ci]
		if g == nil {
			g = &group{firstPos: idx, qty: map[string]int{}, label: map[string]string{}}
			groups[ci] = g
		}
		g.qty[sizeKey] += l.Quantity
		if _, ok := g.label[sizeKey]; !ok {
			g.label[sizeKey] = sizeLabel
		}
		g.total += l.Quantity
	}
	if len(groups) == 0 {
		return FallbackResolution{Lines: slices.Clone(lines)}, nil
	}

	resolvedByChain := map[int][]Line{}
	var res FallbackResolution
	tierSeen := map[int64]bool{}

	for ci, chain := range chains {
		g := groups[ci]
		if g == nil {
			continue
		}
		head := chain[0]
		if most := head.MaxFor(purpose); g.total > most {
			return FallbackResolution{}, fmt.Errorf("%w: at most %d %s per request", ErrItemLimit, most, head.Name)
		}
		if userCap, ok := chainMaxPerUser(chain); ok {
			priorSum := 0
			for _, t := range chain {
				priorSum += prior[t.ID]
			}
			if priorSum+g.total > userCap {
				return FallbackResolution{}, fmt.Errorf("%w: at most %d %s per person", ErrItemLimit, userCap, head.Name)
			}
		}

		// Allocation table: tier index -> sku -> quantity.
		alloc := make([]map[string]int, len(chain))
		for i := range alloc {
			alloc[i] = map[string]int{}
		}

		for _, sizeKey := range orderedChainSizes(chain, g.qty) {
			qty := g.qty[sizeKey]
			carrying := tiersCarryingSize(chain, sizeKey)
			if len(carrying) == 0 {
				return FallbackResolution{}, fmt.Errorf("%w for %s", ErrBadVariant, head.Name)
			}
			displayLabel := carrying[0].label
			if displayLabel == "" {
				displayLabel = g.label[sizeKey]
			}

			sizeTiers := map[int]bool{}
			if stock == nil {
				c := carrying[0]
				alloc[c.tierIdx][c.sku] += qty
				sizeTiers[c.tierIdx] = true
			} else {
				rem := qty
				// Pass 1: in-stock waterfall T_1 -> T_2 -> ... -> T_k.
				for _, c := range carrying {
					free := stock[c.sku].Free
					if free <= 0 {
						continue
					}
					take := min(rem, free)
					alloc[c.tierIdx][c.sku] += take
					sizeTiers[c.tierIdx] = true
					rem -= take
					if rem == 0 {
						break
					}
				}
				// Pass 2: backorder remainder, preferring earliest carrying tier with
				// AllowBackorder && Inbound > 0, else earliest with AllowBackorder.
				if rem > 0 {
					boIdx := -1
					for i, c := range carrying {
						if c.item.AllowBackorder && stock[c.sku].Inbound > 0 {
							boIdx = i
							break
						}
					}
					if boIdx < 0 {
						for i, c := range carrying {
							if c.item.AllowBackorder {
								boIdx = i
								break
							}
						}
					}
					if boIdx < 0 {
						totalFree := 0
						for _, c := range carrying {
							if f := stock[c.sku].Free; f > 0 {
								totalFree += f
							}
						}
						name := head.Name
						if displayLabel != "" {
							name = head.Name + " size " + displayLabel
						}
						if totalFree <= 0 {
							return FallbackResolution{}, fmt.Errorf("%w: %s", ErrOutOfStock, name)
						}
						return FallbackResolution{}, fmt.Errorf("%w: only %d %s left", ErrOutOfStock, totalFree, name)
					}
					c := carrying[boIdx]
					alloc[c.tierIdx][c.sku] += rem
					sizeTiers[c.tierIdx] = true
				}
			}
			if len(sizeTiers) >= 2 {
				res.Splits++
			}
		}

		// Emit concrete lines in deterministic tier + variant order.
		var out []Line
		for ti, tier := range chain {
			if len(alloc[ti]) == 0 {
				continue
			}
			if !tierSeen[tier.ID] {
				tierSeen[tier.ID] = true
				res.TierIDs = append(res.TierIDs, tier.ID)
			}
			if len(tier.Variants) > 0 {
				for _, v := range tier.Variants {
					if q := alloc[ti][v.SKU]; q > 0 {
						out = append(out, Line{ItemID: tier.ID, SKU: v.SKU, Quantity: q})
					}
				}
			} else if q := alloc[ti][tier.SKU]; q > 0 {
				out = append(out, Line{ItemID: tier.ID, SKU: tier.SKU, Quantity: q})
			}
		}
		resolvedByChain[ci] = out
	}

	// Reassemble output: non-chain lines stay in place, and each chain's resolved
	// lines appear at the position of its first input line.
	emitted := map[int]bool{}
	for _, l := range lines {
		ci, inChain := chainOf[l.ItemID]
		if !inChain {
			res.Lines = append(res.Lines, l)
			continue
		}
		if !emitted[ci] {
			emitted[ci] = true
			res.Lines = append(res.Lines, resolvedByChain[ci]...)
		}
	}

	res.Resolved = !sameEffectiveLines(lines, res.Lines, cat)
	return res, nil
}

type tierCarrier struct {
	tierIdx int
	item    Item
	sku     string
	label   string
}

func resolveChainSize(chain []Item, it Item, sku string) (string, string, error) {
	if len(chain[0].Variants) == 0 {
		if sku != "" && sku != it.SKU {
			return "", "", fmt.Errorf("%w: %s doesn't come in sizes", ErrBadVariant, it.Name)
		}
		return "", "", nil
	}
	if v, ok := it.Variant(sku); ok {
		return canonicalSize(v.Label), v.Label, nil
	}
	for _, t := range chain {
		if v, ok := t.Variant(sku); ok {
			return canonicalSize(v.Label), v.Label, nil
		}
	}
	return "", "", fmt.Errorf("%w for %s", ErrBadVariant, it.Name)
}

func canonicalSize(label string) string {
	return strings.ToLower(strings.TrimSpace(label))
}

func orderedChainSizes(chain []Item, wanted map[string]int) []string {
	if len(chain[0].Variants) == 0 {
		return []string{""}
	}
	seen := map[string]bool{}
	var order []string
	for _, tier := range chain {
		for _, v := range tier.Variants {
			k := canonicalSize(v.Label)
			if wanted[k] > 0 && !seen[k] {
				seen[k] = true
				order = append(order, k)
			}
		}
	}
	return order
}

func tiersCarryingSize(chain []Item, sizeKey string) []tierCarrier {
	var out []tierCarrier
	for ti, tier := range chain {
		if len(tier.Variants) == 0 {
			out = append(out, tierCarrier{tierIdx: ti, item: tier, sku: tier.SKU})
			continue
		}
		for _, v := range tier.Variants {
			if canonicalSize(v.Label) == sizeKey {
				out = append(out, tierCarrier{tierIdx: ti, item: tier, sku: v.SKU, label: v.Label})
				break
			}
		}
	}
	return out
}

func chainMaxPerUser(chain []Item) (int, bool) {
	found := false
	limit := 0
	for _, t := range chain {
		if t.MaxPerUser != nil {
			if !found || *t.MaxPerUser < limit {
				limit = *t.MaxPerUser
				found = true
			}
		}
	}
	return limit, found
}

func sameEffectiveLines(a, b []Line, cat map[int64]Item) bool {
	if len(a) != len(b) {
		return false
	}
	effSKU := func(l Line) string {
		if l.SKU != "" {
			return l.SKU
		}
		return cat[l.ItemID].SKU
	}
	for i := range a {
		if a[i].ItemID != b[i].ItemID || a[i].Quantity != b[i].Quantity || effSKU(a[i]) != effSKU(b[i]) {
			return false
		}
	}
	return true
}

// validateChains checks combined chain limits and waterfall invariants in
// Validate for non-staff requests.
func validateChains(in ValidateInput) error {
	if in.Purpose == PurposeStaff {
		return nil
	}
	chains := FallbackChains(in.Catalog, in.Purpose)
	if len(chains) == 0 {
		return nil
	}
	chainOf := map[int64]int{}
	for ci, chain := range chains {
		for _, it := range chain {
			chainOf[it.ID] = ci
		}
	}

	chainTotal := map[int]int{}
	takenBySKU := map[string]int{}
	for _, l := range in.Lines {
		ci, ok := chainOf[l.ItemID]
		if !ok {
			continue
		}
		chainTotal[ci] += l.Quantity
		sku := l.SKU
		if sku == "" {
			sku = in.Catalog[l.ItemID].SKU
		}
		takenBySKU[sku] += l.Quantity
	}

	for ci, total := range chainTotal {
		chain := chains[ci]
		head := chain[0]
		if most := head.MaxFor(in.Purpose); total > most {
			return fmt.Errorf("%w: at most %d %s per request", ErrItemLimit, most, head.Name)
		}
		if userCap, ok := chainMaxPerUser(chain); ok {
			priorSum := 0
			for _, t := range chain {
				priorSum += in.PriorQuantities[t.ID]
			}
			if priorSum+total > userCap {
				return fmt.Errorf("%w: at most %d %s per person", ErrItemLimit, userCap, head.Name)
			}
		}
		if total < head.MinPerRequest {
			return fmt.Errorf("%w: at least %d %s per request", ErrBadQuantity, head.MinPerRequest, head.Name)
		}
		if in.Available == nil {
			continue
		}
		// Check waterfall invariants per size carried in this chain:
		// 1. No later tier takes qty while an earlier tier has unconsumed free stock.
		// 2. No tier backorders (taken > max(free, 0)) while any tier in the chain
		//    carrying that size still has unconsumed free stock.
		sizes := map[string]int{}
		for _, l := range in.Lines {
			if chainOf[l.ItemID] != ci {
				continue
			}
			sk, _, err := resolveChainSize(chain, in.Catalog[l.ItemID], l.SKU)
			if err == nil {
				sizes[sk] += l.Quantity
			}
		}
		for _, sk := range orderedChainSizes(chain, sizes) {
			carrying := tiersCarryingSize(chain, sk)
			for j, later := range carrying {
				if takenBySKU[later.sku] == 0 {
					continue
				}
				for i := 0; i < j; i++ {
					earlier := carrying[i]
					unconsumed := in.Available[earlier.sku] - takenBySKU[earlier.sku]
					if unconsumed > 0 {
						if earlier.label != "" {
							return fmt.Errorf("%w: %s still has size %s, so request that instead", ErrUseUpFirst, earlier.item.Name, earlier.label)
						}
						return fmt.Errorf("%w: %s is still in stock, so request that instead", ErrUseUpFirst, earlier.item.Name)
					}
				}
				if takenBySKU[later.sku] > max(in.Available[later.sku], 0) {
					for _, other := range carrying {
						if other.sku == later.sku {
							continue
						}
						if in.Available[other.sku]-takenBySKU[other.sku] > 0 {
							if other.label != "" {
								return fmt.Errorf("%w: %s still has size %s, so request that instead", ErrUseUpFirst, other.item.Name, other.label)
							}
							return fmt.Errorf("%w: %s is still in stock, so request that instead", ErrUseUpFirst, other.item.Name)
						}
					}
				}
			}
		}
	}
	return nil
}
