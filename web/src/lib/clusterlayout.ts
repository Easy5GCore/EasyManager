/*
 * The EasyCore cluster diagram's layout: where every box, line, label and line
 * jump of the drawing goes, from the cluster view (cluster.ts) alone, and the
 * check that proves the drawing clean (checkLayout). ClusterDiagram.tsx draws
 * exactly these; clusterlayout.test.ts runs the check over every design,
 * every shape of the cluster and every host the page can be served from.
 *
 * The picture: the pairs' headers across the top, then the L3 transit drawn
 * twice, as a tube across the top and another across the bottom (one OSPF
 * segment), each labelled at its far left. The upstream router sits on the
 * top tube, centred on it (halfway between its ends), and is drawn again,
 * faint, centred under the bottom one (the same router: one segment). Between
 * the tubes the pairs stand in columns, (the Wi-Fi gateway,) EasyIMS, the
 * core, EasyDNS, then the ePDG: Node A in the top row, dropping up from its middle to the top tube, Node B in the
 * bottom row, dropping down to the bottom tube, and the pair's own lines
 * straight between them, evenly spaced about the column's middle (three: the
 * heartbeat on it, the ha0 link and the replication either side; two: one
 * either side of it). Each pair's header is centred over its column, in line
 * with its drops.
 *
 * Inside each tube every node has a lane of its own: from its port, where its
 * drop meets the tube, along the tube to the router's port (nodes left of the
 * router run right, nodes right of it run left; the nearer node on the track
 * by the drops, the farther one on the track by the router, so no two lanes
 * meet). The diagram draws a node's lane by its state: flowing when it is the
 * active node, faint when standby, none when down or not known.
 *
 * The core's eight BGP sessions are a line each, node to node, in the two
 * gaps beside the core. The core stands in the middle so that the gap to
 * EasyIMS is the mirror image of the gap to EasyDNS: one gap is routed and
 * mirrored into the other. The ePDG has no BGP, so it stands to the right of
 * EasyDNS, outside the mirrored block, where it touches only the two tubes.
 * The Wi-Fi gateway (EasyAGW), when the stack has one, has no BGP either: it
 * stands at the left end, left of EasyIMS after a gap as narrow as the
 * ePDG's, a pair like the others (or a single node) that touches only the
 * two tubes; its links (S2a to the core, STa to the ePDG's AAA) are written
 * under its header, as the ePDG's are. At the left end it balances the ePDG
 * and the EasyManager on the right: the router stays centred on the tubes
 * with at most three lanes on either side of it (a tube has room for three
 * tracks), and without an EasyManager the core stands right under the router.
 * Without a Wi-Fi gateway the drawing is unchanged.
 *
 * In each gap, Node A to Node A and Node B to Node B run straight across. The
 * two diagonals (Core A to the far Node B, Core B to the far Node A) are each
 * DESIGN's own: straight, smooth curves, or a metro map's level runs and 45
 * degree joins. They must cross: the gap is closed by the two cards on each
 * side, their pair lines and the two tubes, and each diagonal joins opposite
 * corners of it. So the fewest crossings is one per gap, two in all, and
 * every design has exactly that. Each crossing is drawn as a line jump: one
 * line hops over the other in a small semicircle ("crosses, not connected").
 * The rule: a BGP line hops over any other line; of two BGP lines, the one
 * from Core A hops.
 *
 * An EasyManager, when the cluster has one, is one more node: a single card
 * in a column of its own at the right end (right of the ePDG), level with the Node A row, with its
 * drop up to the top tube only (it is one node, not a pair: no Node B, no
 * pair lines, no BGP, no Make Active), its own header centred over it, and
 * its own lane in the top tube. Without one the drawing is unchanged. An
 * EasyManager that runs as a pair (two nodes) is drawn as the products' pairs
 * are: Node A in the Node A row with its drop up to the top tube, Node B in
 * the Node B row with its drop down to the bottom one, the heartbeat between
 * them on the column's middle, the header centred over the pair, its own lane
 * in each tube; Make Active on each card when the host app gives a call.
 *
 * Every pair line and every BGP line is labelled at both ends, each end
 * saying what is at that end (the node's address, when it was last heard,
 * the session's state there); a pair line's title and state sit in its middle.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS, EasyDNS and EasyManager (see
 * cluster.ts and cluster.shared.json).
 */

import type { ClusterEnd, ClusterKind, ClusterLineView, ClusterLinkView, ClusterManagerView, ClusterNodeView, ClusterNote, ClusterPairView, ClusterSessionView, ClusterTone, ClusterView } from "./cluster.ts";

/** The columns, left to right: the Wi-Fi gateway (no BGP) at the left end, the core between the two pairs it peers with over BGP, the ePDG (no BGP) after them; a kind the view does not draw (no Wi-Fi gateway) has no column. */
export const DRAW_ORDER: ClusterKind[] = ["agw", "ims", "core", "dns", "epdg"];

/** The designs the reader picks between (the diagram's Design switch): how the two diagonals of each BGP gap run. */
export const DESIGNS = [
  { id: "straight", name: "Straight", title: "Straight: Straight Lines Node to Node, the Two Diagonals Crossing at Right Angles in the Middle of Each Gap" },
  { id: "curves", name: "Curves", title: "Curves: Smooth Mirrored Curves, Crossing at Right Angles in the Middle of Each Gap" },
  { id: "metro", name: "Metro", title: "Metro: Each Line Leaves Its Node Level, Then Runs at 45 Degrees, Like a Metro Map" },
] as const;
export type DesignId = (typeof DESIGNS)[number]["id"];
export const DEFAULT_DESIGN: DesignId = "metro";
/** OLD_DESIGNS: what the Design switch kept before, by its former number, as today's designs (a former design's id falls back to DEFAULT_DESIGN). */
const OLD_DESIGNS: Record<string, DesignId> = { "1": "straight", "5": "curves", "6": "metro" };

/** readDesign is the reader's design from what the browser kept: DEFAULT_DESIGN when nothing, or a design there is no longer. */
export function readDesign(stored: string | null): DesignId {
  return DESIGNS.find((x) => x.id === stored)?.id ?? (stored ? OLD_DESIGNS[stored] : undefined) ?? DEFAULT_DESIGN;
}

/** textW estimates a label's width in the drawing (no layout pass): generous, so the checks hold in any sans font. */
export const textW = (t: string, size: number, mono?: boolean, bold?: boolean) => t.length * size * (mono ? 0.61 : bold ? 0.6 : 0.55);

/** The canvas margin, a card's width and its rows' pitch. */
export const M = 20;
export const CW = 272;
export const ROW = 19;
/** The card rows' first baseline, down from the card's top. */
export const ROW_Y = 68;
/** The Transit row is the card's second row (MGMT, then Transit). */
const TRANSIT_ROW = 1;
/**
 * A node card's Make Active button: under its rows (the last is Version, or
 * a Detail), over its Floating Addresses; its size, and the room it adds to
 * the card (every card grows by ACT_H). Beside it, in ACT_NOTE_W, the reason
 * it is disabled.
 */
export const ACT = { w: 104, h: 24 };
export const ACT_H = 32;
export const ACT_NOTE_W = CW - 24 - ACT.w - 8;

/**
 * cardParts are a node card's parts below its header, for rowsN rows: where
 * the rows end, the Make Active button, the rule over the floating
 * addresses (sep) and their heading's top (floatY).
 */
export function cardParts(b: { x: number; y: number }, rowsN: number): { rowsEnd: number; act: LBox; sep: number; floatY: number } {
  const rowsEnd = b.y + ROW_Y - 10 + rowsN * ROW;
  const floatY = rowsEnd + 14 + ACT_H;
  return { rowsEnd, act: { id: "act", kind: "act", x: b.x + 12, y: rowsEnd + 4, w: ACT.w, h: ACT.h }, sep: floatY - 8, floatY };
}
/** The router's size; it stands this far under the tallest pair header, and the top tube this far under it. The router drawn again under the bottom tube (as far under it), this high. */
const ROUTER = { w: 270, h: 78 };
const HEAD_GAP = 16;
const RISER_H = 46;
const GHOST_H = 56;
/** The transit's tube: its width and its wall's (every line, box and label keeps clear of it by half its width more). */
export const TUBE_W = 20;
export const TUBE_WALL = 3;
/**
 * A node's lane inside its tube: its width; its track, this far either side
 * of the tube's middle (the near track by the drops, the far one by the
 * router); where it turns into the router's port, this far from the port's
 * middle (the nearer node first); the router's port's width; and how far
 * apart two lanes keep.
 */
export const LANE_W = 2.5;
const LANE_TRACK = 3;
const LANE_TURN = [6, 12];
/** Three lanes on one side of the router (the top tube with an EasyManager): the tracks (near, middle, far), this far from the tube's middle, and where each turns into the port. */
const LANE_TRACK3 = [4, 0, -4];
const LANE_TURN3 = [4, 9, 14];
export const ROUTER_PORT = 32;
export const LANE_SEP = LANE_W + 1.5;
/** Each node's drop, from the middle of its card: Node A's row this far under the top tube, Node B's this far over the bottom one. */
const DROP_H = 50;
/** Between Node A and Node B: the pair's lines, their end labels and their titles. */
const PAIR_GAP = 150;
/** The gap beside the core, where its BGP sessions run (the same on both sides), and the gap before the ePDG. */
export const GAP = 360;
const EPDG_GAP = 120;
/** The gap after the Wi-Fi gateway's column, before EasyIMS's: as the ePDG's (its pair line labels overhang into it, as EasyDNS's into the ePDG's). */
const AGW_GAP = EPDG_GAP;
/** The gap before each column, after the one left of it (the first column has none). */
const GAP_BEFORE: Record<ClusterKind, number> = { agw: 0, ims: AGW_GAP, core: GAP, dns: GAP, epdg: EPDG_GAP };
/** The gap before the EasyManager's column (it has no pair lines, so it needs only the ePDG's labels' overhang and clearance). */
const MGR_GAP = 84;
/** The transit lines run on this far past the outer cards. */
const BUS_PAD = 16;
/** A session's end label, this far in from its card's side. */
const LABEL_U = 14;
/** A session's end label is at most this wide: two side by side fit across the gap. */
const BGP_LABEL_MAX = (GAP - 2 * LABEL_U - 12) / 2;
/** A pair line's labels, this far from its line; its end labels this far from the cards, at most this size. */
export const LABEL_DX = 8;
const END_DY = 5;
const END_SIZE = 9.5;
/**
 * A pair's lines, in their order (ha0 link, heartbeat, replication), PAIR_DX
 * apart and centred on the column's middle, in every pair alike: three put
 * the heartbeat on the middle and the other two either side; two sit one
 * either side of it; one sits on it. Every line's labels sit right of it, in
 * LINE_ROOM (the last line's reach past the card into the gap beside it).
 */
