// Hack Club socks in 3D (socks.ts has the shape and the design). The knit design
// is painted on a canvas in code (hand-lettered "HACK" rows with Orpheus
// doodles, black cuff, heel and toe, a red sole with the Hack Club banner), so the
// socks need no photo to show. A fine knit of stitches catches the light over it,
// and the cuff has real ribs. The product page shows a pair beside a phone: one
// standing as if worn, the other lying on its side with its sole toward you.
// The haul (haul3d.ts) stacks pairs flat in their kraft header cards. Units are inches.
import * as THREE from 'three';
import { FLAG, FLAG_BANNER, FLAG_LETTERS } from './flag';
import { createPhone, createStage, type Viewer } from './paper3d';
import { GAP_IN, PHONE } from './scale';
import { HEEL_AT, pairLayout, patternMarks, SOCK, SOCK_LEN, sockMesh, wrapCopies, type Mark } from './socks';

export type SocksOptions = {
	kind: 'socks';
	front: string; // a photo, shown until the 3D view is ready or without WebGL ('' for none)
	phone?: boolean; // stand a phone beside them for scale (default true)
};

// The cloth's colors, from photos of the real socks under daylight.
const WHITE = '#f1f0eb';
const INK = '#121213';
const RED = '#d3313a';
const KRAFT = '#c9ad80';

/** The design's width: the sock's girth, round the calf. */
const AROUND = 9.4;

// Letter strokes in a box 1 tall (y down), about 0.7 wide, like the brush lettering on the socks.
const GLYPHS: Record<string, [number, number][][]> = {
	H: [[[0.06, 0], [0, 1]], [[0.64, 0.02], [0.6, 1]], [[0.03, 0.52], [0.62, 0.46]]],
	A: [[[0, 1], [0.34, 0], [0.7, 1]], [[0.16, 0.63], [0.56, 0.6]]],
	C: [Array.from({ length: 11 }, (_, i): [number, number] => {
		const a = (0.3 + 1.42 * (i / 10)) * Math.PI;
		return [0.42 + 0.4 * Math.cos(a), 0.5 - 0.5 * Math.sin(a)];
	})],
	K: [[[0.06, 0], [0.03, 1]], [[0.62, 0.02], [0.08, 0.56]], [[0.26, 0.4], [0.68, 1]]]
};

/** "HACK", 1 tall, centered on (0, 0): bold brush strokes, each letter a little askew. */
function drawWord(ctx: CanvasRenderingContext2D, seed: number) {
	ctx.lineWidth = 0.19;
	const letters = 'HACK';
	for (let i = 0; i < 4; i++) {
		ctx.save();
		ctx.translate(-1.55 + i * 0.84, -0.5 + Math.sin(seed * 3.1 + i * 1.7) * 0.05);
		ctx.rotate(Math.sin(seed * 1.3 + i * 2.9) * 0.09);
		ctx.beginPath();
		for (const stroke of GLYPHS[letters[i]]) {
			ctx.moveTo(stroke[0][0], stroke[0][1]);
			for (const [x, y] of stroke.slice(1)) ctx.lineTo(x, y);
		}
		ctx.stroke();
		ctx.restore();
	}
}

/** Orpheus's head drawn in one thin line, trailing a long wavy neck, about 2.4 wide by 1 tall (in word heights). */
function drawDoodle(ctx: CanvasRenderingContext2D) {
	ctx.lineWidth = 0.055;
	ctx.beginPath();
	// The neck, from the left, rising into the head.
	ctx.moveTo(-1.25, 0.28);
	ctx.bezierCurveTo(-0.95, 0.42, -0.65, 0.05, -0.32, 0.12);
	// The head: a long snout pointing right, round at the back.
	ctx.bezierCurveTo(-0.35, -0.12, -0.05, -0.42, 0.45, -0.36);
	ctx.bezierCurveTo(0.95, -0.3, 1.2, -0.12, 1.08, 0.08);
	ctx.bezierCurveTo(0.98, 0.26, 0.5, 0.3, 0.12, 0.24);
	ctx.bezierCurveTo(-0.08, 0.21, -0.22, 0.18, -0.32, 0.12);
	// The eye.
	ctx.moveTo(0.18, -0.1);
	ctx.ellipse(0.1, -0.1, 0.08, 0.07, 0, 0, Math.PI * 2);
	// The nostrils and the smile: a little "ɛ3".
	ctx.moveTo(0.52, -0.2);
	ctx.quadraticCurveTo(0.42, -0.14, 0.52, -0.08);
	ctx.quadraticCurveTo(0.42, -0.02, 0.54, 0.04);
	ctx.moveTo(0.64, -0.2);
	ctx.quadraticCurveTo(0.74, -0.14, 0.64, -0.08);
	ctx.quadraticCurveTo(0.74, -0.02, 0.62, 0.04);
	ctx.moveTo(0.3, 0.12);
	ctx.quadraticCurveTo(0.6, 0.2, 0.9, 0.06);
	ctx.stroke();
}

