import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Dialog as RDialog } from "radix-ui";
import {
  clusterView,
  makeActiveConfirm,
  makeActiveProgress,
  makeActiveState,
  managerMakeActive,
  SWITCH_NAMES,
  SWITCH_WAIT_S,
  type ClusterActions,
  type ClusterSwitchResult,
  type ClusterHere,
  type ClusterKind,
  type ClusterManager,
  type ClusterLineView,
  type ClusterMakeActive,
  type ClusterModel,
  type ClusterNodeView,
  type ClusterPairView,
  type ClusterSwitchPhase,
  type ClusterTone,
  type ClusterView,
  type ClusterManagerPairView,
  type ClusterManagerView,
} from "@/lib/cluster";
import { Maximize2, Minimize2, ZoomIn, ZoomOut } from "lucide-react";
import { Button, ErrorBox } from "@/components/ui";
import { ACT_NOTE_W, cardParts, CW, DEFAULT_DESIGN, DESIGNS, HOST_W, JUMP_R, LANE_W, layoutCluster, readDesign, ROUTER_PORT, ROW, ROW_KEY_X, ROW_Y, rowValueX, SUB_Y, textW, TUBE_W, TUBE_WALL, type ClusterLayout, type DesignId, type HeadRow, type LBgp, type LBox, type LCard, type LCardHead, type LHead, type LJump, type LLane, type LManager, type LPairLine, type LPath, type Pt, wrap } from "@/lib/clusterlayout";

/*
 * The EasyCore cluster as one living picture, the same on every product's
 * HA page (the packet core, EasyIMS, EasyDNS and EasyManager), the Wi-Fi
 * gateway (EasyAGW) among the pairs when the stack has one. Where everything goes is
 * clusterlayout.ts's (its checks prove the drawing clean); this draws it: the
 * transit as a tube across the top and one across the bottom (one segment),
 * the upstream router on the top one (and drawn again, dashed, under the
 * bottom one), every node's own drop from its card's middle into its tube
 * (Node A up, Node B down) through a port that shows the node's state, and
 * inside the tube the node's own lane to the router's port (flowing from the
 * active nodes, faint from a standby); each pair's lines between its two
 * cards, evenly spaced about the column's middle, each pair's header centred
 * over its column, and every BGP session of the
 * core as its own line between its two nodes, the two gaps beside the core
 * mirror images. Every pair line and BGP line is labelled at both ends; each
 * node card carries the node's own health beside its role, and under its
 * rows a Make Active button (any pair, from any host: the button asks
 * first, then follows the switchover). Where two
 * lines cross, one hops over the other in a small semicircle (a line jump):
 * they cross, they are not connected. The reader picks how the BGP
 * diagonals run (the Design switch: Straight, Curves, Metro), kept in the
 * browser.
 *
 * The canvas is drawn large and scaled to fit its panel; zoom in and out,
 * Fit, 100%, drag or Ctrl and the wheel, and Expand to the whole window. The
 * canvas itself has no hover text (the whole picture in words is the
 * drawing's label, for screen readers); its parts have their own.
 *
 * The colours: the nodes' states keep the theme's (active green, standby
 * blue, down red, not known grey). Each kind of link has its own hue (the
 * PALETTE, light and dark): its state is its style and its end dots, solid
 * when good, dashed and faded when not known, red only when down; the data
 * path flows in its own hue, inside the tubes. Each kind is also drawn its
 * own way (tube, arrow, pulse, hops), so no reader depends on the hue alone.
 * Every label is "Label: Value" in title case, every state is also written.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS, EasyDNS and EasyManager (see
 * src/lib/cluster.ts). The only per-product input is `here`, the node the
 * page is served from, which gets the This Host pill.
 */

const tok: Record<ClusterTone, { c: string; s: string }> = {
  ok: { c: "var(--color-ok)", s: "var(--color-ok-soft)" },
  warn: { c: "var(--color-warn)", s: "var(--color-warn-soft)" },
  err: { c: "var(--color-err)", s: "var(--color-err-soft)" },
  info: { c: "var(--color-info)", s: "var(--color-info-soft)" },
  neutral: { c: "var(--color-fg-subtle)", s: "var(--color-neutral-soft)" },
};
const INK = "var(--color-fg)";
const MUTE = "var(--color-fg-muted)";
const LINE = "var(--color-line)";
const PANEL = "var(--color-surface)";
const PG = "var(--color-surface-2)";
const BLUE = "var(--color-accent)";
const BFILL = "var(--color-accent-soft)";
const VIOLET = { c: "var(--color-violet)", s: "var(--color-violet-soft)" };

/**
 * PALETTE is each kind of link's hue, light and dark (checked against the
 * node states' colours and each other in contrast and with colour-blindness
 * simulated; where two hues come close for some readers, the two kinds are
 * also drawn differently): the transit's tube and its core, the data path's
 * flow, the ha0 link, the heartbeat, the replication and the BGP sessions.
 */
export const PALETTE = {
  transit: { light: "#0f766e", dark: "#2dd4bf", meaning: "Transit: the L3 Segment's Tube (OSPF)" },
  core: { light: "#cdece7", dark: "#11403d", meaning: "Transit: the Tube's Core" },
  flow: { light: "#a16207", dark: "#facc15", meaning: "Data Path: Each Node's Own Lane, Flowing From the Active Nodes" },
  link: { light: "#334155", dark: "#cbd5e1", meaning: "ha0 Link: the Pair's Own Cable" },
  heartbeat: { light: "#be185d", dark: "#f472b6", meaning: "Heartbeat" },
  replication: { light: "#0369a1", dark: "#38bdf8", meaning: "Replication" },
  bgp: { light: "#a21caf", dark: "#e879f9", meaning: "BGP Session" },
} as const;
type Hue = keyof typeof PALETTE;
const PALETTE_CSS = `.ecd { ${Object.entries(PALETTE)
  .map(([k, v]) => `--ecd-${k}: ${v.light};`)
  .join(" ")} }
.dark .ecd { ${Object.entries(PALETTE)
  .map(([k, v]) => `--ecd-${k}: ${v.dark};`)
  .join(" ")} }`;
const hue = (k: Hue) => `var(--ecd-${k})`;
const LINE_HUE: Record<ClusterLineView["key"], string> = { link: hue("link"), heartbeat: hue("heartbeat"), replication: hue("replication") };

/** LineLook is how a link is drawn: in its kind's hue, solid when good; red dashed when down; its hue faded and dashed when not known or not configured. dot: the end dots' state colour. */
interface LineLook {
  stroke: string;
  dash?: string;
  opacity: number;
  dot: string;
  text: string;
}
function lineLook(h: string, tone: ClusterTone, dashed: boolean): LineLook {
  if (tone === "err") return { stroke: tok.err.c, dash: "6 4", opacity: 1, dot: tok.err.c, text: tok.err.c };
  if (tone === "ok" && !dashed) return { stroke: h, opacity: 1, dot: tok.ok.c, text: h };
  return { stroke: h, dash: "6 4", opacity: 0.55, dot: tok[tone === "ok" ? "neutral" : tone].c, text: h };
}

/** toneColor: the node and link tones, with standby in the accent blue. */
function toneColor(t: ClusterTone | "standby"): { c: string; s: string } {
  return t === "standby" ? { c: BLUE, s: BFILL } : tok[t];
}

