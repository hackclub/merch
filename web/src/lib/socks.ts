// Hack Club socks in 3D: the shape and the knit design, pure for tests;
// socks3d.ts draws them. A sock is a tube of knit cloth around a spine that runs
// down the leg from the cuff, turns at the ankle and runs out along the foot to
// the toe, as if on an invisible foot. The cloth's design is mapped by how far
// round the tube (u) and how far down the spine (v) a point is, so it follows the
// sock round the heel the way a knitted pattern does. Units are inches.
//
// The real socks (warehouse SKU Swa/Bra/Soc/1st) are
// white crew socks covered in hand-lettered black "HACK" rows with little
// doodles of Orpheus's head between the words, with a black cuff, heel and toe,
// and a red sole with the Hack Club banner on it.

/** Socks are items with the knit finish. */
export const isSocks = (item: { finish: string }) => item.finish === 'knit';

/** A men's crew sock on a size-9 foot. */
export const SOCK = {
	top: 8.5, // floor to the top of the cuff
	cuff: 1.4, // the black ribbed cuff, down from the top
	bend: 2, // radius of the spine's turn at the ankle
	footY: 1.15, // the spine's height along the foot: half the foot's height
	foot: 7.6, // the spine from the ankle to the tip of the toe
	toe: 1.8, // the black toe, back from the tip
	side: 1.6, // half the foot's width, its widest
	heelLen: 1.9, // half the black heel's length, along the spine
	cuffDepth: 1.3 // how far down inside the cuff the opening shows
};

const LEG = SOCK.top - SOCK.footY - SOCK.bend; // the straight leg, down to where it turns
const ARC = (Math.PI * SOCK.bend) / 2;
/** The spine's whole length, cuff to toe: how long the cloth is. */
export const SOCK_LEN = LEG + ARC + SOCK.foot;
/** Where the heel's middle is along the spine. */
export const HEEL_AT = LEG + ARC / 2;

type V2 = [number, number];

/**
 * The spine at s inches from the top of the cuff: its point p (x toward the toe,
 * y up), its direction t, and f, the way the front of the sock faces (the shin,
 * which turns into the top of the foot). The side of the sock is +z throughout.
 */
export function spine(s: number): { p: V2; t: V2; f: V2 } {
	let p: V2, t: V2;
	if (s <= LEG) {
		p = [0, SOCK.top - s];
		t = [0, -1];
	} else if (s <= LEG + ARC) {
		const a = (s - LEG) / SOCK.bend;
		p = [SOCK.bend - SOCK.bend * Math.cos(a), SOCK.footY + SOCK.bend - SOCK.bend * Math.sin(a)];
		t = [Math.sin(a), -Math.cos(a)];
	} else {
		p = [SOCK.bend + (s - LEG - ARC), SOCK.footY];
		t = [1, 0];
	}
	return { p, t, f: [-t[1], t[0]] };
}

const smooth = (a: number, b: number, x: number) => {
	const k = Math.min(1, Math.max(0, (x - a) / (b - a)));
	return k * k * (3 - 2 * k);
};
const lerp = (a: number, b: number, k: number) => a + (b - a) * k;

/**
 * How far the cloth stands from the spine at s: toward the front, the back and
 * the sides. The calf is a little fuller than the cuff and the ankle, the heel
 * pokes out behind the turn, the foot is wide and low, and the toe rounds off.
 */
export function radii(s: number): { front: number; back: number; side: number } {
	const calf = Math.sin(Math.PI * smooth(0.6, LEG + 0.5, s)) * 0.12;
	const toFoot = smooth(LEG - 0.6, LEG + ARC, s);
	let front = lerp(1.3 + calf * 0.6, 1.12, toFoot);
	let back = lerp(1.36 + calf, SOCK.footY, toFoot);
	let side = lerp(1.4 + calf * 0.6, SOCK.side, smooth(LEG, LEG + ARC + 2, s));
	// The ankle draws in a little where the heel's pocket starts.
	const ankle = Math.exp(-(((s - (LEG - 0.4)) / 0.8) ** 2)) * 0.1;
	front -= ankle;
	side -= ankle;
	back -= ankle * 1.6;
	// The heel's pocket, round behind the turn.
	back += 0.9 * Math.exp(-(((s - (HEEL_AT - 0.3)) / 0.85) ** 2));
	// The ball of the foot is the widest; the toe rounds off over its last 1.4 in.
	side += 0.06 * Math.exp(-(((s - (SOCK_LEN - 2.6)) / 1.2) ** 2));
	const d = (SOCK_LEN - s) / 1.4;
	const tip = d >= 1 ? 1 : Math.sqrt(Math.max(0, 1 - (1 - d) ** 2));
	return { front: front * lerp(0.55, 1, tip), back: back * tip, side: side * tip };
}