const WORD_IN = 0.42; // the lettering's height on the sock

function drawMark(ctx: CanvasRenderingContext2D, m: Mark, x: number, n: number) {
	ctx.save();
	ctx.translate(x, m.y);
	ctx.rotate(m.angle);
	ctx.scale(WORD_IN * m.scale, WORD_IN * m.scale);
	if (m.kind === 'word') drawWord(ctx, n);
	else {
		ctx.scale(1.2, 1.2); // the doodles are drawn a little bigger than the words
		drawDoodle(ctx);
	}
	ctx.restore();
}

/** The banner on the sole: its outline and letters in white, reading along the foot toward the toe. */
function drawFlag(ctx: CanvasRenderingContext2D, x: number, y: number, len: number) {
	const k = len / FLAG.w;
	ctx.save();
	ctx.translate(x, y);
	ctx.rotate(Math.PI / 2);
	ctx.scale(k, k);
	ctx.translate(-FLAG.w / 2, -FLAG.h / 2);
	ctx.strokeStyle = WHITE;
	ctx.fillStyle = WHITE;
	ctx.lineWidth = 9;
	ctx.lineJoin = 'round';
	ctx.stroke(new Path2D(FLAG_BANNER));
	for (const d of FLAG_LETTERS) ctx.fill(new Path2D(d));
	ctx.restore();
}

/**
 * The whole design, w × h pixels: u (x) round the sock, from the top of the cuff
 * (y = 0) down to the toe. sockRegion (socks.ts) says the same in numbers.
 */
export function drawSockArt(ctx: CanvasRenderingContext2D, w: number, h: number) {
	const sx = w / AROUND, sy = h / SOCK_LEN;
	ctx.save();
	ctx.scale(sx, sy); // inches from here on
	ctx.fillStyle = WHITE;
	ctx.fillRect(0, 0, AROUND, SOCK_LEN);
	ctx.strokeStyle = INK;
	ctx.lineCap = 'round';
	ctx.lineJoin = 'round';
	patternMarks(AROUND, SOCK_LEN).forEach((m, n) => {
		for (const x of wrapCopies(m.x, 1, AROUND)) drawMark(ctx, m, x, n);
	});
	// The red sole, from under the heel to the toe, round the bottom half of the foot.
	const toeAt = SOCK_LEN - SOCK.toe;
	ctx.fillStyle = RED;
	ctx.fillRect(AROUND * 0.25, HEEL_AT, AROUND * 0.5, toeAt - HEEL_AT);
	drawFlag(ctx, AROUND / 2, HEEL_AT + SOCK.heelLen + (toeAt - HEEL_AT - SOCK.heelLen) / 2, 3.1);
	// The black heel's pocket, toe and cuff.
	ctx.fillStyle = INK;
	ctx.beginPath();
	ctx.ellipse(AROUND / 2, HEEL_AT, AROUND * 0.25, SOCK.heelLen, 0, 0, Math.PI * 2);
	ctx.fill();
	ctx.fillRect(0, toeAt, AROUND, SOCK.toe);
	ctx.fillRect(0, 0, AROUND, SOCK.cuff);
	// The cuff's ribs, a shade lighter on their ridges.
	ctx.strokeStyle = 'rgba(255,255,255,0.07)';
	ctx.lineWidth = AROUND / 64 / 2.5;
	ctx.beginPath();
	for (let i = 0; i < 64; i++) {
		const x = ((i + 0.5) * AROUND) / 64;
		ctx.moveTo(x, 0);
		ctx.lineTo(x, SOCK.cuff);
	}
	ctx.stroke();
	ctx.restore();
}

// Painted once per size and shared by every sock on the page.
const arts = new Map<number, HTMLCanvasElement>();
function sockArt(w: number): HTMLCanvasElement {
	let c = arts.get(w);
	if (!c) {
		c = document.createElement('canvas');
		c.width = w;
		c.height = w * 2;
		drawSockArt(c.getContext('2d')!, c.width, c.height);
		arts.set(w, c);
	}
	return c;
}