export const PAIR_DX = 90;
export const lineOffset = (i: number, n: number) => (i - (n - 1) / 2) * PAIR_DX;
const LINE_ROOM = PAIR_DX - 2 * LABEL_DX;
/** A line jump's radius, and how far every crossing keeps from any corner or end of a line, any box or label, and any other crossing. */
export const JUMP_R = 8;
export const JUMP_SEP = 16;
/** The diagonals' rounded joins: their radius. */
export const CORNER_R = 12;
/** A curved or metro diagonal's drop across the gap: it leaves its node this far above the middle of the space between the rows and meets the other this far below (and the other way round). */
const DIAG_H = 220;
/** A line's end, this clear of any label (its end dot). */
export const DOT_CLEAR = 6;

export type Pt = [number, number];

/** LBox is a box of the drawing: a card, a pair's header, the router, a label (of: the line it labels; end: the end of it, 0 its start, 1 its end), or a card's Make Active button (inside its card: not one of the drawing's boxes). */
export interface LBox {
  id: string;
  kind: "router" | "head" | "card" | "label" | "act";
  x: number;
  y: number;
  w: number;
  h: number;
  of?: string;
  end?: 0 | 1;
}

/**
 * LPath is a line: a transit line, the router's riser onto the top one, a
 * node's drop onto its transit line, a pair's line or a BGP session. ends are
 * the boxes it may meet: a drop starts on its card and ends on a transit
 * line, the riser starts on the router. round: its corners are drawn
 * rounded, with this radius; smooth: its many points are one curve.
 */
export interface LPath {
  id: string;
  kind: "transit" | "riser" | "drop" | "pair" | "bgp";
  pts: Pt[];
  ends: string[];
  round?: number;
  smooth?: boolean;
}

/** LJump is a line jump: where line on hops over line over, its semicircle bulging towards n. */
export interface LJump {
  at: Pt;
  on: string;
  over: string;
  n: Pt;
}

/** HeadRow is one line of a pair's header (centred on the header's middle, its column's). */
export interface HeadRow {
  text: string;
  y: number;
  size: number;
  weight: number;
  tone: ClusterTone | "ink" | "muted";
}

export interface LHead {
  p: ClusterPairView;
  box: LBox;
  rows: HeadRow[];
}

/**
 * LCardHead is a node card's header, each part a box: its title, its host
 * name (cut to fit), its role badge, its health chip (left of the role badge,
 * level with it; under it when the title row is full) and the This Host chip.
 * A single node's empty slot has its title and This Host only.
 */
export interface LCardHead {
  title: LBox;
  sub?: LBox;
  subText: string;
  role?: LBox;
  health?: LBox;
  host?: LBox;
}

/** LCard is a node's card: its box, its header, its Make Active button (act), its drop onto its transit line from its middle (Node A the top one, Node B the bottom one) and its tap (where they meet); a single node's empty slot has none of the three. */
export interface LCard {
  /** "manager": the EasyManager's card (the single node: Node A's row, drop up to the top tube, no Make Active button; a pair's: Node A's row and Node B's like the products', Make Active when the host app gives a call). */
  kind: ClusterKind | "manager";
  id: "a" | "b";
  box: LBox;
  head: LCardHead;
  act?: LBox;
  onTransit: boolean;
  drop?: LPath;
  tap?: Pt;
}

/**
 * LLane is a node's lane inside its tube: from its port (where its drop
 * meets the tube's inside) along its track to the router's port. track: near
 * (by the drops), far (by the router), or straight across (the node right
 * under or over the router).
 */
export interface LLane {
  id: string;
  card: string;
  tube: string;
  track: "near" | "far" | "straight";
  pts: Pt[];
}

/** LTransit is the transit: its two tubes (top and bottom), each one's label at its far left (two lines of text), their heights, and the legend's words for it. */
export interface LTransit {
  paths: LPath[];
  labels: { box: LBox; lines: [string, string] }[];
  top: number;
  bottom: number;
  legend: string;
}

/** LBgpEnd is a BGP line's end label: its box and its words (title, state, what that end announces), cut to fit. */
export interface LBgpEnd {
  box: LBox;
  title: string;
  lines: string[];
}

/** LBgp is one BGP session's line and its two end labels (the core node's end, then the other pair's node's). */
export interface LBgp {
  id: string;
  peer: "ims" | "dns";
  s: ClusterSessionView;
  link: ClusterLinkView;
  path: LPath;
  ends: [LBgpEnd, LBgpEnd];
}

/** LPairEnd is a pair line's end label (Node A's end, Node B's): its box and its words, cut to fit. */
export interface LPairEnd {
  box: LBox;
  text: string;
}

/** LPairLine is one of a pair's own lines with its middle label's box and scale (the label's text starts at its left) and its end labels. */
export interface LPairLine {
  l: ClusterLineView;
  path: LPath;
  label: LBox;
  titleSize: number;
  detailSize: number;
  details: string[];
  ends: [LPairEnd, LPairEnd];
  endSize: number;
}

/** LManager is the EasyManager's header (its box and words, centred over its column) and its card's link ("Open EasyManager" when the page has an address for it; else the note in its place). */
export interface LManager {
  head: { box: LBox; rows: HeadRow[] };
  /** The card (with a pair: Node A's, level with the products' Node A row). */
  card: LCard;
  link: LBox;
  /** A pair of two nodes: Node B's card (level with the Node B row, its drop down to the bottom tube) and the heartbeat between the two; null: the single node. */
  pair: { b: LCard; lines: LPairLine[] } | null;
}

export interface ClusterLayout {
  design: DesignId;
  W: number;
  H: number;
  /** Every card's height and rows. */
  ch: number;
  rowsN: number;
  /** The mirror line: the middle of the core's column (the BGP sessions either side of it mirror each other). */
  axis: number;
  /** The router's place: the middle of the tubes (halfway between their ends), where its riser meets the top tube and the bottom one's meets it again. */
  hub: number;
  heads: LHead[];
  cards: LCard[];
  /** The EasyManager's header and link (its card is the last of cards); null: the cluster has none. */
  manager: LManager | null;
  pairLines: { kind: ClusterKind; lines: LPairLine[] }[];
  transit: LTransit;
  riser: LPath;
  router: LBox;
  /** The router drawn again under the bottom tube, and its riser up to it. */
  ghost: LBox;
  stub: LPath;
  /** Every node's lane inside its tube. */
  lanes: LLane[];
  bgp: LBgp[];
  footer: LBox;
  /** Every box, label, line and line jump, for the check. */
  boxes: LBox[];
  paths: LPath[];
  jumps: LJump[];
}

export const cardId = (kind: ClusterKind | "manager", id: "a" | "b") => `card:${kind}:${id}`;

/** cardHeight is every card's height (they are all the same): the rows, the pill rows and the "+N More" line of the fullest one. */
export function cardHeight(pairs: ClusterPairView[]): { rowsN: number; ch: number } {
  let rowsN = TRANSIT_ROW + 1;
  let pillRows = 1;
  let more = false;
  for (const p of pairs)
    for (const n of p.nodes) {
      rowsN = Math.max(rowsN, n.rows.length);
      pillRows = Math.max(pillRows, p.twoCol ? Math.ceil(n.pills.length / 2) : n.pills.length);
      more = more || n.pillsMore > 0;
    }
  return { rowsN, ch: 58 + rowsN * ROW + 14 + ACT_H + 16 + pillRows * 28 + (more ? 16 : 0) + 6 };
}

/** wrap splits a text into lines no wider than width (at size), at spaces; maxLines at most, the last clipped. */
export function wrap(t: string, size: number, width: number, maxLines = 3, bold = false): string[] {
  const words = t.split(" ");
  const out: string[] = [];
  let cur = "";
  for (const w of words) {
    const next = cur ? `${cur} ${w}` : w;
    if (cur && textW(next, size, false, bold) > width) {
      out.push(cur);
      cur = w;
    } else cur = next;
  }
  if (cur) out.push(cur);
  if (out.length > maxLines) {
    const last = out.slice(maxLines - 1).join(" ");
    out.length = maxLines - 1;
    out.push(clipTo(last, size, width, bold));
  }
  return out.map((l) => clipTo(l, size, width, bold));
}

/** clipTo cuts a text to width (at size) with an ellipsis. */
export function clipTo(t: string, size: number, width: number, bold = false, mono = false): string {
  if (textW(t, size, mono, bold) <= width) return t;
  const n = Math.max(1, Math.floor(width / (size * (mono ? 0.61 : bold ? 0.6 : 0.55))) - 1);
  return `${t.slice(0, n)}\u2026`;
}

/** pillW is a role badge's width (ACTIVE, STANDBY, PROMOTING). */
export const pillW = (word: string) => word.length * 8 + 22;
/** healthW is a health chip's width (its dot, then OK, FAILING, NOT KNOWN); HOST_W the This Host chip's. */
export const healthW = (word: string) => Math.ceil(textW(word.toUpperCase(), 10, false, true)) + 22;
export const HOST_W = Math.ceil(textW("This Host", 9.5, false, true)) + 14;
/** A card's host name's baseline, under its title row. */
export const SUB_Y = 46;
/** A card row's key starts ROW_KEY_X in from the card's left, its value ROW_VALUE_X in (further when a key is wider: the Wi-Fi gateway's Access Modes). */
export const ROW_KEY_X = 14;
export const ROW_VALUE_X = 92;

/** rowValueX is where a card's row values start, in from its left: ROW_VALUE_X, or past its widest key with room (keys and values never meet). */
export function rowValueX(rows: { k: string }[]): number {
  const widest = Math.max(0, ...rows.map((r) => textW(r.k, 12)));
  return Math.max(ROW_VALUE_X, Math.ceil(ROW_KEY_X + widest + 8));
}

/**
 * cardHead lays out a node card's header: the title right of the server
 * icon, the role badge at the top right, the health chip left of it (level
 * with it) when the title row has room, else under it; the This Host chip on
 * the title row when there is room left, else under the chips; the host name
 * under the title, cut short of whatever chip shares its row.
 */