/** Soft floor: keeps the sole at y ≥ 0, flattened where it presses on the floor. */
const floor = (y: number) => (y + Math.sqrt(y * y + 0.006)) / 2;

/**
 * A point on the cloth: s down the spine, theta round it (0 at the front, π at
 * the back and the sole), r a share of the full radius (the inside of the cuff
 * is a little smaller). flat squashes it from the sides, as it lies in its pack.
 */
export function sockPoint(s: number, theta: number, r = 1, flat = 0): [number, number, number] {
	const { p, f } = spine(Math.min(Math.max(s, 0), SOCK_LEN));
	const R = radii(s);
	const c = Math.cos(theta), sn = Math.sin(theta);
	// The foot's bottom is squarer than its top: a flat sole.
	const sole = smooth(LEG, LEG + ARC, s);
	const cc = c < 0 ? -(Math.abs(c) ** lerp(1, 0.6, sole)) : c;
	// Ribs round the cuff.
	const rib = s < SOCK.cuff && r === 1 ? 0.012 * (1 + Math.cos(theta * 64)) : 0;
	// Flattened, the tube spreads out as wide as half its girth.
	const spread = 1 + 0.5 * flat;
	const along = ((c >= 0 ? R.front : R.back) * r + rib) * cc * spread;
	const across = (R.side * r + rib) * sn * (1 - 0.92 * flat);
	const y = p[1] + f[1] * along;
	return [p[0] + f[0] * along, flat ? y : floor(y), across];
}

/** Where the design is on the cloth: u round the sock, v from the toe (0) to the top of the cuff (1). */
export const sockUV = (s: number, theta: number): V2 => [1 - theta / (2 * Math.PI), 1 - s / SOCK_LEN];

export type SockMesh = { position: Float32Array; uv: Float32Array; index: Uint32Array; cols: number; rows: number; capCenter: number };

/**
 * The cloth as a grid of segs × rings quads (plus the opening and the toe's tip):
 * down the inside of the cuff, over its rolled top and down the outside to the
 * toe. The lining is closed at the bottom by a dark floor facing the opening,
 * so looking into the cuff from any side shows the inside of the sock, never
 * the room through it (only front faces are drawn). The grid's first and last columns are the same points (u = 1 and 0), so
 * the design wraps; socks3d.ts evens out their normals.
 */
export function sockMesh(segs: number, rings: number, flat = 0): SockMesh {
	const cols = segs + 1;
	// [s, r, lift]: inside the cuff (r < 1), its rolled top, then the outside.
	const steps: [number, number, number][] = [];
	const inside = Math.max(3, Math.round((rings * SOCK.cuffDepth) / SOCK_LEN));
	for (let k = 0; k <= inside; k++) steps.push([SOCK.cuffDepth * (1 - k / inside), 0.9, 0]);
	steps.push([0, 0.955, 0.06]);
	for (let k = 0; k < rings; k++) steps.push([(SOCK_LEN * k) / rings, 1, 0]);
	const pos: number[] = [], uv: number[] = [];
	for (const [s, r, lift] of steps) {
		const v = r < 1 ? sockUV(0.3, 0)[1] : sockUV(s, 0)[1];
		for (let i = 0; i < cols; i++) {
			const theta = (2 * Math.PI * i) / segs;
			const [x, y, z] = sockPoint(s, theta, r, flat);
			pos.push(x, y + lift, z);
			uv.push(sockUV(s, theta)[0], v);
		}
	}
	const index: number[] = [];
	const n = steps.length;
	for (let j = 0; j < n - 1; j++)
		for (let i = 0; i < segs; i++) {
			const a = j * cols + i, b = a + 1, c = a + cols, d = c + 1;
			index.push(a, b, c, b, d, c);
		}
	// Close the toe with a fan round its tip.
	const tip = pos.length / 3;
	const [tx, ty, tz] = sockPoint(SOCK_LEN, 0, 1, flat);
	pos.push(tx - 0.02, ty, tz);
	uv.push(0.5, 0);
	const last = (n - 1) * cols;
	for (let i = 0; i < segs; i++) index.push(last + i, last + i + 1, tip);
	// Close the lining's bottom: its own ring of points (a crisp edge) round a center on the leg's axis.
	const ring = pos.length / 3;
	for (let i = 0; i < cols; i++) {
		pos.push(pos[i * 3], pos[i * 3 + 1], pos[i * 3 + 2]);
		uv.push(0.5, uv[1]); // one point of the black cuff: plain dark, no knit fanning out from the middle
	}
	const capCenter = pos.length / 3;
	const { p: axis } = spine(SOCK.cuffDepth);
	pos.push(axis[0], axis[1], 0);
	uv.push(0.5, uv[1]);
	for (let i = 0; i < segs; i++) index.push(ring + i, capCenter, ring + i + 1);
	return { position: new Float32Array(pos), uv: new Float32Array(uv), index: new Uint32Array(index), cols, rows: n, capCenter };
}

