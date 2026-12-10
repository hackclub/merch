import { describe, expect, it } from 'vitest';
import {
	isSocks, pairLayout, patternMarks, SOCK, SOCK_LEN, sockFacts, sockMesh, sockPile, sockRegion, spine, wrapCopies
} from './socks';

const bounds = (pos: Float32Array) => {
	const min = [Infinity, Infinity, Infinity], max = [-Infinity, -Infinity, -Infinity];
	for (let i = 0; i < pos.length; i += 3)
		for (let k = 0; k < 3; k++) {
			min[k] = Math.min(min[k], pos[i + k]);
			max[k] = Math.max(max[k], pos[i + k]);
		}
	return { min, max };
};

describe('isSocks', () => {
	it('is the knit finish', () => {
		expect(isSocks({ finish: 'knit' })).toBe(true);
		expect(isSocks({ finish: 'enamel' })).toBe(false);
		expect(isSocks({ finish: '' })).toBe(false);
	});
});

describe('spine', () => {
	it('runs down the leg, turns at the ankle and out along the foot', () => {
		const top = spine(0), end = spine(SOCK_LEN);
		expect(top.p[0]).toBeCloseTo(0);
		expect(top.p[1]).toBeCloseTo(SOCK.top);
		expect(top.t).toEqual([0, -1]);
		expect(end.t[0]).toBeCloseTo(1);
		expect(end.t[1]).toBeCloseTo(0);
		// The front of the leg (the shin) becomes the top of the foot.
		expect(end.f[1]).toBeCloseTo(1);
		expect(end.p[1]).toBeCloseTo(SOCK.footY);
		expect(end.p[0]).toBeGreaterThan(8);
	});
	it('has no jumps where the pieces meet', () => {
		for (let s = 0.05; s < SOCK_LEN; s += 0.05) {
			const a = spine(s - 0.05).p, b = spine(s).p;
			expect(Math.hypot(b[0] - a[0], b[1] - a[1])).toBeCloseTo(0.05, 3);
		}
	});
});

describe('sockMesh', () => {
	const mesh = sockMesh(48, 90);
	const { min, max } = bounds(mesh.position);

	it('stands on the floor, as tall as a crew sock, heel to toe about a foot long', () => {
		expect(min[1]).toBeGreaterThan(-0.05);
		expect(min[1]).toBeLessThan(0.05);
		expect(max[1]).toBeGreaterThan(SOCK.top - 0.05);
		expect(max[1]).toBeLessThan(SOCK.top + 0.2);
		expect(max[0] - min[0]).toBeGreaterThan(10);
		expect(max[0] - min[0]).toBeLessThan(12.5);
		// About 3 in across, like a foot.
		expect(max[2] - min[2]).toBeGreaterThan(2.8);
		expect(max[2] - min[2]).toBeLessThan(3.8);
	});

	it('pokes its heel out behind the ankle', () => {
		let heelX = Infinity, ankleX = Infinity;
		for (let i = 0; i < mesh.position.length; i += 3) {
			const x = mesh.position[i], y = mesh.position[i + 1];
			if (y < 2) heelX = Math.min(heelX, x);
			if (y > 3 && y < 3.6) ankleX = Math.min(ankleX, x);
		}
		expect(heelX).toBeLessThan(ankleX - 0.15);
	});

	it('maps the cloth onto 0…1 with an index into it', () => {
		for (const v of mesh.uv) {
			expect(v).toBeGreaterThanOrEqual(0);
			expect(v).toBeLessThanOrEqual(1);
		}
		const n = mesh.position.length / 3;
		expect(mesh.index.length % 3).toBe(0);
		for (const i of mesh.index) expect(i).toBeLessThan(n);
		expect(mesh.uv.length / 2).toBe(n);
	});

	it('closes the inside of the cuff, so you never see through the sock', () => {
		// A floor inside the cuff, on the leg's axis, joined to every point round the lining's bottom.
		const cap = mesh.capCenter;
		expect(mesh.position[cap * 3]).toBeCloseTo(0, 1);
		expect(mesh.position[cap * 3 + 1]).toBeCloseTo(SOCK.top - SOCK.cuffDepth, 1);
		expect(mesh.position[cap * 3 + 2]).toBeCloseTo(0, 5);
		const fan = [];
		for (let t = 0; t < mesh.index.length; t += 3) if (mesh.index.slice(t, t + 3).includes(cap)) fan.push(t);
		expect(fan.length).toBe(48);
		// It faces up, out of the opening, so it isn't culled from above.
		const [a, b, c] = [mesh.index[fan[0]], mesh.index[fan[0] + 1], mesh.index[fan[0] + 2]].map((i) => [...mesh.position.slice(i * 3, i * 3 + 3)]);
		const u = [b[0] - a[0], b[1] - a[1], b[2] - a[2]], w = [c[0] - a[0], c[1] - a[1], c[2] - a[2]];
		expect(u[2] * w[0] - u[0] * w[2]).toBeGreaterThan(0);
	});

	it('has no stray points round the cuff (no spikes off its rim)', () => {
		for (let i = 0; i < mesh.position.length; i += 3) {
			if (mesh.position[i + 1] < SOCK.top - SOCK.cuff - 0.2) continue;
			expect(Math.hypot(mesh.position[i], mesh.position[i + 2])).toBeLessThan(1.5);
		}
		// Every triangle is a real triangle: no zero-area slivers.
		const p = (i: number) => [...mesh.position.slice(i * 3, i * 3 + 3)];
		for (let t = 0; t < mesh.index.length; t += 3) {
			const [a, b, c] = [p(mesh.index[t]), p(mesh.index[t + 1]), p(mesh.index[t + 2])];
			const u = [b[0] - a[0], b[1] - a[1], b[2] - a[2]], w = [c[0] - a[0], c[1] - a[1], c[2] - a[2]];
			const area = Math.hypot(u[1] * w[2] - u[2] * w[1], u[2] * w[0] - u[0] * w[2], u[0] * w[1] - u[1] * w[0]);
			expect(area).toBeGreaterThan(1e-7);
		}
	});

	it('lies flat, as it comes in its pack, when flattened', () => {
		const flat = bounds(sockMesh(48, 90, 1).position);
		expect(flat.max[2] - flat.min[2]).toBeLessThan(0.6);
		expect(flat.max[1]).toBeGreaterThan(SOCK.top - 0.3);
	});
});