export function cardHead(n: ClusterNodeView, b: LBox): LCardHead {
  const right = b.x + b.w - 12;
  const box = (what: string, x: number, y: number, w: number, h: number): LBox => ({ id: `${b.id}:${what}`, kind: "label", x, y, w, h });
  const title = box("title", b.x + 40, b.y + 10, Math.ceil(textW(n.title, 14, false, true)), 18);
  const titleEnd = title.x + title.w + 8;
  if (n.empty) return { title, subText: "", ...(n.here ? { host: box("host", right - HOST_W, b.y + 13, HOST_W, 16) } : {}) };
  const rw = pillW(n.roleWord);
  const role = box("role", right - rw, b.y + 10, rw, 22);
  const hw = n.health.word ? healthW(n.health.word) : 0;
  const level = hw > 0 && role.x - 6 - hw >= titleEnd;
  const health = hw ? (level ? box("health", role.x - 6 - hw, role.y, hw, role.h) : box("health", right - hw, b.y + 34, hw, 22)) : undefined;
  // The row-1 chip furthest left, and the row-2 chips right to left.
  const row1Left = level && health ? health.x : role.x;
  let row2Right = health && !level ? health.x - 6 : right;
  let host: LBox | undefined;
  if (n.here) {
    if (row1Left - 8 - HOST_W >= titleEnd) host = box("host", row1Left - 8 - HOST_W, b.y + 13, HOST_W, 16);
    else {
      host = box("host", row2Right - HOST_W, b.y + 34, HOST_W, 16);
      row2Right = host.x - 6;
    }
  }
  const room = (row2Right < right ? row2Right - 8 : right) - title.x;
  const subText = clipTo(n.subtitle, 12, room, false, n.subtitleMono);
  // The host name's text: its baseline SUB_Y under the card's top, this box its letters' extent.
  const sub = box("sub", title.x, b.y + SUB_Y - 10, Math.ceil(textW(subText, 12, n.subtitleMono)), 13);
  return { title, sub, subText, role, ...(health ? { health } : {}), ...(host ? { host } : {}) };
}

/** headRows are a pair's header lines (y from the header's top), each centred on the header's middle: its title, its state when not simply OK, product and name, where it was read, its notes, why it is not OK; w: the widest line's width. */
function headRows(p: ClusterPairView, w: number): { rows: HeadRow[]; h: number; w: number } {
  const rows: HeadRow[] = [];
  let y = 16;
  rows.push({ text: clipTo(p.title, 15, w, true), y, size: 15, weight: 700, tone: "ink" });
  if (p.stateLine) {
    y += 18;
    rows.push({ text: clipTo(p.stateLine.text, 12, w, true), y, size: 12, weight: 700, tone: p.stateLine.tone === "neutral" ? "muted" : p.stateLine.tone });
  }
  y += p.stateLine ? 17 : 20;
  const prod = p.name ? `${p.product}: ${p.name}` : p.product;
  rows.push({ text: clipTo(prod, 12, w), y, size: 12, weight: 400, tone: "muted" });
  y += 16;
  rows.push({ text: clipTo(p.source, 11, w), y, size: 11, weight: 400, tone: "muted" });
  const note = (n: ClusterNote) => {
    for (const t of wrap(n.text, 11, w, 2, true)) {
      y += 14.5;
      rows.push({ text: t, y, size: 11, weight: 600, tone: n.tone === "neutral" ? "muted" : n.tone });
    }
  };
  p.notes.forEach(note);
  if (p.reason) {
    const tone: ClusterTone = p.state === "down" ? "err" : p.state === "degraded" ? "warn" : "neutral";
    note({ text: p.reason, tone });
  }
  const widest = Math.max(...rows.map((r) => textW(r.text, r.size, false, r.weight >= 600)));
  return { rows, h: y + 6, w: Math.ceil(Math.min(w, widest)) };
}

/** managerCardHeight is the EasyManager's card's height: its header, its rows and its link (it has no floating addresses). */
export function managerCardHeight(rowsN: number): number {
  const { rowsEnd } = cardParts({ x: 0, y: 0 }, rowsN);
  return rowsEnd + 4 + ACT.h + 12;
}

/** managerHeadRows are the EasyManager's header lines (y from its top), centred on its column: its name, then its manager's name and when it was last seen; w: the widest line's width. */
function managerHeadRows(m: ClusterManagerView, w: number): { rows: HeadRow[]; h: number; w: number } {
  const rows: HeadRow[] = [{ text: clipTo(m.title, 15, w, true), y: 16, size: 15, weight: 700, tone: "ink" }];
  const kind = m.pair ? "Pair" : "Single Node";
  rows.push({ text: clipTo(m.name ? `${kind}: ${m.name}` : kind, 12, w), y: 36, size: 12, weight: 400, tone: "muted" });
  let y = 36;
  if (m.seen) {
    y += 16;
    rows.push({ text: clipTo(m.seen, 11, w), y, size: 11, weight: 400, tone: "muted" });
  }
  const widest = Math.max(...rows.map((r) => textW(r.text, r.size, false, r.weight >= 600)));
  return { rows, h: y + 6, w: Math.ceil(Math.min(w, widest)) };
}

const placeHead = (p: ClusterPairView, rows: HeadRow[], x: number, y: number, w: number, h: number): LHead => ({
  p,
  box: { id: `head:${p.kind}`, kind: "head", x, y, w, h },
  rows: rows.map((r) => ({ ...r, y: y + r.y })),
});

/** detailLines splits the replication's "A -> B, In Step" onto two lines. */
const detailLines = (l: ClusterLineView) => (l.key === "replication" ? l.detail.split(", ") : [l.detail]);

/** lineLabelScale fits every line's label in its room: titles 10.5 and details 10 at most, scaled down together (to 80% at most). */
function lineLabelScale(lines: ClusterLineView[], room: (i: number) => number): number {
  let k = 1;
  lines.forEach((l, i) => {
    const r = room(i);
    k = Math.min(k, r / textW(l.title, 10.5, false, true), ...detailLines(l).map((d) => r / textW(d, 10)));
  });
  return Math.max(0.8, k);
}

/** bgpEnd is a BGP line's end label's words, cut to BGP_LABEL_MAX, and its size: the title, then the state and what that end announces. */
export function bgpEnd(e: ClusterEnd): { title: string; lines: string[]; w: number; h: number } {
  const room = BGP_LABEL_MAX - 18;
  const title = clipTo(e.title, 10.5, room, true);
  const lines = [e.state, ...(e.figure ? [e.figure] : [])].map((l) => clipTo(l, 10, room));
  return { title, lines, w: Math.ceil(Math.max(textW(title, 10.5, false, true), ...lines.map((l) => textW(l, 10)))) + 18, h: 19 + lines.length * 13 + 4 };
}

/** endScale fits every pair line's end labels in their room: END_SIZE at most, scaled down together (to 80% at most; past that, cut). */
function endScale(lines: ClusterLineView[], room: (i: number) => number): number {
  let k = 1;
  lines.forEach((l, i) => {
    for (const t of l.ends) k = Math.min(k, room(i) / textW(t, END_SIZE, l.endsMono));
  });
  return Math.max(0.8, k);
}

/**
 * A gap beside the core: u runs from the core's side (0) to the other pair's
 * facing side (G), y runs down as on the canvas. ya and yb are the Node A and
 * Node B rows' tops, ch the cards' height, mid the middle of the space
 * between the rows.
 */
interface Gap {
  G: number;
  ya: number;
  yb: number;
  ch: number;
  mid: number;
}

/**
 * A route is one session's line across a gap (its key: the core node, then
 * the other pair's node), from the core's side to the other pair's, and the
 * tops of its end labels (h: the label's height): at the core's end, then at
 * the other's. Each end label sits LABEL_U in from its card's side, above
 * or below the line where it leaves the card. round, smooth: as LPath's.
 */
interface Route {
  pts: Pt[];
  at: [(h: number) => number, (h: number) => number];
  round?: number;
  smooth?: boolean;
}

/** cubic is a cubic Bezier curve's points (rounded to 0.01), for a smooth line the check can walk. */
function cubic(p0: Pt, p1: Pt, p2: Pt, p3: Pt, n = 41): Pt[] {
  const out: Pt[] = [];
  for (let i = 0; i <= n; i++) {
    const t = i / n;
    const [a, b, c, d] = [(1 - t) ** 3, 3 * (1 - t) ** 2 * t, 3 * (1 - t) * t ** 2, t ** 3];
    out.push([Math.round((a * p0[0] + b * p1[0] + c * p2[0] + d * p3[0]) * 100) / 100, Math.round((a * p0[1] + b * p1[1] + c * p2[1] + d * p3[1]) * 100) / 100]);
  }
  return out;
}

/**
 * routesOf is a design's four routes across a gap. Node A to Node A runs
 * straight across near the rows' top, Node B to Node B near their bottom (the
 * mirror image about the gap's middle); the two diagonals are each design's
 * own, crossing once, square, in the middle of the gap. A diagonal's end
 * labels sit on the outer side of its level ends: above where it is the
 * upper, below where it is the lower.
 */
function routesOf(design: DesignId, g: Gap): Record<string, Route> {
  const { G, ya, yb, ch, mid } = g;
  const above = (y: number) => (h: number) => y - 8 - h;
  const below = (y: number) => () => y + 8;
  const aa: Route = { pts: [[0, ya + 40], [G, ya + 40]], at: [above(ya + 40), above(ya + 40)] };
  const bb: Route = { pts: [[0, yb + ch - 40], [G, yb + ch - 40]], at: [below(yb + ch - 40), below(yb + ch - 40)] };
  const diagonals = (y1: number, y2: number, ab: Pt[], ba: Pt[], extra: Partial<Route>): Record<string, Route> => ({
    aa,
    ab: { pts: ab, at: [above(y1), below(y2)], ...extra },
    ba: { pts: ba, at: [below(y2), above(y1)], ...extra },
    bb,
  });
  switch (design) {
    case "straight": {
      // Straight from node to node, at 45 degrees, so the two cross square in the middle of the gap.
      const [y1, y2] = [mid - G / 2, mid + G / 2];
      return diagonals(y1, y2, [[0, y1], [G, y2]], [[0, y2], [G, y1]], {});
    }
    case "curves": {
      // Leaving and meeting the cards level, at 45 degrees in the middle (control points G - DIAG_H in from each end).
      const [y1, y2] = [mid - DIAG_H / 2, mid + DIAG_H / 2];
      const k = G - DIAG_H;
      return diagonals(y1, y2, cubic([0, y1], [k, y1], [G - k, y2], [G, y2]), cubic([0, y2], [k, y2], [G - k, y1], [G, y1]), { smooth: true });
    }
    case "metro": {
      // Level out of the card, 45 degrees across the middle, level into the other card, the joins rounded.
      const [y1, y2] = [mid - DIAG_H / 2, mid + DIAG_H / 2];
      const s = (G - DIAG_H) / 2;
      return diagonals(y1, y2, [[0, y1], [s, y1], [G - s, y2], [G, y2]], [[0, y2], [s, y2], [G - s, y1], [G, y1]], { round: CORNER_R });
    }
  }
}