const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, Math.max(1, n - 1))}…` : s);
const pathD = (pts: Pt[]) => pts.map((p, i) => `${i ? "L" : "M"}${p[0]} ${p[1]}`).join(" ");

/**
 * lineD is a line's path: through its points, its corners rounded when the
 * line rounds them, and at
 * each crossing where the line hops (the layout's jumps on it) a semicircle
 * of JUMP_R over the other line, bulging the jump's way. hopsOnly: the hops
 * alone (under them, a band of the panel's colour sets each hop off the line
 * it passes over).
 */
function lineD(path: LPath, jumps: LJump[], hopsOnly = false): string {
  const pts = path.pts;
  const f = (v: number) => Math.round(v * 100) / 100;
  // Each point's distance along the line, and the point at any distance.
  const S = [0];
  for (let i = 1; i < pts.length; i++) S.push(S[i - 1] + Math.hypot(pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1]));
  const at = (d: number): Pt => {
    let i = 1;
    while (i < pts.length - 1 && S[i] < d) i++;
    const k = (d - S[i - 1]) / (S[i] - S[i - 1] || 1);
    return [pts[i - 1][0] + k * (pts[i][0] - pts[i - 1][0]), pts[i - 1][1] + k * (pts[i][1] - pts[i - 1][1])];
  };
  const along = (p: Pt) => {
    let best = { d: 0, gap: Infinity };
    for (let i = 1; i < pts.length; i++) {
      const [a, b] = [pts[i - 1], pts[i]];
      const L = S[i] - S[i - 1] || 1;
      const k = Math.max(0, Math.min(1, ((p[0] - a[0]) * (b[0] - a[0]) + (p[1] - a[1]) * (b[1] - a[1])) / (L * L)));
      const gap = Math.hypot(a[0] + k * (b[0] - a[0]) - p[0], a[1] + k * (b[1] - a[1]) - p[1]);
      if (gap < best.gap) best = { d: S[i - 1] + k * L, gap };
    }
    return best.d;
  };
  // The hops, in order along the line: from JUMP_R before the crossing to JUMP_R after it.
  const hops = jumps
    .filter((j) => j.on === path.id)
    .map((j) => {
      const d = along(j.at);
      const [p, q] = [at(d - JUMP_R), at(d + JUMP_R)];
      // The sweep that bulges towards n, for this way along the line.
      const sweep = (q[0] - p[0]) * j.n[1] - (q[1] - p[1]) * j.n[0] < 0 ? 1 : 0;
      return { from: d - JUMP_R, to: d + JUMP_R, p, q, sweep };
    })
    .sort((m, n) => m.from - n.from);
  const arc = (h: (typeof hops)[number]) => `A${JUMP_R} ${JUMP_R} 0 0 ${h.sweep} ${f(h.q[0])} ${f(h.q[1])}`;
  if (hopsOnly) return hops.map((h) => `M${f(h.p[0])} ${f(h.p[1])} ${arc(h)}`).join(" ");
  const out = [`M${f(pts[0][0])} ${f(pts[0][1])}`];
  const r = path.round ?? 0;
  let hi = 0;
  const hopsBefore = (d: number) => {
    while (hi < hops.length && hops[hi].from <= d) {
      out.push(`L${f(hops[hi].p[0])} ${f(hops[hi].p[1])}`, arc(hops[hi]));
      hi++;
    }
  };
  const inHop = (d: number) => hops.some((h) => d > h.from && d < h.to);
  for (let i = 1; i < pts.length - 1; i++) {
    const rr = Math.min(r, (S[i] - S[i - 1]) / 2, (S[i + 1] - S[i]) / 2);
    hopsBefore(S[i] - rr);
    if (inHop(S[i])) continue;
    if (rr > 0) {
      const [p, q] = [at(S[i] - rr), at(S[i] + rr)];
      out.push(`L${f(p[0])} ${f(p[1])}`, `Q${f(pts[i][0])} ${f(pts[i][1])} ${f(q[0])} ${f(q[1])}`);
    } else out.push(`L${f(pts[i][0])} ${f(pts[i][1])}`);
  }
  hopsBefore(Infinity);
  const last = pts[pts.length - 1];
  out.push(`L${f(last[0])} ${f(last[1])}`);
  return out.join(" ");
}

type TProps = { x: number; y: number; children: ReactNode; anchor?: "start" | "middle" | "end"; fill?: string; size?: number; weight?: number; mono?: boolean };
function T({ x, y, children, anchor, fill = INK, size = 12.5, weight = 400, mono }: TProps) {
  return (
    <text x={x} y={y} textAnchor={anchor} fill={fill} fontSize={size} fontWeight={weight} fontFamily={mono ? "var(--font-mono)" : undefined}>
      {children}
    </text>
  );
}

/** StatePill is a node's role badge in its card's top right corner: ACTIVE, STANDBY, PROMOTING (b: its box). */
function StatePill({ b, word, color }: { b: LBox; word: string; color: { c: string; s: string } }) {
  return (
    <g>
      <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={b.h / 2} fill={color.s} stroke={color.c} />
      <T x={b.x + b.w / 2} y={b.y + b.h / 2 + 4.5} anchor="middle" fill={color.c} size={11.5} weight={700}>
        {word.toUpperCase()}
      </T>
    </g>
  );
}

/** HealthChip is a node's own health beside its role badge: a dot and OK (green), FAILING (red) or NOT KNOWN (grey); its hover text says what it rests on. */
function HealthChip({ b, n }: { b: LBox; n: ClusterNodeView }) {
  const t = tok[n.health.tone];
  return (
    <g>
      <title>{`${n.title}: Health: ${n.health.word}: ${n.health.why}`}</title>
      <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={b.h / 2} fill={t.s} stroke={t.c} />
      <circle cx={b.x + 10} cy={b.y + b.h / 2} r={3} fill={t.c} />
      <T x={b.x + 17} y={b.y + b.h / 2 + 3.8} fill={t.c} size={10} weight={700}>
        {n.health.word.toUpperCase()}
      </T>
    </g>
  );
}

/** HostPill marks the card of the host this page is served from (b: its box). */
function HostPill({ b }: { b: LBox }) {
  return (
    <g>
      <title>The host this page is served from</title>
      <rect x={b.x} y={b.y} width={HOST_W} height={16} rx={8} fill={VIOLET.s} stroke={VIOLET.c} />
      <T x={b.x + HOST_W / 2} y={b.y + 11.5} anchor="middle" fill={VIOLET.c} size={9.5} weight={700}>
        This Host
      </T>
    </g>
  );
}

function Pill({ x, y, w, left, right, tone, dashed, mono = true }: { x: number; y: number; w: number; left: string; right: string; tone: ClusterTone; dashed?: boolean; mono?: boolean }) {
  const t = tone === "ok" ? { c: BLUE, s: BFILL } : tok[tone];
  const size = mono ? 11 : 11.5;
  const room = w - 20 - (right ? textW(right, 11) + 8 : 0);
  return (
    <g>
      <rect x={x} y={y} width={w} height={22} rx={11} fill={t.s} stroke={t.c} strokeDasharray={dashed ? "4 3" : undefined} />
      <T x={x + 10} y={y + 15.5} fill={t.c} size={size} weight={500} mono={mono}>
        {clip(left, Math.floor(room / (size * (mono ? 0.61 : 0.55))))}
      </T>
      {right && (
        <T x={x + w - 10} y={y + 15.5} anchor="end" fill={t.c} size={11}>
          {right}
        </T>
      )}
    </g>
  );
}

/** ServerIcon is a small rack server front: two bays and a status LED. */
function ServerIcon({ x, y, led }: { x: number; y: number; led: string }) {
  return (
    <g>
      <rect x={x} y={y} width={20} height={16} rx={2.5} fill={BFILL} stroke={BLUE} strokeWidth={1.4} />
      <line x1={x + 3.5} y1={y + 8} x2={x + 16.5} y2={y + 8} stroke={BLUE} strokeWidth={1} />
      <line x1={x + 3.5} y1={y + 4.5} x2={x + 11} y2={y + 4.5} stroke={BLUE} strokeWidth={1.4} strokeLinecap="round" />
      <line x1={x + 3.5} y1={y + 11.5} x2={x + 11} y2={y + 11.5} stroke={BLUE} strokeWidth={1.4} strokeLinecap="round" />
      <circle cx={x + 15} cy={y + 4.5} r={1.6} fill={led} />
      <circle cx={x + 15} cy={y + 11.5} r={1.6} fill={led} />
    </g>
  );
}

/** arrow is one arrow on the router's top face, in the face's circle coordinates. */
function arrow(deg: number, out: boolean, r1 = 6, r2 = 21): string {
  const a = (deg * Math.PI) / 180;
  const [ux, uy, px, py] = [Math.cos(a), Math.sin(a), -Math.sin(a), Math.cos(a)];
  const P = (r: number, w: number) => `${(ux * r + px * w).toFixed(2)},${(uy * r + py * w).toFixed(2)}`;
  const sw = 2.2;
  const hw = 5.6;
  const hl = 7;
  return out
    ? [P(r1, sw), P(r2 - hl, sw), P(r2 - hl, hw), P(r2, 0), P(r2 - hl, -hw), P(r2 - hl, -sw), P(r1, -sw)].join(" ")
    : [P(r2, sw), P(r1 + hl, sw), P(r1 + hl, hw), P(r1, 0), P(r1 + hl, -hw), P(r1 + hl, -sw), P(r2, -sw)].join(" ");
}

/** RouterIcon is the network-diagram router: a shaded puck with two arrows in and two out on its top face. */
function RouterIcon({ cx, cy }: { cx: number; cy: number }) {
  const id = useId().replace(/:/g, "");
  const rx = 25;
  const ry = 8.5;
  const h = 15;
  const dark = "color-mix(in srgb, var(--color-accent) 55%, #000)";
  const light = "color-mix(in srgb, var(--color-accent) 70%, #fff)";
  return (
    <g aria-hidden>
      <defs>
        <linearGradient id={`${id}s`} x1="0" x2="1" y1="0" y2="0">
          <stop offset="0" style={{ stopColor: dark }} />
          <stop offset="0.45" style={{ stopColor: "var(--color-accent)" }} />
          <stop offset="1" style={{ stopColor: dark }} />
        </linearGradient>
        <linearGradient id={`${id}t`} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" style={{ stopColor: light }} />
          <stop offset="1" style={{ stopColor: "var(--color-accent)" }} />
        </linearGradient>
      </defs>
      <ellipse cx={cx} cy={cy + h + 4} rx={rx + 2} ry={ry - 2} fill="#000" opacity={0.22} />
      <path d={`M${cx - rx} ${cy} V${cy + h} A${rx} ${ry} 0 0 0 ${cx + rx} ${cy + h} V${cy} Z`} fill={`url(#${id}s)`} />
      <ellipse cx={cx} cy={cy} rx={rx} ry={ry} fill={`url(#${id}t)`} stroke={light} strokeWidth={0.8} />
      <g transform={`translate(${cx} ${cy}) scale(1 ${ry / rx})`} fill="#fff">
        <polygon points={arrow(-135, false)} />
        <polygon points={arrow(45, false)} />
        <polygon points={arrow(-45, true)} />
        <polygon points={arrow(135, true)} />
      </g>
    </g>
  );
}

