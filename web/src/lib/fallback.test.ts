import { describe, expect, it } from 'vitest';
import {
	adminChainPreview,
	chainBackorderNote,
	chainBreakdownText,
	chainPriorityNote,
	chainShortNote,
	chainSoldOut,
	chainVariants,
	disabledSizes,
	displayItems,
	fallbackChains,
	findItemChain,
	requestProblems,
	resolveFallbackLines,
	switchPurposeCart
} from './fallback';
import type { Item, SkuStock } from './types';

function makeItem(overrides: Partial<Item> & { id: number; name: string; sku: string }): Item {
	return {
		description: '',
		images: [],
		visible: true,
		sort_order: overrides.id,
		max_per_request: 15,
		staff_max_per_request: null,
		min_per_request: 1,
		quick_picks: [],
		max_per_user: null,
		width_in: null,
		height_in: null,
		variants: [],
		finish: '',
		thickness_in: null,
		weight_oz: null,
		photos: [],
		print_files: [],
		packs: '',
		binding: '',
		pages: [],
		ships_with: [],
		club_only: true,
		staff_only: false,
		model: '',
		allow_backorder: false,
		use_up_first: null,
		clip: '',
		...overrides
	};
}

const oldShirt = makeItem({
	id: 603,
	name: 'Hack Club T-Shirt',
	sku: 'Swa/Shirt/HC',
	images: ['old-front.jpg'],
	allow_backorder: false,
	variants: [
		{ label: 'S', sku: 'Swa/Shirt/HC/S', weight_oz: 5.5 },
		{ label: 'M', sku: 'Swa/Shirt/HC/M', weight_oz: 6.0 },
		{ label: 'L', sku: 'Swa/Shirt/HC/L', weight_oz: 6.6 },
		{ label: 'XL', sku: 'Swa/Shirt/HC/XL', weight_oz: 6.9 }
	]
});

const heidiShirt = makeItem({
	id: 970,
	name: 'Hack Club Heidi T-Shirt',
	sku: 'Swa/Shirt/HHw',
	images: ['heidi-front.jpg'],
	allow_backorder: false,
	use_up_first: 603,
	variants: [
		{ label: 'S', sku: 'Swa/Shirt/HHw/S', weight_oz: 6.0 },
		{ label: 'M', sku: 'Swa/Shirt/HHw/M', weight_oz: 6.5 },
		{ label: 'L', sku: 'Swa/Shirt/HHw/L', weight_oz: 7.0 },
		{ label: 'XL', sku: 'Swa/Shirt/HHw/XL', weight_oz: 7.5 },
		{ label: 'XXL', sku: 'Swa/Shirt/HHw/XXL', weight_oz: 8.0 },
		{ label: '3XL', sku: 'Swa/Shirt/HHw/3XL', weight_oz: 8.5 }
	]
});

const premiumShirt = makeItem({
	id: 980,
	name: 'Hack Club Heidi T-Shirt (Premium)',
	sku: 'Swa/Shirt/HHw/Prm',
	images: ['heidi-front.jpg'],
	allow_backorder: true,
	use_up_first: 970,
	variants: [
		{ label: 'S', sku: 'Swa/Shirt/HHw/Prm/S', weight_oz: 7.0 },
		{ label: 'M', sku: 'Swa/Shirt/HHw/Prm/M', weight_oz: 7.5 },
		{ label: 'L', sku: 'Swa/Shirt/HHw/Prm/L', weight_oz: 8.0 },
		{ label: 'XL', sku: 'Swa/Shirt/HHw/Prm/XL', weight_oz: 8.5 },
		{ label: 'XXL', sku: 'Swa/Shirt/HHw/Prm/XXL', weight_oz: 9.0 }
	]
});

const pin = makeItem({
	id: 10,
	name: 'Hack Club Enamel Pin',
	sku: 'Swa/Pin/HC',
	club_only: false,
	max_per_request: 10
});

