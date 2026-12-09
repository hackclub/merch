// Multi-tier fallback chains (items.use_up_first): mirrors internal/swag/fallback.go.
// Non-staff (club, event, teacher, personal) see one unified row per chain with the
// union of sizes across tiers and an automatic stock waterfall (T_1 -> T_2 -> ... -> T_k).
// HQ staff (purpose === 'staff') see every tier individually and bypass the waterfall.

import { countText, stockErrors } from './backorder';
import { cartErrors, cartLines, pruneCart, pruneSizes, type Cart, type Sizes } from './cart';
import { forPurpose, itemsFor, offered } from './purpose';
import type { Item, Line, Purpose, SkuStock, Variant } from './types';

export type Stock = Record<string, SkuStock> | undefined;

export type ResolvedLine = {
	item_id: number;
	sku?: string;
	quantity: number;
	item: Item;
	size?: string;
	backordered?: boolean;
	tierIndex?: number;
	chainHeadId?: number;
};

export type ChainResolution = {
	head: Item;
	chain: Item[];
	lines: ResolvedLine[];
	errors: string[];
	usesFallback: boolean;
	multiTier: boolean;
};

export type FallbackResult = {
	lines: ResolvedLine[];
	errors: string[];
	resolved: boolean;
	splits: number;
	tierIds: number[];
	byChain: Record<number, ChainResolution>;
};

const stockKnown = (stock: Stock): stock is Record<string, SkuStock> => !!stock && Object.keys(stock).length > 0;

export const canonicalSize = (label: string): string => label.trim().toLowerCase();

const APPAREL_RANK: Record<string, number> = {
	xs: 0,
	s: 1,
	m: 2,
	l: 3,
	xl: 4,
	xxl: 5,
	'2xl': 5,
	'3xl': 6,
	'4xl': 7
};

const sizeRank = (label: string): number => APPAREL_RANK[canonicalSize(label)] ?? Number.POSITIVE_INFINITY;

/**
 * Builds maximal ordered linear fallback chains [T_1, T_2, ..., T_k] (k >= 2)
 * from items.use_up_first among visible items offered for purpose.
 * Walks transparently past hidden or unoffered predecessors/middle tiers.
 * Mirrors swag.FallbackChains.
 */
export function fallbackChains(items: Item[], purpose: Purpose | ''): Item[][] {
	const byId = new Map<number, Item>();
	const active = new Map<number, Item>();
	const ids: number[] = [];

	for (const raw of items) {
		byId.set(raw.id, raw);
		if (raw.visible && offered(raw, purpose)) {
			active.set(raw.id, forPurpose(raw, purpose));
			ids.push(raw.id);
		}
	}
	ids.sort((a, b) => a - b);

	const predOf = new Map<number, number>();
	const nextOf = new Map<number, number>();

	for (const id of ids) {
		const it = active.get(id)!;
		const seen = new Set<number>([id]);
		let cur = it.use_up_first ?? null;
		while (cur != null) {
			if (seen.has(cur)) break;
			seen.add(cur);
			if (active.has(cur)) {
				predOf.set(id, cur);
				if (!nextOf.has(cur)) nextOf.set(cur, id);
				break;
			}
			const parent = byId.get(cur);
			if (!parent) break;
			cur = parent.use_up_first ?? null;
		}
	}

	const chains: Item[][] = [];
	for (const id of ids) {
		if (predOf.has(id) || !nextOf.has(id)) continue;
		const chain: Item[] = [];
		const seen = new Set<number>();
		let cur: number | undefined = id;
		while (cur != null && !seen.has(cur)) {
			seen.add(cur);
			const item = active.get(cur);
			if (item) chain.push(item);
			cur = nextOf.get(cur);
		}
		if (chain.length >= 2) chains.push(chain);
	}
	return chains;
}

/** Finds the active fallback chain containing `item` for `purpose`, or null. */
export function findItemChain(item: Item, items: Item[], purpose: Purpose | ''): Item[] | null {
	if (purpose === 'staff') return null;
	return fallbackChains(items, purpose).find((c) => c.some((t) => t.id === item.id)) ?? null;
}