/** RouterBox is the upstream router: the icon, "Upstream Router" and what it is to the nodes (the icon above the words when the box is narrow). */
function RouterBox({ b, sub }: { b: LBox; sub: string }) {
  if (b.w < 240)
    return (
      <g role="group" aria-label={`Upstream router: ${sub}`}>
        <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={5} fill={PG} stroke={LINE} />
        <RouterIcon cx={b.x + b.w / 2} cy={b.y + 24} />
        <T x={b.x + b.w / 2} y={b.y + 70} anchor="middle" weight={700} size={14}>
          Upstream Router
        </T>
        <T x={b.x + b.w / 2} y={b.y + 89} anchor="middle" size={12} fill={MUTE}>
          {sub}
        </T>
      </g>
    );
  const tx = b.x + 72 + (b.w - 72 - 14) / 2;
  return (
    <g role="group" aria-label={`Upstream router: ${sub}`}>
      <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={5} fill={PG} stroke={LINE} />
      <RouterIcon cx={b.x + 40} cy={b.y + b.h / 2 - 9} />
      <T x={tx} y={b.y + 30} anchor="middle" weight={700} size={14}>
        Upstream Router
      </T>
      <T x={tx} y={b.y + 50} anchor="middle" size={12} fill={MUTE}>
        {sub}
      </T>
    </g>
  );
}

/** GhostRouter is the upstream router drawn again under the bottom tube, dashed and faint: the same router, the bottom tube's way to it (one segment). */
function GhostRouter({ b }: { b: LBox }) {
  const tx = b.x + 72 + (b.w - 72 - 14) / 2;
  return (
    <g role="group" aria-label="The upstream router again: the same router, one segment">
      <title>The upstream router, drawn again: the bottom tube is the same segment, so Node B's lanes reach the same router</title>
      <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={5} fill="none" stroke={hue("transit")} strokeOpacity={0.7} strokeDasharray="6 4" />
      <g opacity={0.55}>
        <RouterIcon cx={b.x + 40} cy={b.y + b.h / 2 - 9} />
      </g>
      <T x={tx} y={b.y + 24} anchor="middle" weight={700} size={13} fill={MUTE}>
        Upstream Router
      </T>
      <T x={tx} y={b.y + 42} anchor="middle" size={11.5} fill={MUTE}>
        The Same Router: One Segment
      </T>
    </g>
  );
}

/** PulseLine makes a whole straight wire glow once; remounted (keyed) on every new heartbeat or report. */
function PulseLine({ x1, y1, x2, y2, color }: { x1: number; y1: number; x2: number; y2: number; color: string }) {
  return (
    <g className="ha-pulse" aria-hidden>
      <line className="ha-glow" x1={x1} y1={y1} x2={x2} y2={y2} stroke={color} strokeLinecap="round" />
    </g>
  );
}

/** Flow is the data path: dashes flowing along a path in the flow's hue, over a faint band of it (width: the band's; inside a tube, its core's). */
function Flow({ d, width = 8 }: { d: string; width?: number }) {
  return (
    <g aria-hidden>
      <path d={d} fill="none" stroke={hue("flow")} strokeOpacity={0.2} strokeWidth={width} />
      <path d={d} fill="none" stroke={hue("flow")} strokeWidth={2.5} strokeDasharray="10 8" className="ha-flow" />
    </g>
  );
}

/** Dot is a line's end dot: filled with the line's state (green good, red down, grey not known), ringed in the panel's colour. */
function Dot({ x, y, color, r = 4 }: { x: number; y: number; color: string; r?: number }) {
  return <circle cx={x} cy={y} r={r} fill={color} stroke={PANEL} strokeWidth={1.5} />;
}

/**
 * NodeCard is one host: its role, figures and, on the holder, the pair's
 * floating addresses. It rests on the transit (Wide: its bottom edge on the
 * line; Tall: its left edge), which runs along its edge and not through it.
 */
function NodeCard({ n, p, b, head, rowsN, act, ma, onAct }: { n: ClusterNodeView; p: ClusterPairView | ClusterManagerPairView; b: LBox; head: LCardHead; rowsN: number; act?: LBox; ma?: ClusterMakeActive; onAct?: () => void }) {
  const { x, y, h: ch } = b;
  const label = `${p.title} ${n.title}: ${n.empty ? "none" : `${n.roleWord}, Health: ${n.health.word}`}${n.holds ? ", holds the floating addresses" : ""}${n.here ? ", this host" : ""}`;
  if (n.empty)
    return (
      <g role="group" aria-label={label}>
        <title>{label}</title>
        <rect x={b.x} y={y} width={b.w} height={ch} rx={4} fill="none" stroke={LINE} strokeDasharray="6 4" />
        <ServerIcon x={x + 12} y={y + 11} led={tok.neutral.c} />
        <T x={head.title.x} y={y + 23} weight={700} size={14} fill={MUTE}>
          {n.title}
        </T>
        <T x={x + CW / 2} y={y + ch / 2 - 4} anchor="middle" fill={MUTE} size={13} weight={600}>
          No Standby
        </T>
        <T x={x + CW / 2} y={y + ch / 2 + 16} anchor="middle" fill={MUTE} size={12}>
          Single Node: No Failover
        </T>
        {head.host && <HostPill b={head.host} />}
      </g>
    );
  const color = toneColor(n.roleTone);
  const framed = n.roleTone !== "neutral";
  const { floatY: y0, sep } = cardParts(b, rowsN);
  const pw = (CW - 24 - 8) / 2;
  // The rows' values start past the widest key (the Wi-Fi gateway's Access Modes), at least where every card's do.
  const vx = rowValueX(n.rows);
  return (
    <g role="group" aria-label={label} opacity={n.greyed ? 0.6 : 1}>
      <title>{label}</title>
      <rect x={b.x} y={y} width={b.w} height={ch} rx={4} fill={PG} stroke={framed ? color.c : LINE} strokeWidth={framed ? 2 : 1} strokeDasharray={n.greyed ? "6 4" : undefined} />
      <ServerIcon x={x + 12} y={y + 11} led={color.c} />
      <T x={head.title.x} y={y + 23} weight={700} size={14}>
        {n.title}
      </T>
      <T x={head.title.x} y={y + SUB_Y} fill={MUTE} size={12} mono={n.subtitleMono}>
        {head.subText}
      </T>
      {head.role && <StatePill b={head.role} word={n.roleWord} color={color} />}
      {head.health && <HealthChip b={head.health} n={n} />}
      {head.host && <HostPill b={head.host} />}
      {n.rows.map((r, i) => {
        const shown = clip(r.v, Math.floor((CW - vx - 10) / (12 * (r.mono ? 0.61 : 0.55))));
        return (
          <g key={r.k}>
            {shown !== r.v && <title>{`${r.k}: ${r.v}`}</title>}
            <T x={x + ROW_KEY_X} y={y + ROW_Y + i * ROW} fill={MUTE} size={12}>
              {r.k}
            </T>
            <T x={x + vx} y={y + ROW_Y + i * ROW} size={12} mono={r.mono} fill={r.tone ? tok[r.tone].c : r.v === "—" ? MUTE : undefined}>
              {shown}
            </T>
          </g>
        );
      })}
      {act && ma?.show && <MakeActiveButton b={act} ma={ma} name={`${SWITCH_NAMES[p.kind]} ${n.title}`} onAct={onAct} />}
      <line x1={x + 12} y1={sep} x2={x + CW - 12} y2={sep} stroke={LINE} />
      <T x={x + 14} y={y0 + 8} fill={MUTE} size={12} weight={600}>
        {n.holds ? `Floating Addresses: ${n.floatCount}` : "Floating Addresses"}
      </T>
      {n.pills.length === 0 ? (
        <Pill x={x + 12} y={y0 + 16} w={CW - 24} left={n.pillNote} right="" tone={n.pillTone} dashed mono={false} />
      ) : p.twoCol ? (
        n.pills.map((a, i) => <Pill key={a.address} x={x + 12 + (i % 2) * (pw + 8)} y={y0 + 16 + Math.floor(i / 2) * 28} w={pw} left={a.address} right="" tone="ok" />)
      ) : (
        n.pills.map((a, i) => <Pill key={a.address} x={x + 12} y={y0 + 16 + i * 28} w={CW - 24} left={a.address} right={a.purpose} tone="ok" />)
      )}
      {n.pillsMore > 0 && (
        <T x={x + 14} y={y0 + 16 + (p.twoCol ? Math.ceil(n.pills.length / 2) : n.pills.length) * 28 + 12} fill={MUTE} size={12}>
          {`+${n.pillsMore} More`}
        </T>
      )}
    </g>
  );
}

/**
 * ManagerCard is the EasyManager's card: one node (Single Node), drawn in the
 * same card style as every node (server icon, role badge, health chip, rows
 * "Label: Value") but with no Make Active button (it is not in a pair) and no
 * floating addresses; under its rows, "Open EasyManager" when the page has its
 * address, else a note that it stands alone.
 */