const plushie = makeItem({
	id: 20,
	name: 'Orpheus Plushie',
	sku: 'Swa/Plu/Orph',
	club_only: false,
	staff_only: true,
	max_per_request: 2
});

const catalogItems = [pin, oldShirt, heidiShirt, premiumShirt, plushie];

const defaultStock: Record<string, SkuStock> = {
	'Swa/Shirt/HC/S': { in_stock: 3, inbound: 0 },
	'Swa/Shirt/HC/M': { in_stock: 0, inbound: 0 },
	'Swa/Shirt/HC/L': { in_stock: 10, inbound: 0 },
	'Swa/Shirt/HC/XL': { in_stock: 2, inbound: 0 },
	'Swa/Shirt/HHw/S': { in_stock: 10, inbound: 0 },
	'Swa/Shirt/HHw/M': { in_stock: 5, inbound: 0 },
	'Swa/Shirt/HHw/L': { in_stock: 20, inbound: 0 },
	'Swa/Shirt/HHw/XL': { in_stock: 0, inbound: 0 },
	'Swa/Shirt/HHw/XXL': { in_stock: 4, inbound: 0 },
	'Swa/Shirt/HHw/3XL': { in_stock: 0, inbound: 0 },
	'Swa/Shirt/HHw/Prm/S': { in_stock: 20, inbound: 0 },
	'Swa/Shirt/HHw/Prm/M': { in_stock: 20, inbound: 0 },
	'Swa/Shirt/HHw/Prm/L': { in_stock: 20, inbound: 0 },
	'Swa/Shirt/HHw/Prm/XL': { in_stock: 5, inbound: 0 },
	'Swa/Shirt/HHw/Prm/XXL': { in_stock: 10, inbound: 0 },
	'Swa/Pin/HC': { in_stock: 50, inbound: 0 },
	'Swa/Plu/Orph': { in_stock: 10, inbound: 0 }
};

describe('fallbackChains', () => {
	it('builds an ordered 3-tier linear chain for club/event/teacher', () => {
		for (const p of ['club', 'event', 'teacher'] as const) {
			const chains = fallbackChains(catalogItems, p);
			expect(chains).toHaveLength(1);
			expect(chains[0].map((i) => i.id)).toEqual([603, 970, 980]);
		}
	});

	it('promotes T_2 to chain head automatically when /api/catalog omits hidden T_1', () => {
		// /api/catalog returns only visible items with use_up_first resolved to the nearest visible ancestor (null here).
		const promotedHeidi = { ...heidiShirt, use_up_first: null };
		const chains = fallbackChains([pin, promotedHeidi, premiumShirt], 'club');
		expect(chains).toHaveLength(1);
		expect(chains[0].map((i) => i.id)).toEqual([970, 980]);
	});

	it('connects T_1 -> T_3 when /api/catalog skips a hidden middle tier T_2', () => {
		// /api/catalog omits hidden T_2 and rewrites T_3.use_up_first to T_1.
		const relinkedPremium = { ...premiumShirt, use_up_first: oldShirt.id };
		const chains = fallbackChains([oldShirt, relinkedPremium], 'club');
		expect(chains).toHaveLength(1);
		expect(chains[0].map((i) => i.id)).toEqual([603, 980]);
	});

	it('returns empty for personal when chain items are club_only', () => {
		expect(fallbackChains(catalogItems, 'personal')).toEqual([]);
	});

	it('guards against cycles safely', () => {
		const a = makeItem({ id: 1, name: 'A', sku: 'S/A', use_up_first: 2 });
		const b = makeItem({ id: 2, name: 'B', sku: 'S/B', use_up_first: 1 });
		expect(fallbackChains([a, b], 'club')).toEqual([]);
	});
});

