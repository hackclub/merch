import { render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from './api';
import { session } from './session.svelte';
import { describeClick } from './track';
import type { SwagRequest } from './types';
import MyRequests from '../routes/requests/+page.svelte';

vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/requests'), state: {} } }));

const mailed = '2026-10-17T16:00:00Z';
const day = new Date(mailed).toLocaleDateString();
const none = 'No tracking number is available.';
const base = {
	id: 42, user_id: 1, status: 'dispatched', purpose: 'personal', address: { country: 'US' }, shipping_fee_cents: 0, paid_at: null,
	note: '', admin_note: '', theseus_order_id: 'pkg!abc123', tracking_number: '', carrier: '', mailed_at: null, source: 'app',
	created_at: '2026-10-14T16:00:00Z', lines: []
} as unknown as SwagRequest;

/** My requests with one request, as the page shows it. */
async function show(over: Partial<SwagRequest>) {
	vi.spyOn(api, 'get').mockImplementation(async (path: string) => (path === '/api/requests' ? { requests: [{ ...base, ...over }], items: [] } : { runs: [] }) as never);
	render(MyRequests);
	await screen.findByText('#42');
	const card = document.getElementById('request-42')!;
	return { card, text: card.textContent!.replace(/\s+/g, ' '), link: card.querySelector<HTMLAnchorElement>('[data-track="package_link"]') };
}

describe('My requests package status', () => {
	beforeEach(() => {
		session.me = { user: { id: 1, name: 'Orpheus', email: 'orpheus@hackclub.com' }, roles: { author: false, admin: false } } as unknown as typeof session.me;
	});
	afterEach(() => {
		vi.restoreAllMocks();
		session.me = null;
	});

	it('says a mailed letter has no tracking number, and links its page without promising one', async () => {
		const { text, link } = await show({ mailed_at: mailed });
		expect(text).toContain(`Mailed ${day}`);
		expect(text).toContain(none);
		expect(link?.textContent).toBe('Check package status');
		expect(text).not.toMatch(/tracking shows up|once it's mailed|Follow it/);
	});

	it('shows the carrier and number when there is one', async () => {
		const { text, link } = await show({ mailed_at: mailed, tracking_number: '9400', carrier: 'USPS' });
		expect(text).toContain(`Mailed ${day}`);
		expect(text).toContain('Tracking: USPS 9400');
		expect(text).not.toContain(none);
		expect(link).not.toBeNull();
	});

	it('only says it went to the warehouse before it has a date or number', async () => {
		const { text, link } = await show({});
		expect(text).toContain('Sent to warehouse');
		expect(text).not.toMatch(/mailed|tracking/i);
		expect(link?.textContent).toBe('Check package status');
	});

	it('keeps the status without a package page', async () => {
		const { text, link } = await show({ mailed_at: mailed, theseus_order_id: '' });
		expect(text).toContain(none);
		expect(link).toBeNull();
	});

	it('shows nothing about a package while a request is in review', async () => {
		const { text, link } = await show({ status: 'pending' });
		expect(text).not.toMatch(/mailed|tracking/i);
		expect(link).toBeNull();
	});

	it('opens the package page in its own tab and logs the click without the tracking number', async () => {
		const { card, link } = await show({ mailed_at: mailed, tracking_number: '9400', carrier: 'USPS' });
		expect(link!.target).toBe('_blank');
		expect(link!.rel).toBe('external noopener');
		expect(describeClick(link!)).toEqual({
			el: 'a', text: 'Check package status', href: 'https://mail.hackclub.com/packages/pkg!abc123', area: 'package_link'
		});
		const line = [...card.querySelectorAll('p')].find((p) => p.textContent?.includes('9400'))!;
		expect(describeClick(line)).toEqual({ el: 'p', dead: true });
	});
});