function ManagerCard({ m, c, link }: { m: ClusterManagerView; c: LCard; link: LBox }) {
  const { node: n } = m;
  const { x, y, h } = c.box;
  const { head } = c;
  const color = toneColor(n.roleTone);
  const label = `${m.title} ${m.name}: ${n.roleWord}, Health: ${n.health.word}`;
  return (
    <g role="group" aria-label={label} opacity={n.greyed ? 0.6 : 1}>
      <title>{label}</title>
      <rect x={x} y={y} width={c.box.w} height={h} rx={4} fill={PG} stroke={color.c} strokeWidth={n.roleTone === "neutral" ? 1 : 2} strokeDasharray={n.greyed ? "6 4" : undefined} />
      <ServerIcon x={x + 12} y={y + 11} led={color.c} />
      <T x={head.title.x} y={y + 23} weight={700} size={14}>
        {n.title}
      </T>
      <T x={head.title.x} y={y + SUB_Y} fill={MUTE} size={12} mono={n.subtitleMono}>
        {head.subText}
      </T>
      {head.role && <StatePill b={head.role} word={n.roleWord} color={color} />}
      {head.health && <HealthChip b={head.health} n={n} />}
      {n.rows.map((r, i) => (
        <g key={r.k}>
          <T x={x + 14} y={y + ROW_Y + i * ROW} fill={MUTE} size={12}>
            {r.k}
          </T>
          <T x={x + 92} y={y + ROW_Y + i * ROW} size={12} mono={r.mono} fill={r.v === "—" ? MUTE : undefined}>
            {clip(r.v, Math.floor((CW - 92 - 10) / (12 * (r.mono ? 0.61 : 0.55))))}
          </T>
        </g>
      ))}
      {m.url ? (
        <a href={m.url} target="_blank" rel="noopener noreferrer" aria-label="Open EasyManager" style={{ cursor: "pointer" }}>
          <rect x={link.x} y={link.y} width={link.w} height={link.h} rx={5} fill={BFILL} stroke={BLUE} />
          <T x={link.x + link.w / 2} y={link.y + link.h / 2 + 4.5} anchor="middle" fill={BLUE} size={12} weight={700}>
            Open EasyManager
          </T>
        </a>
      ) : (
        <T x={link.x + 2} y={link.y + link.h / 2 + 4.5} fill={MUTE} size={12}>
          Not Part of a Pair: No Failover
        </T>
      )}
    </g>
  );
}

/** ManagerHead is the EasyManager's header, across the top, centred over its column (in line with its drop). */
function ManagerHead({ m, h }: { m: ClusterManagerView; h: LManager["head"] }) {
  return (
    <g role="group" aria-label={`${m.title}: ${m.pair ? "Pair" : m.node.roleWord}. ${h.rows.slice(1).map((r) => r.text).join(" ")}`}>
      <title>{m.pair ? `${m.title} (${m.name}): ${m.pair.nodes.map((n) => `${n.title} ${n.roleWord}, Health: ${n.health.word}`).join("; ")}` : `${m.title} (${m.name}): ${m.node.roleWord}, Health: ${m.node.health.word}`}</title>
      {h.rows.map((r, i) => (
        <T key={i} x={h.box.x + h.box.w / 2} y={r.y} anchor="middle" fill={headFill(r)} size={r.size} weight={r.weight}>
          {r.text}
        </T>
      ))}
    </g>
  );
}

/**
 * MakeActiveButton is a node card's Make Active button (b: its box), under
 * its rows and over its Floating Addresses: on a standby this host can
 * switch now, it asks first (onAct opens the question); on the active node it
 * says Active Now; otherwise it is disabled, the reason beside it and, in
 * its tooltip, what the reason means. A press does not pan the canvas.
 */
function MakeActiveButton({ b, ma, name, onAct }: { b: LBox; ma: ClusterMakeActive; name: string; onAct?: () => void }) {
  const on = ma.enabled && !!onAct;
  const now = ma.label === "Active Now";
  const look = now ? tok.ok : on ? { c: BLUE, s: BFILL } : { c: MUTE, s: PG };
  const note = ma.word ? wrap(ma.word, 10, ACT_NOTE_W, 2) : [];
  const go = () => {
    if (on) onAct?.();
  };
  return (
    <g
      className={on ? "ecd-act" : undefined}
      role="button"
      tabIndex={on ? 0 : -1}
      aria-disabled={!on}
      aria-label={`${now ? `${name}: Active Now` : `Make ${name} Active`}${ma.word ? `: ${ma.word}` : ""}`}
      onPointerDown={(e) => e.stopPropagation()}
      onClick={(e) => {
        e.stopPropagation();
        go();
      }}
      onKeyDown={(e) => {
        if (e.key !== "Enter" && e.key !== " ") return;
        e.preventDefault();
        go();
      }}
    >
      <title>{ma.why}</title>
      <rect className="ecd-act-ring" x={b.x - 3} y={b.y - 3} width={b.w + 6} height={b.h + 6} rx={7} fill="none" stroke={BLUE} strokeWidth={2} opacity={0} />
      <rect className="ecd-act-bg" x={b.x} y={b.y} width={b.w} height={b.h} rx={5} fill={look.s} stroke={look.c} strokeWidth={1.25} strokeDasharray={!on && !now ? "4 3" : undefined} />
      <T x={b.x + b.w / 2} y={b.y + b.h / 2 + 4.5} anchor="middle" fill={look.c} size={12} weight={700}>
        {ma.label}
      </T>
      {note.map((t, i) => (
        <T key={t} x={b.x + b.w + 8} y={b.y + b.h / 2 + 3.5 + (i - (note.length - 1) / 2) * 11} fill={MUTE} size={10}>
          {t}
        </T>
      ))}
    </g>
  );
}

/**
 * PairLines are a pair's lines straight from Node A to Node B, each in its
 * kind's hue: its title and state beside its middle, each end's words beside
 * that end (the node's ha0 address, when it was last heard, whether it sends
 * or receives the copy), its end dots its state. The replication's arrow
 * points the way it copies; the heartbeat glows on each beat.
 */
function PairLines({ p, lines }: { p: ClusterPairView | ClusterManagerPairView; lines: LPairLine[] }) {
  return (
    <g role="group" aria-label={`${p.title} pair lines: ${p.lines.map((l) => `${l.title} ${l.detail} (Node A: ${l.ends[0]}, Node B: ${l.ends[1]})`).join(", ")}`}>
      {lines.map(({ l, path, label, titleSize: ts, detailSize: ds, details, ends, endSize }) => {
        const [[x0, y0], [x1, y1]] = path.pts;
        const look = lineLook(LINE_HUE[l.key], l.tone, l.dashed);
        const len = Math.hypot(x1 - x0, y1 - y0) || 1;
        const [dx, dy] = [(x1 - x0) / len, (y1 - y0) / len];
        const down = l.arrow === "down";
        // The arrow's tip, its direction and its base's corners.
        const [tx, ty, sx, sy] = down ? [x1 - 2 * dx, y1 - 2 * dy, -dx, -dy] : [x0 + 2 * dx, y0 + 2 * dy, dx, dy];
        const head = `${tx},${ty} ${tx + 10 * sx - 5 * sy},${ty + 10 * sy + 5 * sx} ${tx + 10 * sx + 5 * sy},${ty + 10 * sy - 5 * sx}`;
        const lx = label.x;
        return (
          <g key={l.key}>
            <title>{`${p.title}: ${l.title}: ${l.detail}. Node A: ${l.ends[0]}. Node B: ${l.ends[1]}`}</title>
            <line x1={x0} y1={y0} x2={x1} y2={y1} stroke={look.stroke} strokeOpacity={look.opacity} strokeWidth={l.key === "link" ? 3 : 2} strokeDasharray={look.dash} />
            {l.pulseKey && <PulseLine key={l.pulseKey} x1={x0} y1={y0} x2={x1} y2={y1} color={look.stroke} />}
            {l.arrow !== "up" && <Dot x={x0} y={y0} color={look.dot} />}
            {l.arrow !== "down" && <Dot x={x1} y={y1} color={look.dot} />}
            {l.arrow && <polygon points={head} fill={look.stroke} />}
            <T x={lx} y={label.y + ts * 0.85} fill={look.text} size={ts} weight={700}>
              {l.title}
            </T>
            {details.map((d, j) => (
              <T key={d} x={lx} y={label.y + ts * 0.85 + (j + 1) * (ds + 3)} fill={l.tone === "err" ? tok.err.c : MUTE} size={ds}>
                {d}
              </T>
            ))}
            {ends.map((e) => (
              <T key={e.box.id} x={e.box.x} y={e.box.y + endSize * 0.85} fill={MUTE} size={endSize} mono={l.endsMono && e.text !== "\u2014"}>
                {e.text}
              </T>
            ))}
          </g>
        );
      })}
    </g>
  );
}

/** Port is where a drop (or the router's riser) enters a tube, on the tube's wall at x (edge: the wall's outer side; w: its width, the router's takes every lane): filled with the node's state, green active, blue standby, red not answering, grey not known. */
function Port({ x, edge, fill, w = 14, dashed }: { x: number; edge: number; fill: string; w?: number; dashed?: boolean }) {
  return <rect x={x - w / 2} y={edge - 3.5} width={w} height={7} rx={2} fill={fill} fillOpacity={dashed ? 0.55 : 1} stroke={PANEL} strokeWidth={1.5} />;
}

/** CHEVRON_EVERY: a flowing lane's chevrons (pointing to the router), this far apart along its run, the first this far from its port. */
const CHEVRON_EVERY = 120;
const CHEVRON_FROM = 44;

/**
 * Lane is one node's lane inside its tube, from its port to the router's:
 * flowing (dashes moving to the router, over a faint band, with chevrons
 * pointing the way) from the active node; faint and still from a standby;
 * not drawn for a node that is down or not known.
 */
function Lane({ lane, look }: { lane: LLane; look: "flow" | "faint" }) {
  const d = pathD(lane.pts);
  if (look === "faint") return <path d={d} fill="none" stroke={hue("flow")} strokeOpacity={0.4} strokeWidth={1.5} strokeLinejoin="round" aria-hidden />;
  // The chevrons along the run (the longest level piece), each pointing towards the router.
  const run = lane.pts.length === 4 ? [lane.pts[1], lane.pts[2]] : null;
  const marks: string[] = [];
  if (run) {
    const [[a, y], [b]] = run;
    const dir = Math.sign(b - a);
    for (let s = CHEVRON_FROM; s < Math.abs(b - a) - 16; s += CHEVRON_EVERY) {
      const x = a + dir * s;
      marks.push(`${x - dir * 3},${y - 2.6} ${x + dir * 1.5},${y} ${x - dir * 3},${y + 2.6}`);
    }
  }
  return (
    <g aria-hidden>
      <path d={d} fill="none" stroke={hue("flow")} strokeOpacity={0.22} strokeWidth={LANE_W + 2} strokeLinejoin="round" />
      <path d={d} fill="none" stroke={hue("flow")} strokeWidth={LANE_W} strokeDasharray="7 5" strokeLinejoin="round" className="ha-lane" />
      {marks.map((m) => (
        <polygon key={m} points={m} fill={hue("flow")} />
      ))}
    </g>
  );
}