describe('chainVariants', () => {
	it('computes union of sizes in canonical apparel order then custom labels in tier order', () => {
		const t1 = makeItem({
			id: 1, name: 'T1', sku: 'T1',
			variants: [
				{ label: 'L', sku: 'T1/L' },
				{ label: 'S', sku: 'T1/S' },
				{ label: 'Youth', sku: 'T1/Y' }
			]
		});
		const t2 = makeItem({
			id: 2, name: 'T2', sku: 'T2', use_up_first: 1,
			variants: [
				{ label: '3XL', sku: 'T2/3XL' },
				{ label: 'XS', sku: 'T2/XS' },
				{ label: 'M', sku: 'T2/M' },
				{ label: 'XXL', sku: 'T2/XXL' },
				{ label: 'XL', sku: 'T2/XL' },
				{ label: 'Tall', sku: 'T2/Tall' }
			]
		});
		expect(chainVariants([t1, t2]).map((v) => [v.label, v.sku])).toEqual([
			['XS', 'T2/XS'],
			['S', 'T1/S'],
			['M', 'T2/M'],
			['L', 'T1/L'],
			['XL', 'T2/XL'],
			['XXL', 'T2/XXL'],
			['3XL', 'T2/3XL'],
			['Youth', 'T1/Y'],
			['Tall', 'T2/Tall']
		]);
	});
});

describe('displayItems', () => {
	it('collapses a multi-item chain into one unified head item for non-staff', () => {
		const shown = displayItems(catalogItems, 'club', defaultStock);
		expect(shown.map((i) => i.id)).toEqual([10, 603]);
		const unified = shown[1];
		expect(unified.name).toBe('Hack Club T-Shirt');
		expect(unified.variants.map((v) => v.label)).toEqual(['S', 'M', 'L', 'XL', 'XXL', '3XL']);
		expect(unified.images).toEqual(['old-front.jpg']);
	});

	it('uses the next in-stock tier image when tier 1 is completely out of stock', () => {
		const noOldStock: Record<string, SkuStock> = {
			...defaultStock,
			'Swa/Shirt/HC/S': { in_stock: 0, inbound: 0 },
			'Swa/Shirt/HC/M': { in_stock: 0, inbound: 0 },
			'Swa/Shirt/HC/L': { in_stock: 0, inbound: 0 },
			'Swa/Shirt/HC/XL': { in_stock: 0, inbound: 0 }
		};
		const shown = displayItems(catalogItems, 'club', noOldStock);
		expect(shown.find((i) => i.id === 603)?.images).toEqual(['heidi-front.jpg']);
	});

	it('keeps all 3 shirts as separate rows for HQ staff', () => {
		const shown = displayItems(catalogItems, 'staff', defaultStock);
		expect(shown.map((i) => i.id)).toEqual([10, 603, 970, 980, 20]);
		expect(shown.find((i) => i.id === 603)?.variants.map((v) => v.label)).toEqual(['S', 'M', 'L', 'XL']);
	});
});