// Knit stitches: columns of little Vs, as a bump map. One tile is 4 × 4 stitches.
let knit: HTMLCanvasElement | null = null;
function knitTile(): HTMLCanvasElement {
	if (knit) return knit;
	const n = 64, cell = n / 4;
	const c = document.createElement('canvas');
	c.width = c.height = n;
	const ctx = c.getContext('2d')!;
	ctx.fillStyle = '#3a3a3a';
	ctx.fillRect(0, 0, n, n);
	const leg = (x: number, y: number, a: number) => {
		const g = ctx.createRadialGradient(0, 0, 0, 0, 0, cell * 0.42);
		g.addColorStop(0, '#f0f0f0');
		g.addColorStop(1, '#3a3a3a');
		ctx.save();
		ctx.translate(x, y);
		ctx.rotate(a);
		ctx.scale(0.42, 1);
		ctx.fillStyle = g;
		ctx.beginPath();
		ctx.arc(0, 0, cell * 0.48, 0, Math.PI * 2);
		ctx.fill();
		ctx.restore();
	};
	for (let j = -1; j <= 4; j++)
		for (let i = 0; i < 4; i++) {
			const x = i * cell, y = j * cell;
			// Each stitch is two legs leaning in toward the bottom of the V.
			for (const dx of [0, n, -n]) {
				leg(x + cell * 0.3 + dx, y + cell * 0.5, -0.45);
				leg(x + cell * 0.7 + dx, y + cell * 0.5, 0.45);
			}
		}
	return (knit = c);
}

/** Wales (stitch columns) per inch round the sock and courses (rows) per inch down it. */
const WALES_IN = 15, COURSES_IN = 18;

/** Soft knit cotton printed with the socks' design. */
export function sockMaterial(artWidth: number, anisotropy = 4): THREE.MeshPhysicalMaterial {
	const map = new THREE.CanvasTexture(sockArt(artWidth));
	map.colorSpace = THREE.SRGBColorSpace;
	map.wrapS = THREE.RepeatWrapping;
	map.anisotropy = anisotropy;
	const bump = new THREE.CanvasTexture(knitTile());
	bump.wrapS = bump.wrapT = THREE.RepeatWrapping;
	bump.repeat.set(Math.round((AROUND * WALES_IN) / 4), Math.round((SOCK_LEN * COURSES_IN) / 4));
	bump.anisotropy = anisotropy;
	return new THREE.MeshPhysicalMaterial({
		map, bumpMap: bump, bumpScale: 0.8, roughness: 0.95,
		// A little fuzz at grazing angles; more would wash the black cuff out to grey.
		sheen: 0.2, sheenRoughness: 0.8, sheenColor: new THREE.Color(0x8a8a8a)
	});
}

/** One sock, standing on y = 0; flat = 1 squashes it flat, as it lies in its pack. */
export function sockGeometry(segs: number, rings: number, flat = 0): THREE.BufferGeometry {
	const m = sockMesh(segs, rings, flat);
	const geo = new THREE.BufferGeometry();
	geo.setAttribute('position', new THREE.BufferAttribute(m.position, 3));
	geo.setAttribute('uv', new THREE.BufferAttribute(m.uv, 2));
	geo.setIndex(new THREE.BufferAttribute(m.index, 1));
	geo.computeVertexNormals();
	// The seam's two columns are the same points: give them the same normal, so it doesn't show.
	const nrm = geo.getAttribute('normal') as THREE.BufferAttribute;
	const v = new THREE.Vector3(), w = new THREE.Vector3();
	for (let j = 0; j < m.rows; j++) {
		const a = j * m.cols, b = a + m.cols - 1;
		v.fromBufferAttribute(nrm, a).add(w.fromBufferAttribute(nrm, b)).normalize();
		nrm.setXYZ(a, v.x, v.y, v.z);
		nrm.setXYZ(b, v.x, v.y, v.z);
	}
	geo.computeBoundingBox();
	return geo;
}

function place(o: THREE.Object3D, p: { x: number; y: number; z: number; rotX: number; rotY: number }) {
	o.position.set(p.x, p.y, p.z);
	o.rotation.set(p.rotX, p.rotY, 0, 'YXZ');
}

/** The pair: one standing, one lying on its side in front, sole out (pairLayout). */
export function createPair(segs: number, rings: number, artWidth: number, anisotropy?: number): THREE.Group {
	const geo = sockGeometry(segs, rings);
	const mat = sockMaterial(artWidth, anisotropy);
	const { standing, lying } = pairLayout();
	const group = new THREE.Group();
	for (const p of [standing, lying]) {
		const sock = new THREE.Mesh(geo, mat);
		sock.castShadow = sock.receiveShadow = true;
		place(sock, p);
		group.add(sock);
	}
	return group;
}