const headFill = (r: HeadRow) => (r.tone === "ink" ? INK : r.tone === "muted" ? MUTE : tok[r.tone].c);

/** PairHead is a pair's header, across the top, centred over its column (in line with its drops): the pair, its state when not simply OK, its product and name, where it was read, its links to the core and why it is not OK. */
function PairHead({ h }: { h: LHead }) {
  const { p, box, rows } = h;
  return (
    <g role="group" aria-label={`${p.title}: ${p.stateWord}. ${rows.slice(1).map((r) => r.text).join(" ")}`}>
      <title>{`${p.title} (${p.product}${p.name ? ` ${p.name}` : ""}): State: ${p.stateWord}${p.reason ? `: ${p.reason}` : ""}. ${p.source}`}</title>
      {rows.map((r, i) => (
        <T key={i} x={box.x + box.w / 2} y={r.y} anchor="middle" fill={headFill(r)} size={r.size} weight={r.weight}>
          {r.text}
        </T>
      ))}
    </g>
  );
}

/**
 * BgpLine is one BGP session between its core node and the other pair's
 * node, in the BGP hue: solid Established, red dashed down, faded dashed not
 * configured or not known; its end dots its state; the one that carries the
 * routes now (the active core node's with the pair's active node, EasyIMS
 * and EasyDNS alike) has the data path flowing along it, in a band of the
 * data path's hue. It hops every line it
 * crosses. Each end has its label: the core node's names the session and its
 * state as that node reads it, the far end's its node and address.
 */
function BgpLine({ b, jumps }: { b: LBgp; jumps: LJump[] }) {
  const { s, path, ends } = b;
  const look = lineLook(hue("bgp"), s.tone, s.dashed);
  const d = lineD(path, jumps);
  const hops = lineD(path, jumps, true);
  const [p0, p1] = [path.pts[0], path.pts[path.pts.length - 1]];
  const stateFill = s.tone === "ok" ? tok.ok.c : s.tone === "err" ? tok.err.c : MUTE;
  return (
    <g role="group" aria-label={`BGP ${s.title}: ${s.detail}${s.figures ? `, ${s.figures}` : ""}`}>
      <title>{s.tip}</title>
      {hops && <path d={hops} fill="none" stroke={PANEL} strokeWidth={8} />}
      {s.live && <path d={d} fill="none" stroke={hue("flow")} strokeOpacity={0.24} strokeWidth={11} strokeLinejoin="round" />}
      <path d={d} fill="none" stroke={look.stroke} strokeOpacity={look.opacity} strokeWidth={s.up ? 3 : 2.25} strokeDasharray={look.dash} strokeLinejoin="round" />
      {s.live && <path d={d} fill="none" stroke={hue("flow")} strokeWidth={2.5} strokeDasharray="10 8" strokeLinejoin="round" className="ha-flow" />}
      <Dot x={p0[0]} y={p0[1]} color={look.dot} />
      <Dot x={p1[0]} y={p1[1]} color={look.dot} />
      {ends.map(({ box, title, lines }, e) => (
        <g key={box.id}>
          <rect x={box.x} y={box.y} width={box.w} height={box.h} rx={5} fill={PG} stroke={look.stroke} strokeOpacity={look.opacity} strokeDasharray={look.dash ? "4 3" : undefined} />
          <T x={box.x + 9} y={box.y + 14} fill={s.tone === "neutral" ? MUTE : INK} size={10.5} weight={700}>
            {title}
          </T>
          {lines.map((t, i) => (
            <T key={`${e}${i}`} x={box.x + 9} y={box.y + 28 + i * 13} fill={i === 0 ? stateFill : MUTE} size={10} weight={i === 0 ? 600 : 400}>
              {t}
            </T>
          ))}
        </g>
      ))}
    </g>
  );
}

const PULSE_CSS = `
.ha-pulse .ha-glow { opacity: 0; stroke-width: 2; animation: ha-glow 0.8s ease-out; }
@keyframes ha-glow { 0% { opacity: 0; stroke-width: 2; } 25% { opacity: 0.7; stroke-width: 9; } 100% { opacity: 0; stroke-width: 2; } }
.ha-flow { animation: ha-flow 0.9s linear infinite; }
@keyframes ha-flow { to { stroke-dashoffset: -18; } }
.ha-lane { animation: ha-lane 0.8s linear infinite; }
@keyframes ha-lane { to { stroke-dashoffset: -12; } }
@media (prefers-reduced-motion: reduce) { .ha-pulse .ha-glow, .ha-flow, .ha-lane { animation: none; } }
.ecd-act { cursor: pointer; outline: none; }
.ecd-act:hover .ecd-act-bg { fill: var(--color-accent); fill-opacity: 0.3; }
.ecd-act:focus-visible .ecd-act-ring { opacity: 1; }
`;