describe('resolveFallbackLines', () => {
	it('waterfalls per size across tiers with automatic partial-stock splits', () => {
		// Ask for 5 S (old has 3, heidi has 10 -> 3 old + 2 heidi),
		// 2 M (old has 0, heidi has 5 -> 2 heidi),
		// 4 XL (old has 2, heidi has 0, premium has 5 -> 2 old + 2 premium)
		const res = resolveFallbackLines(
			[
				{ item_id: 603, sku: 'Swa/Shirt/HC/S', quantity: 5 },
				{ item_id: 603, sku: 'Swa/Shirt/HC/M', quantity: 2 },
				{ item_id: 603, sku: 'Swa/Shirt/HC/XL', quantity: 4 }
			],
			catalogItems,
			defaultStock,
			'club'
		);
		expect(res.errors).toEqual([]);
		expect(res.resolved).toBe(true);
		expect(res.splits).toBe(2); // S split and XL split
		expect(res.tierIds).toEqual([603, 970, 980]);
		expect(res.lines.map((l) => [l.item_id, l.sku, l.quantity, l.size])).toEqual([
			[603, 'Swa/Shirt/HC/S', 3, 'S'],
			[603, 'Swa/Shirt/HC/XL', 2, 'XL'],
			[970, 'Swa/Shirt/HHw/S', 2, 'S'],
			[970, 'Swa/Shirt/HHw/M', 2, 'M'],
			[980, 'Swa/Shirt/HHw/Prm/XL', 2, 'XL']
		]);
		expect(chainBreakdownText(res.byChain[603])).toBe(
			'Sending: 3 × Hack Club T-Shirt (S), 2 × Hack Club T-Shirt (XL), 2 × Hack Club Heidi T-Shirt (S), 2 × Hack Club Heidi T-Shirt (M), 2 × Hack Club Heidi T-Shirt (Premium) (XL)'
		);
	});

	it('prefers any in-stock lower tier before backordering an earlier tier (Pass 2)', () => {
		const t1 = { ...oldShirt, allow_backorder: true };
		const t2 = { ...heidiShirt, allow_backorder: true };
		const stock: Record<string, SkuStock> = {
			'Swa/Shirt/HC/S': { in_stock: 1, inbound: 100 },
			'Swa/Shirt/HHw/S': { in_stock: 2, inbound: 0 }
		};
		// Request 5 S: Pass 1 takes 1 from t1, 2 from t2; Pass 2 backorders remaining 2 on t1 (has inbound > 0)
		const res = resolveFallbackLines([{ item_id: 603, sku: 'Swa/Shirt/HC/S', quantity: 5 }], [t1, t2], stock, 'club');
		expect(res.errors).toEqual([]);
		expect(res.lines.map((l) => [l.item_id, l.sku, l.quantity, !!l.backordered])).toEqual([
			[603, 'Swa/Shirt/HC/S', 3, true],
			[970, 'Swa/Shirt/HHw/S', 2, false]
		]);
		expect(chainBackorderNote(res.byChain[603], stock)).toContain('100 size S');
	});

	it('returns an out-of-stock error naming the pool and total free stock when no tier can backorder', () => {
		// 3XL is only on heidi (0 free, allow_backorder: false)
		const resZero = resolveFallbackLines(
			[{ item_id: 603, sku: 'Swa/Shirt/HHw/3XL', quantity: 1 }],
			catalogItems,
			defaultStock,
			'club'
		);
		expect(resZero.errors).toEqual(['Hack Club T-Shirt: size 3XL is out of stock.']);

		// Partial stock across tiers with no backorderable tier
		const noBO = [oldShirt, heidiShirt, { ...premiumShirt, allow_backorder: false }];
		const lowStock: Record<string, SkuStock> = {
			'Swa/Shirt/HC/S': { in_stock: 2, inbound: 0 },
			'Swa/Shirt/HHw/S': { in_stock: 1, inbound: 0 },
			'Swa/Shirt/HHw/Prm/S': { in_stock: 0, inbound: 0 }
		};
		const resShort = resolveFallbackLines([{ item_id: 603, sku: 'Swa/Shirt/HC/S', quantity: 5 }], noBO, lowStock, 'club');
		expect(resShort.errors).toEqual(['Hack Club T-Shirt: only 3 left in size S.']);
	});

	it('allocates to earliest carrying tier when warehouse stock is unknown/empty', () => {
		const res = resolveFallbackLines(
			[
				{ item_id: 603, sku: 'Swa/Shirt/HC/S', quantity: 2 },
				{ item_id: 603, sku: 'Swa/Shirt/HHw/XXL', quantity: 1 }
			],
			catalogItems,
			undefined,
			'club'
		);
		expect(res.errors).toEqual([]);
		expect(res.lines.map((l) => [l.item_id, l.sku, l.quantity])).toEqual([
			[603, 'Swa/Shirt/HC/S', 2],
			[970, 'Swa/Shirt/HHw/XXL', 1]
		]);
	});

	it('bypasses waterfall for HQ staff and leaves lines untouched', () => {
		const res = resolveFallbackLines(
			[{ item_id: 980, sku: 'Swa/Shirt/HHw/Prm/S', quantity: 2 }],
			catalogItems,
			defaultStock,
			'staff'
		);
		expect(res.resolved).toBe(false);
		expect(res.lines.map((l) => [l.item_id, l.sku, l.quantity])).toEqual([[980, 'Swa/Shirt/HHw/Prm/S', 2]]);
	});
});

