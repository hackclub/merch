import { track } from './track';
import type { Address, RequestStatus } from './types';

// billingDetails bills the shipping address, so the card form only asks for the card.
export function billingDetails(a: Address) {
	return {
		name: `${a.first_name.trim()} ${a.last_name.trim()}`.trim(),
		phone: a.phone_number.trim(),
		address: {
			line1: a.line_1.trim(),
			line2: a.line_2.trim(),
			city: a.city.trim(),
			state: a.state.trim(),
			postal_code: a.postal_code.trim(),
			country: a.country.trim().toUpperCase()
		}
	};
}

export type PayError = { type?: string; code?: string; decline_code?: string; message?: string };

// CardForm is the card field on the page (CardField.svelte, Stripe's Payment Element):
// a card, or Apple Pay where the browser has it.
export type CardForm = {
	check(): Promise<string | null>; // what's wrong with what they typed, or null
	method(): string; // what they chose to pay with: 'card' or 'apple_pay'
	setAmount(cents: number): void;
	confirm(clientSecret: string, returnUrl: string): Promise<{ error?: PayError }>;
};

// payShipping charges the card for a request's shipping. It returns '' once the
// card goes through, or what went wrong. Card failures are recorded by their
// codes, never their message.
export async function payShipping(
	card: CardForm,
	requestId: number,
	start: (path: string) => Promise<{ client_secret: string; amount_cents: number }>,
	origin: string,
	report: (name: string, props: Record<string, unknown>) => void = track
): Promise<string> {
	let intent;
	try {
		intent = await start(`/api/requests/${requestId}/pay`);
	} catch (e) {
		return e instanceof Error ? e.message : 'Could not start the payment.';
	}
	card.setAmount(intent.amount_cents);
	// Cards that need a bank check (3-D Secure) open it over the page; a few
	// send people away and back to My requests.
	const { error } = await card.confirm(intent.client_secret, `${origin}/requests?paid=${requestId}`);
	if (!error) return '';
	report('payment_error', { request_id: requestId, method: card.method(), type: error.type, code: error.code, decline_code: error.decline_code });
	return error.message || "Your card didn't go through.";
}

// paidNotice is what My requests says after a payment (?paid=<id>).
export function paidNotice(requests: { id: number; status: RequestStatus }[] | null, paid: string | null): string {
	const r = paid && requests?.find((r) => String(r.id) === paid);
	if (!r) return '';
	if (r.status === 'awaiting_payment') return `We're still waiting to hear from the bank about request #${r.id}. Reload in a minute.`;
	return `Thanks! We got your payment for request #${r.id}. We'll ship it soon.`;
}

const DAY = 24 * 60 * 60 * 1000;
const day = (d: Date, weekday = false) => d.toLocaleDateString('en-US', { ...(weekday ? { weekday: 'short' as const } : {}), month: 'short', day: 'numeric' });

// payByText tells a requester when an unpaid request is cancelled (the server's
// pay_by, a week after it was made).
export function payByText(payBy: string | undefined, now = new Date()): string {
	if (!payBy) return '';
	const by = new Date(payBy);
	if (by <= now) return "The week to pay is up, so we'll cancel this request shortly.";
	return `Pay by ${day(by, true)}, or we'll cancel this request.`;
}

// payByAdmin is the same for the admin request list, with the time left.
export function payByAdmin(payBy: string | undefined, now = new Date()): string {
	if (!payBy) return '';
	const by = new Date(payBy);
	const left = by.getTime() - now.getTime();
	if (left <= 0) return 'overdue; auto-cancels within 15 minutes';
	const days = Math.floor(left / DAY);
	return `auto-cancels ${day(by)} (${days < 1 ? 'under a day' : days === 1 ? '1 day' : `${days} days`} left)`;
}