/** ClusterSvg is the drawing itself, at the layout's size; actOf is each card's Make Active button, onAct what pressing an enabled one does. */
function ClusterSvg({ L, v, actOf, onAct }: { L: ClusterLayout; v: ClusterView; actOf: (p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView) => ClusterMakeActive; onAct?: (p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView) => void }) {
  const by = Object.fromEntries(v.pairs.map((p) => [p.kind, p])) as Record<string, ClusterPairView>;
  const nodeOf = (kind: string, id: "a" | "b") => by[kind].nodes[id === "a" ? 0 : 1];
  const isActive = (p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView) => (n.role === "active" || n.role === "single" || !!n.serving) && n.attach === "up" && !p.greyed;
  const portFill = (p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView) => (isActive(p, n) ? tok.ok.c : n.attach === "up" ? BLUE : n.attach === "down" ? tok.err.c : tok.neutral.c);
  const tr = L.transit;
  const [r0, r1] = L.riser.pts;
  const [g0] = L.stub.pts;
  const rx = r0[0];
  const half = TUBE_W / 2;
  // Where a drop meets its tube's wall: Node A the top tube's underside, Node B the bottom tube's top.
  const edgeOf = (id: "a" | "b") => (id === "a" ? tr.top + half : tr.bottom - half);
  const cardOf = new Map(L.cards.map((c) => [c.box.id, c]));
  // The nodes of the pairs (the EasyManager's card is drawn on its own: it is no pair's node).
  const pairCards = L.cards.filter((c): c is LCard & { kind: ClusterKind } => c.kind !== "manager");
  const mgr = v.manager;
  const portOf = (c: LCard): { p: ClusterPairView | ClusterManagerPairView | null; n: ClusterNodeView } | null =>
    c.kind === "manager" ? (mgr ? (mgr.pair ? { p: mgr.pair, n: mgr.pair.nodes[c.id === "a" ? 0 : 1] } : { p: null, n: mgr.node }) : null) : { p: by[c.kind], n: nodeOf(c.kind, c.id) };
  // Each lane's look: flowing from the active node, faint from a standby that answers, none from a node down or not known.
  const laneLook = (l: LLane): "flow" | "faint" | null => {
    const c = cardOf.get(l.card);
    if (!c) return null;
    const pn = portOf(c);
    if (!pn) return null;
    // The EasyManager is no pair: it flows when it is up and healthy, else it has no lane.
    if (!pn.p) return pn.n.attach === "up" && pn.n.health.tone === "ok" ? "flow" : pn.n.attach === "up" ? "faint" : null;
    return isActive(pn.p, pn.n) ? "flow" : pn.n.attach === "up" && !pn.p.greyed ? "faint" : null;
  };
  const flowing = (tube: string) => L.lanes.some((l) => l.tube === tube && laneLook(l) === "flow");
  const active = L.cards.filter((c) => {
    const pn = portOf(c);
    return !!c.drop && !!pn && (pn.p ? isActive(pn.p, pn.n) : pn.n.attach === "up" && pn.n.health.tone === "ok");
  });
  return (
    <svg viewBox={`0 0 ${L.W} ${L.H}`} width={L.W} height={L.H} className="ecd block h-full w-full" role="group" aria-label={v.summary}>
      <RouterBox b={L.router} sub={v.transit.startsWith("L3") ? "OSPF Neighbor of Every Node" : "Every Node's Gateway"} />
      <GhostRouter b={L.ghost} />
      {pairCards.map(({ kind, id, box, head, act }) => {
        const [p, n] = [by[kind], nodeOf(kind, id)];
        return <NodeCard key={box.id} n={n} p={p} b={box} head={head} rowsN={L.rowsN} act={act} ma={actOf(p, n)} onAct={onAct ? () => onAct(p, n) : undefined} />;
      })}
      {/* the transit: a tube across the top and one across the bottom (a wall in its hue round a darker core), each labelled at its far left; the router's riser onto the top one, the bottom one's to the router drawn again under it */}
      {mgr && L.manager && !mgr.pair && <ManagerCard m={mgr} c={L.manager.card} link={L.manager.link} />}
      {mgr?.pair && L.manager?.pair && [L.manager.card, L.manager.pair.b].map((c) => {
        const n = mgr.pair!.nodes[c.id === "a" ? 0 : 1];
        return <NodeCard key={c.box.id} n={n} p={mgr.pair!} b={c.box} head={c.head} rowsN={L.rowsN} act={c.act} ma={actOf(mgr.pair!, n)} onAct={onAct ? () => onAct(mgr.pair!, n) : undefined} />;
      })}
      <g role="group" aria-label={`${tr.labels[0].lines[0]}: ${tr.legend}`}>
        <line x1={r0[0]} y1={r0[1]} x2={r1[0]} y2={r1[1] - half} stroke={hue("transit")} strokeWidth={3} />
        <line x1={g0[0]} y1={g0[1]} x2={g0[0]} y2={tr.bottom + half} stroke={hue("transit")} strokeOpacity={0.7} strokeWidth={3} strokeDasharray="6 4" />
        {tr.paths.map((p) => (
          <g key={p.id}>
            <path d={pathD(p.pts)} fill="none" stroke={hue("transit")} strokeWidth={TUBE_W} strokeLinecap="round" />
            <path d={pathD(p.pts)} fill="none" stroke={hue("core")} strokeWidth={TUBE_W - 2 * TUBE_WALL} strokeLinecap="round" />
          </g>
        ))}
        {tr.labels.map(({ box, lines }) => (
          <g key={box.id}>
            <T x={box.x} y={box.y + 13} weight={700} size={13} fill={hue("transit")}>
              {lines[0]}
            </T>
            <T x={box.x} y={box.y + 30} size={12} fill={MUTE}>
              {lines[1]}
            </T>
          </g>
        ))}
      </g>
      {/* inside the tubes, every node's own lane to the router's port; up the riser (and down to the router drawn again) while a lane flows */}
      {L.lanes.map((l) => {
        const look = laneLook(l);
        return look ? <Lane key={l.id} lane={l} look={look} /> : null;
      })}
      {flowing(tr.paths[0].id) && <Flow d={`M${rx} ${r1[1] - half} V${r0[1]}`} width={6} />}
      {flowing(tr.paths[1].id) && <Flow d={`M${rx} ${tr.bottom + half} V${g0[1]}`} width={6} />}
      {/* every node's own drop into its tube, from its card's middle, through its port: Node A up to the top tube, Node B down to the bottom one */}
      {L.cards.map((c) => {
        if (!c.drop) return null;
        const pn = portOf(c);
        if (!pn) return null;
        const n = pn.n;
        const [[x, y]] = c.drop.pts;
        const look = n.attach === "up" ? { stroke: hue("transit"), opacity: 1, dash: undefined } : n.attach === "down" ? { stroke: tok.err.c, opacity: 1, dash: "6 4" } : { stroke: hue("transit"), opacity: 0.55, dash: "6 4" };
        return (
          <g key={c.drop.id}>
            <title>{`${pn.p ? pn.p.title : "EasyManager"} ${pn.p ? n.title : mgr?.name ?? ""}: On the Transit: ${n.attach === "up" ? "Up" : n.attach === "down" ? "Not Answering" : "Not Known"}`}</title>
            <line x1={x} y1={y} x2={x} y2={edgeOf(c.id)} stroke={look.stroke} strokeOpacity={look.opacity} strokeWidth={n.holds ? 3 : 2} strokeDasharray={look.dash} />
          </g>
        );
      })}
      {active.map((c) => (
        <Flow key={`flow${c.box.id}`} d={`M${c.drop!.pts[0][0]} ${c.drop!.pts[0][1]} V${edgeOf(c.id)}`} />
      ))}
      <Port x={rx} edge={r1[1] - half} fill={hue("transit")} w={ROUTER_PORT} />
      <Port x={rx} edge={tr.bottom + half} fill={hue("transit")} w={ROUTER_PORT} dashed />
      {L.cards.map((c) => {
        if (!c.tap) return null;
        const pn = portOf(c);
        if (!pn) return null;
        const fill = pn.p ? portFill(pn.p, pn.n) : pn.n.attach === "up" ? tok.ok.c : pn.n.attach === "down" ? tok.err.c : tok.neutral.c;
        return <Port key={`port${c.box.id}`} x={c.tap[0]} edge={edgeOf(c.id)} fill={fill} />;
      })}
      {L.heads.map((h) => (
        <PairHead key={h.box.id} h={h} />
      ))}
      {mgr && L.manager && <ManagerHead m={mgr} h={L.manager.head} />}
      {L.pairLines.map(({ kind, lines }) => (
        <PairLines key={kind} p={by[kind]} lines={lines} />
      ))}
      {mgr?.pair && L.manager?.pair && <PairLines p={mgr.pair} lines={L.manager.pair.lines} />}
      {/* the core's BGP sessions, a line each, node to node, hopping every line they cross (the hopping ones drawn last, over the lines they hop) */}
      {[...L.bgp.filter((b) => !L.jumps.some((j) => j.on === b.id)), ...L.bgp.filter((b) => L.jumps.some((j) => j.on === b.id))].map((b) => (
        <BgpLine key={b.id} b={b} jumps={L.jumps} />
      ))}
      <T x={L.footer.x} y={L.footer.y + 12} fill={MUTE} size={11.5}>
        {v.footer}
      </T>
    </svg>
  );
}

const ZOOM_MIN = 0.15;
const ZOOM_MAX = 3;
const STEP = 1.25;
const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));

function ToolButton({ label, onClick, children, disabled }: { label: string; onClick: () => void; children: ReactNode; disabled?: boolean }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onClick}
      disabled={disabled}
      className="inline-flex h-7 min-w-7 items-center justify-center gap-1 rounded-md border border-line bg-surface px-2 text-[12px] font-medium text-fg hover:bg-surface-2 disabled:opacity-40"
    >
      {children}
    </button>
  );
}

/**
 * Canvas shows a large drawing scaled to fit its panel (Fit), or at any zoom
 * (the buttons, or Ctrl and the wheel), dragged to pan when it is larger than
 * the panel; Expand opens it over the whole window (Esc closes it). Zoomed
 * in past the panel's height, it pans up and down too (drag, or the wheel
 * until its end, then the page scrolls on). fitKey changes go back to Fit;
 * extra sits at the toolbar's start.
 */
function Canvas({ w, h, full, onFull, fitKey, extra, children }: { w: number; h: number; full: boolean; onFull: (on: boolean) => void; fitKey: string; extra?: ReactNode; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [box, setBox] = useState({ w: 0, h: 0 });
  const [zoom, setZoom] = useState<number | null>(null);
  const [pan, setPan] = useState<{ x: number; y: number } | null>(null);
  const [dragging, setDragging] = useState(false);
  const drag = useRef<{ x: number; y: number; px: number; py: number } | null>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const read = () => setBox({ w: el.clientWidth, h: el.clientHeight });
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const fit = box.w > 0 ? (full ? Math.min(box.w / w, box.h / h) : box.w / w) : 0;
  const s = zoom ?? fit;
  const winH = typeof window === "undefined" ? 900 : window.innerHeight;
  // Inline, the panel is the fitted drawing's height (inside its 1 px border), taller when zoomed in, up to most of the window.
  const cap = Math.max(winH * 0.8, h * fit);
  const vh = full ? box.h : Math.round(Math.max(Math.min(h * s, cap), Math.min(h * fit, cap)));
  const cw = w * s;
  const chh = h * s;
  const place = (p: { x: number; y: number } | null) => ({
    x: cw <= box.w ? (box.w - cw) / 2 : clamp(p ? p.x : (box.w - cw) / 2, box.w - cw, 0),
    y: chh <= vh ? (vh - chh) / 2 : clamp(p ? p.y : 0, vh - chh, 0),
  });
  const at = place(pan);
  const pannable = cw > box.w + 0.5 || chh > vh + 0.5;
  const zoomTo = (next: number, cx = box.w / 2, cy = vh / 2) => {
    const n = clamp(next, ZOOM_MIN, ZOOM_MAX);
    setZoom(n);
    setPan({ x: cx - ((cx - at.x) * n) / s, y: cy - ((cy - at.y) * n) / s });
  };
  const fitNow = () => {
    setZoom(null);
    setPan(null);
  };
  useEffect(() => {
    setZoom(null);
    setPan(null);
  }, [fitKey]);
  // Ctrl (or Cmd) and the wheel zoom at the pointer; expanded, the wheel alone pans; inline, it pans a drawing taller than the panel until its end.
  const live = useRef({ s, at, zoomTo, full, pannable, vh, chh });
  live.current = { s, at, zoomTo, full, pannable, vh, chh };
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      const c = live.current;
      if (e.ctrlKey || e.metaKey) {
        e.preventDefault();
        const r = el.getBoundingClientRect();
        c.zoomTo(c.s * Math.exp(-e.deltaY * 0.0025), e.clientX - r.left, e.clientY - r.top);
      } else if (c.full && c.pannable) {
        e.preventDefault();
        setPan({ x: c.at.x - e.deltaX, y: c.at.y - e.deltaY });
      } else if (!c.full && c.chh > c.vh + 0.5 && e.deltaY) {
        const y = clamp(c.at.y - e.deltaY, c.vh - c.chh, 0);
        if (Math.abs(y - c.at.y) < 0.5) return;
        e.preventDefault();
        setPan({ x: c.at.x, y });
      }
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);
  return (
    <div className={full ? "flex min-h-0 flex-1 flex-col gap-2" : "flex flex-col gap-2"}>
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        {full && <span className="mr-3 text-[14px] font-semibold text-fg">The EasyCore Cluster</span>}
        {extra}
        <span className="flex-1" />
        <span className="mr-1 text-[12px] tabular-nums text-fg-muted" aria-live="polite">
          {`Zoom: ${Math.round(s * 100)}%${zoom === null ? " (Fit)" : ""}`}
        </span>
        <ToolButton label="Zoom Out" onClick={() => zoomTo(s / STEP)} disabled={s <= ZOOM_MIN + 1e-6}>
          <ZoomOut size={14} aria-hidden />
        </ToolButton>
        <ToolButton label="Zoom In" onClick={() => zoomTo(s * STEP)} disabled={s >= ZOOM_MAX - 1e-6}>
          <ZoomIn size={14} aria-hidden />
        </ToolButton>
        <ToolButton label="Fit to the Panel" onClick={fitNow}>
          Fit
        </ToolButton>
        <ToolButton label="Actual Size (100%)" onClick={() => zoomTo(1)}>
          100%
        </ToolButton>
        <ToolButton label={full ? "Close Full Screen (Esc)" : "Expand to Full Screen"} onClick={() => onFull(!full)}>
          {full ? <Minimize2 size={14} aria-hidden /> : <Maximize2 size={14} aria-hidden />}
          {full ? "Close" : "Expand"}
        </ToolButton>
      </div>
      <div
        ref={ref}
        className={`relative overflow-hidden rounded-md border border-line bg-surface ${full ? "min-h-0 flex-1" : ""} ${pannable ? (dragging ? "cursor-grabbing select-none" : "cursor-grab") : ""}`}
        style={{ height: full ? undefined : vh ? vh + 2 : undefined, touchAction: pannable ? "none" : undefined }}
        onPointerDown={(e) => {
          if (e.button !== 0 || !pannable) return;
          drag.current = { x: e.clientX, y: e.clientY, px: at.x, py: at.y };
          e.currentTarget.setPointerCapture(e.pointerId);
          setDragging(true);
        }}
        onPointerMove={(e) => {
          const d = drag.current;
          if (d) setPan({ x: d.px + e.clientX - d.x, y: d.py + e.clientY - d.y });
        }}
        onPointerUp={() => {
          drag.current = null;
          setDragging(false);
        }}
        onPointerCancel={() => {
          drag.current = null;
          setDragging(false);
        }}
      >
        {s > 0 && (
          <div className="absolute" style={{ left: at.x, top: at.y, width: cw, height: chh }}>
            {children}
          </div>
        )}
      </div>
    </div>
  );
}