describe('disabledSizes', () => {
	it('for non-staff unified row, disables a size only when 0 free across all tiers and none allow backorder', () => {
		const unified = displayItems(catalogItems, 'club', defaultStock).find((i) => i.id === 603)!;
		const off = disabledSizes(unified, catalogItems, defaultStock, 'club');
		// M is 0 on old, 5 on heidi -> NOT disabled
		// XL is 2 on old, 0 on heidi, 5 on premium -> NOT disabled
		// 3XL is only on heidi, 0 free, allow_backorder false -> DISABLED
		expect([...off]).toEqual(['Swa/Shirt/HHw/3XL']);
	});

	it('for staff, disables only out-of-stock non-backorderable sizes on that specific item', () => {
		expect([...disabledSizes(oldShirt, catalogItems, defaultStock, 'staff')]).toEqual(['Swa/Shirt/HC/M']);
		expect([...disabledSizes(heidiShirt, catalogItems, defaultStock, 'staff')]).toEqual(['Swa/Shirt/HHw/XL', 'Swa/Shirt/HHw/3XL']);
		expect([...disabledSizes(premiumShirt, catalogItems, defaultStock, 'staff')]).toEqual([]); // allow_backorder: true
	});
});

describe('switchPurposeCart', () => {
	it('non-staff -> staff maps unified quantities onto their currently resolved concrete items', () => {
		const cart = { 603: 7, 10: 2 };
		const sizes = { 603: { 'Swa/Shirt/HC/S': 5, 'Swa/Shirt/HC/M': 2 } };
		const next = switchPurposeCart(cart, sizes, catalogItems, 'club', 'staff', defaultStock);
		// 5 S -> 3 old + 2 heidi; 2 M -> 2 heidi; plus 2 pins
		expect(next.cart).toEqual({ 10: 2, 603: 3, 970: 4 });
		expect(next.sizes).toEqual({
			603: { 'Swa/Shirt/HC/S': 3 },
			970: { 'Swa/Shirt/HHw/S': 2, 'Swa/Shirt/HHw/M': 2 }
		});
	});

	it('staff -> non-staff merges picked sizes across chain members into unified head and clamps to max_per_request', () => {
		const cart = { 603: 8, 970: 6, 980: 4, 20: 1 };
		const sizes = {
			603: { 'Swa/Shirt/HC/S': 8 },
			970: { 'Swa/Shirt/HHw/S': 2, 'Swa/Shirt/HHw/XXL': 4 },
			980: { 'Swa/Shirt/HHw/Prm/M': 4 }
		};
		// Total shirts = 18, max_per_request = 15; plushie (20) is staff_only -> pruned
		const next = switchPurposeCart(cart, sizes, catalogItems, 'staff', 'club', defaultStock);
		expect(next.cart).toEqual({ 603: 15 });
		// Canonical order: S (10), M (4), XXL (1 clamped from 4)
		expect(next.sizes).toEqual({
			603: { 'Swa/Shirt/HC/S': 10, 'Swa/Shirt/HC/M': 4, 'Swa/Shirt/HHw/XXL': 1 }
		});
	});

	it('switching to personal prunes club_only items cleanly', () => {
		const cart = { 603: 3, 10: 2 };
		const sizes = { 603: { 'Swa/Shirt/HC/S': 3 } };
		const next = switchPurposeCart(cart, sizes, catalogItems, 'club', 'personal', defaultStock);
		expect(next.cart).toEqual({ 10: 2 });
		expect(next.sizes).toEqual({});
	});
});