/** ROUTE_KEYS are the sessions the drawing has a line for: the core's two nodes with each node of EasyIMS and EasyDNS. */
export const ROUTE_KEYS = ["ims:aa", "ims:ab", "ims:ba", "ims:bb", "dns:aa", "dns:ab", "dns:ba", "dns:bb"];

/** coreNode is the core node a BGP line starts from (its id: bgp:<pair>:<core node><other node>), or "" for any other line. */
const coreNode = (id: string) => (id.startsWith("bgp:") ? (id.split(":")[2] ?? "").charAt(0) : "");

/**
 * jumperOf is the line that hops where two lines cross (the rule): a BGP
 * line over anything else; of two BGP lines, the one from Core A. null: the
 * crossing is not allowed (neither is a BGP line, or the two BGP lines are
 * both from Core A or both not).
 */
export function jumperOf(a: Seg, b: Seg): string | null {
  if (a.kind === "bgp" && b.kind !== "bgp") return a.owner;
  if (b.kind === "bgp" && a.kind !== "bgp") return b.owner;
  if (a.kind !== "bgp" || b.kind !== "bgp") return null;
  const [fa, fb] = [coreNode(a.owner) === "a", coreNode(b.owner) === "a"];
  return fa === fb ? null : fa ? a.owner : b.owner;
}

/**
 * jumpsOf puts a line jump on every crossing of the drawing, on the line the
 * rule says (crossings the rule does not allow get none: the check reports
 * them). The hop bulges upwards (on an upright piece: away from axis), so
 * the two gaps mirror each other.
 */
export function jumpsOf(paths: LPath[], axis: number): LJump[] {
  const out: LJump[] = [];
  for (const c of crossingsOf(segments({ paths }))) {
    const on = jumperOf(c.s, c.t);
    if (!on) continue;
    const s = on === c.s.owner ? c.s : c.t;
    const [dx, dy] = [s.b[0] - s.a[0], s.b[1] - s.a[1]];
    const l = Math.hypot(dx, dy) || 1;
    let n: Pt = [-dy / l, dx / l];
    if (Math.abs(n[1]) < 1e-9) n = [c.at[0] < axis ? -1 : 1, 0];
    else if (n[1] > 0) n = [-n[0], -n[1]];
    const r2 = (v: number) => Math.round(v * 100) / 100 || 0;
    out.push({ at: [r2(c.at[0]), r2(c.at[1])], on, over: on === c.s.owner ? c.t.owner : c.s.owner, n: [r2(n[0]), r2(n[1])] });
  }
  return out;
}

/**
 * lanesOf is every node's lane inside its tube: up (Node A) or down (Node B)
 * from its port onto its track, along it towards the router, then across
 * into the router's port at hub (the router stands over the top tube there,
 * and again under the bottom one). On each side of the hub the nearer node
 * takes the near track (by the drops) and turns into the port first, the
 * farther node the far track (by the router), turning in further out: so no
 * two lanes meet. A node right under (or over) the router goes straight
 * across.
 */
export function lanesOf(cards: LCard[], hub: number, top: number, bottom: number): LLane[] {
  const inner = TUBE_W / 2 - TUBE_WALL;
  const out: LLane[] = [];
  for (const [tube, y, id] of [["transit", top, "a"], ["transit:bottom", bottom, "b"]] as const) {
    // s: the side the drops come in from (Node A's from below the top tube, Node B's from above the bottom one).
    const s = id === "a" ? 1 : -1;
    const mine = cards.filter((c) => c.drop && c.id === id);
    for (const c of mine) {
      const px = c.tap![0];
      const lane = { id: `lane:${c.kind}:${c.id}`, card: c.box.id, tube };
      if (Math.abs(px - hub) < 0.5) {
        out.push({ ...lane, track: "straight", pts: [[px, y + s * inner], [px, y - s * inner]] });
        continue;
      }
      const side = Math.sign(px - hub);
      const rank = mine.filter((o) => Math.sign(o.tap![0] - hub) === side && Math.abs(o.tap![0] - hub) > 0.5 && Math.abs(o.tap![0] - hub) < Math.abs(px - hub)).length;
      const far = rank > 0;
      // Up to two lanes on a side: the near and far tracks; three (an EasyManager's column on the top tube): near, middle, far.
      const three = mine.filter((o) => Math.sign(o.tap![0] - hub) === side && Math.abs(o.tap![0] - hub) > 0.5).length > 2;
      const ty = y + s * (three ? LANE_TRACK3[Math.min(rank, 2)] : far ? -LANE_TRACK : LANE_TRACK);
      const tx = hub + side * (three ? LANE_TURN3[Math.min(rank, 2)] : LANE_TURN[Math.min(rank, LANE_TURN.length - 1)]);
      out.push({ ...lane, track: far ? "far" : "near", pts: [[px, y + s * inner], [px, ty], [tx, ty], [tx, y - s * inner]] });
    }
  }
  return out;
}

/**
 * layoutCluster places the whole drawing in one of the DESIGNS. Every card
 * is the same size, so the rows line up; the lines meet the cards at fixed
 * places, so the picture keeps its shape whatever the state.
 */