/** ZoomCanvas is Canvas inline, or over the whole window once expanded. */
function ZoomCanvas({ w, h, label, fitKey, extra, children }: { w: number; h: number; label: string; fitKey: string; extra?: ReactNode; children: ReactNode }) {
  const [full, setFull] = useState(false);
  useEffect(() => {
    if (!full) return;
    // Esc closes the full screen, unless it closes a Make Active question over it (read first: the question closes on the same key).
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !document.querySelector(".ecd-ask")) setFull(false);
    };
    window.addEventListener("keydown", onKey, true);
    const overflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      window.removeEventListener("keydown", onKey, true);
      document.body.style.overflow = overflow;
    };
  }, [full]);
  if (!full)
    return (
      <Canvas w={w} h={h} full={false} onFull={setFull} fitKey={fitKey} extra={extra}>
        {children}
      </Canvas>
    );
  return (
    <>
      <div className="flex h-24 items-center justify-center rounded-md border border-dashed border-line text-[12px] text-fg-muted">
        The Cluster Diagram Is Open Full Screen: Press Esc or Close To Return
      </div>
      {createPortal(
        <div role="dialog" aria-modal="true" aria-label={label} className="fixed inset-0 z-[1000] flex flex-col bg-bg p-3">
          <Canvas w={w} h={h} full onFull={setFull} fitKey={fitKey} extra={extra}>
            {children}
          </Canvas>
        </div>,
        document.body,
      )}
    </>
  );
}

/** The former layout switch's key (cleared: there is no layout choice now), and the Design switch's, kept in the browser's storage. */
const OLD_LAYOUT_KEY = "easycore.cluster.layout";
const DESIGN_KEY = "easycore.cluster.design";
/** DesignSwitch is the toolbar's "Design: Straight | Curves | Metro", each design described in its tooltip. */
function DesignSwitch({ value, onChange }: { value: DesignId; onChange: (d: DesignId) => void }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className="text-[12px] text-fg-muted" aria-hidden>
        Design:
      </span>
      <span className="inline-flex gap-0.5 rounded-md border border-line bg-surface-2 p-0.5" role="radiogroup" aria-label="Design">
        {DESIGNS.map((d) => (
          <button
            key={d.id}
            type="button"
            role="radio"
            aria-checked={value === d.id}
            title={d.title}
            onClick={() => onChange(d.id)}
            className={`inline-flex h-6 items-center justify-center rounded px-2.5 text-[12px] font-medium transition-colors ${value === d.id ? "bg-surface text-fg shadow-xs ring-1 ring-line" : "text-fg-muted hover:text-fg"}`}
          >
            {d.name}
          </button>
        ))}
      </span>
    </span>
  );
}

/**
 * MakeActiveDialog asks before a Make Active (what it does to the pair's
 * users, what the pair does), then follows it: the call is asked, refused
 * (the pair's reason) or failed (its error); once accepted it waits until
 * the node reports active in the cluster view, which its page keeps reading
 * (timed out after SWITCH_WAIT_S; it still turns done if the node reports
 * active later).
 * Above the expanded canvas too.
 */