describe('notes & admin preview', () => {
	it('shows priority note while tier 1 has free stock, and hides it once tier 1 is out everywhere', () => {
		expect(chainPriorityNote(oldShirt, catalogItems, defaultStock, 'club')).toContain('Hack Club T-Shirt');
		expect(chainPriorityNote(oldShirt, catalogItems, defaultStock, 'club')).toContain('Hack Club Heidi T-Shirt');

		const noOldStock: Record<string, SkuStock> = {
			...defaultStock,
			'Swa/Shirt/HC/S': { in_stock: 0, inbound: 0 },
			'Swa/Shirt/HC/M': { in_stock: 0, inbound: 0 },
			'Swa/Shirt/HC/L': { in_stock: 0, inbound: 0 },
			'Swa/Shirt/HC/XL': { in_stock: 0, inbound: 0 }
		};
		expect(chainPriorityNote(oldShirt, catalogItems, noOldStock, 'club')).toBe('');
		expect(chainPriorityNote(oldShirt, catalogItems, defaultStock, 'staff')).toBe('');
	});

	it('finds the chain for any tier item and formats admin chain preview', () => {
		expect(findItemChain(premiumShirt, catalogItems, 'club')?.map((i) => i.id)).toEqual([603, 970, 980]);
		expect(adminChainPreview(heidiShirt, catalogItems)).toBe(
			'Fallback order: 1. Hack Club T-Shirt → 2. Hack Club Heidi T-Shirt → 3. Hack Club Heidi T-Shirt (Premium)'
		);
		expect(adminChainPreview(pin, catalogItems)).toBe('');
	});

	it('formats short-stock note on a unified chain row', () => {
		const res = resolveFallbackLines(
			[{ item_id: 603, sku: 'Swa/Shirt/HHw/3XL', quantity: 1 }],
			catalogItems,
			defaultStock,
			'club'
		);
		expect(chainShortNote(oldShirt, [oldShirt, heidiShirt, premiumShirt], res.byChain[603], defaultStock, { 603: 1 })).toBe(
			'Size 3XL is out of stock.'
		);
	});

	it('chainSoldOut is true only when no tier has free stock and none can be backordered', () => {
		const chain = [oldShirt, heidiShirt, premiumShirt];
		expect(chainSoldOut(chain, defaultStock)).toBe(false);
		expect(chainSoldOut(chain, {})).toBe(false); // unknown stock is never sold out
		const none: Record<string, SkuStock> = { 'Swa/Shirt/HC/S': { in_stock: 0, inbound: 0 } };
		expect(chainSoldOut(chain, none)).toBe(false); // Premium can be backordered
		expect(chainSoldOut([oldShirt, heidiShirt], none)).toBe(true);
		expect(chainSoldOut([oldShirt, { ...heidiShirt, allow_backorder: true }], none)).toBe(false);
	});

	it('requestProblems uses waterfall for non-staff chain items and direct stock for staff/standalone', () => {
		// M is 0 on old shirt, 5 on heidi -> no problem for club!
		expect(
			requestProblems({ 603: 2 }, { 603: { 'Swa/Shirt/HC/M': 2 } }, catalogItems, defaultStock, 'club')
		).toEqual([]);
		// Same M on old shirt for staff -> out of stock!
		expect(
			requestProblems({ 603: 2 }, { 603: { 'Swa/Shirt/HC/M': 2 } }, catalogItems, defaultStock, 'staff')
		).toEqual(['Hack Club T-Shirt: size M is out of stock.']);
		// 3XL on unified club row -> out of stock across whole chain!
		expect(
			requestProblems({ 603: 1 }, { 603: { 'Swa/Shirt/HHw/3XL': 1 } }, catalogItems, defaultStock, 'club')
		).toEqual(['Hack Club T-Shirt: size 3XL is out of stock.']);
	});
});