export function layoutCluster(v: ClusterView, design: DesignId = DEFAULT_DESIGN): ClusterLayout {
  const by = Object.fromEntries(v.pairs.map((p) => [p.kind, p])) as Record<ClusterKind, ClusterPairView>;
  const { rowsN, ch } = cardHeight(v.pairs);
  const nodeOf = (kind: ClusterKind, id: "a" | "b") => by[kind].nodes[id === "a" ? 0 : 1];

  // The columns drawn: every kind the view has (no Wi-Fi gateway column when the stack has none).
  const order = DRAW_ORDER.filter((k) => !!by[k]);
  const last = order[order.length - 1];
  // Across: the columns, the gaps beside the core alike, narrower ones after the Wi-Fi gateway and before the ePDG; the transit lines past the outer cards.
  const colX = {} as Record<ClusterKind, number>;
  let x = M + BUS_PAD;
  order.forEach((k, i) => {
    if (i > 0) x += GAP_BEFORE[k];
    colX[k] = x;
    x += CW;
  });
  const x1 = M;
  // The EasyManager's column, when there is one, after the last pair's.
  const mgrX = colX[last] + CW + MGR_GAP;
  const lastRight = v.manager ? mgrX + CW : colX[last] + CW;
  const x2 = lastRight + BUS_PAD;
  const axis = colX.core + CW / 2;
  // The router's place: the middle of the tubes, halfway between their ends.
  const hub = (x1 + x2) / 2;

  // Down: the headers, the router, the top tube, Node A's row, the pair's lines, Node B's row, the bottom tube, the router again.
  const hr = Object.fromEntries(order.map((k) => [k, headRows(by[k], CW)])) as Record<ClusterKind, ReturnType<typeof headRows>>;
  const mrows = v.manager ? managerHeadRows(v.manager, CW) : null;
  const maxHeadH = Math.max(...order.map((k) => hr[k].h), mrows ? mrows.h : 0);
  const RY = M + maxHeadH + HEAD_GAP;
  const TOP = RY + ROUTER.h + RISER_H;
  const ya = TOP + DROP_H;
  const yb = ya + ch + PAIR_GAP;
  const BOT = yb + ch + DROP_H;

  // The transit: a tube across the top and one across the bottom.
  const bus = (y: number): Pt[] => [
    [x1, y],
    [x2, y],
  ];
  const transitPaths: LPath[] = [
    { id: "transit", kind: "transit", pts: bus(TOP), ends: [] },
    { id: "transit:bottom", kind: "transit", pts: bus(BOT), ends: [] },
  ];

  // The cards, each (but a single node's empty slot) with its drop from its middle: Node A up to the top tube, Node B down to the bottom one.
  const cards: LCard[] = order.flatMap((kind) =>
    (["a", "b"] as const).map((id): LCard => {
      const box: LBox = { id: cardId(kind, id), kind: "card", x: colX[kind], y: id === "a" ? ya : yb, w: CW, h: ch };
      const n = nodeOf(kind, id);
      const head = cardHead(n, box);
      if (n.empty) return { kind, id, box, head, onTransit: false };
      const act = { ...cardParts(box, rowsN).act, id: `act:${kind}:${id}` };
      const dx = box.x + CW / 2;
      const pts: Pt[] = id === "a" ? [[dx, box.y], [dx, TOP]] : [[dx, box.y + ch], [dx, BOT]];
      const drop: LPath = { id: `drop:${kind}:${id}`, kind: "drop", pts, ends: [box.id] };
      return { kind, id, box, head, act, onTransit: true, drop, tap: pts[1] };
    }),
  );

  // The EasyManager's card: one node, Node A's row, its drop up to the top tube from its middle; shorter than a pair's cards (no floating addresses), its link under its rows.
  let manager: LManager | null = null;
  const mp = v.manager?.pair ?? null;
  if (v.manager && mp) {
    // A pair: two cards the size of the products' (Node A's row and Node B's), each with its drop from its middle, Node A up to the top tube, Node B down to the bottom one: the heartbeat between them, the header centred over the column (so over the midpoint of the two drops).
    const dx = mgrX + CW / 2;
    const one = (id: "a" | "b"): LCard => {
      const n = mp.nodes[id === "a" ? 0 : 1];
      const box: LBox = { id: cardId("manager", id), kind: "card", x: mgrX, y: id === "a" ? ya : yb, w: CW, h: ch };
      const act = { ...cardParts(box, rowsN).act, id: `act:manager:${id}` };
      const pts: Pt[] = id === "a" ? [[dx, box.y], [dx, TOP]] : [[dx, box.y + ch], [dx, BOT]];
      const drop: LPath = { id: `drop:manager:${id}`, kind: "drop", pts, ends: [box.id] };
      return { kind: "manager", id, box, head: cardHead(n, box), act, onTransit: true, drop, tap: pts[1] };
    };
    const [a, b] = [one("a"), one("b")];
    const head = { box: { id: "head:manager", kind: "head" as const, x: dx - mrows!.w / 2, y: M, w: mrows!.w, h: mrows!.h }, rows: mrows!.rows.map((r) => ({ ...r, y: M + r.y })) };
    manager = { head, card: a, link: a.act!, pair: { b, lines: [] } };
    cards.push(a, b);
  } else if (v.manager) {
    const box: LBox = { id: cardId("manager", "a"), kind: "card", x: mgrX, y: ya, w: CW, h: managerCardHeight(v.manager.node.rows.length) };
    const dx = box.x + CW / 2;
    const drop: LPath = { id: "drop:manager:a", kind: "drop", pts: [[dx, box.y], [dx, TOP]], ends: [box.id] };
    const card: LCard = { kind: "manager", id: "a", box, head: cardHead(v.manager.node, box), onTransit: true, drop, tap: drop.pts[1] };
    const link: LBox = { id: "act:manager:a", kind: "act", x: box.x + 12, y: cardParts(box, v.manager.node.rows.length).act.y, w: CW - 24, h: ACT.h };
    const head = { box: { id: "head:manager", kind: "head" as const, x: dx - mrows!.w / 2, y: M, w: mrows!.w, h: mrows!.h }, rows: mrows!.rows.map((r) => ({ ...r, y: M + r.y })) };
    manager = { head, card, link, pair: null };
    cards.push(card);
  }

  // The router centred on the top tube, and again centred under the bottom tube, each with its riser from its middle; each tube's label at its far left, outside it.
  const router: LBox = { id: "router", kind: "router", x: hub - ROUTER.w / 2, y: RY, w: ROUTER.w, h: ROUTER.h };
  const riser: LPath = { id: "riser", kind: "riser", pts: [[hub, RY + ROUTER.h], [hub, TOP]], ends: ["router"] };
  const ghost: LBox = { id: "router:bottom", kind: "router", x: hub - ROUTER.w / 2, y: BOT + RISER_H, w: ROUTER.w, h: GHOST_H };
  const stub: LPath = { id: "riser:bottom", kind: "riser", pts: [[hub, ghost.y], [hub, BOT]], ends: [ghost.id] };
  const label = (of: string, y: number, lines: [string, string], up: boolean) => {
    const w = Math.ceil(Math.max(textW(lines[0], 13, false, true), textW(lines[1], 12)));
    const h = 34;
    const off = TUBE_W / 2 + 6;
    return { box: { id: `label:${of}:${up ? "top" : "bottom"}`, kind: "label" as const, x: x1 + 4, y: up ? y - off - h : y + off, w, h, of }, lines };
  };
  const labels = [label("transit", TOP, [v.transit, "Every Node A Drops Up to It"], true), label("transit:bottom", BOT, [`${v.transit} (Same Segment)`, "Every Node B Drops Down to It"], false)];
  const transit: LTransit = { paths: transitPaths, labels, top: TOP, bottom: BOT, legend: "Transit: One Segment, Drawn Top and Bottom: Node A Drops Up to It, Node B Down" };

  // Each node's lane in its tube, from its port to the router's: the nearer node on each side of the router on the near track, the farther on the far one.
  const lanes = lanesOf(cards, hub, TOP, BOT);

  // Each pair's own lines, straight down from Node A to Node B about the column's middle, each labelled right of it: its title and state in the middle, each end's words by that end.
  const pairLinesOf = (kind: ClusterKind | "manager", lines: ClusterLineView[], cx: number): LPairLine[] => {
    const room = () => LINE_ROOM;
    const k = lineLabelScale(lines, room);
    const ts = 10.5 * k;
    const ds = 10 * k;
    const es = END_SIZE * endScale(lines, room);
    return lines.map((l, i): LPairLine => {
      const lx = cx + lineOffset(i, lines.length);
      const pts: Pt[] = [
        [lx, ya + ch],
        [lx, yb],
      ];
      const details = detailLines(l);
      const block = ts + details.length * (ds + 3);
      const w = Math.max(textW(l.title, ts, false, true), ...details.map((d) => textW(d, ds)));
      const id = `pair:${kind}:${l.key}`;
      const lb: LBox = { id: `label:${id}`, kind: "label", x: lx + LABEL_DX, y: (ya + ch + yb) / 2 - block / 2, w, h: block + 3, of: id };
      const end = (e: 0 | 1): LPairEnd => {
        const text = clipTo(l.ends[e], es, LINE_ROOM, false, l.endsMono);
        const eh = es + 3;
        return { text, box: { id: `label:${id}:${e ? "b" : "a"}`, kind: "label", x: lx + LABEL_DX, y: e ? yb - END_DY - eh : ya + ch + END_DY, w: Math.ceil(textW(text, es, l.endsMono)), h: eh, of: id, end: e } };
      };
      return { l, path: { id, kind: "pair", pts, ends: [cardId(kind, "a"), cardId(kind, "b")] }, label: lb, titleSize: ts, detailSize: ds, details, ends: [end(0), end(1)], endSize: es };
    });
  };
  const pairLines = order.map((kind) => ({ kind, lines: pairLinesOf(kind, by[kind].lines, colX[kind] + CW / 2) }));
  // The EasyManager's pair, when it is one: its heartbeat on its column's middle, as every pair's lines are.
  if (manager?.pair) manager.pair.lines = pairLinesOf("manager", v.manager!.pair!.lines, mgrX + CW / 2);

  // The BGP sessions: a line each across its gap, EasyIMS's the mirror image of EasyDNS's, each end labelled LABEL_U in from its card.
  const gap: Gap = { G: GAP, ya, yb, ch, mid: (ya + ch + yb) / 2 };
  const routes = routesOf(design, gap);
  const coreL = colX.core;
  const coreR = colX.core + CW;
  const toX = (peer: "ims" | "dns", u: number) => (peer === "ims" ? coreL - u : coreR + u);
  const bgp: LBgp[] = v.links
    .filter((l) => l.bgp && (l.to === "ims" || l.to === "dns"))
    .flatMap((link) =>
      link.sessions.flatMap((s): LBgp[] => {
        const peer = link.to as "ims" | "dns";
        const r = routes[s.key];
        if (!r) return [];
        const id = `bgp:${peer}:${s.key}`;
        const path: LPath = { id, kind: "bgp", pts: r.pts.map(([u, y]): Pt => [toX(peer, u), y]), ends: [cardId("core", s.from), cardId(peer, s.to)] };
        if (r.round) path.round = r.round;
        if (r.smooth) path.smooth = true;
        const end = (e: 0 | 1): LBgpEnd => {
          const t = bgpEnd(s.ends[e]);
          // The label's left edge: LABEL_U from the core's side (its end) or from the other card's (the far end), into the gap.
          const u = e === 0 ? LABEL_U : GAP - LABEL_U;
          const x = peer === "ims" ? (e === 0 ? toX(peer, u) - t.w : toX(peer, u)) : e === 0 ? toX(peer, u) : toX(peer, u) - t.w;
          return { title: t.title, lines: t.lines, box: { id: `label:${id}:${e ? "far" : "core"}`, kind: "label", x, y: r.at[e](t.h), w: t.w, h: t.h, of: id, end: e } };
        };
        return [{ id, peer, s, link, path, ends: [end(0), end(1)] }];
      }),
    );

  // The headers, across the top, each centred over its column (in line with its drops).
  const heads = order.map((kind) => placeHead(by[kind], hr[kind].rows, colX[kind] + CW / 2 - hr[kind].w / 2, M, hr[kind].w, hr[kind].h));

  const paths: LPath[] = [...transitPaths, riser, stub, ...cards.flatMap((c) => (c.drop ? [c.drop] : [])), ...pairLines.flatMap((p) => p.lines.map((l) => l.path)), ...(manager?.pair?.lines ?? []).map((l) => l.path), ...bgp.map((b) => b.path)];
  const jumps = jumpsOf(paths, axis);

  // Everything's extent, then the footer under it.
  const allPts = paths.flatMap((p) => p.pts);
  const allBoxes: LBox[] = [router, ghost, ...cards.map((c) => c.box), ...heads.map((h) => h.box), ...(manager ? [manager.head.box] : []), ...bgp.flatMap((b) => b.ends.map((e) => e.box)), ...labels.map((l) => l.box)];
  const maxX = Math.max(...allPts.map((p) => p[0]), ...allBoxes.map((b) => b.x + b.w));
  const maxY = Math.max(...allPts.map((p) => p[1]), ...allBoxes.map((b) => b.y + b.h));
  const footerY = maxY + 18;
  const footer: LBox = { id: "label:footer", kind: "label", x: M, y: footerY, w: Math.ceil(textW(v.footer, 11.5)), h: 16 };
  const W = Math.ceil(Math.max(maxX, footer.x + footer.w) + M);
  const H = Math.ceil(footerY + footer.h + M);

  const boxes: LBox[] = [
    router,
    ghost,
    ...heads.map((h) => h.box),
    ...(manager ? [manager.head.box] : []),
    ...cards.map((c) => c.box),
    ...labels.map((l) => l.box),
    ...pairLines.flatMap((p) => p.lines.flatMap((l) => [l.label, ...l.ends.map((e) => e.box)])),
    ...(manager?.pair?.lines ?? []).flatMap((l) => [l.label, ...l.ends.map((e) => e.box)]),
    ...bgp.flatMap((b) => b.ends.map((e) => e.box)),
    footer,
  ];
  return { design, W, H, ch, rowsN, axis, hub, heads, cards, manager, pairLines, transit, riser, router, ghost, stub, lanes, bgp, footer, boxes, paths, jumps };
}

// ---------------------------------------------------------------- the check

export interface Seg {
  a: Pt;
  b: Pt;
  owner: string;
  kind: LPath["kind"];
  i: number;
}

const EPS = 0.01;
/** Lines keep this far from each other and from boxes that are not their ends; labels this far from other lines. */
export const MIN_SEP = 10;
export const LABEL_SEP = 4;
/** A label is at most this far from its own line. */
export const LABEL_NEAR = 24;
const same = (p: Pt, q: Pt) => Math.abs(p[0] - q[0]) < 0.5 && Math.abs(p[1] - q[1]) < 0.5;
const sub = (p: Pt, q: Pt): Pt => [p[0] - q[0], p[1] - q[1]];
const cross2 = (u: Pt, v: Pt) => u[0] * v[1] - u[1] * v[0];
const dot = (u: Pt, v: Pt) => u[0] * v[0] + u[1] * v[1];
const len = (u: Pt) => Math.hypot(u[0], u[1]);
const horizontal = (s: Seg) => Math.abs(s.a[1] - s.b[1]) < EPS;