/**
 * Union of sizes across all tiers in a chain, sorted in canonical apparel order
 * (XS, S, M, L, XL, XXL/2XL, 3XL, 4XL), then any other labels in tier discovery order.
 */
export function chainVariants(chain: Item[]): Variant[] {
	const seen = new Map<string, { variant: Variant; order: number }>();
	let order = 0;
	for (const tier of chain) {
		for (const v of tier.variants) {
			const key = canonicalSize(v.label);
			if (!seen.has(key)) {
				seen.set(key, { variant: v, order: order++ });
			}
		}
	}
	return [...seen.values()]
		.sort((a, b) => sizeRank(a.variant.label) - sizeRank(b.variant.label) || a.order - b.order)
		.map((x) => x.variant);
}

function tierHasFreeStock(tier: Item, stock: Record<string, SkuStock>): boolean {
	const skus = tier.variants.length ? tier.variants.map((v) => v.sku) : [tier.sku];
	return skus.some((sku) => (stock[sku]?.in_stock ?? 0) > 0);
}

function chainMaxPerUser(chain: Item[]): number | null {
	let limit: number | null = null;
	for (const t of chain) {
		if (t.max_per_user != null && (limit == null || t.max_per_user < limit)) {
			limit = t.max_per_user;
		}
	}
	return limit;
}

/** Builds the unified display item for a multi-item chain (used for non-staff). */
export function unifyChainItem(chain: Item[], stock?: Stock): Item {
	const head = chain[0];
	const previewTier = (stockKnown(stock) ? chain.find((t) => tierHasFreeStock(t, stock)) : undefined) ?? head;
	const images = previewTier.images.length ? previewTier.images : head.images;
	const clip = previewTier.clip || head.clip;
	return {
		...head,
		variants: head.variants.length ? chainVariants(chain) : [],
		max_per_user: chainMaxPerUser(chain),
		allow_backorder: chain.some((t) => t.allow_backorder),
		images,
		clip
	};
}

/**
 * Items to render on the request form for `purpose`:
 * - HQ staff see every offered item individually (no collapsing).
 * - Non-staff see each multi-item fallback chain collapsed into one unified head item.
 */
export function displayItems(items: Item[], purpose: Purpose | '', stock?: Stock): Item[] {
	const offeredItems = itemsFor(items, purpose);
	if (purpose === 'staff') return offeredItems;

	const chains = fallbackChains(items, purpose);
	if (!chains.length) return offeredItems;

	const unifiedByHead = new Map<number, Item>();
	const collapsedMembers = new Set<number>();
	for (const chain of chains) {
		unifiedByHead.set(chain[0].id, unifyChainItem(chain, stock));
		for (const member of chain.slice(1)) collapsedMembers.add(member.id);
	}

	return offeredItems
		.filter((i) => !collapsedMembers.has(i.id))
		.map((i) => unifiedByHead.get(i.id) ?? i);
}

type TierCarrier = { tierIdx: number; item: Item; sku: string; label: string };

function resolveChainSize(chain: Item[], item: Item, sku: string | undefined): { key: string; label: string } | null {
	if (!chain[0].variants.length) {
		return { key: '', label: '' };
	}
	if (!sku) return null;
	const own = item.variants.find((v) => v.sku === sku);
	if (own) return { key: canonicalSize(own.label), label: own.label };
	for (const tier of chain) {
		const found = tier.variants.find((v) => v.sku === sku);
		if (found) return { key: canonicalSize(found.label), label: found.label };
	}
	return null;
}

function tiersCarryingSize(chain: Item[], sizeKey: string): TierCarrier[] {
	const out: TierCarrier[] = [];
	for (let ti = 0; ti < chain.length; ti++) {
		const tier = chain[ti];
		if (!tier.variants.length) {
			out.push({ tierIdx: ti, item: tier, sku: tier.sku, label: '' });
			continue;
		}
		const v = tier.variants.find((x) => canonicalSize(x.label) === sizeKey);
		if (v) out.push({ tierIdx: ti, item: tier, sku: v.sku, label: v.label });
	}
	return out;
}