/** The kraft header card folded over a flat pair's cuffs, printed with the banner in black (made once; three.js uploads it again if a view disposed it). */
let card: { geo: THREE.BoxGeometry; mat: THREE.MeshStandardMaterial } | null = null;
function headerCard(): THREE.Mesh {
	if (card) return new THREE.Mesh(card.geo, card.mat);
	const c = document.createElement('canvas');
	c.width = 256;
	c.height = 192;
	const ctx = c.getContext('2d')!;
	ctx.fillStyle = KRAFT;
	ctx.fillRect(0, 0, c.width, c.height);
	ctx.save();
	ctx.translate(c.width / 2, c.height * 0.42);
	ctx.rotate(-0.12);
	const k = 150 / FLAG.w;
	ctx.scale(k, k);
	ctx.translate(-FLAG.w / 2, -FLAG.h / 2);
	ctx.fillStyle = '#2a2421';
	ctx.fill(new Path2D(FLAG_BANNER));
	ctx.fillStyle = KRAFT;
	for (const d of FLAG_LETTERS) ctx.fill(new Path2D(d));
	ctx.restore();
	const map = new THREE.CanvasTexture(c);
	map.colorSpace = THREE.SRGBColorSpace;
	card = { geo: new THREE.BoxGeometry(3.6, 2.6, 0.04), mat: new THREE.MeshStandardMaterial({ map, roughness: 0.85 }) };
	return new THREE.Mesh(card.geo, card.mat);
}

/**
 * A pair as it ships: two socks flat on top of each other with a header card
 * over the cuffs, lying on y = 0 and centered in PAIR_IN's footprint.
 */
export function createPackedPair(geo: THREE.BufferGeometry, mat: THREE.Material): THREE.Group {
	const pair = new THREE.Group(); // in the socks' own side view: x toward the toe, y up the leg
	const t = (geo.boundingBox?.max.z ?? 0.15) * 2;
	for (let i = 0; i < 2; i++) {
		const sock = new THREE.Mesh(geo, mat);
		sock.position.z = (i - 0.5) * t * 0.95;
		sock.castShadow = sock.receiveShadow = true;
		pair.add(sock);
	}
	const front = headerCard(), back = headerCard();
	front.position.set(0.05, SOCK.top - 1.05, t + 0.03);
	back.position.set(0.05, SOCK.top - 1.05, -t - 0.03);
	back.rotation.y = Math.PI;
	for (const m of [front, back]) (m.castShadow = true), pair.add(m);
	// Laid down flat, toe to the right, the leg reaching away from you.
	const flat = new THREE.Group();
	pair.rotation.x = -Math.PI / 2;
	const box = geo.boundingBox!;
	pair.position.set(-(box.min.x + box.max.x) / 2, t + 0.05, (box.min.y + box.max.y) / 2);
	flat.add(pair);
	return flat;
}

const PAIR_TURN = -0.6;

/** The pair beside a phone, turning slowly like the prints do. */
export function createSocksViewer(canvas: HTMLCanvasElement, opts: SocksOptions, onReady: () => void): Viewer {
	const withPhone = opts.phone !== false;
	const shared = canvas.dataset.gl === 'shared';
	const { w, d } = pairLayout();
	// It turns, so give it room for the floor it sweeps, not just its front.
	const span = Math.max(w, d) * 1.12;
	const sceneW = withPhone ? span + GAP_IN + PHONE.w : span;
	const sceneH = Math.max(SOCK.top, withPhone ? PHONE.h : 0);
	const left = -sceneW / 2;
	const stage = createStage(canvas, sceneW, sceneH);
	const pivot = new THREE.Group();
	pivot.position.set(left + span / 2, 0, 0);
	// Tiles are small: a coarser sock and design than the product page's.
	const pair = shared ? createPair(72, 140, 1024, 4) : createPair(160, 300, 2048, stage.renderer.capabilities.getMaxAnisotropy());
	// Turned so the views' resting angle shows both socks' shapes, the black heel and the banner on the sole, not a sole end-on.
	pair.rotation.y = PAIR_TURN;
	pivot.add(pair);
	stage.scene.add(pivot);
	if (withPhone) {
		const phone = createPhone();
		phone.position.set(left + span + GAP_IN + PHONE.w / 2, PHONE.h / 2, 0);
		stage.scene.add(phone);
	}
	onReady();

	const viewer: Viewer = {
		angle: 0,
		zoom: 1,
		resize: stage.resize,
		render() {
			pivot.rotation.y = viewer.angle;
			// Frame the whole scene at zoom 1; zooming moves toward the socks.
			const x = THREE.MathUtils.lerp(0, pivot.position.x, Math.min(1, (1 - viewer.zoom) * 1.6));
			stage.frame(x, sceneW, sceneH, viewer.zoom);
			stage.render();
		},
		dispose: stage.dispose
	};
	return viewer;
}
