import type { Item, RequestLine, SwagRequest } from './types';

/** "2 × Sticker", with what was asked for when an admin shipped something else. */
export function lineText(l: RequestLine): string {
	const name = l.variant ? `${l.name} (${l.variant})` : l.name;
	if (l.requested_quantity == null) return `${l.quantity} × ${name}`;
	if (l.requested_quantity === 0) return `${l.quantity} × ${name} (added by Hack Club)`;
	if (l.quantity === 0) return `${name}: left out of this package (you asked for ${l.requested_quantity})`;
	return `${l.quantity} × ${name} (you asked for ${l.requested_quantity})`;
}

/**
 * The Ship action's body: only the quantities the admin changed (0 removes a line), items added by SKU
 * (a size's own SKU for sized items, so a size swap is the old size at 0 plus the new one), and a note
 * to the requester.
 */
export function shipBody(lines: RequestLine[], edits: Record<string, number>, note: string, added: Record<string, number> = {}) {
	return {
		lines: [
			...lines.filter((l) => l.sku in edits && edits[l.sku] !== l.quantity).map((l) => ({ sku: l.sku, quantity: edits[l.sku] })),
			...Object.entries(added).filter(([, q]) => q > 0).map(([sku, quantity]) => ({ sku, quantity }))
		],
		note: note.trim()
	};
}

/** What an admin can add when shipping: every visible item, each size on its own, that isn't in the request yet. */
export function addOptions(items: Pick<Item, 'sku' | 'name' | 'visible' | 'variants'>[], lines: Pick<RequestLine, 'sku'>[]) {
	const have = new Set(lines.map((l) => l.sku));
	return items
		.filter((i) => i.visible)
		.flatMap((i) => (i.variants.length ? i.variants.map((v) => ({ sku: v.sku, label: `${i.name} (${v.label})` })) : [{ sku: i.sku, label: i.name }]))
		.filter((o) => !have.has(o.sku));
}

/** The customs invoice PDF of a paid request going abroad (the gift's contents and values), or null. */
// packageURL is a shipped request's public page on mail.hackclub.com: its
// status, then the tracking number once the warehouse mails it.
export function packageURL(r: Pick<SwagRequest, 'status' | 'theseus_order_id'>): string | null {
	if (r.status !== 'dispatched' || !r.theseus_order_id) return null;
	return `https://mail.hackclub.com/packages/${r.theseus_order_id}`;
}

export function customsInvoiceURL(r: Pick<SwagRequest, 'id' | 'status'> & { address: Pick<SwagRequest['address'], 'country'> }): string | null {
	if (r.address.country === 'US' || (r.status !== 'pending' && r.status !== 'dispatched')) return null;
	return `/api/requests/${r.id}/customs-invoice`;
}