function sameEffectiveLines(a: Line[], b: ResolvedLine[], byId: Map<number, Item>): boolean {
	if (a.length !== b.length) return false;
	const effSKU = (l: { item_id: number; sku?: string }) => l.sku || byId.get(l.item_id)?.sku || '';
	for (let i = 0; i < a.length; i++) {
		if (a[i].item_id !== b[i].item_id || a[i].quantity !== b[i].quantity || effSKU(a[i]) !== effSKU(b[i])) {
			return false;
		}
	}
	return true;
}

/**
 * Resolves request lines across multi-item fallback chains via a two-pass per-size
 * stock waterfall. Staff bypasses the chain and gets lines back unchanged.
 * Mirrors swag.ResolveFallbackLines 1-to-1.
 */
export function resolveFallbackLines(lines: Line[], items: Item[], stock: Stock, purpose: Purpose | ''): FallbackResult {
	const byId = new Map<number, Item>(items.map((i) => [i.id, forPurpose(i, purpose)]));
	const plainLine = (l: Line): ResolvedLine | null => {
		const item = byId.get(l.item_id);
		if (!item) return null;
		const size = l.sku ? item.variants.find((v) => v.sku === l.sku)?.label : undefined;
		return { item_id: l.item_id, sku: l.sku, quantity: l.quantity, item, size };
	};

	if (purpose === 'staff' || !lines.length) {
		return {
			lines: lines.map(plainLine).filter((x): x is ResolvedLine => x !== null),
			errors: [],
			resolved: false,
			splits: 0,
			tierIds: [],
			byChain: {}
		};
	}

	const chains = fallbackChains(items, purpose);
	if (!chains.length) {
		return {
			lines: lines.map(plainLine).filter((x): x is ResolvedLine => x !== null),
			errors: [],
			resolved: false,
			splits: 0,
			tierIds: [],
			byChain: {}
		};
	}

	const chainOf = new Map<number, number>();
	chains.forEach((chain, ci) => {
		for (const t of chain) chainOf.set(t.id, ci);
	});

	type Group = { qty: Map<string, number>; label: Map<string, string>; total: number };
	const groups = new Map<number, Group>();

	for (const l of lines) {
		const ci = chainOf.get(l.item_id);
		if (ci == null || l.quantity < 1) continue;
		const chain = chains[ci];
		const item = byId.get(l.item_id)!;
		const sz = resolveChainSize(chain, item, l.sku);
		if (!sz) continue;
		let g = groups.get(ci);
		if (!g) {
			g = { qty: new Map(), label: new Map(), total: 0 };
			groups.set(ci, g);
		}
		g.qty.set(sz.key, (g.qty.get(sz.key) ?? 0) + l.quantity);
		if (!g.label.has(sz.key)) g.label.set(sz.key, sz.label);
		g.total += l.quantity;
	}

	if (!groups.size) {
		return {
			lines: lines.map(plainLine).filter((x): x is ResolvedLine => x !== null),
			errors: [],
			resolved: false,
			splits: 0,
			tierIds: [],
			byChain: {}
		};
	}

	const resolvedByChain = new Map<number, ResolvedLine[]>();
	const byChain: Record<number, ChainResolution> = {};
	const allErrors: string[] = [];
	const tierIds: number[] = [];
	const tierSeen = new Set<number>();
	let splits = 0;

	const hasStock = stockKnown(stock);

	for (let ci = 0; ci < chains.length; ci++) {
		const g = groups.get(ci);
		if (!g) continue;
		const chain = chains[ci];
		const head = chain[0];
		const chainErrors: string[] = [];

		if (g.total > head.max_per_request) {
			chainErrors.push(`${head.name}: at most ${head.max_per_request} per request.`);
		}

		// Allocation table: tier index -> sku -> { qty, backordered }
		const alloc: Map<string, { qty: number; backordered: boolean }>[] = chain.map(() => new Map());
		const orderedSizes = head.variants.length
			? chainVariants(chain)
					.map((v) => canonicalSize(v.label))
					.filter((k) => (g.qty.get(k) ?? 0) > 0)
			: [''];

		for (const sizeKey of orderedSizes) {
			const qty = g.qty.get(sizeKey) ?? 0;
			if (qty <= 0) continue;
			const carrying = tiersCarryingSize(chain, sizeKey);
			if (!carrying.length) continue;
			const displayLabel = carrying[0].label || g.label.get(sizeKey) || '';

			const sizeTiers = new Set<number>();
			if (!hasStock) {
				const c = carrying[0];
				const prev = alloc[c.tierIdx].get(c.sku) ?? { qty: 0, backordered: false };
				alloc[c.tierIdx].set(c.sku, { qty: prev.qty + qty, backordered: prev.backordered });
				sizeTiers.add(c.tierIdx);
			} else {
				let rem = qty;
				// Pass 1: free stock waterfall T_1 -> T_2 -> ... -> T_k
				for (const c of carrying) {
					const free = stock[c.sku]?.in_stock ?? 0;
					if (free <= 0) continue;
					const take = Math.min(rem, free);
					const prev = alloc[c.tierIdx].get(c.sku) ?? { qty: 0, backordered: false };
					alloc[c.tierIdx].set(c.sku, { qty: prev.qty + take, backordered: prev.backordered });
					sizeTiers.add(c.tierIdx);
					rem -= take;
					if (rem === 0) break;
				}
				// Pass 2: backorder remainder on earliest carrying tier with allow_backorder && inbound > 0,
				// else earliest with allow_backorder, else out-of-stock error naming the pool and total free stock.
				if (rem > 0) {
					let boIdx = carrying.findIndex((c) => c.item.allow_backorder && (stock[c.sku]?.inbound ?? 0) > 0);
					if (boIdx < 0) boIdx = carrying.findIndex((c) => c.item.allow_backorder);
					if (boIdx < 0) {
						const totalFree = carrying.reduce((sum, c) => sum + Math.max(stock[c.sku]?.in_stock ?? 0, 0), 0);
						if (totalFree <= 0) {
							chainErrors.push(displayLabel ? `${head.name}: size ${displayLabel} is out of stock.` : `${head.name}: out of stock.`);
						} else {
							chainErrors.push(
								displayLabel
									? `${head.name}: only ${totalFree} left in size ${displayLabel}.`
									: `${head.name}: only ${totalFree} left.`
							);
						}
					} else {
						const c = carrying[boIdx];
						const prev = alloc[c.tierIdx].get(c.sku) ?? { qty: 0, backordered: false };
						alloc[c.tierIdx].set(c.sku, { qty: prev.qty + rem, backordered: true });
						sizeTiers.add(c.tierIdx);
					}
				}
			}
			if (sizeTiers.size >= 2) splits++;
		}

		// Emit concrete lines in deterministic tier + variant order.
		const out: ResolvedLine[] = [];
		const usedTierIndices = new Set<number>();
		for (let ti = 0; ti < chain.length; ti++) {
			const tier = chain[ti];
			if (!alloc[ti].size) continue;
			usedTierIndices.add(ti);
			if (!tierSeen.has(tier.id)) {
				tierSeen.add(tier.id);
				tierIds.push(tier.id);
			}
			if (tier.variants.length) {
				for (const v of tier.variants) {
					const entry = alloc[ti].get(v.sku);
					if (entry && entry.qty > 0) {
						out.push({
							item_id: tier.id,
							sku: v.sku,
							quantity: entry.qty,
							item: tier,
							size: v.label,
							backordered: entry.backordered,
							tierIndex: ti,
							chainHeadId: head.id
						});
					}
				}
			} else {
				const entry = alloc[ti].get(tier.sku);
				if (entry && entry.qty > 0) {
					out.push({
						item_id: tier.id,
						sku: tier.sku,
						quantity: entry.qty,
						item: tier,
						backordered: entry.backordered,
						tierIndex: ti,
						chainHeadId: head.id
					});
				}
			}
		}

		resolvedByChain.set(ci, out);
		byChain[head.id] = {
			head,
			chain,
			lines: out,
			errors: chainErrors,
			usesFallback: out.some((l) => (l.tierIndex ?? 0) > 0),
			multiTier: usedTierIndices.size >= 2
		};
		allErrors.push(...chainErrors);
	}

	const finalLines: ResolvedLine[] = [];
	const emitted = new Set<number>();
	for (const l of lines) {
		const ci = chainOf.get(l.item_id);
		if (ci == null) {
			const pl = plainLine(l);
			if (pl) finalLines.push(pl);
			continue;
		}
		if (!emitted.has(ci)) {
			emitted.add(ci);
			finalLines.push(...(resolvedByChain.get(ci) ?? []));
		}
	}

	return {
		lines: finalLines,
		errors: allErrors,
		resolved: !sameEffectiveLines(lines, finalLines, byId),
		splits,
		tierIds,
		byChain
	};
}