describe('sockRegion', () => {
	const at = (s: number, theta: number) => sockRegion(1 - theta / (2 * Math.PI), 1 - s / SOCK_LEN);
	it('knows the black cuff, heel and toe, the red sole and the white body', () => {
		expect(at(0.5, 0)).toBe('cuff');
		expect(at(3, 0)).toBe('body'); // the shin
		expect(at(3, Math.PI)).toBe('body'); // the calf
		const heel = SOCK.top - SOCK.footY - SOCK.bend + (Math.PI * SOCK.bend) / 4;
		expect(at(heel, Math.PI)).toBe('heel');
		expect(at(SOCK_LEN - 3.5, Math.PI)).toBe('sole');
		expect(at(SOCK_LEN - 3.5, 0)).toBe('body'); // the top of the foot
		expect(at(SOCK_LEN - 0.4, 0)).toBe('toe');
		expect(at(SOCK_LEN - 0.4, Math.PI)).toBe('toe');
	});
});

describe('patternMarks', () => {
	const W = 9.4, H = SOCK_LEN;
	const marks = patternMarks(W, H);
	it('repeats a whole number of times around, so the pattern has no seam', () => {
		const rows = new Map<number, number[]>();
		for (const m of marks.filter((m) => m.kind === 'word')) rows.set(m.row, [...(rows.get(m.row) ?? []), m.x]);
		for (const xs of rows.values()) {
			xs.sort((a, b) => a - b);
			expect(xs.length).toBe(4);
			for (let i = 1; i < xs.length; i++) expect(xs[i] - xs[i - 1]).toBeCloseTo(W / 4, 0);
		}
	});
	it('alternates HACK with an Orpheus doodle, rows staggered, down the whole sock', () => {
		expect(marks.filter((m) => m.kind === 'doodle').length).toBe(marks.filter((m) => m.kind === 'word').length);
		const first = marks.filter((m) => m.row === 0 && m.kind === 'word')[0].x;
		const second = marks.filter((m) => m.row === 1 && m.kind === 'word')[0].x;
		expect(Math.abs(second - first)).toBeGreaterThan(0.3);
		expect(Math.max(...marks.map((m) => m.y))).toBeGreaterThan(H - 1);
		for (const m of marks) expect(m.x).toBeGreaterThanOrEqual(0), expect(m.x).toBeLessThan(W);
	});
	it('is the same every time (no flicker between views)', () => {
		expect(patternMarks(W, H)).toEqual(marks);
	});
});

describe('wrapCopies', () => {
	it('draws a mark again across the seam when it reaches over it', () => {
		expect(wrapCopies(0.2, 1, 10)).toEqual([0.2, 10.2]);
		const [a, b] = wrapCopies(9.7, 1, 10);
		expect(a).toBe(9.7);
		expect(b).toBeCloseTo(-0.3);
		expect(wrapCopies(5, 1, 10)).toEqual([5]);
	});
});

describe('pairLayout', () => {
	it('stands one sock and lays the other on its side, not touching', () => {
		const { standing, lying, w, d } = pairLayout();
		expect(standing.rotX).toBe(0);
		expect(Math.abs(lying.rotX)).toBeCloseTo(Math.PI / 2);
		// The lying sock's sole faces the viewer (+z) and it rests on the floor.
		expect(lying.y).toBeGreaterThan(1);
		const gap = Math.abs(standing.z - lying.z);
		expect(gap).toBeGreaterThan(SOCK.side * 2);
		expect(w).toBeGreaterThan(10);
		expect(d).toBeGreaterThan(5);
	});
});

describe('sockPile', () => {
	it('stacks pairs in their packs, about 0.6 in each', () => {
		const p = sockPile(3);
		expect(p.count).toBe(3);
		expect(p.height).toBeCloseTo(1.8);
		expect(p.w).toBeGreaterThan(10);
		expect(p.d).toBeGreaterThan(7);
	});
});

describe('sockFacts', () => {
	it('says what it is', () => {
		expect(sockFacts()).toBe('A pair of crew socks · one size');
	});
});