/** segments are every straight piece of every line. */
export function segments(L: Pick<ClusterLayout, "paths">): Seg[] {
  const out: Seg[] = [];
  for (const p of L.paths) for (let i = 0; i + 1 < p.pts.length; i++) out.push({ a: p.pts[i], b: p.pts[i + 1], owner: p.id, kind: p.kind, i });
  return out;
}

/** meet is where two segments meet: nowhere, at one point, or along a stretch (they run on top of each other). */
function meet(s: Seg, t: Seg): { p: Pt; overlap: boolean } | null {
  const r = sub(s.b, s.a);
  const q = sub(t.b, t.a);
  const d = cross2(r, q);
  const w = sub(t.a, s.a);
  if (Math.abs(d) < 1e-9) {
    if (Math.abs(cross2(w, r)) / (len(r) || 1) > EPS) return null;
    const rr = dot(r, r) || 1;
    const t0 = dot(w, r) / rr;
    const t1 = dot(sub(t.b, s.a), r) / rr;
    const lo = Math.max(0, Math.min(t0, t1));
    const hi = Math.min(1, Math.max(t0, t1));
    if (lo > hi + EPS / (len(r) || 1)) return null;
    const p: Pt = [s.a[0] + lo * r[0], s.a[1] + lo * r[1]];
    return { p, overlap: (hi - lo) * len(r) > EPS };
  }
  const u = cross2(w, q) / d;
  const v = cross2(w, r) / d;
  const e = 1e-6;
  if (u < -e || u > 1 + e || v < -e || v > 1 + e) return null;
  return { p: [s.a[0] + u * r[0], s.a[1] + u * r[1]], overlap: false };
}

const isEnd = (p: Pt, s: Seg) => same(p, s.a) || same(p, s.b);

/** A crossing: two lines through one point, neither ending there. */
export interface Crossing {
  at: Pt;
  s: Seg;
  t: Seg;
}

/** crossingsOf lists where two segments of different lines cross (each passes through the other). */
export function crossingsOf(segs: Seg[]): Crossing[] {
  const out: Crossing[] = [];
  for (let i = 0; i < segs.length; i++)
    for (let j = i + 1; j < segs.length; j++) {
      const [s, t] = [segs[i], segs[j]];
      if (s.owner === t.owner) continue;
      const m = meet(s, t);
      if (m && !m.overlap && !isEnd(m.p, s) && !isEnd(m.p, t)) out.push({ at: m.p, s, t });
    }
  return out;
}

type Rect = { x1: number; y1: number; x2: number; y2: number };
const boxRect = (b: LBox): Rect => ({ x1: b.x, y1: b.y, x2: b.x + b.w, y2: b.y + b.h });
/** rdist is the gap between two rectangles (an axis-parallel segment is a flat one): 0 when they meet. */
const rdist = (a: Rect, b: Rect) => Math.hypot(Math.max(0, a.x1 - b.x2, b.x1 - a.x2), Math.max(0, a.y1 - b.y2, b.y1 - a.y2));
/** ptSeg is a point's distance from a segment. */
function ptSeg(p: Pt, s: Seg): number {
  const r = sub(s.b, s.a);
  const rr = dot(r, r);
  const k = rr ? Math.max(0, Math.min(1, dot(sub(p, s.a), r) / rr)) : 0;
  return len(sub(p, [s.a[0] + k * r[0], s.a[1] + k * r[1]]));
}
/** segDist is the gap between two segments that do not meet. */
const segDist = (s: Seg, t: Seg) => Math.min(ptSeg(s.a, t), ptSeg(s.b, t), ptSeg(t.a, s), ptSeg(t.b, s));
const ptBox = (p: Pt, b: LBox) => rdist({ x1: p[0], y1: p[1], x2: p[0], y2: p[1] }, boxRect(b));
/** segBox is the gap between a segment (at any slant) and a box: 0 when it reaches the box. */
function segBox(s: Seg, b: LBox): number {
  if (segThrough(s, b, 0) || ptBox(s.a, b) === 0 || ptBox(s.b, b) === 0) return 0;
  const corners: Pt[] = [
    [b.x, b.y],
    [b.x + b.w, b.y],
    [b.x, b.y + b.h],
    [b.x + b.w, b.y + b.h],
  ];
  return Math.min(ptBox(s.a, b), ptBox(s.b, b), ...corners.map((c) => ptSeg(c, s)));
}

const overlaps = (a: LBox, b: LBox, e = 0) => a.x < b.x + b.w - e && b.x < a.x + a.w - e && a.y < b.y + b.h - e && b.y < a.y + a.h - e;
const inside = (a: LBox, W: number, H: number) => a.x >= -0.5 && a.y >= -0.5 && a.x + a.w <= W + 0.5 && a.y + a.h <= H + 0.5;
/** segThrough: a segment passes through a box's inside (e: how far in). */
function segThrough(s: Seg, r: LBox, e: number): boolean {
  const lo = [r.x + e, r.y + e];
  const hi = [r.x + r.w - e, r.y + r.h - e];
  // Clip the segment to the shrunk box (Liang-Barsky).
  let t0 = 0;
  let t1 = 1;
  const d = sub(s.b, s.a);
  for (const k of [0, 1] as const) {
    if (Math.abs(d[k]) < 1e-12) {
      if (s.a[k] <= lo[k] || s.a[k] >= hi[k]) return false;
      continue;
    }
    let ta = (lo[k] - s.a[k]) / d[k];
    let tb = (hi[k] - s.a[k]) / d[k];
    if (ta > tb) [ta, tb] = [tb, ta];
    t0 = Math.max(t0, ta);
    t1 = Math.min(t1, tb);
    if (t0 >= t1) return false;
  }
  return true;
}

export interface LayoutCheck {
  /** Every fault ([] is a clean drawing). */
  faults: string[];
  /** How many times two lines cross (each drawn as a line jump). */
  crossings: number;
}

/**
 * checkLayout lists every fault of a layout and counts its crossings:
 * - the transit is not two lines, one straight across the top, above every
 *   card, and one straight across the bottom, below every card; a line of it
 *   bends or breaks;
 * - a node has no drop, its drop does not leave the middle of its card or
 *   does not reach its transit line (Node A the top one, Node B the bottom
 *   one); the router has no riser to the top line from its middle, or the
 *   bottom line none to the router drawn under it; a router (top or bottom)
 *   is not centred on its tube (within 1); any other line touches the
 *   transit, or comes within MIN_SEP of its tube (TUBE_W wide);
 * - a node has no lane in its tube, or more than one; a lane leaves the
 *   tube's inside (or runs along its wall), does not start at its node's port
 *   or does not end in the router's port; two lanes meet or run closer than
 *   LANE_SEP;
 * - a pair's lines are not centred on its column's middle (their mean more
 *   than 1 off it), out of their order, not evenly spaced, or spaced unlike
 *   every other pair's; a pair's header is not centred on its column's
 *   middle (within 1);
 * - a node card's header has two parts that collide, a part outside the
 *   header, or a health chip neither level with its role badge nor right
 *   under it;
 * - a node's card has no Make Active button, or one not inside the card,
 *   not under its rows (Version last), not over its Floating Addresses, or
 *   too narrow for its label; an empty slot has one;
 * - two lines cross where the rule allows no crossing (only a BGP line may
 *   cross another; of two BGP lines, one from Core A and one not), not at a
 *   right angle, with a third line through the same point, without a line
 *   jump, or with the jump on the other line; a crossing closer than
 *   JUMP_SEP to any corner or end of a line (a rounded corner: its radius
 *   more), any box or label, or another crossing; a line jump where no two
 *   lines cross;
 * - two lines touch or run on top of each other (they may only meet at a bend
 *   of one line, or where a drop or the riser meets the transit);
 * - two lines run closer than MIN_SEP (but where they cross); a line runs
 *   closer than MIN_SEP to a box that is not its end (or, past its first and
 *   last piece, to its ends; a curve may not pass back through them);
 * - a line runs through a box that is not one of its ends, or through a label;
 * - two boxes overlap (a label with a label, a card or any other box); a
 *   label sits farther than LABEL_NEAR from its line, covers a line jump or
 *   comes within DOT_CLEAR of a line's end;
 * - a pair line or a BGP line lacks a label at either end, has more than one
 *   there, or its end label is not next to that end (within LABEL_NEAR of it,
 *   nearer it than the other end);
 * - anything leaves the canvas; a line does not start and end on its boxes.
 */