/**
 * Sizes that should be disabled/crossed out in SizeSteppers (can still lower if > 0):
 * - Non-staff unified row: only when 0 free across ALL carrying tiers AND none allow backorder.
 * - Staff & standalone items: when 0 free on that item AND !allow_backorder.
 */
export function disabledSizes(item: Item, items: Item[], stock: Stock, purpose: Purpose | ''): Set<string> {
	const out = new Set<string>();
	if (!stockKnown(stock) || !item.variants.length) return out;

	if (purpose !== 'staff') {
		const chain = fallbackChains(items, purpose).find((c) => c[0].id === item.id);
		if (chain) {
			for (const v of chainVariants(chain)) {
				const carrying = tiersCarryingSize(chain, canonicalSize(v.label));
				const anyFree = carrying.some((c) => (stock[c.sku]?.in_stock ?? 0) > 0);
				const anyBackorder = carrying.some((c) => c.item.allow_backorder);
				if (!anyFree && !anyBackorder) out.add(v.sku);
			}
			return out;
		}
	}

	if (item.allow_backorder) return out;
	for (const v of item.variants) {
		if ((stock[v.sku]?.in_stock ?? 0) <= 0) out.add(v.sku);
	}
	return out;
}

/**
 * Preserves and converts picked items when switching purpose (or normalizing on load):
 * - non-staff -> staff: maps unified pool quantities onto currently resolved concrete items.
 * - staff -> non-staff (or non-staff -> non-staff): merges any chain member quantities into the
 *   unified head (clamped to max_per_request) using canonical union variant SKUs.
 * - -> personal: prunes club_only items cleanly.
 */
