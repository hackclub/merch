import { describe, expect, it } from 'vitest';
import { addOptions, customsInvoiceURL, lineText, packageStatus, packageURL, shipBody } from './ship';

const lines = [
	{ item_id: 1, sku: 'Sti/A', name: 'Sticker', quantity: 3 },
	{ item_id: 2, sku: 'Swa/Shirt/M', name: 'Shirt', variant: 'M', quantity: 1 }
];

describe('shipBody', () => {
	it('sends only the quantities the admin changed, and the note', () => {
		expect(shipBody(lines, { 'Sti/A': 3, 'Swa/Shirt/M': 0 }, ' Out of shirts. ')).toEqual({
			lines: [{ sku: 'Swa/Shirt/M', quantity: 0 }],
			note: 'Out of shirts.'
		});
	});
	it('ships as asked with no edits', () => {
		expect(shipBody(lines, {}, '')).toEqual({ lines: [], note: '' });
	});
	it('adds items by SKU, a size by its own SKU, so a swap is the old size at 0 plus the new one', () => {
		expect(shipBody(lines, { 'Swa/Shirt/M': 0 }, '', { 'Swa/Shirt/L': 1, 'Pri/A': 0, 'Sti/B': 2 })).toEqual({
			lines: [{ sku: 'Swa/Shirt/M', quantity: 0 }, { sku: 'Swa/Shirt/L', quantity: 1 }, { sku: 'Sti/B', quantity: 2 }],
			note: ''
		});
	});
});

describe('addOptions', () => {
	const items = [
		{ id: 2, sku: 'Swa/Shirt', name: 'Shirt', visible: true, variants: [{ label: 'M', sku: 'Swa/Shirt/M' }, { label: 'L', sku: 'Swa/Shirt/L' }] },
		{ id: 3, sku: 'Pri/A', name: 'Poster', visible: true, variants: [] },
		{ id: 4, sku: 'Pri/H', name: 'Hidden', visible: false, variants: [] },
		{ id: 1, sku: 'Sti/A', name: 'Sticker', visible: true, variants: [] }
	];
	it('lists every visible item and every size not already in the request', () => {
		expect(addOptions(items, lines)).toEqual([
			{ sku: 'Swa/Shirt/L', label: 'Shirt (L)' },
			{ sku: 'Pri/A', label: 'Poster' }
		]);
	});
});

describe('lineText', () => {
	it('says what shipped and what was asked for', () => {
		expect(lineText(lines[1])).toBe('1 × Shirt (M)');
		expect(lineText({ ...lines[0], quantity: 2, requested_quantity: 3 })).toBe('2 × Sticker (you asked for 3)');
		expect(lineText({ ...lines[0], quantity: 0, requested_quantity: 3 })).toBe('Sticker: left out of this package (you asked for 3)');
		expect(lineText({ ...lines[0], quantity: 5, requested_quantity: 0 })).toBe('5 × Sticker (added by Hack Club)');
	});
});

describe('customsInvoiceURL', () => {
	const r = { id: 42, status: 'pending' as const, address: { country: 'DE' } };
	it('links paid requests going abroad to their invoice', () => {
		expect(customsInvoiceURL(r)).toBe('/api/requests/42/customs-invoice');
		expect(customsInvoiceURL({ ...r, status: 'dispatched' })).toBe('/api/requests/42/customs-invoice');
	});
	it('has none in the US, before paying, or once closed', () => {
		expect(customsInvoiceURL({ ...r, address: { country: 'US' } })).toBeNull();
		for (const status of ['awaiting_payment', 'rejected', 'cancelled'] as const) expect(customsInvoiceURL({ ...r, status })).toBeNull();
	});
});

describe('packageURL', () => {
	it("links a shipped request's public page on mail.hackclub.com", () => {
		expect(packageURL({ status: 'dispatched', theseus_order_id: 'pkg!abc123' })).toBe('https://mail.hackclub.com/packages/pkg!abc123');
	});
	it('has no link before it ships or without a warehouse order', () => {
		expect(packageURL({ status: 'pending', theseus_order_id: '' })).toBeNull();
		expect(packageURL({ status: 'dispatched', theseus_order_id: '' })).toBeNull();
	});
});

describe('packageStatus', () => {
	const mailed = '2026-10-17T16:00:00Z';
	const day = new Date(mailed).toLocaleDateString();
	const none = 'No tracking number is available.';

	// What each mix of mailing date, tracking number and carrier says; "no tracking number" is for dispatched requests alone.
	const says: [date: string, tracking: string, carrier: string, lines: string[]][] = [
		['', '', '', []],
		['', '', 'USPS', []],
		['', '9400', '', ['Tracking: 9400']],
		['', '9400', 'USPS', ['Tracking: USPS 9400']],
		[mailed, '9400', '', [`Mailed ${day}`, 'Tracking: 9400']],
		[mailed, '9400', 'USPS', [`Mailed ${day}`, 'Tracking: USPS 9400']],
		[mailed, '', 'USPS', [`Mailed ${day}`, none]],
		[mailed, '', '', [`Mailed ${day}`, none]]
	];
	for (const status of ['awaiting_payment', 'pending', 'dispatched', 'rejected', 'cancelled'] as const)
		it(`covers every mix of date, number, carrier and package ID when ${status}`, () => {
			for (const [date, tracking, carrier, lines] of says)
				for (const blank of ['', '  ', null] as string[]) // missing values come as any of these
					for (const id of ['pkg!abc123', blank]) {
						const r = { status, mailed_at: date || blank, tracking_number: tracking || blank, carrier: carrier || blank, theseus_order_id: id };
						expect(packageStatus(r), JSON.stringify(r)).toEqual(status === 'dispatched' ? lines : lines.filter((l) => l !== none));
						expect(packageURL(r), JSON.stringify(r)).toBe(status === 'dispatched' && id === 'pkg!abc123' ? 'https://mail.hackclub.com/packages/pkg!abc123' : null);
					}
		});

	it('trims a padded number', () => {
		expect(packageStatus({ status: 'dispatched', mailed_at: null, tracking_number: ' 9400 ', carrier: ' USPS ' })).toEqual(['Tracking: USPS 9400']);
	});

	it('ignores a date it cannot read', () => {
		expect(packageStatus({ status: 'dispatched', mailed_at: 'soon', tracking_number: '', carrier: '' })).toEqual([]);
	});

	it('follows a request from the warehouse to the mail to a late tracking number', () => {
		const sent = { status: 'dispatched' as const, mailed_at: null, tracking_number: '', carrier: '' };
		expect(packageStatus(sent)).toEqual([]);
		expect(packageStatus({ ...sent, mailed_at: mailed })).toEqual([`Mailed ${day}`, none]);
		expect(packageStatus({ ...sent, mailed_at: mailed, tracking_number: '9400', carrier: 'USPS' })).toEqual([`Mailed ${day}`, 'Tracking: USPS 9400']);
	});
});
