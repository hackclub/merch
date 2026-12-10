<script lang="ts">
	import { api, ApiError } from '$lib/api';
	import { addressChanged, canEditAddress, normalizeAddressDraft, validateAddressDraft } from '$lib/addressEdit';
	import type { Address, SwagRequest } from '$lib/types';

	let { request }: { request: SwagRequest } = $props();

	let editing = $state(false);
	let saving = $state(false);
	let error = $state('');
	let draft = $state<Address>({
		first_name: '',
		last_name: '',
		line_1: '',
		line_2: '',
		city: '',
		state: '',
		postal_code: '',
		country: '',
		phone_number: ''
	});

	const editable = $derived(canEditAddress(request));

	function startEdit() {
		draft = { ...request.address };
		error = '';
		editing = true;
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		const normalized = normalizeAddressDraft(draft);
		const invalid = validateAddressDraft(normalized);
		if (invalid) {
			error = invalid;
			return;
		}
		if (!addressChanged(request.address, normalized)) {
			editing = false;
			return;
		}
		saving = true;
		error = '';
		try {
			const updated = await api.put<SwagRequest>(`/api/admin/requests/${request.id}/address`, normalized);
			request.address = updated.address;
			request.internal_note = updated.internal_note ?? '';
			editing = false;
		} catch (err) {
			error = err instanceof ApiError ? err.message : String(err);
		}
		saving = false;
	}
</script>

<div class="addr-cell" data-track="request_address" data-private>
	{#if editing}
		<form class="addr-form" onsubmit={save}>
			<div class="grid2">
				<label><span>First name</span><input bind:value={draft.first_name} required /></label>
				<label><span>Last name</span><input bind:value={draft.last_name} required /></label>
			</div>
			<label><span>Address line 1</span><input bind:value={draft.line_1} required /></label>
			<label><span>Address line 2</span><input bind:value={draft.line_2} placeholder="Apt, suite, unit (optional)" /></label>
			<div class="grid2">
				<label><span>City</span><input bind:value={draft.city} required /></label>
				<label><span>State / region</span><input bind:value={draft.state} /></label>
			</div>
			<div class="grid2">
				<label><span>Postal code</span><input bind:value={draft.postal_code} required /></label>
				<label><span>Country</span><input value={draft.country} readonly disabled title="Country cannot be changed after submission" /></label>
			</div>
			<label>
				<span>Phone{draft.country !== 'US' ? ' (required)' : ''}</span>
				<input bind:value={draft.phone_number} required={draft.country !== 'US'} />
			</label>
			<div class="muted note">Country cannot be changed after submission.</div>
			{#if error}<p class="error">{error}</p>{/if}
			<div class="row">
				<button type="submit" disabled={saving}>{saving ? 'Saving…' : 'Save address'}</button>
				<button type="button" class="secondary" onclick={() => (editing = false)} disabled={saving}>Cancel</button>
			</div>
		</form>
	{:else}
		<div>{request.address.first_name} {request.address.last_name}</div>
		<div>{request.address.line_1}{#if request.address.line_2}, {request.address.line_2}{/if}</div>
		<div>{request.address.city}{#if request.address.state}, {request.address.state}{/if} {request.address.postal_code} {request.address.country}</div>
		{#if request.address.phone_number}<div class="muted">{request.address.phone_number}</div>{/if}
		{#if editable}
			<div><button type="button" class="link muted" onclick={startEdit}>edit address</button></div>
		{/if}
	{/if}
</div>

<style>
	.addr-cell {
		min-width: 13rem;
	}
	.addr-form {
		background: var(--tile);
		padding: 0.5rem;
		display: flex;
		flex-direction: column;
		gap: 0.35rem;
		min-width: 17rem;
	}
	.grid2 {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 0.35rem;
	}
	label {
		display: flex;
		flex-direction: column;
		gap: 0.1rem;
	}
	label span {
		font-family: var(--mono);
		text-transform: uppercase;
		font-size: 0.65rem;
		color: var(--muted);
	}
	.addr-form input {
		width: 100%;
		padding: 0.25rem 0.35rem;
		font-size: 0.85rem;
	}
	.note {
		font-size: 0.75rem;
	}
	.error {
		margin: 0;
		font-size: 0.8rem;
	}
</style>