export type SockRegion = 'cuff' | 'body' | 'heel' | 'sole' | 'toe';

/** Which part of the sock a point of its design is: u, v as in sockUV. */
export function sockRegion(u: number, v: number): SockRegion {
	const s = (1 - v) * SOCK_LEN;
	const back = Math.abs(2 * Math.PI * (1 - u) - Math.PI) / Math.PI; // 0 at the back, 1 at the front
	if (s < SOCK.cuff) return 'cuff';
	if (s > SOCK_LEN - SOCK.toe) return 'toe';
	if (((s - HEEL_AT) / SOCK.heelLen) ** 2 + (back / 0.5) ** 2 < 1) return 'heel';
	if (s > HEEL_AT && back < 0.5) return 'sole';
	return 'body';
}

/** One hand-lettered "HACK" or one doodle of Orpheus, placed on the flat design (inches). */
export type Mark = { kind: 'word' | 'doodle'; row: number; x: number; y: number; angle: number; scale: number };

/** Rows of the design, and how many times "HACK" goes round the sock in each. */
export const ROW_IN = 0.62;
export const PER_ROW = 4;

// The same "random" each time, so a sock looks the same in every view.
const jitter = (n: number) => {
	const x = Math.sin(n * 127.1 + 311.7) * 43758.5453;
	return x - Math.floor(x);
};

/**
 * The all-over design on a w × h sheet of cloth (inches; w is round the sock):
 * rows of "HACK", each followed by a doodle, PER_ROW times round so it meets
 * itself at the seam, every other row moved along half a step, each mark a
 * little tipped like it was drawn by hand.
 */
export function patternMarks(w: number, h: number): Mark[] {
	const step = w / PER_ROW;
	const marks: Mark[] = [];
	const rows = Math.ceil(h / ROW_IN) + 1;
	for (let row = 0; row < rows; row++) {
		const y = (row + 0.5) * ROW_IN;
		const start = ((row % 2) * step) / 2 + ((row * 0.37) % 1) * 0.3;
		for (let k = 0; k < PER_ROW; k++) {
			const n = row * PER_ROW + k;
			const x = (start + k * step) % w;
			marks.push({ kind: 'word', row, x, y: y + (jitter(n) - 0.5) * 0.06, angle: -0.1 + (jitter(n + 0.5) - 0.5) * 0.12, scale: 0.95 + jitter(n + 0.25) * 0.1 });
			marks.push({
				kind: 'doodle', row, x: (x + step * 0.56) % w, y: y + 0.04,
				angle: -0.08 + (jitter(n + 0.75) - 0.5) * 0.16, scale: 0.92 + jitter(n + 0.6) * 0.14
			});
		}
	}
	return marks;
}

/** Where to draw something at x on a design w wide that wraps round: again across the seam if it reaches over it. */
export function wrapCopies(x: number, reach: number, w: number): number[] {
	const xs = [x];
	if (x - reach < 0) xs.push(x + w);
	if (x + reach > w) xs.push(x - w);
	return xs;
}

/** How a sock sits in a scene: its position (inches) and turn (radians). */
export type Placement = { x: number; y: number; z: number; rotX: number; rotY: number };

/**
 * The pair on the product page: one sock standing as if worn, the other lying on
 * its side in front with its red sole and the Hack Club banner toward you, its
 * leg reaching back beside the standing one. Centered on x and z; w × d is the
 * floor they take up.
 */
export function pairLayout(): { standing: Placement; lying: Placement; w: number; d: number } {
	const heelX = -1.7, toeX = SOCK.bend + SOCK.foot;
	const legBack = SOCK.top - SOCK.footY;
	// Lying, its leg runs back along -z; the standing sock goes beside the leg, behind the foot.
	const lying = { x: 0, y: SOCK.side, z: 0, rotX: -Math.PI / 2, rotY: 0 };
	const standing = { x: 2 * SOCK.side + 0.4 - heelX, y: 0, z: -(2 * SOCK.footY + 0.4 + SOCK.side + 1.2), rotX: 0, rotY: 0.35 };
	const minX = heelX, maxX = standing.x + toeX, minZ = -legBack - 0.2, maxZ = SOCK.footY * 2;
	const cx = (minX + maxX) / 2, cz = (minZ + maxZ) / 2;
	for (const p of [lying, standing]) (p.x -= cx), (p.z -= cz);
	return { standing, lying, w: maxX - minX, d: maxZ - minZ };
}

/** A pair folded flat in its header card: how much table it takes and how tall n stand. */
export const PAIR_IN = { w: 12.2, d: 9.3, t: 0.6 };

export function sockPile(n: number): { w: number; d: number; height: number; count: number } {
	return { w: PAIR_IN.w, d: PAIR_IN.d, height: PAIR_IN.t * n, count: n };
}

/** What the product page says under the 3D view. */
export const sockFacts = () => 'A pair of crew socks · one size';