function MakeActiveDialog({ v, ask, onClose, onMakeActive }: { v: ClusterView; ask: { kind: ClusterKind | "manager"; id: "a" | "b" }; onClose: () => void; onMakeActive: (kind: ClusterKind | "manager", node: "a" | "b") => Promise<ClusterSwitchResult> }) {
  const p = ask.kind === "manager" ? v.manager?.pair : v.pairs.find((x) => x.kind === ask.kind);
  const n = p?.nodes.find((x) => x.id === ask.id);
  const [phase, setPhase] = useState<ClusterSwitchPhase | null>(null);
  const [reason, setReason] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [since, setSince] = useState(0);
  const [tick, setTick] = useState(0);
  const active = n?.role === "active";
  const following = phase === "waiting" || phase === "timeout";
  useEffect(() => {
    if (!following) return;
    if (active) {
      setPhase("done");
      return;
    }
    const t = window.setInterval(() => setTick(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [following, active]);
  const waited = since ? Math.max(0, Math.round((tick - since) / 1000)) : 0;
  useEffect(() => {
    if (phase === "waiting" && waited >= SWITCH_WAIT_S) setPhase("timeout");
  }, [phase, waited]);
  if (!p || !n) return null;
  const q = makeActiveConfirm(p, n);
  const go = async () => {
    setPhase("sending");
    setError(null);
    setReason("");
    try {
      const r = await onMakeActive(ask.kind, ask.id);
      setReason(r.reason ?? "");
      if (!r.accepted) {
        setPhase("refused");
        return;
      }
      const t = Date.now();
      setSince(t);
      setTick(t);
      setPhase("waiting");
    } catch (e) {
      setError(e);
      setPhase("failed");
    }
  };
  const prog = phase ? makeActiveProgress(phase, p, n, reason, waited) : null;
  const busy = phase === "sending";
  const started = following || phase === "done";
  return (
    <RDialog.Root
      open
      onOpenChange={(o) => {
        if (!o && !busy) onClose();
      }}
    >
      <RDialog.Portal>
        <RDialog.Overlay className="fixed inset-0 z-[1100] bg-[rgb(2_6_23/0.6)]" />
        <RDialog.Content className="ecd-ask fixed top-1/2 left-1/2 z-[1101] flex max-h-[calc(100dvh-2rem)] w-[calc(100vw-2rem)] max-w-md -translate-x-1/2 -translate-y-1/2 flex-col rounded-xl border border-line bg-surface text-fg shadow-2xl">
          <div className="border-b border-line px-5 py-3.5">
            <RDialog.Title className="text-base font-semibold">{q.title}</RDialog.Title>
            <RDialog.Description className="sr-only">{q.effect}</RDialog.Description>
          </div>
          <div className="space-y-2 px-5 py-4 text-sm">
            <p>{q.effect}</p>
            <p className="text-fg-muted">{q.what}</p>
            {prog && (
              <p role="status" aria-live="polite" className="font-medium" style={{ color: tok[prog.tone].c }}>
                {prog.text}
              </p>
            )}
            {phase === "failed" && error ? <ErrorBox error={error} /> : null}
          </div>
          <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line px-5 py-3">
            {started ? (
              <Button onClick={onClose}>Close</Button>
            ) : (
              <>
                <Button onClick={onClose} disabled={busy}>
                  Cancel
                </Button>
                <Button variant="danger" onClick={() => void go()} loading={busy}>
                  {phase === "refused" || phase === "failed" ? "Try Again" : q.confirm}
                </Button>
              </>
            )}
          </div>
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

/**
 * ClusterDiagram draws the whole cluster from the cluster view (GET
 * /ha/cluster of the product serving the page, polled), live: roles, the
 * floating addresses' holder, the pairs' lines, every BGP session and the
 * glow on each new heartbeat follow every poll. here is the node the page is
 * served from. actions is the product's Make Active wiring: what stands
 * against each pair's switchover there (the permission, its own pair's HA
 * status) and its call; each pair's switch path is in the model (without
 * actions every Make Active button is disabled: Not Switchable Here). The
 * reader's design (the Design switch) is
 * kept in the browser.
 */
export function ClusterDiagram({ model, now, here, actions, manager }: { model: ClusterModel | null | undefined; now?: number; here?: ClusterHere | null; actions?: ClusterActions | null; manager?: ClusterManager | null }) {
  const [ask, setAsk] = useState<{ kind: ClusterKind | "manager"; id: "a" | "b" } | null>(null);
  const [design, setDesign] = useState<DesignId>(() => {
    try {
      return readDesign(window.localStorage.getItem(DESIGN_KEY));
    } catch {
      return DEFAULT_DESIGN;
    }
  });
  useEffect(() => {
    try {
      window.localStorage.removeItem(OLD_LAYOUT_KEY);
      // A former design's value: kept as today's design, or dropped for the default.
      const stored = window.localStorage.getItem(DESIGN_KEY);
      if (stored !== null) window.localStorage.setItem(DESIGN_KEY, readDesign(stored));
    } catch {
      // Storage refused (private mode): nothing kept there to clear.
    }
  }, []);
  const choose = (d: DesignId) => {
    setDesign(d);
    try {
      window.localStorage.setItem(DESIGN_KEY, d);
    } catch {
      // Storage refused (private mode): the choice holds for this page only.
    }
  };
  const v = clusterView(model, now ?? Date.now(), here, manager);
  const L = layoutCluster(v, design);
  return (
    <figure className="ecd w-full">
      <style>{`${PALETTE_CSS}\n${PULSE_CSS}`}</style>
      <ZoomCanvas w={L.W} h={L.H} label="The EasyCore cluster" fitKey={design} extra={<DesignSwitch value={design} onChange={choose} />}>
        <ClusterSvg
          L={L}
          v={v}
          actOf={(p, n) => (p.kind === "manager" ? managerMakeActive(p, n, actions?.onMakeActiveManager ? (actions.caps.manager ?? { denied: null, block: null }) : null) : makeActiveState(p, n, actions ? actions.caps[p.kind] : null))}
          onAct={actions ? (p, n) => setAsk({ kind: p.kind, id: n.id }) : undefined}
        />
      </ZoomCanvas>
      {ask && actions && <MakeActiveDialog key={`${ask.kind}:${ask.id}`} v={v} ask={ask} onClose={() => setAsk(null)} onMakeActive={(kind, node) => (kind === "manager" ? (actions.onMakeActiveManager ?? (() => Promise.reject(new Error("No call for the EasyManager pair"))))(node) : actions.onMakeActive(kind, node))} />}
      <figcaption className="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-[12px] text-fg-muted">
        <LegendBox color="var(--color-ok)" text="Active Node" />
        <LegendBox color={BLUE} text="Standby Node" />
        {v.manager && (
          <span className="inline-flex items-center gap-1.5">
            <svg width="30" height="14" aria-hidden>
              <rect x="1" y="1" width="28" height="12" rx="3" fill="none" stroke={tok.ok.c} strokeWidth="2" />
            </svg>
            {v.manager.pair ? "EasyManager: a Pair Like the Others: Node A Drops Up to the Top Tube, Node B Down to the Bottom One; the Service /32 Floats to the Active Node" : "EasyManager: One Node, Not in a Pair, on the Management Network and the Transit (Top Tube Only); No Make Active"}
          </span>
        )}
        <LegendBox color="var(--color-fg-subtle)" text="Not Known" dashed />
        <span className="inline-flex items-center gap-1.5">
          <svg width="30" height="14" aria-hidden>
            <rect x="1" y="1" width="28" height="12" rx="6" fill={VIOLET.s} stroke={VIOLET.c} />
          </svg>
          This Host
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="98" height="14" aria-hidden>
            {[tok.ok, tok.err, tok.neutral].map((t, i) => (
              <g key={t.c}>
                <rect x={1 + i * 33} y="1" width="30" height="12" rx="6" fill={t.s} stroke={t.c} />
                <circle cx={8 + i * 33} cy="7" r="2.5" fill={t.c} />
              </g>
            ))}
          </svg>
          Node Health, Beside Its Role: Green OK, Red Failing, Grey Not Known
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="40" height="20" aria-hidden>
            <line x1="10" y1="10" x2="30" y2="10" stroke={hue("transit")} strokeWidth="20" strokeLinecap="round" />
            <line x1="10" y1="10" x2="30" y2="10" stroke={hue("core")} strokeWidth="14" strokeLinecap="round" />
            <line x1="8" y1="7" x2="32" y2="7" stroke={hue("flow")} strokeWidth="2" strokeDasharray="5 3" />
            <line x1="8" y1="13" x2="32" y2="13" stroke={hue("flow")} strokeOpacity="0.4" strokeWidth="1.5" />
          </svg>
          {`${L.transit.legend}; Inside It, Each Node's Own Lane to the Router`}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="62" height="12" aria-hidden>
            {[tok.ok.c, BLUE, tok.err.c, tok.neutral.c].map((c, i) => (
              <rect key={c} x={1 + i * 16} y="2.5" width="14" height="7" rx="2" fill={c} />
            ))}
          </svg>
          Node Port on the Transit: Green Active, Blue Standby, Red Not Answering, Grey Not Known
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="30" height="10" aria-hidden>
            <line x1="0" y1="5" x2="30" y2="5" stroke={hue("flow")} strokeOpacity="0.22" strokeWidth="5" />
            <line x1="0" y1="5" x2="30" y2="5" stroke={hue("flow")} strokeWidth="2.5" strokeDasharray="7 5" />
            <polygon points="19,2.4 23.5,5 19,7.6" fill={hue("flow")} />
          </svg>
          Data Path: Each Node's Own Lane, From Its Port to the Router's: Flowing (the Chevrons Point the Way) From an Active Node, Faint From a Standby, None From a Node Down or Not Known
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="30" height="14" aria-hidden>
            <rect x="1" y="1" width="28" height="12" rx="3" fill="none" stroke={hue("transit")} strokeOpacity="0.7" strokeDasharray="4 3" />
          </svg>
          Upstream Router Drawn Again Under the Bottom Tube: the Same Router, One Segment
        </span>
        <LegendItem color={hue("link")} text="ha0 Link: the Pair's Own Cable" width={3} />
        <LegendItem color={hue("heartbeat")} text="Heartbeat: Glows on Each Beat" />
        <LegendItem color={hue("replication")} text="Replication: the Arrow Points the Way It Copies" arrow />
        <LegendItem color={hue("bgp")} text="BGP Session: the One Carrying the Routes (Active Core Node to Active Node, EasyIMS and EasyDNS Alike) Has the Data Path Flowing Along It" />
        <span className="inline-flex items-center gap-1.5">
          <svg width="96" height="10" aria-hidden>
            <line x1="5" y1="5" x2="27" y2="5" stroke={hue("bgp")} strokeWidth="2.5" />
            <circle cx="5" cy="5" r="3.5" fill={tok.ok.c} />
            <line x1="37" y1="5" x2="59" y2="5" stroke={tok.err.c} strokeWidth="2.5" strokeDasharray="5 3" />
            <circle cx="37" cy="5" r="3.5" fill={tok.err.c} />
            <line x1="69" y1="5" x2="91" y2="5" stroke={hue("bgp")} strokeOpacity="0.55" strokeWidth="2.5" strokeDasharray="5 3" />
            <circle cx="69" cy="5" r="3.5" fill={tok.neutral.c} />
          </svg>
          Link State: Solid With Green Ends Good, Red Dashed Down, Faded Dashed With Grey Ends Not Known or Not Configured
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="30" height="18" aria-hidden>
            <line x1="15" y1="0" x2="15" y2="18" stroke={hue("bgp")} strokeWidth="2" />
            <path d="M7 13 A8 8 0 0 1 23 13" fill="none" stroke={PANEL} strokeWidth="6" />
            <path d="M0 13 H7 A8 8 0 0 1 23 13 H30" fill="none" stroke={hue("bgp")} strokeWidth="2.5" />
          </svg>
          Line Jump: The Lines Cross, Not Connected (a BGP Line Hops Over Any Other; of Two BGP Lines, the One From Core A)
        </span>
        <span>End Labels: Each End of a Line Says What Is at That End</span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="98" height="14" aria-hidden>
            <rect x="1" y="1" width="30" height="12" rx="3" fill={BFILL} stroke={BLUE} />
            <rect x="34" y="1" width="30" height="12" rx="3" fill={tok.ok.s} stroke={tok.ok.c} />
            <rect x="67" y="1" width="30" height="12" rx="3" fill="none" stroke={MUTE} strokeDasharray="4 3" />
          </svg>
          Make Active: Switches the Pair to That Node (It Asks First); Active Now on the Active Node; Disabled With the Reason Beside It
        </span>
      </figcaption>
    </figure>
  );
}

function LegendItem({ color, text, dashed, flowing, arrow, width = 2.5 }: { color: string; text: string; dashed?: boolean; flowing?: boolean; arrow?: boolean; width?: number }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="24" height="10" aria-hidden>
        {flowing && <line x1="0" y1="5" x2="24" y2="5" stroke={color} strokeOpacity="0.2" strokeWidth="8" />}
        <line x1="0" y1="5" x2={arrow ? 17 : 24} y2="5" stroke={color} strokeWidth={flowing ? 2.5 : width} strokeDasharray={dashed || flowing ? "5 3" : undefined} />
        {arrow && <polygon points="24,5 15,0.5 15,9.5" fill={color} />}
      </svg>
      {text}
    </span>
  );
}

function LegendBox({ color, text, dashed }: { color: string; text: string; dashed?: boolean }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="16" height="12" aria-hidden>
        <rect x="1" y="1" width="14" height="10" rx="2" fill="none" stroke={color} strokeWidth="2" strokeDasharray={dashed ? "3 2" : undefined} />
      </svg>
      {text}
    </span>
  );
}