export function checkLayout(L: Pick<ClusterLayout, "W" | "H" | "boxes" | "paths" | "cards" | "jumps" | "lanes" | "rowsN">): LayoutCheck {
  const P: string[] = [];
  const f = (p: Pt) => `(${Math.round(p[0])},${Math.round(p[1])})`;
  const byId = new Map(L.boxes.map((b) => [b.id, b]));
  const paths = new Map(L.paths.map((p) => [p.id, p]));
  const segs = segments(L);

  // The transit: two straight lines, one across the top, above every card, and one across the bottom, below every card.
  const transits = L.paths.filter((p) => p.kind === "transit");
  if (transits.length !== 2) P.push(`the transit is drawn as ${transits.length} lines, not two`);
  for (const p of transits) if (p.pts.length !== 2) P.push(`the transit bends or breaks: ${p.id} has ${p.pts.length} points`);
  const tsegs = segs.filter((s) => s.kind === "transit");
  const cy0 = Math.min(...L.cards.map((c) => c.box.y));
  const cy1 = Math.max(...L.cards.map((c) => c.box.y + c.box.h));
  const tops = tsegs.filter((s) => horizontal(s) && s.a[1] < cy0 - MIN_SEP);
  const bottoms = tsegs.filter((s) => horizontal(s) && s.a[1] > cy1 + MIN_SEP);
  if (tops.length !== 1) P.push(`the transit has ${tops.length} lines across the top, not one`);
  if (bottoms.length !== 1) P.push(`the transit has ${bottoms.length} lines across the bottom, not one`);
  for (const s of tsegs) if (!tops.includes(s) && !bottoms.includes(s)) P.push(`the transit's piece ${s.owner}[${s.i}] is not straight across the top or the bottom`);
  const [top, bottom] = [tops.length === 1 ? tops[0] : null, bottoms.length === 1 ? bottoms[0] : null];
  const onRun = (p: Pt, s: Seg | null) => !!s && ptSeg(p, s) < 0.5;
  for (const c of L.cards) {
    if (!c.onTransit) continue;
    const drops = L.paths.filter((p) => p.kind === "drop" && p.ends[0] === c.box.id);
    if (drops.length !== 1) P.push(`${c.box.id} has ${drops.length} drops to the transit, not one`);
    for (const d of drops) if (!onRun(d.pts[d.pts.length - 1], c.id === "a" ? top : bottom)) P.push(`line ${d.id} does not reach the ${c.id === "a" ? "top" : "bottom"} transit line`);
  }
  // The router's riser onto the top line, and the bottom line's up to the router drawn under it.
  const risers = L.paths.filter((p) => p.kind === "riser");
  const ups = risers.filter((r) => r.ends[0] === "router");
  const downs = risers.filter((r) => r.ends[0] !== "router");
  if (ups.length !== 1) P.push(`the router has ${ups.length} risers to the top transit line, not one`);
  if (downs.length !== 1) P.push(`the bottom transit line has ${downs.length} risers to the router, not one`);
  for (const r of ups) if (!onRun(r.pts[r.pts.length - 1], top)) P.push(`line ${r.id} does not reach the top transit line`);
  for (const r of downs) if (!onRun(r.pts[r.pts.length - 1], bottom)) P.push(`line ${r.id} does not reach the bottom transit line`);
  // Each router centred on its tube (halfway between its ends): the top one on the top tube, the one drawn again on the bottom tube.
  for (const [rid, tid] of [["router", "transit"], ["router:bottom", "transit:bottom"]] as const) {
    const b = byId.get(rid);
    const t = L.paths.find((p) => p.id === tid);
    if (!b || !t) continue;
    const off = b.x + b.w / 2 - (t.pts[0][0] + t.pts[t.pts.length - 1][0]) / 2;
    if (Math.abs(off) > 1) P.push(`${rid} is centred ${Math.round(off * 10) / 10} from the middle of ${tid}, not on it`);
  }
  // Every drop and riser leaves the middle of its card or router.
  for (const p of L.paths) {
    if (p.kind !== "drop" && p.kind !== "riser") continue;
    const b = byId.get(p.ends[0]);
    if (b && Math.abs(p.pts[0][0] - (b.x + b.w / 2)) > 0.5) P.push(`line ${p.id} leaves ${b.id} ${Math.round(p.pts[0][0] - b.x)} from its left, not from its middle (${Math.round(b.w / 2)})`);
  }

  // The lanes: one per node in its tube's inside, from its port to the router's, apart from every other.
  const inner = TUBE_W / 2 - TUBE_WALL;
  const portOf = (tube: string) => (tube === top?.owner ? ups[0] : tube === bottom?.owner ? downs[0] : undefined);
  for (const c of L.cards) {
    if (!c.onTransit) continue;
    const n = L.lanes.filter((l) => l.card === c.box.id).length;
    if (n !== 1) P.push(`${c.box.id} has ${n} lanes in the transit, not one`);
  }
  for (const l of L.lanes) {
    const c = L.cards.find((x) => x.box.id === l.card);
    const t = transits.find((x) => x.id === l.tube);
    if (!c?.drop || !t) {
      P.push(`lane ${l.id} has no node's drop or no tube`);
      continue;
    }
    const want = c.id === "a" ? top?.owner : bottom?.owner;
    if (l.tube !== want) P.push(`lane ${l.id} runs in ${l.tube}, not the tube ${c.box.id} drops to`);
    const ty = t.pts[0][1];
    const [lo, hi] = [Math.min(t.pts[0][0], t.pts[1][0]), Math.max(t.pts[0][0], t.pts[1][0])];
    const out = l.pts.find((q) => Math.abs(q[1] - ty) > inner + 0.01 || q[0] < lo || q[0] > hi);
    if (out) P.push(`lane ${l.id} leaves the tube at ${f(out)}`);
    for (let i = 0; i + 1 < l.pts.length; i++) {
      const [a, b] = [l.pts[i], l.pts[i + 1]];
      if (Math.abs(a[1] - b[1]) < EPS && Math.abs(a[1] - ty) > inner - LANE_W / 2 + 0.01) P.push(`lane ${l.id} runs along the tube's wall at ${f(a)}`);
    }
    const s = Math.sign(c.drop.pts[0][1] - ty);
    if (!same(l.pts[0], [c.drop.pts[0][0], ty + s * inner])) P.push(`lane ${l.id} does not start at ${c.box.id}'s port`);
    const r = portOf(l.tube);
    const e = l.pts[l.pts.length - 1];
    if (!r || Math.abs(e[1] - (ty - s * inner)) > 0.5 || Math.abs(e[0] - r.pts[0][0]) > ROUTER_PORT / 2 - LANE_W / 2 + 0.01) P.push(`lane ${l.id} does not end in the router's port`);
  }
  const lsegs = L.lanes.flatMap((l) => segments({ paths: [{ id: l.id, kind: "drop", pts: l.pts, ends: [] }] }).map((x) => ({ ...x, tube: l.tube })));
  const lanePairs = new Set<string>();
  for (let i = 0; i < lsegs.length; i++)
    for (let j = i + 1; j < lsegs.length; j++) {
      const [a, b] = [lsegs[i], lsegs[j]];
      if (a.owner === b.owner || a.tube !== b.tube) continue;
      const key = `${a.owner} ${b.owner}`;
      if (lanePairs.has(key)) continue;
      const m = meet(a, b);
      const d = m ? 0 : segDist(a, b);
      if (m || d < LANE_SEP) {
        lanePairs.add(key);
        P.push(m ? `lanes ${a.owner} and ${b.owner} meet at ${f(m.p)}` : `lanes ${a.owner} and ${b.owner} run ${Math.round(d * 10) / 10} apart`);
      }
    }

  // Each pair's lines: in their order, evenly spaced, centred on its column's middle (their mean within 1 of it), spaced as in every other pair.
  const ORDER = ["link", "heartbeat", "replication"];
  const cols = new Map<string, { mid: number; xs: [number, string][] }>();
  for (const p of L.paths) {
    if (p.kind !== "pair") continue;
    const [, kind, key] = p.id.split(":");
    const b = byId.get(p.ends[0]);
    if (!b || !kind || !key) continue;
    const c = cols.get(kind) ?? { mid: b.x + b.w / 2, xs: [] };
    c.xs.push([p.pts[0][0], key]);
    cols.set(kind, c);
  }
  let pitch: number | undefined;
  for (const [kind, { mid, xs }] of cols) {
    const mean = xs.reduce((a, [x]) => a + x, 0) / xs.length;
    if (Math.abs(mean - mid) > 1) P.push(`the lines of ${kind} are centred ${Math.round((mean - mid) * 10) / 10} from the middle of its column, not on it`);
    const byX = [...xs].sort((a, b) => a[0] - b[0]);
    const keys = byX.map(([, k]) => k);
    if (keys.join() !== [...keys].sort((a, b) => ORDER.indexOf(a) - ORDER.indexOf(b)).join()) P.push(`the lines of ${kind} are out of order: ${keys.join(", ")}`);
    const gaps = byX.slice(1).map(([x], i) => Math.round((x - byX[i][0]) * 100) / 100);
    if (gaps.some((g) => Math.abs(g - gaps[0]) > 0.5)) P.push(`the lines of ${kind} are not evenly spaced: ${gaps.join(", ")} apart`);
    else if (gaps.length) {
      if (pitch === undefined) pitch = gaps[0];
      else if (Math.abs(gaps[0] - pitch) > 0.5) P.push(`the lines of ${kind} are ${gaps[0]} apart; the other pairs' ${pitch}`);
    }
  }
  // Each pair's header centred on its column's middle (in line with its drops).
  for (const b of L.boxes) {
    if (b.kind !== "head") continue;
    const col = byId.get(cardId(b.id.slice("head:".length) as ClusterKind, "a"));
    if (col && Math.abs(b.x + b.w / 2 - (col.x + col.w / 2)) > 1) P.push(`the header ${b.id} is centred ${Math.round(b.x + b.w / 2 - col.x - col.w / 2)} from the middle of its column, not on it`);
  }

  // Every node card's header: its parts inside it, none colliding, the health chip level with the role badge (or right under it).
  for (const c of L.cards) {
    const h = c.head;
    const parts = Object.entries({ title: h.title, "host name": h.sub, "role badge": h.role, "health chip": h.health, "This Host chip": h.host }).filter((x): x is [string, LBox] => !!x[1]);
    const b = c.box;
    for (const [what, x] of parts) if (x.x < b.x + 8 - 0.5 || x.x + x.w > b.x + b.w - 8 + 0.5 || x.y < b.y + 6 || x.y + x.h > b.y + ROW_Y - 10) P.push(`${b.id}'s ${what} leaves its header`);
    for (let i = 0; i < parts.length; i++)
      for (let j = i + 1; j < parts.length; j++) {
        const [[wa, a], [wb, q]] = [parts[i], parts[j]];
        if (overlaps({ ...a, x: a.x - 3, y: a.y - 2, w: a.w + 6, h: a.h + 4 }, q)) P.push(`${b.id}'s ${wa} and ${wb} collide`);
      }
    if (h.health && h.role && !(h.health.y === h.role.y && h.health.h === h.role.h) && !(Math.abs(h.health.x + h.health.w - h.role.x - h.role.w) < 0.5 && h.health.y >= h.role.y + h.role.h)) P.push(`${b.id}'s health chip is neither level with its role badge nor right under it`);
  }

  // Every node's card: its Make Active button between its rows (Version last) and its Floating Addresses, inside the card, wide enough for its label, clear of the rows' text and of the rule over the addresses.
  for (const c of L.cards) {
    const b = c.box;
    const a = c.act;
    if (c.kind === "manager") continue;
    if (!c.drop) {
      if (a) P.push(`${b.id} is an empty slot with a Make Active button`);
      continue;
    }
    if (!a) {
      P.push(`${b.id} has no Make Active button`);
      continue;
    }
    const { rowsEnd, sep } = cardParts(b, L.rowsN);
    if (a.x < b.x + 8 - 0.5 || a.x + a.w > b.x + b.w - 8 + 0.5) P.push(`${b.id}'s Make Active button leaves its card`);
    if (a.y < rowsEnd) P.push(`${b.id}'s Make Active button is ${Math.round(rowsEnd - a.y)} into its rows, not under them`);
    if (a.y + a.h > sep - 6) P.push(`${b.id}'s Make Active button reaches its Floating Addresses (${Math.round(a.y + a.h - sep + 6)} too low)`);
    if (a.w < Math.max(...["Make Active", "Active Now"].map((t) => textW(t, 12, false, true))) + 16) P.push(`${b.id}'s Make Active button is too narrow for its label`);
  }

  // Lines meeting: crossings (with their jumps), touches and overlaps. The transit is a tube: everything keeps clear of it by half its width more.
  const tube = (x: Seg) => (x.kind === "transit" ? TUBE_W / 2 : 0);
  const crossings: Crossing[] = [];
  const close: { s: Seg; t: Seg; d: number }[] = [];
  for (let i = 0; i < segs.length; i++)
    for (let j = i + 1; j < segs.length; j++) {
      const [s, t] = [segs[i], segs[j]];
      const m = meet(s, t);
      if (!m) {
        if (s.owner !== t.owner) {
          const d = segDist(s, t) - tube(s) - tube(t);
          if (d < MIN_SEP) close.push({ s, t, d });
        }
        continue;
      }
      if (m.overlap) {
        P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run on top of each other at ${f(m.p)}`);
        continue;
      }
      const endS = isEnd(m.p, s);
      const endT = isEnd(m.p, t);
      if (s.owner === t.owner) {
        // A bend of one line: consecutive pieces end there.
        if (Math.abs(s.i - t.i) === 1 && endS && endT) continue;
        P.push(`line ${s.owner} meets itself at ${f(m.p)}`);
        continue;
      }
      if (!endS && !endT) {
        crossings.push({ at: m.p, s, t });
        continue;
      }
      // A drop or a riser ends on the transit: the only touch there is (a drop and a riser right over it end at the same point of it).
      const endOf = (x: Seg) => (paths.get(x.owner)?.pts ?? []).at(-1) ?? [NaN, NaN];
      const meets = (x: Seg, y: Seg, endX: boolean) => x.kind === "transit" && (y.kind === "drop" || y.kind === "riser") && !endX && same(m.p, endOf(y));
      if (meets(s, t, endS) || meets(t, s, endT)) continue;
      const onTube = (x: Seg) => (x.kind === "drop" || x.kind === "riser") && same(m.p, endOf(x)) && tsegs.some((z) => ptSeg(m.p, z) < 0.5);
      if (onTube(s) && onTube(t)) continue;
      P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] touch at ${f(m.p)}`);
    }

  // Close by: two lines nearing the point where they cross (a curve's pieces there) are not running close.
  for (const { s, t, d } of close) {
    const owners = [s.owner, t.owner];
    const nearCross = crossings.some((c) => owners.includes(c.s.owner) && owners.includes(c.t.owner) && ptSeg(c.at, s) < 2 * JUMP_SEP && ptSeg(c.at, t) < 2 * JUMP_SEP);
    if (!nearCross) P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run ${Math.round(d)} apart`);
  }

  // Every crossing: two lines at a right angle, the jump on the line the rule says, room around it (a curve's corners are its ends).
  const corners = L.paths.flatMap((p) => (p.smooth ? [p.pts[0], p.pts[p.pts.length - 1]] : p.pts).map((q) => ({ q, owner: p.id, min: JUMP_SEP + (p.round ?? 0) })));
  const used = new Set<LJump>();
  crossings.forEach((c, n) => {
    const what = `the crossing of ${c.s.owner} and ${c.t.owner} at ${f(c.at)}`;
    const ds = sub(c.s.b, c.s.a);
    const dt = sub(c.t.b, c.t.a);
    if (Math.abs(dot(ds, dt)) / (len(ds) * len(dt) || 1) > 0.02) P.push(`${what} is not at a right angle`);
    const third = segs.filter((x) => x.owner !== c.s.owner && x.owner !== c.t.owner && ptSeg(c.at, x) < 0.5);
    if (third.length) P.push(`${what} has ${third[0].owner} through it too: more than two lines cross there`);
    const on = jumperOf(c.s, c.t);
    const jump = L.jumps.find((j) => same(j.at, c.at));
    if (jump) used.add(jump);
    if (!on) P.push(`lines ${c.s.owner} and ${c.t.owner} cross at ${f(c.at)}: only a BGP line may cross another, and of two BGP lines one must be from Core A and the other not`);
    else if (!jump) P.push(`lines ${c.s.owner} and ${c.t.owner} cross at ${f(c.at)} without a line jump`);
    else if (jump.on !== on || jump.over !== (on === c.s.owner ? c.t.owner : c.s.owner)) P.push(`the line jump at ${f(c.at)} is on ${jump.on}; the rule puts it on ${on}`);
    for (const k of corners) {
      const d = len(sub(k.q, c.at));
      if (d < k.min) P.push(`${what} is ${Math.round(d)} from a corner or end of ${k.owner}`);
    }
    for (const b of L.boxes) {
      const d = ptBox(c.at, b);
      if (d < JUMP_SEP) P.push(`${what} is ${Math.round(d)} from ${b.id}`);
    }
    for (let k = n + 1; k < crossings.length; k++) {
      const d = len(sub(crossings[k].at, c.at));
      if (d < JUMP_SEP) P.push(`${what} is ${Math.round(d)} from the crossing at ${f(crossings[k].at)}`);
    }
  });
  for (const j of L.jumps) if (!used.has(j)) P.push(`a line jump at ${f(j.at)} where no two lines cross`);

  // Each line's ends: on its boxes (a drop and the riser end on the transit).
  const onEdge = (p: Pt, b: LBox) =>
    (Math.abs(p[0] - b.x) < 0.5 || Math.abs(p[0] - b.x - b.w) < 0.5 || Math.abs(p[1] - b.y) < 0.5 || Math.abs(p[1] - b.y - b.h) < 0.5) && p[0] >= b.x - 0.5 && p[0] <= b.x + b.w + 0.5 && p[1] >= b.y - 0.5 && p[1] <= b.y + b.h + 0.5;
  for (const p of L.paths) {
    if (p.kind === "transit") continue;
    const ends = p.ends.map((id) => byId.get(id));
    if (ends.some((b) => !b)) P.push(`line ${p.id} ends on a box that is not drawn`);
    const e0 = ends[0];
    if (e0 && !onEdge(p.pts[0], e0)) P.push(`line ${p.id} does not start on ${e0.id}`);
    const e1 = ends[ends.length - 1];
    if ((p.kind === "bgp" || p.kind === "pair") && e1 && !onEdge(p.pts[p.pts.length - 1], e1)) P.push(`line ${p.id} does not end on ${e1.id}`);
  }
  // Lines and boxes: through none but its ends, and keeping clear of every other.
  for (const s of segs) {
    const own = paths.get(s.owner);
    const allowed = new Set(own ? own.ends : []);
    const n = own ? own.pts.length - 1 : 1;
    for (const b of L.boxes) {
      if (allowed.has(b.id)) {
        // Its own ends: only its first and last piece may reach them (a curve's pieces near them: not back into them).
        if (s.i > 0 && s.i < n - 1) {
          if (own?.smooth) {
            if (segThrough(s, b, 1)) P.push(`line ${s.owner}[${s.i}] runs back into its own ${b.id}`);
          } else if (segBox(s, b) < MIN_SEP) P.push(`line ${s.owner}[${s.i}] runs ${Math.round(segBox(s, b))} from its own ${b.id}`);
        }
        continue;
      }
      if (segThrough(s, b, b.kind === "label" ? 0 : 1)) {
        P.push(`line ${s.owner}[${s.i}] runs through ${b.id}`);
        continue;
      }
      const d = segBox(s, b) - tube(s);
      const min = b.kind === "label" ? LABEL_SEP : MIN_SEP;
      if (d < min) P.push(`line ${s.owner}[${s.i}] runs ${Math.round(d)} from ${b.id}`);
    }
  }
  for (const b of L.boxes) {
    if (!b.of) continue;
    const own = segs.filter((s) => s.owner === b.of);
    if (own.length === 0) P.push(`label ${b.id} labels a line that is not drawn`);
    else if (Math.min(...own.map((s) => segBox(s, b))) > LABEL_NEAR) P.push(`label ${b.id} is far from its line`);
  }
  // Labels clear of the line jumps and of every line's end (its end dot).
  const labels = L.boxes.filter((b) => b.kind === "label");
  for (const j of L.jumps) for (const b of labels) if (ptBox(j.at, b) < JUMP_R + LABEL_SEP) P.push(`label ${b.id} covers the line jump at ${f(j.at)}`);
  for (const p of L.paths) {
    if (p.kind !== "pair" && p.kind !== "bgp" && p.kind !== "drop") continue;
    for (const q of [p.pts[0], p.pts[p.pts.length - 1]]) for (const b of labels) if (ptBox(q, b) < DOT_CLEAR) P.push(`label ${b.id} covers the end of line ${p.id} at ${f(q)}`);
  }
  // Both ends of every pair line and BGP line labelled, each label next to its own end.
  for (const p of L.paths) {
    if (p.kind !== "pair" && p.kind !== "bgp") continue;
    const ends = [p.pts[0], p.pts[p.pts.length - 1]];
    ([0, 1] as const).forEach((e) => {
      const mine = labels.filter((b) => b.of === p.id && b.end === e);
      const where = e ? "end" : "start";
      if (mine.length !== 1) P.push(`line ${p.id} has ${mine.length} labels at its ${where}, not one`);
      for (const b of mine) {
        const [d, other] = [ptBox(ends[e], b), ptBox(ends[1 - e], b)];
        if (d > LABEL_NEAR || d >= other) P.push(`label ${b.id} is not next to the ${where} of ${p.id}`);
      }
    });
  }
  for (let i = 0; i < L.boxes.length; i++)
    for (let j = i + 1; j < L.boxes.length; j++) if (overlaps(L.boxes[i], L.boxes[j], 0.5)) P.push(`boxes ${L.boxes[i].id} and ${L.boxes[j].id} overlap`);
  for (const b of L.boxes) if (!inside(b, L.W, L.H)) P.push(`box ${b.id} leaves the canvas`);
  for (const s of segs) for (const p of [s.a, s.b]) if (p[0] < 0 || p[0] > L.W || p[1] < 0 || p[1] > L.H) P.push(`line ${s.owner} leaves the canvas at ${f(p)}`);
  return { faults: P, crossings: crossings.length };
}