export function switchPurposeCart(
	cart: Cart,
	sizes: Sizes,
	items: Item[],
	fromPurpose: Purpose | '',
	toPurpose: Purpose | '',
	stock?: Stock
): { cart: Cart; sizes: Sizes } {
	const targetDisplay = displayItems(items, toPurpose, stock);

	// Non-staff -> staff: expand unified chain selections into their resolved concrete items.
	if (fromPurpose !== 'staff' && toPurpose === 'staff') {
		const prevDisplay = displayItems(items, fromPurpose, stock);
		const rawLines = cartLines(cart, prevDisplay, sizes);
		const res = resolveFallbackLines(rawLines, items, stock, fromPurpose);

		const nextCart: Cart = {};
		const nextSizes: Sizes = {};
		for (const l of res.lines) {
			nextCart[l.item_id] = (nextCart[l.item_id] ?? 0) + l.quantity;
			if (l.item.variants.length && l.sku) {
				nextSizes[l.item_id] = { ...(nextSizes[l.item_id] ?? {}), [l.sku]: (nextSizes[l.item_id]?.[l.sku] ?? 0) + l.quantity };
			}
		}
		const prunedSizes = pruneSizes(nextSizes, targetDisplay);
		const prunedCart = pruneCart(nextCart, targetDisplay, prunedSizes);
		return { cart: prunedCart, sizes: prunedSizes };
	}

	// Target is non-staff: merge any picked chain members into the unified head.
	if (toPurpose !== 'staff') {
		const chains = fallbackChains(items, toPurpose);
		const nextCart: Cart = { ...cart };
		const nextSizes: Sizes = {};
		for (const [idStr, map] of Object.entries(sizes)) {
			nextSizes[Number(idStr)] = { ...map };
		}

		for (const chain of chains) {
			const head = chain[0];
			const memberIds = new Set(chain.map((t) => t.id));
			const hasAny = chain.some((t) => (nextCart[t.id] ?? 0) > 0 || Object.keys(nextSizes[t.id] ?? {}).length > 0);
			if (!hasAny) continue;

			if (head.variants.length) {
				const union = chainVariants(chain);
				const bySize = new Map<string, number>();
				for (const tier of chain) {
					const picked = nextSizes[tier.id] ?? {};
					for (const [sku, q] of Object.entries(picked)) {
						if (q <= 0) continue;
						const sz = resolveChainSize(chain, tier, sku);
						if (!sz) continue;
						bySize.set(sz.key, (bySize.get(sz.key) ?? 0) + q);
					}
					delete nextSizes[tier.id];
					delete nextCart[tier.id];
				}
				const mergedSizes: Record<string, number> = {};
				let remaining = head.max_per_request;
				let total = 0;
				for (const v of union) {
					const want = bySize.get(canonicalSize(v.label)) ?? 0;
					if (want <= 0 || remaining <= 0) continue;
					const take = Math.min(want, remaining);
					mergedSizes[v.sku] = take;
					remaining -= take;
					total += take;
				}
				if (total > 0) {
					nextSizes[head.id] = mergedSizes;
					nextCart[head.id] = total;
				}
			} else {
				let total = 0;
				for (const id of memberIds) {
					total += nextCart[id] ?? 0;
					delete nextCart[id];
				}
				if (total > 0) {
					nextCart[head.id] = Math.min(total, head.max_per_request);
				}
			}
		}

		const prunedSizes = pruneSizes(nextSizes, targetDisplay);
		const prunedCart = pruneCart(nextCart, targetDisplay, prunedSizes);
		return { cart: prunedCart, sizes: prunedSizes };
	}

	// Staff -> staff: simply prune against staff display items.
	const prunedSizes = pruneSizes(sizes, targetDisplay);
	const prunedCart = pruneCart(cart, targetDisplay, prunedSizes);
	return { cart: prunedCart, sizes: prunedSizes };
}

