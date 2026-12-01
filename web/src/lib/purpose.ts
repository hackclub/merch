import type { Classroom, Item, Purpose } from './types';

const REASON =
	"In 2-3 sentences, how will you use it? Please include specifics (including estimated # of people you're getting swag for) and links. If you're requesting multiple t-shirts, please include the names of the people they're for.\n\n" +
	'This will be reviewed before we send your shipment, usually with 6-10 hour turnaround. More detail helps us approve more requests. We may adjust quantities up or down based on what you put here. (For events people often don\'t request enough stickers, for example)';

/** What a request is for. The request form asks this first, like the old Fillout forms. Mirrors swag.Purposes.
 * Clubs and events say how they'll use it (reason, with an example); personal requests don't.
 * A `beside` option sits on the right of the one before it, on one row (staff, the rare pick, next to clubs). */
export const PURPOSES: { value: Purpose; label: string; short: string; reason: string; example: string; beside?: boolean }[] = [
	{ value: 'personal', label: 'To share with friends (or at school, etc)', short: 'Personal', reason: '', example: '' },
	{
		value: 'event', label: "I'm running a hackathon or exhibiting at an event", short: 'Event',
		reason: REASON,
		example: 'e.g. Running https://example-hacks.dev on Nov 8, about 120 hackers expected.'
	},
	{ value: 'teacher', label: "I'm a teacher", short: 'Teacher', reason: 'How will you use these materials to introduce your students to Hack Club? Please do not include student names or personal details.', example: 'e.g. Sharing mini-magazines during our high school coding class and putting up a poster with ways to get involved.' },
	{
		value: 'club', label: 'I run a Hack Club', short: 'Hack Club',
		reason: REASON,
		example: 'e.g. Handing out stickers and mini-magazines at our school club fair on Sept 12.'
	},
	{
		value: 'staff', label: "I'm HQ staff", short: 'Staff', beside: true,
		reason: REASON,
		example: 'e.g. Hack Club table at Maker Faire Bay Area on Nov 8, about 300 visitors.'
	}
];

/** Teachers, clubs, events and staff hand swag out to groups: they get every item but staff-only ones, the sticker-pack nudge and the table haul. */
export const forGroups = (purpose: Purpose | ''): boolean => purpose === 'teacher' || purpose === 'club' || purpose === 'event' || purpose === 'staff';

/** Group requests must say how they'll use what they ask for. Mirrors swag.ErrNoReason. */
export const needsReason = forGroups;

/** Club-only items (the full-size magazine, the T-shirt) aren't offered for personal requests;
 * staff-only items (the Orpheus plushie) are offered only to staff. Mirrors Item.Offered. */
export const offered = (item: Item, purpose: Purpose | ''): boolean =>
	item.staff_only ? purpose === 'staff' : purpose !== 'personal' || !item.club_only;

/** The item as a request for this purpose sees it: staff get its staff limit (400 Mini-Magazines, where
 * everyone else gets 200), and a quick pick at it when it has quick picks. Mirrors Item.MaxFor. */
export function forPurpose(item: Item, purpose: Purpose | ''): Item {
	const most = item.staff_max_per_request;
	if (purpose !== 'staff' || most == null || most <= item.max_per_request) return item;
	const picks = item.quick_picks.length && !item.quick_picks.includes(most) ? [...item.quick_picks, most] : item.quick_picks;
	return { ...item, max_per_request: most, quick_picks: picks };
}

/** The items to show for a purpose, with its limits; everything until one is picked. */
export const itemsFor = (items: Item[], purpose: Purpose | ''): Item[] => items.filter((i) => offered(i, purpose)).map((i) => forPurpose(i, purpose));

/** "Up to 200 per request (400 for HQ staff), 2 per person", for the product page. */
export function limitFact(item: Item): string {
	const staff = item.staff_max_per_request != null && item.staff_max_per_request > item.max_per_request ? ` (${item.staff_max_per_request} for HQ staff)` : '';
	return `Up to ${item.max_per_request} per request${staff}${item.max_per_user != null ? `, ${item.max_per_user} per person` : ''}`;
}

/** Reads a purpose saved to localStorage; with none saved, "To share with friends" is picked. */
export const parsePurpose = (raw: string | null): Purpose | '' => PURPOSES.find((p) => p.value === raw)?.value ?? 'personal';

/** "Hack Club" for 'club'; '' for imported requests, which have no purpose. */
export const purposeLabel = (p: string): string => PURPOSES.find((x) => x.value === p)?.short ?? '';

/** What staff are here for: swag from the shop (the default), or postcards and posters printed for them. */
export type StaffNeed = 'swag' | 'print';

export const STAFF_NEEDS: { value: StaffNeed; label: string }[] = [
	{ value: 'swag', label: 'I want to request swag' },
	{ value: 'print', label: 'I want to get postcards / posters made' }
];

/** Reads a saved staff choice; requesting swag unless they picked printing. */
export const parseNeed = (raw: string | null): StaffNeed => (raw === 'print' ? 'print' : 'swag');

/** The print flow replaces the swag list only for staff who asked to get something made. */
export const printing = (purpose: Purpose | '', need: StaffNeed): boolean => purpose === 'staff' && need === 'print';

/** The teacher's classroom questions, empty. The student count starts blank, not 0: it's required. */
export const blankClassroom = (): Classroom => ({ school: '', grades: '', students: null });

/** Reads classroom details saved in a draft; undefined when there are none. */
export function readClassroom(raw: unknown): Classroom | undefined {
	if (!raw || typeof raw !== 'object') return undefined;
	const c = raw as Record<string, unknown>;
	const n = Number(c.students);
	return { school: String(c.school ?? ''), grades: String(c.grades ?? ''), students: c.students == null || !Number.isFinite(n) ? null : n };
}
