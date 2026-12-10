import { describe, expect, it } from 'vitest';
import { addressChanged, canEditAddress, normalizeAddressDraft, validateAddressDraft } from './addressEdit';
import type { Address } from './types';

const baseUS: Address = {
	first_name: 'Orpheus',
	last_name: 'Dino',
	line_1: '15 Falls Rd',
	line_2: '',
	city: 'Shelburne',
	state: 'VT',
	postal_code: '05482',
	country: 'US',
	phone_number: ''
};

describe('canEditAddress', () => {
	it('allows pending and awaiting_payment app requests only', () => {
		expect(canEditAddress({ status: 'pending', source: 'app' })).toBe(true);
		expect(canEditAddress({ status: 'awaiting_payment', source: 'app' })).toBe(true);
		expect(canEditAddress({ status: 'dispatched', source: 'app' })).toBe(false);
		expect(canEditAddress({ status: 'rejected', source: 'app' })).toBe(false);
		expect(canEditAddress({ status: 'cancelled', source: 'app' })).toBe(false);
		expect(canEditAddress({ status: 'pending', source: 'fillout' })).toBe(false);
	});
});

describe('normalizeAddressDraft', () => {
	it('trims fields and uppercases country', () => {
		expect(
			normalizeAddressDraft({
				...baseUS,
				first_name: ' Orpheus ',
				line_1: ' 15 Falls Rd ',
				country: ' us '
			})
		).toEqual(baseUS);
	});
});

describe('validateAddressDraft', () => {
	it('accepts valid US and international addresses', () => {
		expect(validateAddressDraft(baseUS)).toBe('');
		expect(
			validateAddressDraft({
				...baseUS,
				city: 'Toronto',
				state: 'ON',
				postal_code: 'M5V 2T6',
				country: 'CA',
				phone_number: '+1 416 555 0100'
			})
		).toBe('');
	});

	it('rejects missing required fields and international without phone', () => {
		expect(validateAddressDraft({ ...baseUS, line_1: '  ' })).toMatch(/line_1/);
		expect(validateAddressDraft({ ...baseUS, country: 'CA', phone_number: '' })).toMatch(/phone_number/);
		expect(validateAddressDraft({ ...baseUS, first_name: 'a'.repeat(201) })).toMatch(/too long/);
	});
});

describe('addressChanged', () => {
	it('detects real differences after normalization', () => {
		expect(addressChanged(baseUS, { ...baseUS, city: ' Shelburne ' })).toBe(false);
		expect(addressChanged(baseUS, { ...baseUS, line_2: 'Apt 2' })).toBe(true);
	});
});