/**
 * Calm pre-pick note under a unified chain's title explaining the automatic priority.
 * Only shown for non-staff while tier 1 still has free stock in at least one size;
 * disappears automatically once tier 1 is out of stock everywhere.
 */
export function chainPriorityNote(item: Item, items: Item[], stock: Stock, purpose: Purpose | ''): string {
	if (purpose === 'staff') return '';
	const chain = fallbackChains(items, purpose).find((c) => c[0].id === item.id);
	if (!chain) return '';
	const [first, second] = chain;
	if (stockKnown(stock) && !tierHasFreeStock(first, stock)) return '';
	if (first.variants.length) {
		return `${first.name} ships first while in stock; out-of-stock sizes get the ${second.name}.`;
	}
	return `${first.name} ships first while in stock; once it runs out, we send the ${second.name}.`;
}

/**
 * Crisp inline fulfillment summary shown when a unified chain resolves to multiple tiers
 * or falls back to a later tier (e.g. "Sending: 2 × Hack Club T-Shirt (S), 3 × Hack Club Heidi T-Shirt (M)").
 */
export function chainBreakdownText(res: ChainResolution | undefined): string {
	if (!res || !res.lines.length || (!res.multiTier && !res.usesFallback)) return '';
	const parts = res.lines.map((l) => `${l.quantity} × ${l.item.name}${l.size ? ` (${l.size})` : ''}`);
	return `Sending: ${parts.join(', ')}`;
}

