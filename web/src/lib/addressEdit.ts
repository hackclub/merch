import type { Address, SwagRequest } from './types';

const REQUIRED: (keyof Address)[] = ['first_name', 'last_name', 'line_1', 'city', 'postal_code', 'country'];
const ALL: (keyof Address)[] = [
	'first_name',
	'last_name',
	'line_1',
	'line_2',
	'city',
	'state',
	'postal_code',
	'country',
	'phone_number'
];

export function canEditAddress(req: Pick<SwagRequest, 'status' | 'source'>): boolean {
	return req.source === 'app' && (req.status === 'pending' || req.status === 'awaiting_payment');
}

export function normalizeAddressDraft(a: Address): Address {
	return {
		first_name: a.first_name.trim(),
		last_name: a.last_name.trim(),
		line_1: a.line_1.trim(),
		line_2: a.line_2.trim(),
		city: a.city.trim(),
		state: a.state.trim(),
		postal_code: a.postal_code.trim(),
		country: a.country.trim().toUpperCase(),
		phone_number: a.phone_number.trim()
	};
}

export function validateAddressDraft(a: Address): string {
	const n = normalizeAddressDraft(a);
	for (const k of REQUIRED) {
		if (!n[k]) return `${k} is required`;
	}
	for (const k of ALL) {
		if (n[k].length > 200) return `${k} is too long`;
	}
	if (!/^[A-Z]{2}$/.test(n.country)) return 'country must be a 2-letter ISO code';
	if (n.country !== 'US' && !n.phone_number) return 'phone_number is required for international shipping (customs)';
	return '';
}

export function addressChanged(before: Address, after: Address): boolean {
	const a = normalizeAddressDraft(before);
	const b = normalizeAddressDraft(after);
	return ALL.some((k) => a[k] !== b[k]);
}