/** Backorder notice for resolved lines in a unified chain. */
export function chainBackorderNote(res: ChainResolution | undefined, stock: Stock): string {
	if (!res || !stockKnown(stock)) return '';
	for (const l of res.lines) {
		if (!l.item.allow_backorder) continue;
		const st = stock[l.sku ?? l.item.sku];
		if (!st || st.in_stock >= l.quantity || st.inbound <= 0) continue;
		return `${countText(st.inbound)}${l.size ? ` size ${l.size}` : ''} are inbound to Hack Club HQ. Your package will ship on arrival.`;
	}
	return '';
}

/** Short-stock or sold-out notice for a unified chain row. */
export function chainShortNote(
	item: Item,
	chain: Item[] | undefined,
	res: ChainResolution | undefined,
	stock: Stock,
	cart: Cart
): string {
	if (!chain || !stockKnown(stock)) return '';
	if (cart[item.id]) {
		const err = res?.errors[0];
		if (!err) return '';
		const prefix = `${item.name}: `;
		const msg = err.startsWith(prefix) ? err.slice(prefix.length) : err;
		return msg ? `${msg[0].toUpperCase()}${msg.slice(1)}` : '';
	}
	return chainSoldOut(chain, stock) ? 'Out of stock.' : '';
}

/** A unified chain row is sold out when no tier has free stock in any size and none can be backordered. */
export function chainSoldOut(chain: Item[], stock: Stock): boolean {
	if (!stockKnown(stock) || chain.some((t) => t.allow_backorder)) return false;
	return !chain.some((t) => tierHasFreeStock(t, stock));
}

/**
 * Read-only fallback chain preview for the Admin Items tab (walks all items including hidden).
 * Example: "Fallback order: 1. Hack Club T-Shirt → 2. Hack Club Heidi T-Shirt → 3. Hack Club Heidi T-Shirt (Premium)"
 */
export function adminChainPreview(item: Item, allItems: Item[]): string {
	const byId = new Map<number, Item>(allItems.map((i) => [i.id, i]));
	const nextOf = new Map<number, number>();
	const sorted = [...allItems].sort((a, b) => a.id - b.id);
	for (const it of sorted) {
		if (it.use_up_first != null && byId.has(it.use_up_first) && it.use_up_first !== it.id) {
			if (!nextOf.has(it.use_up_first)) nextOf.set(it.use_up_first, it.id);
		}
	}

	// Walk back to head of this item's chain.
	let head = item;
	const backSeen = new Set<number>([item.id]);
	while (head.use_up_first != null && byId.has(head.use_up_first) && !backSeen.has(head.use_up_first)) {
		backSeen.add(head.use_up_first);
		head = byId.get(head.use_up_first)!;
	}

	// Walk forward from head.
	const chain: Item[] = [];
	const fwdSeen = new Set<number>();
	let cur: Item | undefined = head;
	while (cur && !fwdSeen.has(cur.id)) {
		fwdSeen.add(cur.id);
		chain.push(cur);
		const nxt = nextOf.get(cur.id);
		cur = nxt != null ? byId.get(nxt) : undefined;
	}

	if (chain.length < 2) return '';
	const labels = chain.map((t, i) => `${i + 1}. ${t.name}${t.visible ? '' : ' (hidden)'}`);
	return `Fallback order: ${labels.join(' → ')}`;
}

/**
 * Combined cart & stock errors for Submit validation, using waterfall resolution
 * for chain items (non-staff) and direct stock checks for standalone/staff items.
 */
export function requestProblems(
	cart: Cart,
	sizes: Sizes,
	items: Item[],
	stock: Stock,
	purpose: Purpose | '',
	resolved?: FallbackResult
): string[] {
	const shown = displayItems(items, purpose, stock);
	const res = resolved ?? resolveFallbackLines(cartLines(cart, shown, sizes), items, stock, purpose);
	const chainHeadIds = new Set(Object.keys(res.byChain).map(Number));
	const nonChainShown = shown.filter((i) => !chainHeadIds.has(i.id));
	return [...cartErrors(cart, shown, sizes), ...stockErrors(cart, nonChainShown, sizes, stock), ...res.errors];
}

