// Run: npm --prefix web test. The cluster diagram's layout is clean in every
// design, every shape of the cluster and from every host: the transit is a
// straight tube across the top above every card and one across the bottom
// below every card, Node A drops to the top one and Node B to the bottom one
// by a line of its own from its card's middle, and nothing else touches it;
// the upstream router is centred on the top tube and again under the bottom
// one, its riser from its middle; inside the tubes every node has its own
// lane from its port to the router's,
// no two meeting; each pair's lines are evenly spaced about its column's
// middle (three or two alike), as in every pair, and its header is centred
// over the column, in line with its drops, no two headers overlapping; every
// card's header has room for its role badge, its health chip and the This
// Host chip, and its Make Active button sits between its rows (Version
// last) and its Floating Addresses; the canvas has no hover text of its own; every crossing is two
// lines at a right angle, drawn as a line jump on the line the rule says, with
// room around it, and there are exactly the fewest possible (one in each gap
// beside the core where both diagonals are drawn); the gap to EasyIMS is the
// mirror image of the gap to EasyDNS; no two lines touch or run on top of
// each other or close, no line runs through a box, no label overlaps another
// label, a card, a line or a line jump, or strays from its line; every pair
// line and BGP line is labelled at both ends; nothing leaves the canvas; and
// every BGP session is its own line from its own core node to its own node of
// the other pair. The check itself is shown to catch each kind of fault. A
// Wi-Fi gateway (EasyAGW) is one more pair at the left end, a single node
// or a pair with a node down alike, with or without an EasyManager (ten pair
// hosts and the EasyManager), clean the same way; without one the drawing is
// the same as before.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS, EasyDNS and EasyManager (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import { clusterView, makeActiveConfirm, managerMakeActive, SWITCH_EFFECT, type ClusterBGPSession, type ClusterHere, type ClusterModel, type ClusterPair } from "./cluster.ts";
import { readFileSync } from "node:fs";
import { ACT, ACT_NOTE_W, CW, cardHead, cardId, cardParts, checkLayout, CORNER_R, DEFAULT_DESIGN, DESIGNS, JUMP_R, LANE_SEP, LANE_W, layoutCluster, lineOffset, PAIR_DX, readDesign, ROUTE_KEYS, ROUTER_PORT, ROW_KEY_X, ROW_VALUE_X, rowValueX, textW, TUBE_W, TUBE_WALL, type ClusterLayout, type DesignId, type LJump, type LPath, type Pt } from "./clusterlayout.ts";

const AT = "2026-01-01T10:00:00Z";
const NOW = Date.parse(AT) + 3000;

const node = (id: string, host: string, role: string, i: number, extra: object = {}) => ({
  id,
  hostname: host,
  management: `198.51.100.${i}`,
  transit: `203.0.113.${i}`,
  loopback: `192.0.2.${100 + i}`,
  link: `192.0.2.${200 + i}`,
  role,
  answering: true,
  version: "v1.2.3",
  ...extra,
});

function pair(kind: string, name: string, i: number, extra: Partial<ClusterPair> = {}): ClusterPair {
  return {
    kind,
    product: { core: "EasyOpen5GS", ims: "EasyIMS", epdg: "EasyCore-ePDG", dns: "EasyDNS" }[kind] ?? kind,
    name,
    state: "ok",
    paired: true,
    active: "a",
    degraded: false,
    floating: [{ address: `192.0.2.${i}`, purpose: kind === "core" ? "core-nf" : kind, holder: "a" }],
    nodes: [node("a", name, "active", i, kind === "dns" ? { ns_name: "ns1.dns.example.net." } : {}), node("b", `${name}-B`, "standby", i + 1, kind === "dns" ? { ns_name: "ns2.dns.example.net." } : {})],
    // Only the core and EasyIMS copy databases (a replication line); EasyDNS and the ePDG have the ha0 link and the heartbeat.
    health: kind === "core" || kind === "ims" ? { link_up: true, heartbeat_up: true, replication_ok: true, replication_lag_seconds: 0, last_pulse: AT } : { link_up: true, heartbeat_up: true, last_pulse: AT },
    source: "local",
    at: AT,
    ...extra,
  };
}

function session(from: string, to: string, toNode: string, state: string, upS = 0, sent = 3): ClusterBGPSession {
  return { from: { pair: "core", node: from }, to: { pair: to, node: toNode }, address: `192.0.2.${toNode === "a" ? 150 : 151}`, state, up_since: upS ? new Date(Date.parse(AT) - upS * 1000).toISOString() : null, prefixes_sent: sent, prefixes_received: 1 };
}

const all4 = (to: string, state = "Established"): ClusterBGPSession[] => ["a", "b"].flatMap((f) => ["a", "b"].map((t) => session(f, to, t, state, 2 * 86400 + 21 * 3600 + 7, 12)));

/** The whole cluster, every pair a working pair; the core peers with EasyIMS (all Established), EasyDNS not configured. */
function full(): ClusterModel {
  const core = pair("core", "CORE-00101", 10, {
    active: "b",
    floating: [1, 2, 3, 4, 5, 6, 7, 8, 9].map((i) => ({ address: `192.0.2.${10 + i}`, purpose: "core-nf", holder: "b" })),
  });
  return {
    schema: "easycore.cluster/v1",
    at: AT,
    reporter: "b",
    pairs: [
      core,
      pair("ims", "IMS-00101", 20, { source: "link" }),
      pair("epdg", "EPDG-00101", 30, { source: "poll", floating: [{ address: "192.0.2.30", purpose: "epdg", holder: "a" }, { address: "192.0.2.31", purpose: "aaa", holder: "a" }] }),
      pair("dns", "DNS-00101", 40, { source: "owner", floating: [{ address: "192.0.2.60", purpose: "dns-auth", holder: "a" }, { address: "192.0.2.61", purpose: "dns-recursive", holder: "a" }] }),
    ],
    bgp: all4("ims"),
  };
}

const single = (p: ClusterPair): ClusterPair => ({ ...p, paired: false, active: "a", nodes: [{ ...(p.nodes ?? [])[0], role: "single" }], health: null });

/** Every shape the check runs over: name, model, the page's host. */
function shapes(): [string, ClusterModel | null][] {
  const out: [string, ClusterModel | null][] = [];
  out.push(["the whole cluster, EasyDNS BGP not configured", full()]);
  const rep = full();
  rep.pairs = rep.pairs!.map((p) => (p.kind === "dns" ? { ...p, health: { ...p.health, replication_ok: true, replication_lag_seconds: 0 } } : p));
  out.push(["EasyDNS reporting a replication (three lines)", rep]);
  const dns = full();
  dns.bgp = [...all4("ims"), ...all4("dns")];
  out.push(["every session to EasyIMS and EasyDNS Established", dns]);
  const mixed = full();
  mixed.bgp = [session("a", "ims", "a", "Established", 40), session("a", "ims", "b", "OpenConfirm"), session("b", "ims", "a", "Idle"), session("b", "ims", "b", "Established", 3600 * 5 + 180), session("b", "dns", "a", "Connect"), session("b", "dns", "b", "Established", 9)];
  out.push(["some sessions down, some not configured", mixed]);
  out.push(["no cluster view", null]);
  const older = full();
  delete older.bgp;
  out.push(["an older core that leaves BGP out", older]);
  const s1 = full();
  s1.pairs = s1.pairs!.map((p) => (p.kind === "core" ? single(p) : p));
  s1.bgp = [session("a", "ims", "a", "Established", 60), session("a", "ims", "b", "Established", 60)];
  out.push(["a single-node core", s1]);
  const s2 = full();
  s2.pairs = s2.pairs!.map((p) => (p.kind === "ims" || p.kind === "dns" ? single(p) : p));
  s2.bgp = [session("a", "ims", "a", "Established", 60), session("b", "ims", "a", "Established", 60)];
  out.push(["single-node EasyIMS and EasyDNS", s2]);
  const gone = full();
  gone.pairs = gone.pairs!.map((p) => (p.kind === "dns" || p.kind === "epdg" ? { kind: p.kind, product: p.product, state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p));
  out.push(["no EasyDNS and no ePDG in the stack", gone]);
  const down = full();
  down.pairs = down.pairs!.map((p) =>
    p.kind === "ims"
      ? { ...p, state: "down", reason: "neither node answers its health check over the management network, nor over the transit, for a long while now", nodes: (p.nodes ?? []).map((n) => ({ ...n, answering: false, detail: "no answer" })), health: { link_up: false, heartbeat_up: false } }
      : p.kind === "epdg"
        ? { kind: "epdg", product: "EasyCore-ePDG", state: "unknown", paired: false, degraded: false, reason: "the ePDG nodes' management addresses are not set", floating: [], nodes: [], source: "none" }
        : p,
  );
  down.bgp = all4("ims", "Active");
  out.push(["EasyIMS down, the ePDG not known, every session down", down]);
  return out;
}

const HERES = [null, { kind: "core" as const, node: "a" }, { kind: "dns" as const, node: "b" }];

/** The fewest crossings any drawing can have with every session drawn: one in each gap beside the core (see clusterlayout.ts). */
const MIN_CROSSINGS = 2;

const IDS: DesignId[] = DESIGNS.map((d) => d.id);
const hereName = (here: (typeof HERES)[number]) => (here ? `${here.kind} ${here.node}` : "none");

const layouts = (): [string, ClusterLayout, ClusterModel | null][] =>
  IDS.flatMap((d) => shapes().flatMap(([name, m]) => HERES.map((here): [string, ClusterLayout, ClusterModel | null] => [`${d}: ${name} (here: ${hereName(here)})`, layoutCluster(clusterView(m, NOW, here), d), m])));

const everySession = (): ClusterModel => {
  const m = full();
  m.bgp = [...all4("ims"), ...all4("dns")];
  return m;
};

/** gapsCrossed is how many gaps beside the core have both diagonals drawn: each must cross exactly once. */
const gapsCrossed = (L: ClusterLayout) => ["ims", "dns"].filter((p) => L.bgp.some((b) => b.id === `bgp:${p}:ab`) && L.bgp.some((b) => b.id === `bgp:${p}:ba`)).length;

test("the designs: Straight, Curves and Metro, Metro by default", () => {
  assert.deepEqual(
    DESIGNS.map((d) => [d.id, d.name]),
    [
      ["straight", "Straight"],
      ["curves", "Curves"],
      ["metro", "Metro"],
    ],
  );
  assert.equal(DEFAULT_DESIGN, "metro");
  assert.equal(layoutCluster(clusterView(everySession(), NOW)).design, "metro");
  for (const d of DESIGNS) assert.match(d.title, new RegExp(`^${d.name}: [A-Z]`));
  // What the browser kept: a design by its id, or by the number it had among the former six; anything else, Metro.
  assert.deepEqual(
    [null, "straight", "curves", "metro", "1", "5", "6", "ports", "folded", "orthogonal", "2", ""].map(readDesign),
    ["metro", "straight", "curves", "metro", "straight", "curves", "metro", "metro", "metro", "metro", "metro", "metro"],
  );
});

test("the drawing is clean in every design, every shape and from every host: the transit top and bottom, one crossing in each gap with both diagonals, every crossing a line jump, both ends of every line labelled, no overlaps, nothing off the canvas", () => {
  const all = layouts();
  assert.equal(all.length, 3 * 10 * 3);
  for (const [name, L] of all) {
    const r = checkLayout(L);
    assert.deepEqual(r.faults, [], name);
    assert.equal(r.crossings, gapsCrossed(L), name);
    assert.ok(r.crossings <= MIN_CROSSINGS, `${name}: ${r.crossings} crossings`);
    assert.equal(L.jumps.length, r.crossings, name);
  }
});

test("with every session drawn there are exactly two crossings in every design, from every host and in every shape that has the sessions: Core A's diagonal hopping Core B's in each gap", () => {
  const withAll = shapes().map(([name, m]): [string, ClusterModel | null] => {
    if (!m) return [name, m];
    const x = structuredClone(m);
    x.bgp = [...all4("ims"), ...all4("dns")];
    return [name, x];
  });
  let full8 = 0;
  for (const d of IDS)
    for (const [name, m] of withAll)
      for (const here of HERES) {
        const what = `${d}: ${name} (here: ${hereName(here)})`;
        const L = layoutCluster(clusterView(m, NOW, here), d);
        const r = checkLayout(L);
        assert.deepEqual(r.faults, [], what);
        if (L.bgp.length < 8) continue;
        full8++;
        assert.equal(r.crossings, MIN_CROSSINGS, what);
        assert.deepEqual(
          L.jumps.map((j) => [j.on, j.over]).sort(),
          [
            ["bgp:dns:ab", "bgp:dns:ba"],
            ["bgp:ims:ab", "bgp:ims:ba"],
          ],
          what,
        );
      }
  assert.ok(full8 >= 3 * 4 * 3, `${full8} layouts with all eight sessions`);
});

test("in every design the gap to EasyIMS is the mirror image of the gap to EasyDNS: lines, end labels and line jumps", () => {
  const near = (a: number, b: number) => Math.abs(a - b) < 0.02;
  for (const d of IDS)
    for (const here of HERES) {
      const what = `${d} (here: ${hereName(here)})`;
      const L = layoutCluster(clusterView(everySession(), NOW, here), d);
      const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
      assert.equal(L.axis, core.x + CW / 2, what);
      const mx = (x: number) => 2 * L.axis - x;
      for (const k of ["aa", "ab", "ba", "bb"]) {
        const [i, n] = [L.bgp.find((b) => b.id === `bgp:ims:${k}`)!, L.bgp.find((b) => b.id === `bgp:dns:${k}`)!];
        assert.equal(i.path.pts.length, n.path.pts.length, `${what} ${k}`);
        i.path.pts.forEach((p, j) => assert.ok(near(mx(p[0]), n.path.pts[j][0]) && near(p[1], n.path.pts[j][1]), `${what} ${k} point ${j}`));
        assert.deepEqual([i.path.round, i.path.smooth], [n.path.round, n.path.smooth], `${what} ${k}`);
        // The end labels: the same place each side of the core (the same size when the two sessions read alike).
        i.ends.forEach((e, j) => {
          const [a, b] = [e.box, n.ends[j].box];
          if (a.w === b.w && a.h === b.h) assert.ok(near(mx(a.x + a.w), b.x) && near(a.y, b.y), `${what} ${k} end ${j}`);
        });
      }
      const [ji, jn] = [L.jumps.find((j) => j.on === "bgp:ims:ab")!, L.jumps.find((j) => j.on === "bgp:dns:ab")!];
      assert.ok(near(mx(ji.at[0]), jn.at[0]) && near(ji.at[1], jn.at[1]) && near(-ji.n[0], jn.n[0]) && near(ji.n[1], jn.n[1]), what);
    }
});

test("the transit: a tube across the top and one across the bottom, each labelled at its far left, the router centred on the top one and drawn again centred under the bottom one, Node A dropping up and Node B down from their cards' middles", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const t = L.paths.filter((p) => p.kind === "transit");
  const cards = L.cards.map((c) => c.box);
  const [top, bottom] = [L.transit.top, L.transit.bottom];
  for (const b of cards) assert.ok(b.y > top && b.y + b.h < bottom, b.id);
  // The pairs' headers across the top, each over its column, above the router (none between a tube and its cards, where the drops run).
  for (const h of L.heads) {
    const col = L.cards.find((c) => c.kind === h.p.kind)!.box;
    assert.ok(Math.abs(h.box.x + h.box.w / 2 - (col.x + CW / 2)) < 0.5 && h.box.w <= CW, h.box.id);
    assert.ok(h.box.y + h.box.h < L.router.y, h.box.id);
  }
  const right = Math.max(...cards.map((b) => b.x + b.w));
  const left = Math.min(...cards.map((b) => b.x));
  assert.equal(t.length, 2);
  assert.deepEqual(
    t.map((p) => p.pts.map((q) => q[1])),
    [
      [top, top],
      [bottom, bottom],
    ],
  );
  for (const p of t) assert.ok(p.pts[0][0] < left && p.pts[1][0] > right, p.id);
  // Each tube's label at its far left: above the top one, below the bottom one, clear of the tube.
  const [lt, lb] = L.transit.labels.map((l) => l.box);
  assert.deepEqual([lt.of, lb.of], ["transit", "transit:bottom"]);
  for (const b of [lt, lb]) assert.ok(b.x > t[0].pts[0][0] && b.x < left, b.id);
  assert.equal(lt.y + lt.h, top - TUBE_W / 2 - 6);
  assert.equal(lb.y, bottom + TUBE_W / 2 + 6);
  // The router centred on the top line (halfway between its ends), its riser from its middle; drawn again centred under the bottom line, its riser up to it.
  assert.equal(L.hub, (t[0].pts[0][0] + t[0].pts[1][0]) / 2);
  assert.equal(L.hub, (t[1].pts[0][0] + t[1].pts[1][0]) / 2);
  const [r0, r1] = L.riser.pts;
  assert.deepEqual([r0, r1], [
    [L.hub, L.router.y + L.router.h],
    [L.hub, top],
  ]);
  assert.equal(L.router.x + L.router.w / 2, L.hub);
  assert.deepEqual(L.stub.pts, [
    [L.hub, L.ghost.y],
    [L.hub, bottom],
  ]);
  assert.deepEqual([L.ghost.x, L.ghost.w, L.ghost.y - bottom], [L.router.x, L.router.w, top - L.router.y - L.router.h]);
  // The columns: EasyIMS, the core, EasyDNS, the ePDG; Node A over Node B; Node A straight up to the top line, Node B straight down to the bottom one.
  const order = ["ims", "core", "dns", "epdg"].map((k) => L.cards.find((c) => c.kind === k)!.box.x);
  assert.deepEqual([...order].sort((m, n) => m - n), order);
  for (const c of L.cards) {
    assert.ok(c.onTransit && c.drop && c.tap, c.box.id);
    const [p, q] = c.drop!.pts;
    assert.equal(c.drop!.pts.length, 2);
    assert.ok(p[0] === q[0] && p[0] === c.box.x + CW / 2, c.box.id);
    assert.deepEqual([p[1], q[1]], c.id === "a" ? [c.box.y, top] : [c.box.y + c.box.h, bottom], c.box.id);
    assert.deepEqual(c.tap, q);
  }
  // Nothing else meets the transit: every BGP and pair line keeps between the two tubes, clear of them.
  for (const p of L.paths.filter((x) => x.kind === "bgp" || x.kind === "pair")) for (const q of p.pts) assert.ok(q[1] > top + TUBE_W / 2 + 10 && q[1] < bottom - TUBE_W / 2 - 10, p.id);
});

test("each design's diagonals: Straight from node to node at 45 degrees, Curves smooth and level at both ends, Metro level then 45 degrees with rounded joins", () => {
  const diagonals = (d: DesignId) => layoutCluster(clusterView(everySession(), NOW), d).bgp.filter((x) => x.id.endsWith("ab") || x.id.endsWith("ba"));
  for (const b of diagonals("straight")) {
    const [a, e] = b.path.pts;
    assert.equal(b.path.pts.length, 2, b.id);
    assert.ok(Math.abs(Math.abs(e[0] - a[0]) - Math.abs(e[1] - a[1])) < 0.01, b.id);
    assert.deepEqual([b.path.round, b.path.smooth], [undefined, undefined], b.id);
  }
  for (const b of diagonals("curves")) {
    const p = b.path.pts;
    assert.ok(p.length > 20 && b.path.smooth, b.id);
    // Level where it leaves and where it meets a card.
    assert.ok(Math.abs(p[1][1] - p[0][1]) < 0.5 && Math.abs(p[p.length - 2][1] - p[p.length - 1][1]) < 0.5, b.id);
  }
  for (const b of diagonals("metro")) {
    const [a, c1, c2, e] = b.path.pts;
    assert.equal(b.path.pts.length, 4, b.id);
    assert.ok(a[1] === c1[1] && c2[1] === e[1] && Math.abs(Math.abs(c2[0] - c1[0]) - Math.abs(c2[1] - c1[1])) < 0.01, b.id);
    assert.equal(b.path.round, CORNER_R);
  }
});

test("every BGP session is its own line, from its own core node to its own node of the other pair", () => {
  const m = full();
  m.bgp = [...all4("ims"), session("a", "dns", "b", "Idle")];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L.bgp.map((b) => [b.id, b.path.ends]),
    ROUTE_KEYS.map((k) => [`bgp:${k}`, [cardId("core", k[4] as "a" | "b"), cardId(k.slice(0, 3) as "ims" | "dns", k[5] as "a" | "b")]]),
  );
  // Each line carries its own state, and its own label, next to the core.
  assert.deepEqual(
    L.bgp.filter((b) => b.peer === "dns").map((b) => [b.s.title, b.s.detail, b.s.tone]),
    [
      ["Core A \u2192 DNS A", "Not Configured", "neutral"],
      ["Core A \u2192 DNS B", "Down: Idle", "err"],
      ["Core B \u2192 DNS A", "Not Configured", "neutral"],
      ["Core B \u2192 DNS B", "Not Configured", "neutral"],
    ],
  );
  // Both ends labelled: the core node's end names the session and gives its state there, the far end names its node.
  assert.deepEqual(
    L.bgp.map((b) => b.ends.map((e) => [e.box.of, e.box.end])),
    L.bgp.map((b) => [
      [b.id, 0],
      [b.id, 1],
    ]),
  );
  const dnsAb = L.bgp.find((b) => b.id === "bgp:dns:ab")!;
  assert.deepEqual(
    dnsAb.ends.map((e) => [e.title, ...e.lines]),
    [
      ["Core A \u2192 DNS B", "Down: Idle", "Announces: 3"],
      ["DNS B: 192.0.2.151", "Down", "Announces: 1"],
    ],
  );
  // The live one: the active core node (b) with EasyIMS's active node (a).
  assert.deepEqual(
    L.bgp.filter((b) => b.s.live).map((b) => b.id),
    ["bgp:ims:ba"],
  );
  // EasyIMS's sessions leave the core's left side, EasyDNS's its right; each end label 14 in from its card's side.
  const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
  for (const b of L.bgp) {
    const far = b.path.pts[b.path.pts.length - 1][0];
    const [c, e] = b.ends.map((x) => x.box);
    assert.equal(b.path.pts[0][0], b.peer === "ims" ? core.x : core.x + CW, b.id);
    assert.equal(b.peer === "ims" ? c.x + c.w : c.x, b.peer === "ims" ? core.x - 14 : core.x + CW + 14, b.id);
    assert.equal(b.peer === "ims" ? e.x : e.x + e.w, b.peer === "ims" ? far + 14 : far - 14, b.id);
  }
  assert.deepEqual(checkLayout(L).faults, []);
});

test("every pair line is labelled at both ends, just inside the gap below Node A and above Node B, each end saying what is at that end", () => {
  for (const d of IDS) {
    const L = layoutCluster(clusterView(everySession(), NOW), d);
    for (const { kind, lines } of L.pairLines)
      for (const pl of lines) {
        const [a, b] = pl.path.pts;
        const [ea, eb] = pl.ends.map((e) => e.box);
        assert.deepEqual([ea.of, ea.end, eb.of, eb.end], [pl.path.id, 0, pl.path.id, 1], pl.path.id);
        assert.ok(ea.y > a[1] && ea.y < a[1] + 10 && eb.y + eb.h < b[1] && eb.y + eb.h > b[1] - 10, `${d} ${pl.path.id}`);
        assert.ok(ea.x > a[0] && eb.x > b[0], pl.path.id);
        // Its middle label between the two.
        assert.ok(pl.label.y > ea.y + ea.h && pl.label.y + pl.label.h < eb.y, `${d} ${pl.path.id}`);
        assert.deepEqual(
          pl.ends.map((e) => e.text),
          pl.l.ends,
          `${kind} ${pl.l.key}`,
        );
      }
  }
  const core = layoutCluster(clusterView(everySession(), NOW)).pairLines.find((p) => p.kind === "core")!.lines;
  assert.deepEqual(
    core.map((l) => l.ends.map((e) => e.text)),
    [
      ["192.0.2.210", "192.0.2.211"],
      ["Heard: \u2014", "Heard: \u2014"],
      ["Receives", "Sends"],
    ],
  );
});

test("a pair that is not set up has no BGP lines; a single node's empty slot has no line and no drop; without the diagonals nothing crosses", () => {
  const m = full();
  m.pairs = m.pairs!.map((p) => (p.kind === "dns" ? { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p.kind === "ims" ? single(p) : p));
  m.bgp = [session("a", "ims", "a", "Established", 60), session("b", "ims", "a", "Established", 60)];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L.bgp.map((b) => b.id),
    ["bgp:ims:aa", "bgp:ims:ba"],
  );
  assert.equal(L.cards.length, 8);
  const empty = L.cards.find((c) => c.kind === "ims" && c.id === "b")!;
  assert.deepEqual([empty.onTransit, empty.drop, empty.tap], [false, undefined, undefined]);
  assert.equal(L.paths.some((p) => p.ends.includes(cardId("ims", "b")) && p.kind !== "pair"), false);
  // An absent pair's nodes still drop (they are drawn, not known).
  assert.ok(L.cards.filter((c) => c.kind === "dns").every((c) => c.drop));
  assert.deepEqual(checkLayout(L), { faults: [], crossings: 0 });
  assert.deepEqual(L.jumps, []);
});


test("inside each tube every node has its own lane, from its port to the router's: the nearer node by the drops, the farther by the router, no two meeting, each side the mirror of the other", () => {
  for (const d of IDS)
    for (const [name, m] of shapes()) {
      const L = layoutCluster(clusterView(m, NOW), d);
      const what = `${d}: ${name}`;
      const inner = TUBE_W / 2 - TUBE_WALL;
      for (const c of L.cards) {
        const mine = L.lanes.filter((l) => l.card === c.box.id);
        assert.equal(mine.length, c.onTransit ? 1 : 0, `${what} ${c.box.id}`);
        for (const l of mine) {
          const [y, s] = c.id === "a" ? [L.transit.top, 1] : [L.transit.bottom, -1];
          assert.equal(l.tube, c.id === "a" ? "transit" : "transit:bottom", l.id);
          assert.deepEqual(l.pts[0], [c.box.x + CW / 2, y + s * inner], `${what} ${l.id} starts at its port`);
          const e = l.pts[l.pts.length - 1];
          assert.ok(e[1] === y - s * inner && Math.abs(e[0] - L.hub) <= ROUTER_PORT / 2 - LANE_W / 2, `${what} ${l.id} ends in the router's port`);
          for (const q of l.pts) assert.ok(Math.abs(q[1] - y) <= inner, `${what} ${l.id} inside the tube`);
        }
      }
    }
  // The tracks: the core and EasyDNS (nearest the router on their sides) by the drops, EasyIMS and the ePDG (farther) by the router.
  const L = layoutCluster(clusterView(everySession(), NOW));
  assert.deepEqual(
    L.lanes.map((l) => [l.id, l.track]),
    ["ims", "core", "dns", "epdg"].flatMap((k) => ["a", "b"].map((id) => [`lane:${k}:${id}`, k === "core" || k === "dns" ? "near" : "far"])).sort((p, q) => (p[0].endsWith(":a") === q[0].endsWith(":a") ? 0 : p[0].endsWith(":a") ? -1 : 1)),
  );
  // Each side the mirror of the other about the router: EasyIMS's lane the ePDG's (as far out), the core's EasyDNS's from its track on (its turn into the port).
  const mx = (x: number) => 2 * L.hub - x;
  const near = (a: number, b: number) => Math.abs(a - b) < 0.02;
  for (const id of ["a", "b"]) {
    const lane = (k: string) => L.lanes.find((l) => l.id === `lane:${k}:${id}`)!;
    for (const [l, r, from] of [["ims", "epdg", 0], ["core", "dns", 2]] as const) {
      const [i, n] = [lane(l), lane(r)];
      assert.equal(i.pts.length, n.pts.length, `${l} ${r} ${id}`);
      i.pts.forEach((p, j) => assert.ok(near(p[1], n.pts[j][1]) && (j < from || near(mx(p[0]), n.pts[j][0])), `${l} ${r} ${id} point ${j}`));
    }
  }
  assert.deepEqual(checkLayout(L).faults, []);
});

test("each router is centred on its tube (the top one on the top tube, the one drawn again under the bottom tube), its riser from its middle, clear of every header and card, in every design and shape and from every host", () => {
  for (const d of IDS)
    for (const [name, m] of shapes())
      for (const here of HERES) {
        const L = layoutCluster(clusterView(m, NOW, here), d);
        const what = `${d}: ${name} (here: ${hereName(here)})`;
        for (const [b, riser, tube] of [[L.router, L.riser, "transit"], [L.ghost, L.stub, "transit:bottom"]] as const) {
          const t = L.paths.find((p) => p.id === tube)!;
          const mid = (t.pts[0][0] + t.pts[1][0]) / 2;
          assert.ok(Math.abs(b.x + b.w / 2 - mid) <= 1, `${what} ${b.id} on ${tube}'s middle`);
          assert.ok(riser.pts.every((q) => Math.abs(q[0] - (b.x + b.w / 2)) <= 0.5), `${what} ${riser.id} from ${b.id}'s middle`);
          for (const o of [...L.heads.map((h) => h.box), ...L.cards.map((c) => c.box)])
            assert.ok(b.x + b.w <= o.x || o.x + o.w <= b.x || b.y + b.h <= o.y || o.y + o.h <= b.y, `${what} ${b.id} clear of ${o.id}`);
        }
        assert.ok(L.router.y + L.router.h < L.transit.top && L.ghost.y > L.transit.bottom, what);
      }
});

test("each pair's lines are evenly spaced about its column's middle, as in every other pair: three with the heartbeat on it, two one either side of it, one on it; each labelled right of its line", () => {
  assert.deepEqual([0, 1, 2].map((i) => lineOffset(i, 3)), [-PAIR_DX, 0, PAIR_DX]);
  assert.deepEqual([0, 1].map((i) => lineOffset(i, 2)), [-PAIR_DX / 2, PAIR_DX / 2]);
  assert.deepEqual(lineOffset(0, 1), 0);
  const m = everySession();
  m.pairs = m.pairs!.map((p) => (p.kind === "epdg" ? single(p) : p));
  for (const d of IDS) {
    const L = layoutCluster(clusterView(m, NOW), d);
    const at = Object.fromEntries(
      L.pairLines.map(({ kind, lines }) => {
        const mid = L.cards.find((c) => c.kind === kind)!.box.x + CW / 2;
        for (const l of lines) assert.equal(l.label.x, l.path.pts[0][0] + 8, l.path.id);
        return [kind, Object.fromEntries(lines.map((l) => [l.l.key, l.path.pts[0][0] - mid]))];
      }),
    );
    assert.deepEqual(
      at,
      {
        ims: { link: -PAIR_DX, heartbeat: 0, replication: PAIR_DX },
        core: { link: -PAIR_DX, heartbeat: 0, replication: PAIR_DX },
        dns: { link: -PAIR_DX / 2, heartbeat: PAIR_DX / 2 },
        epdg: { link: 0 },
      },
      d,
    );
    assert.deepEqual(checkLayout(L).faults, [], d);
  }
});

test("each pair's header is centred over its column, in line with its drops, every line of it on the column's middle; no two headers overlap", () => {
  for (const d of IDS)
    for (const [name, m] of shapes()) {
      const L = layoutCluster(clusterView(m, NOW), d);
      for (const h of L.heads) {
        const c = L.cards.find((x) => x.kind === h.p.kind && x.id === "a")!;
        const mid = h.box.x + h.box.w / 2;
        assert.ok(Math.abs(mid - (c.box.x + CW / 2)) < 0.5, `${d}: ${name} ${h.box.id}`);
        if (c.drop) assert.ok(Math.abs(mid - c.drop.pts[0][0]) < 0.5, `${d}: ${name} ${h.box.id} over its drop`);
      }
      for (let i = 0; i < L.heads.length; i++)
        for (let j = i + 1; j < L.heads.length; j++) {
          const [a, b] = [L.heads[i].box, L.heads[j].box];
          assert.ok(a.x + a.w < b.x || b.x + b.w < a.x, `${d}: ${name} ${a.id} and ${b.id}`);
        }
    }
});

test("each node card's header: the health chip level with the role badge, the This Host chip clear of both, the host name cut short of them; a wide role puts the health chip under the badge", () => {
  const L = layoutCluster(clusterView(everySession(), NOW, { kind: "core", node: "b" }));
  for (const c of L.cards) {
    const { role, health, host, sub } = c.head;
    assert.ok(role && health && sub, c.box.id);
    assert.deepEqual([health!.y, health!.h, health!.x + health!.w + 6], [role!.y, role!.h, role!.x], c.box.id);
    assert.equal(!!host, c.kind === "core" && c.id === "b", c.box.id);
  }
  const here = L.cards.find((c) => c.kind === "core" && c.id === "b")!.head;
  assert.ok(here.host!.y >= here.role!.y + here.role!.h && here.sub!.x + here.sub!.w <= here.host!.x - 8);
  // The health chip's words: OK, Failing, Not Known, from the node's own state.
  const v = clusterView(everySession(), NOW);
  assert.deepEqual(
    v.pairs.flatMap((p) => p.nodes.map((n) => n.health.word)),
    Array(8).fill("OK"),
  );
  // A promoting node that reports a fault: the chip under the badge, right-aligned with it, the This Host chip left of it.
  const n = { ...v.pairs[0].nodes[0], roleWord: "Promoting", health: { word: "Failing" as const, tone: "err" as const, why: "Fault" }, here: true };
  const coreA = L.cards.find((c) => c.kind === "core" && c.id === "a")!;
  const h = cardHead(n, coreA.box);
  assert.ok(h.health!.y >= h.role!.y + h.role!.h && h.health!.x + h.health!.w === h.role!.x + h.role!.w);
  assert.ok(h.host!.x + h.host!.w <= h.health!.x && h.sub!.x + h.sub!.w <= h.host!.x);
  assert.deepEqual(checkLayout({ ...base(L), cards: L.cards.map((c) => (c === coreA ? { ...c, head: h } : c)) }).faults, []);
});

test("a pair's header says its state only when it is not simply OK, in its tone, under its title; it carries no state chip", () => {
  const m = everySession();
  m.pairs = m.pairs!.map((p) => (p.kind === "ims" ? { ...p, state: "degraded", reason: "the standby does not follow" } : p.kind === "core" ? single(p) : p));
  const L = layoutCluster(clusterView(m, NOW));
  const rows = (k: string) => L.heads.find((h) => h.p.kind === k)!.rows;
  assert.deepEqual(rows("ims").slice(0, 2).map((r) => [r.text, r.tone]), [["EasyIMS", "ink"], ["State: Degraded", "warn"]]);
  assert.deepEqual(rows("core")[1].text, "State: Single Node");
  assert.equal(rows("dns").some((r) => r.text.startsWith("State:")), false);
  assert.deepEqual(checkLayout(L).faults, []);
});

test("the BGP session that carries the routes flows on both sides of the core alike: the active core node's with each pair's active node", () => {
  // As the live core reports it: Core B active, sending 3 to every node of EasyIMS and EasyDNS, Core A 0; EasyIMS A and EasyDNS B active.
  const m = everySession();
  m.pairs = m.pairs!.map((p) => (p.kind === "dns" ? { ...p, active: "b", nodes: (p.nodes ?? []).map((n) => ({ ...n, role: n.id === "b" ? "active" : "standby" })), floating: (p.floating ?? []).map((f) => ({ ...f, holder: "b" })) } : p));
  m.bgp = ["b", "a"].flatMap((f) => ["ims", "dns"].flatMap((to) => ["a", "b"].map((t) => session(f, to, t, "Established", 3600, f === "b" ? 3 : 0))));
  const live = (x: ClusterModel) => {
    const L = layoutCluster(clusterView(x, NOW));
    return L.bgp.filter((b) => b.s.live);
  };
  assert.deepEqual(
    live(m).map((b) => b.id),
    ["bgp:ims:ba", "bgp:dns:bb"],
  );
  // With EasyDNS A active instead, the two are mirror images about the core.
  const mm = structuredClone(m);
  mm.pairs = mm.pairs!.map((p) => (p.kind === "dns" ? { ...p, active: "a", nodes: (p.nodes ?? []).map((n) => ({ ...n, role: n.id === "a" ? "active" : "standby" })) } : p));
  const [i, n] = live(mm);
  assert.deepEqual([i.id, n.id], ["bgp:ims:ba", "bgp:dns:ba"]);
  const axis = layoutCluster(clusterView(mm, NOW)).axis;
  i.path.pts.forEach((p, j) => assert.ok(Math.abs(2 * axis - p[0] - n.path.pts[j][0]) < 0.02 && Math.abs(p[1] - n.path.pts[j][1]) < 0.02, `point ${j}`));
});

test("the canvas has no hover text of its own: the drawing's words are its label, for screen readers; its parts keep their own", () => {
  const src = readFileSync(new URL("../components/ha/ClusterDiagram.tsx", import.meta.url), "utf8");
  const svg = src.match(/<svg viewBox=\{`0 0 \$\{L\.W\} \$\{L\.H\}`\}[^>]*>/);
  assert.ok(svg, "the drawing's svg");
  // A group (not an image: its Make Active buttons are reachable), labelled with the whole picture in words.
  assert.match(svg![0], /role="group" aria-label=\{v\.summary\}/);
  assert.doesNotMatch(svg![0], /\btitle=/);
  // The first thing in the drawing is not a <title> (the browser would show it over the whole canvas).
  const after = src.slice(src.indexOf(svg![0]) + svg![0].length).trimStart();
  assert.doesNotMatch(after, /^<title>/);
  // The canvas's frame (Canvas) has no title either.
  const canvas = src.slice(src.indexOf("function Canvas("), src.indexOf("function ZoomCanvas("));
  assert.doesNotMatch(canvas.replace(/<ToolButton[^>]*>/g, ""), /\btitle=/);
  // Its parts do: every node card, pair line and BGP session.
  for (const part of ["function NodeCard(", "function PairLines(", "function BgpLine(", "function MakeActiveButton("]) assert.match(src.slice(src.indexOf(part), src.indexOf(part) + 4000), /<title>/, part);
});

test("every node's card has its Make Active button between its rows (Version last) and its Floating Addresses, inside the card, wide enough for its label; an empty slot has none; the cards grow by its room alone", () => {
  for (const d of IDS)
    for (const [name, m] of shapes()) {
      const L = layoutCluster(clusterView(m, NOW), d);
      const v = clusterView(m, NOW);
      for (const c of L.cards) {
        const n = v.pairs.find((p) => p.kind === c.kind)!.nodes[c.id === "a" ? 0 : 1];
        const what = `${d}: ${name} ${c.box.id}`;
        if (n.empty) {
          assert.equal(c.act, undefined, what);
          continue;
        }
        const a = c.act!;
        const { rowsEnd, sep, floatY } = cardParts(c.box, L.rowsN);
        // Under the last row's text (its baseline 9 above rowsEnd), over the rule above the addresses, inside the card.
        const lastBase = c.box.y + 68 + (n.rows.length - 1) * 19;
        assert.ok(a.y >= lastBase + 6 && a.y >= rowsEnd, `${what} under its rows`);
        assert.ok(a.y + a.h <= sep - 6 && sep < floatY, `${what} over its Floating Addresses`);
        assert.ok(a.x >= c.box.x + 8 && a.x + a.w + 8 + ACT_NOTE_W <= c.box.x + c.box.w - 8 + 0.5, `${what} with its reason inside the card`);
        assert.deepEqual([a.w, a.h], [ACT.w, ACT.h], what);
      }
      assert.deepEqual(checkLayout(L).faults, [], `${d}: ${name}`);
    }
});

const has = (found: { faults: string[] }, re: RegExp) => assert.equal(found.faults.some((p) => re.test(p)), true, `${re}\n${found.faults.join("\n")}`);
const base = (L: ClusterLayout) => ({ W: L.W, H: L.H, boxes: L.boxes, paths: L.paths, cards: L.cards, jumps: L.jumps, lanes: L.lanes, rowsN: L.rowsN });

test("the check finds a broken, bent or misplaced transit, a node without its drop or with its drop to the wrong line, and a line on the transit", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  const tr = L.paths.find((p) => p.id === "transit")!;
  const [a, b] = tr.pts;
  const y = a[1];
  const without = (...ids: string[]) => L.paths.filter((p) => !ids.includes(p.id));
  // The top line in two pieces, and bent.
  const mid = (a[0] + b[0]) / 2;
  const p1 = { ...tr, pts: [a, [mid - 140, y]] as Pt[] };
  const p2 = { ...tr, id: "transit:2", pts: [[mid + 140, y], b] as Pt[] };
  has(checkLayout({ ...B, paths: [p1, p2, ...without("transit")] }), /^the transit is drawn as 3 lines, not two$/);
  has(checkLayout({ ...B, paths: [p1, ...without("transit")] }), /^line drop:\w+:a does not reach the top transit line$/);
  has(checkLayout({ ...B, paths: [{ ...tr, pts: [a, [mid, y], [mid + 7, y + 7], b] }, ...without("transit")] }), /^the transit bends or breaks/);
  // The top line moved down among the cards; the bottom line gone.
  const low = L.cards[0].box.y + 20;
  has(checkLayout({ ...B, paths: [{ ...tr, pts: [[a[0], low], [b[0], low]] }, ...without("transit")] }), /^the transit has 0 lines across the top, not one$/);
  has(checkLayout({ ...B, paths: without("transit:bottom") }), /^the transit has 0 lines across the bottom, not one$/);
  // A third piece of the transit, upright between the cards.
  const cx = (L.cards[0].box.x + L.cards[0].box.w + L.cards[2].box.x) / 2;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "transit:x", kind: "transit", pts: [[cx, y + 40], [cx, y + 80]], ends: [] }] }), /^the transit's piece transit:x\[0\] is not straight across the top or the bottom$/);
  // A node without its drop, a drop short of its line, and Node B's drop to the top line.
  has(checkLayout({ ...B, paths: without("drop:dns:b") }), /^card:dns:b has 0 drops to the transit, not one$/);
  const d = L.paths.find((p) => p.id === "drop:ims:a")!;
  has(checkLayout({ ...B, paths: L.paths.map((p) => (p.id === d.id ? { ...d, pts: [d.pts[0], [d.pts[1][0], y + 12]] as Pt[] } : p)) }), /^line drop:ims:a does not reach the top transit line$/);
  const db = L.paths.find((p) => p.id === "drop:epdg:b")!;
  const up = { ...db, pts: [[db.pts[0][0], L.cards.find((c) => c.box.id === "card:epdg:b")!.box.y], [db.pts[0][0], y]] as Pt[] };
  has(checkLayout({ ...B, paths: L.paths.map((p) => (p.id === db.id ? up : p)) }), /^line drop:epdg:b does not reach the bottom transit line$/);
  // A line ending on the top line, clear of every drop.
  const taken = [...L.cards.map((c) => c.tap![0]), L.riser.pts[0][0]];
  let x = a[0] + 40;
  while (taken.some((t) => Math.abs(t - x) < 40)) x += 4;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "bgp:x:ax", kind: "bgp", pts: [[x, y + 40], [x, y]], ends: [] }] }), /bgp:x:ax.* touch|touch.*bgp:x:ax/);
});

test("the check finds a crossing without its jump or with it on the wrong line, too near a corner or another crossing, not at a right angle, of lines that may not cross or of three, and a jump on nothing", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  const path = (id: string) => L.paths.find((p) => p.id === id)!;
  const f = (p: Pt) => `\\(${Math.round(p[0])},${Math.round(p[1])}\\)`;
  // A crossing without its jump, and with the jump on the other line.
  const [j0] = L.jumps;
  const others = L.jumps.filter((j) => j !== j0);
  has(checkLayout({ ...B, jumps: others }), new RegExp(`^lines ${j0.on} and ${j0.over} cross at ${f(j0.at)} without a line jump$`));
  has(checkLayout({ ...B, jumps: [...others, { ...j0, on: j0.over, over: j0.on }] }), new RegExp(`^the line jump at ${f(j0.at)} is on ${j0.over}; the rule puts it on ${j0.on}$`));
  // A line from Core B across Core A's line 8 from its corner (with the jump on Core A's, as the rule says).
  const ab = path("bgp:dns:ab");
  const [cx, cy] = ab.pts[1];
  const near: LPath = { id: "bgp:x:bx", kind: "bgp", pts: [[cx - 8, cy - 20], [cx - 8, cy + 20]], ends: [] };
  const nearJump: LJump = { at: [cx - 8, cy], on: "bgp:dns:ab", over: "bgp:x:bx", n: [0, -1] };
  const nearFound = checkLayout({ ...B, paths: [...L.paths, near], jumps: [...L.jumps, nearJump] });
  has(nearFound, /^the crossing of .*bgp:dns:ab.* is 8 from a corner or end of bgp:dns:ab$/);
  assert.equal(nearFound.faults.some((p) => /without a line jump|rule puts it/.test(p)), false);
  // A line from Core B across Core A's straight line at a slant.
  const aa = path("bgp:dns:aa");
  const [mx, my] = [(aa.pts[0][0] + aa.pts[1][0]) / 2, aa.pts[0][1]];
  const slant: LPath = { id: "bgp:x:by", kind: "bgp", pts: [[mx - 20, my - 30], [mx + 20, my + 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, slant], jumps: [...L.jumps, { at: [mx, my], on: "bgp:dns:aa", over: "bgp:x:by", n: [0, -1] }] }), /^the crossing of bgp:dns:aa and bgp:x:by at .* is not at a right angle$/);
  // Lines that may not cross: a pair line across the top line; two lines from Core B.
  const t = path("transit");
  const px = (t.pts[0][0] + 30) as number;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "pair:x", kind: "pair", pts: [[px, t.pts[0][1] - 40], [px, t.pts[0][1] + 12]], ends: [] }] }), /^lines transit and pair:x cross at .*: only a BGP line may cross another/);
  const bb = path("bgp:dns:bb");
  const bx = (bb.pts[0][0] + bb.pts[1][0]) / 2;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "bgp:x:bz", kind: "bgp", pts: [[bx, bb.pts[0][1] - 30], [bx, bb.pts[0][1] + 30]], ends: [] }] }), /^lines bgp:dns:bb and bgp:x:bz cross at .*: only a BGP line may cross another, and of two BGP lines one must be from Core A and the other not$/);
  // A line crossing both diagonals 8 across from their crossing (11 from it along each), and a third line through it.
  const close: LPath = { id: "bgp:x:bw", kind: "bgp", pts: [[j0.at[0] + 8, j0.at[1] - 30], [j0.at[0] + 8, j0.at[1] + 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, close] }), /^the crossing of .* is 11 from the crossing at/);
  const three: LPath = { id: "bgp:x:bv", kind: "bgp", pts: [[j0.at[0], j0.at[1] - 30], [j0.at[0], j0.at[1] + 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, three] }), /more than two lines cross there/);
  // A jump where nothing crosses.
  has(checkLayout({ ...B, jumps: [...L.jumps, { at: [aa.pts[0][0] + 120, aa.pts[0][1]], on: aa.id, over: "transit", n: [0, -1] }] }), /^a line jump at .* where no two lines cross$/);
});

test("the check finds a line through a box, a touch, lines on top of each other or too close, a line hugging a box, an overlap, a stray label, a line off its box and anything off the canvas", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  // A line through a card that is not its end.
  const cb = L.cards.find((c) => c.kind === "core" && c.id === "b")!.box;
  const through: LPath = { id: "bgp:x:bt", kind: "bgp", pts: [[cb.x + cb.w / 2, cb.y + cb.h + 30], [cb.x + cb.w / 2, cb.y + cb.h - 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, through] }), /^line bgp:x:bt\[0\] runs through card:core:b/);
  // Two lines that touch end to side, one on top of another, one hugging another 4 apart.
  const ln = L.bgp.find((x) => x.id === "bgp:ims:bb")!.path;
  const [m0, m1] = ln.pts;
  const mx = (m0[0] + m1[0]) / 2;
  const touch: LPath = { id: "bgp:x:bt", kind: "bgp", pts: [[mx, m0[1]], [mx - 60, m0[1] - 60]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, touch] }), /bgp:x:bt.* touch|touch.*bgp:x:bt/);
  const onTop: LPath = { id: "bgp:x:bo", kind: "bgp", pts: [[mx - 30, m0[1]], [mx + 30, m0[1]]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, onTop] }), /run on top of each other/);
  const hug: LPath = { id: "bgp:x:bh", kind: "bgp", pts: [[mx - 30, m0[1] - 4], [mx + 30, m0[1] - 4]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, hug] }), /^lines .* run 4 apart/);
  // A line hugging a card it does not belong to, 4 from its side, and a slanted one 4 from its corner.
  const hb: LPath = { id: "bgp:x:bg", kind: "bgp", pts: [[cb.x + cb.w + 4, cb.y + 60], [cb.x + cb.w + 4, cb.y + 100]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, hb] }), /^line bgp:x:bg\[0\] runs 4 from card:core:b/);
  const k = 2 * Math.SQRT2;
  const sl: LPath = { id: "bgp:x:bs", kind: "bgp", pts: [[cb.x + cb.w + k - 20, cb.y + cb.h + k + 20], [cb.x + cb.w + k + 20, cb.y + cb.h + k - 20]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, sl] }), /^line bgp:x:bs\[0\] runs 4 from card:core:b/);
  // Two labels on top of each other, and a label far from its line.
  const lab = L.bgp[0].ends[0].box;
  has(checkLayout({ ...B, boxes: [...L.boxes, { ...lab, id: "label:twin" }] }), /label:twin.*overlap|overlap.*label:twin/);
  has(checkLayout({ ...B, boxes: L.boxes.map((x) => (x.id === lab.id ? { ...x, x: L.W - x.w - 1, y: L.H - x.h - 1 } : x)) }), new RegExp(`^label ${lab.id} is far from its line$`));
  // A line along the tube, 4 clear of its edge.
  const t = L.paths.find((p) => p.id === "transit")!;
  const ty = t.pts[0][1] + TUBE_W / 2 + 4;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "pair:x", kind: "pair", pts: [[t.pts[0][0] + 300, ty], [t.pts[0][0] + 400, ty]], ends: [] }] }), /^lines transit\[0\] and pair:x\[0\] run 4 apart$/);
  // A BGP line that stops short of its card.
  const p0 = L.bgp[0].path;
  const short = { ...p0, pts: [[p0.pts[0][0] - 5, p0.pts[0][1]], ...p0.pts.slice(1)] as Pt[] };
  has(checkLayout({ ...B, paths: L.paths.map((x) => (x.id === p0.id ? short : x)) }), new RegExp(`^line ${p0.id} does not start on ${p0.ends[0]}$`));
  // Off the canvas.
  has(checkLayout({ ...B, W: L.W - 40 }), /leaves the canvas/);
});

test("the check finds a drop off its card's middle, a missing riser, a lane missing, outside the tube, off its port or the router's, two lanes too close, a pair's lines off its middle or unlike the others', and a card header's parts colliding", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  // A drop from its card's left, and no riser up to the router drawn under the bottom tube.
  const d = L.paths.find((p) => p.id === "drop:dns:a")!;
  const moved = { ...d, pts: d.pts.map((q) => [q[0] - 112, q[1]]) as Pt[] };
  has(checkLayout({ ...B, paths: L.paths.map((p) => (p.id === d.id ? moved : p)) }), /^line drop:dns:a leaves card:dns:a 24 from its left, not from its middle \(136\)$/);
  has(checkLayout({ ...B, paths: L.paths.filter((p) => p.id !== "riser:bottom") }), /^the bottom transit line has 0 risers to the router, not one$/);
  // A router off its tube's middle (the top one, and the one drawn again under the bottom tube), its riser with it.
  const offHub = (id: string, rid: string, dx: number) => ({
    ...B,
    boxes: L.boxes.map((b) => (b.id === id ? { ...b, x: b.x + dx } : b)),
    paths: L.paths.map((p) => (p.id === rid ? { ...p, pts: p.pts.map((q) => [q[0] + dx, q[1]]) as Pt[] } : p)),
  });
  has(checkLayout(offHub("router", "riser", -196)), /^router is centred -196 from the middle of transit, not on it$/);
  has(checkLayout(offHub("router:bottom", "riser:bottom", 40)), /^router:bottom is centred 40 from the middle of transit:bottom, not on it$/);
  assert.ok(!checkLayout(offHub("router", "riser", 0.8)).faults.some((f) => f.startsWith("router is centred")));
  // A lane missing, a lane off the tube, one that starts away from its port, one that ends short of the router's port.
  const ims = L.lanes.find((l) => l.id === "lane:ims:a")!;
  const others = L.lanes.filter((l) => l !== ims);
  has(checkLayout({ ...B, lanes: others }), /^card:ims:a has 0 lanes in the transit, not one$/);
  const lane = (pts: Pt[]) => checkLayout({ ...B, lanes: [...others, { ...ims, pts }] });
  const [p0, p1, p2, p3] = ims.pts;
  const out = Math.sign(p1[1] - L.transit.top);
  has(lane([p0, [p1[0], p1[1] + 6 * out], [p2[0], p2[1] + 6 * out], p3]), /^lane lane:ims:a leaves the tube at/);
  has(lane([p0, [p1[0], p1[1] + 3 * out], [p2[0], p2[1] + 3 * out], p3]), /^lane lane:ims:a runs along the tube's wall at/);
  has(lane([[p0[0] + 30, p0[1]], [p1[0] + 30, p1[1]], p2, p3]), /^lane lane:ims:a does not start at card:ims:a's port$/);
  has(lane([p0, p1, [p2[0] - 40, p2[1]], [p3[0] - 40, p3[1]]]), /^lane lane:ims:a does not end in the router's port$/);
  // Two lanes on one track, and two closer than LANE_SEP.
  const dns = L.lanes.find((l) => l.id === "lane:dns:a")!;
  const epdg = L.lanes.find((l) => l.id === "lane:epdg:a")!;
  const onDns = { ...epdg, pts: epdg.pts.map((q, i) => (i === 1 || i === 2 ? [q[0], dns.pts[1][1]] : q)) as Pt[] };
  has(checkLayout({ ...B, lanes: L.lanes.map((l) => (l === epdg ? onDns : l)) }), /^lanes lane:dns:a and lane:epdg:a meet at/);
  const tight = { ...epdg, pts: epdg.pts.map((q, i) => (i === 2 || i === 3 ? [dns.pts[2][0] + LANE_SEP - 1, q[1]] : q)) as Pt[] };
  has(checkLayout({ ...B, lanes: L.lanes.map((l) => (l === epdg ? tight : l)) }), /^lanes lane:dns:a and lane:epdg:a run 3 apart$/);
  // A pair's lines off its column's middle, not evenly spaced, out of order, or spaced unlike the other pairs'.
  const shift = (moves: Record<string, number>) => L.paths.map((p) => (p.id in moves ? { ...p, pts: p.pts.map((q) => [q[0] + moves[p.id], q[1]]) as Pt[] } : p));
  has(checkLayout({ ...B, paths: shift({ "pair:dns:link": 12, "pair:dns:heartbeat": 12 }) }), /^the lines of dns are centred 12 from the middle of its column, not on it$/);
  has(checkLayout({ ...B, paths: shift({ "pair:core:replication": -10, "pair:core:link": 10 }) }), /^the lines of core are 80 apart; the other pairs' 90$/);
  has(checkLayout({ ...B, paths: shift({ "pair:core:replication": -10 }) }), /^the lines of core are not evenly spaced: 90, 80 apart$/);
  has(checkLayout({ ...B, paths: shift({ "pair:core:link": PAIR_DX, "pair:core:heartbeat": -PAIR_DX }) }), /^the lines of core are out of order: heartbeat, link, replication$/);
  has(checkLayout({ ...B, paths: shift({ "pair:epdg:link": 5, "pair:epdg:heartbeat": -5 }) }), /^the lines of epdg are 80 apart; the other pairs' 90$/);
  // A header off its column's middle, and two headers on top of each other.
  const heads = (id: string, x: number) => L.boxes.map((b) => (b.id === id ? { ...b, x } : b));
  const hd = L.boxes.find((b) => b.id === "head:dns")!;
  has(checkLayout({ ...B, boxes: heads("head:dns", hd.x + 20) }), /^the header head:dns is centred 20 from the middle of its column, not on it$/);
  const hc = L.boxes.find((b) => b.id === "head:core")!;
  has(checkLayout({ ...B, boxes: heads("head:ims", hc.x) }), /^boxes head:ims and head:core overlap$/);
  // A card header whose health chip lies over the title, and one not level with its role badge.
  const c = L.cards.find((x) => x.box.id === "card:core:a")!;
  const cards = (head: typeof c.head) => L.cards.map((x) => (x === c ? { ...c, head } : x));
  has(checkLayout({ ...B, cards: cards({ ...c.head, health: { ...c.head.health!, x: c.head.title.x + 10 } }) }), /^card:core:a's title and health chip collide$/);
  has(checkLayout({ ...B, cards: cards({ ...c.head, health: { ...c.head.health!, y: c.head.health!.y + 3 } }) }), /^card:core:a's health chip is neither level with its role badge nor right under it$/);
  // A card without its Make Active button, one in its rows, one over its Floating Addresses, one out of the card, one too narrow; an empty slot with one.
  const acts = (act: typeof c.act) => L.cards.map((x) => (x === c ? { ...c, act } : x));
  const a = c.act!;
  has(checkLayout({ ...B, cards: acts(undefined) }), /^card:core:a has no Make Active button$/);
  has(checkLayout({ ...B, cards: acts({ ...a, y: a.y - 12 }) }), /^card:core:a's Make Active button is 8 into its rows, not under them$/);
  has(checkLayout({ ...B, cards: acts({ ...a, y: a.y + 14 }) }), /^card:core:a's Make Active button reaches its Floating Addresses \(10 too low\)$/);
  has(checkLayout({ ...B, cards: acts({ ...a, x: c.box.x + c.box.w - a.w + 4 }) }), /^card:core:a's Make Active button leaves its card$/);
  has(checkLayout({ ...B, cards: acts({ ...a, w: 70 }) }), /^card:core:a's Make Active button is too narrow for its label$/);
  const m = everySession();
  m.pairs = m.pairs!.map((p) => (p.kind === "epdg" ? single(p) : p));
  const S = layoutCluster(clusterView(m, NOW));
  const slot = S.cards.find((x) => x.box.id === "card:epdg:b")!;
  has(checkLayout({ ...base(S), cards: S.cards.map((x) => (x === slot ? { ...slot, act: { ...a, x: slot.box.x + 12, y: slot.box.y + 100 } } : x)) }), /^card:epdg:b is an empty slot with a Make Active button$/);
});

test("the check finds a line without a label at an end or with two there, an end label away from its end, a label over a line jump or a line's end", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  const b = L.bgp.find((x) => x.id === "bgp:ims:ab")!;
  const [core, far] = b.ends.map((e) => e.box);
  const pl = L.pairLines.find((p) => p.kind === "core")!.lines[0];
  // A BGP line without its far end's label, a pair line without Node B's, and a line with two at its start.
  has(checkLayout({ ...B, boxes: L.boxes.filter((x) => x.id !== far.id) }), /^line bgp:ims:ab has 0 labels at its end, not one$/);
  has(checkLayout({ ...B, boxes: L.boxes.filter((x) => x.id !== pl.ends[1].box.id) }), new RegExp(`^line ${pl.path.id} has 0 labels at its end, not one$`));
  const twin = { ...core, id: "label:twin", y: core.y - core.h - 20 };
  has(checkLayout({ ...B, boxes: [...L.boxes, twin] }), /^line bgp:ims:ab has 2 labels at its start, not one$/);
  // The core end's label moved to the far end (and the far end's to the core's).
  const swapped = L.boxes.map((x) => (x.id === core.id ? { ...x, end: 1 as const } : x.id === far.id ? { ...x, end: 0 as const } : x));
  has(checkLayout({ ...B, boxes: swapped }), /^label label:bgp:ims:ab:core is not next to the end of bgp:ims:ab$/);
  // A label over a line jump, and one over the end of a line.
  const [j] = L.jumps;
  const over = { id: "label:over", kind: "label" as const, x: j.at[0] - 4, y: j.at[1] + JUMP_R, w: 8, h: 8 };
  has(checkLayout({ ...B, boxes: [...L.boxes, over] }), /^label label:over covers the line jump at/);
  const e0 = b.path.pts[0];
  const onEnd = { id: "label:end", kind: "label" as const, x: e0[0] - 24, y: e0[1] + 2, w: 20, h: 10 };
  has(checkLayout({ ...B, boxes: [...L.boxes, onEnd] }), /^label label:end covers the end of line bgp:ims:ab at/);
});

// ---------------------------------------------------------------- the EasyManager

const MANAGER = { name: "MANAGER-00101", version: "v0.1.0", management: "198.51.100.40", transit: "203.0.113.40", address: "192.0.2.40", health: "ok" as const, seen_at: AT, url: "https://198.51.100.40" };

test("the EasyManager is one more node: with it the drawing is clean in every design, shape, host and health; without it the drawing is the cluster of pairs, unchanged", () => {
  for (const d of IDS)
    for (const [name, m] of shapes())
      for (const here of HERES)
        for (const health of ["ok", "failing", "unknown"] as const)
          for (const url of ["https://198.51.100.40", undefined]) {
            const L = layoutCluster(clusterView(m, NOW, here, { ...MANAGER, health, url }), d);
            const c = checkLayout(L);
            assert.deepEqual(c.faults, [], `${d}: ${name} (${hereName(here)}, ${health}, ${url ?? "no url"})`);
            assert.ok(L.manager, "the manager is drawn");
          }
  for (const d of IDS)
    for (const [name, m] of shapes()) {
      const [without, withNone] = [layoutCluster(clusterView(m, NOW, null), d), layoutCluster(clusterView(m, NOW, null, null), d)];
      assert.equal(without.manager, null, name);
      assert.deepEqual(withNone, without, `${d}: ${name}: no manager is the same drawing`);
      assert.equal(without.cards.length, 8);
    }
});

test("the EasyManager's card: one card level with the Node A row in a fifth column right of the ePDG, its drop up to the top tube only from its middle, its own lane there, its header centred over it, no Make Active, no pair lines, no bottom drop; the crossings stay the two of the BGP gaps", () => {
  for (const d of IDS)
    for (const [name, m] of shapes()) {
      const L = layoutCluster(clusterView(m, NOW, null, MANAGER), d);
      const base = layoutCluster(clusterView(m, NOW, null), d);
      const mg = L.manager!;
      const card = mg.card;
      assert.equal(L.cards.length, 9, name);
      assert.equal(card.box.id, cardId("manager", "a"));
      const epdg = L.cards.find((c) => c.kind === "epdg" && c.id === "a")!;
      assert.ok(card.box.x >= epdg.box.x + epdg.box.w + 40, `${name}: it is right of the ePDG, clear of it`);
      assert.equal(card.box.y, epdg.box.y, "level with the Node A row");
      assert.equal(card.drop!.pts[0][0], card.box.x + card.box.w / 2, "its drop leaves its middle");
      assert.equal(card.drop!.pts[1][1], L.transit.top, "up to the top tube");
      assert.equal(L.paths.filter((p) => p.kind === "drop" && p.ends[0] === card.box.id).length, 1);
      assert.equal(L.lanes.filter((l) => l.card === card.box.id && l.tube === "transit").length, 1);
      assert.equal(L.lanes.filter((l) => l.card === card.box.id).length, 1);
      assert.equal(mg.head.box.x + mg.head.box.w / 2, card.box.x + card.box.w / 2, "its header is centred over it");
      assert.equal(card.act, undefined, "no Make Active");
      assert.equal(L.pairLines.length, 4);
      assert.equal(checkLayout(L).crossings, checkLayout(base).crossings, `${d}: ${name}: no new crossings`);
      assert.equal(Math.abs(L.hub - (L.transit.paths[0].pts[0][0] + L.transit.paths[0].pts[1][0]) / 2) < 0.5, true, "the router stays centred on the tube");
    }
});

test("the EasyManager's words: Single Node, MGMT, Transit, Service /32 and Version, a health pill, an Open EasyManager link when it has an address; the diagram's input wins over the model's", () => {
  const v = clusterView(full(), NOW, null, MANAGER);
  assert.deepEqual(v.manager!.node.rows.map((r) => `${r.k}: ${r.v}`), ["MGMT: 198.51.100.40", "Transit: 203.0.113.40", "Service /32: 192.0.2.40", "Version: v0.1.0"]);
  assert.equal(v.manager!.node.roleWord, "Single Node");
  assert.equal(v.manager!.node.health.word, "OK");
  assert.equal(v.manager!.url, MANAGER.url);
  assert.equal(v.manager!.seen, "Seen: 3 s Ago");
  assert.match(v.summary, /EasyManager MANAGER-00101: Single Node, Health: OK/);
  for (const [h, w] of [["failing", "Failing"], ["unknown", "Not Known"]] as const) assert.equal(clusterView(full(), NOW, null, { ...MANAGER, health: h }).manager!.node.health.word, w);
  // From the model (a core that reports one); the input overrides it; garbage is ignored.
  const m = { ...full(), manager: { ...MANAGER, name: "FROM-MODEL" } };
  assert.equal(clusterView(m, NOW).manager!.name, "FROM-MODEL");
  assert.equal(clusterView(m, NOW, null, MANAGER).manager!.name, "MANAGER-00101");
  assert.equal(clusterView({ ...full(), manager: {} as never }, NOW).manager, null);
  assert.equal(clusterView(full(), NOW).manager, null);
  assert.doesNotMatch(clusterView(full(), NOW).summary, /EasyManager/);
});

// ---------------------------------------------------------------- the EasyManager as a pair

const MGR_NODES = (roles: ["active" | "standby" | "unknown", "active" | "standby" | "unknown"] = ["active", "standby"], health: "ok" | "failing" | "unknown" = "ok") =>
  (["a", "b"] as const).map((id, i) => ({ id, name: `MANAGER-00101${i ? "-B" : ""}`, role: roles[i], management: `198.51.100.${40 + i}`, transit: `203.0.113.${40 + i}`, loopback: `192.0.2.${140 + i}`, health }));
const PAIR = { ...MANAGER, nodes: MGR_NODES() };

test("the EasyManager pair: two cards the size of the products', Node A level with the Node A row and Node B with the Node B row, in one column right of the ePDG, drops up and down from their middles, a heartbeat between them centred on the column, the header centred over it, in every design, shape, host and role; no new crossings", () => {
  for (const d of IDS)
    for (const [name, m] of shapes())
      for (const here of HERES)
        for (const roles of [["active", "standby"], ["standby", "active"], ["unknown", "unknown"]] as const)
          for (const health of ["ok", "failing", "unknown"] as const) {
            const L = layoutCluster(clusterView(m, NOW, here, { ...MANAGER, nodes: MGR_NODES([...roles], health) }), d);
            const base = layoutCluster(clusterView(m, NOW, here), d);
            const c = checkLayout(L);
            const tag = `${d}: ${name} (${hereName(here)}, ${roles.join("/")}, ${health})`;
            assert.deepEqual(c.faults, [], tag);
            const mg = L.manager!;
            const [ca, cb] = [mg.card, mg.pair!.b];
            assert.equal(L.cards.length, 10, tag);
            assert.deepEqual([ca.box.id, cb.box.id], [cardId("manager", "a"), cardId("manager", "b")]);
            const epdg = { a: L.cards.find((x) => x.kind === "epdg" && x.id === "a")!, b: L.cards.find((x) => x.kind === "epdg" && x.id === "b")! };
            assert.ok(ca.box.x >= epdg.a.box.x + epdg.a.box.w + 40, `${tag}: right of the ePDG, clear of it`);
            assert.equal(ca.box.x, cb.box.x, "one column");
            assert.equal(ca.box.y, epdg.a.box.y, "Node A level with the Node A row");
            assert.equal(cb.box.y, epdg.b.box.y, "Node B level with the Node B row");
            assert.equal(ca.box.h, epdg.a.box.h, "the products' card height");
            const mid = ca.box.x + ca.box.w / 2;
            assert.deepEqual(ca.drop!.pts, [[mid, ca.box.y], [mid, L.transit.top]], "Node A's drop: its middle up to the top tube");
            assert.deepEqual(cb.drop!.pts, [[mid, cb.box.y + cb.box.h], [mid, L.transit.bottom]], "Node B's drop: its middle down to the bottom tube");
            assert.equal(L.lanes.filter((l) => l.card === ca.box.id && l.tube === "transit").length, 1);
            assert.equal(L.lanes.filter((l) => l.card === cb.box.id && l.tube === "transit:bottom").length, 1);
            assert.equal(mg.head.box.x + mg.head.box.w / 2, mid, "the header is centred over the pair, on the midpoint of the two drops");
            assert.equal((ca.drop!.pts[0][0] + cb.drop!.pts[0][0]) / 2, mid);
            assert.equal(mg.pair!.lines.length, 1, "the heartbeat");
            const hb = mg.pair!.lines[0];
            assert.equal(hb.l.key, "heartbeat");
            assert.deepEqual(hb.path.pts, [[mid, ca.box.y + ca.box.h], [mid, cb.box.y]], "the heartbeat from Node A's bottom to Node B's top, on the column's middle");
            assert.deepEqual(hb.path.ends, [ca.box.id, cb.box.id]);
            assert.equal(L.pairLines.length, 4);
            assert.ok(ca.act && cb.act, "both cards have a Make Active box");
            assert.equal(c.crossings, checkLayout(base).crossings, `${tag}: no new crossings`);
            assert.equal(L.paths.filter((p) => p.kind === "drop" && p.id.startsWith("drop:manager")).length, 2);
          }
});

test("the EasyManager with none or one node keeps the single-node drawing exactly; with two it is a pair", () => {
  for (const d of IDS)
    for (const [name, m] of shapes()) {
      const single = layoutCluster(clusterView(m, NOW, null, MANAGER), d);
      for (const nodes of [undefined, null, [], MGR_NODES().slice(0, 1)]) {
        const L = layoutCluster(clusterView(m, NOW, null, { ...MANAGER, nodes }), d);
        assert.deepEqual(L, single, `${d}: ${name}: ${JSON.stringify(nodes)}`);
        assert.equal(L.manager!.pair, null);
        assert.equal(L.cards.length, 9);
      }
      assert.ok(layoutCluster(clusterView(m, NOW, null, PAIR), d).manager!.pair);
    }
});

test("the EasyManager pair's words: Node A and Node B, Active green and Standby blue, MGMT, Transit, Loopback and Version per node, the floating Service /32 on the active node's card only, the heartbeat between them", () => {
  const v = clusterView(full(), NOW, null, PAIR);
  const p = v.manager!.pair!;
  assert.equal(p.kind, "manager");
  assert.deepEqual(p.nodes.map((n) => n.title), ["Node A", "Node B"]);
  assert.deepEqual(p.nodes.map((n) => [n.roleWord, n.roleTone]), [["Active", "ok"], ["Standby", "standby"]]);
  assert.deepEqual(p.nodes[0].rows.map((r) => `${r.k}: ${r.v}`), ["MGMT: 198.51.100.40", "Transit: 203.0.113.40", "Loopback: 192.0.2.140", "Version: v0.1.0"]);
  assert.deepEqual(p.nodes.map((n) => n.pills.map((x) => x.address)), [["192.0.2.40"], []], "the service /32 is on the active node only");
  assert.deepEqual(p.nodes.map((n) => n.holds), [true, false]);
  assert.equal(p.nodes[1].pillNote, "None: Node A Holds It");
  assert.equal(p.active, "a");
  assert.deepEqual(p.lines.map((l) => [l.key, l.detail, l.tone]), [["heartbeat", "Up", "ok"]]);
  assert.match(v.summary, /EasyManager MANAGER-00101: Node A Active, Health: OK; Node B Standby, Health: OK/);
  // Standby first: the /32 follows the active node.
  const sw = clusterView(full(), NOW, null, { ...MANAGER, nodes: MGR_NODES(["standby", "active"]) }).manager!.pair!;
  assert.deepEqual(sw.nodes.map((n) => n.pills.length), [0, 1]);
  assert.equal(sw.active, "b");
  // Roles the reporter cannot tell (the core's owner record has none): no holder, nothing greyed by role alone when the node is known.
  const un = clusterView(full(), NOW, null, { ...MANAGER, nodes: MGR_NODES(["unknown", "unknown"], "ok") }).manager!.pair!;
  assert.equal(un.active, "");
  assert.deepEqual(un.nodes.map((n) => n.pills.length), [0, 0]);
  assert.equal(un.nodes[0].pillNote, "None: No Node Holds It");
  // A failing node: the heartbeat is lost and the node is not answering.
  const bad = clusterView(full(), NOW, null, { ...MANAGER, nodes: [MGR_NODES()[0], { ...MGR_NODES()[1], health: "failing" as const }] }).manager!.pair!;
  assert.deepEqual([bad.lines[0].detail, bad.nodes[1].attach, bad.nodes[1].health.word], ["Lost", "down", "Failing"]);
});

test("Make Active on the EasyManager pair: hidden without a call (the products), enabled on the standby with one, Active Now on the active node, off for a node failing", () => {
  const p = clusterView(full(), NOW, null, PAIR).manager!.pair!;
  for (const n of p.nodes) assert.equal(managerMakeActive(p, n, null).show, false, "no call: no button");
  const cap = { denied: null, block: null };
  assert.deepEqual([managerMakeActive(p, p.nodes[0], cap).label, managerMakeActive(p, p.nodes[0], cap).enabled], ["Active Now", false]);
  assert.deepEqual([managerMakeActive(p, p.nodes[1], cap).label, managerMakeActive(p, p.nodes[1], cap).enabled], ["Make Active", true]);
  assert.match(managerMakeActive(p, p.nodes[1], cap).why, /EasyManager Node B/);
  const denied = managerMakeActive(p, p.nodes[1], { denied: { word: "Needs Control", why: "x" }, block: null });
  assert.deepEqual([denied.enabled, denied.word], [false, "Needs Control"]);
  const bad = clusterView(full(), NOW, null, { ...MANAGER, nodes: [MGR_NODES()[0], { ...MGR_NODES()[1], health: "failing" as const }] }).manager!.pair!;
  assert.equal(managerMakeActive(bad, bad.nodes[1], cap).enabled, false);
  const q = makeActiveConfirm(p, p.nodes[1]);
  assert.equal(q.title, "Make EasyManager Node B Active?");
  assert.equal(q.effect, SWITCH_EFFECT.manager);
});

// ---------------------------------------------------------------- the Wi-Fi gateway (EasyAGW)

const AGW_STATE = { sessions: 12, by_access_mode: { auth_only: 10, tunnel: 2, vlan: 0 }, default_mode: "auth_only", tunnels: 3, aaa: { address: "203.0.113.11", connected: true }, s2a: { peer: "198.51.100.37", echo: "healthy" }, radsec: false };

function agwPair(extra: Partial<ClusterPair> = {}): ClusterPair {
  return pair("agw", "EASYAGW-00101", 50, { product: "EasyAGW", source: "poll", floating: [{ address: "192.0.2.50", purpose: "agw", holder: "a" }], agw: AGW_STATE, ...extra });
}

/** withAgw is a model with the Wi-Fi gateway pair added (no model stays none). */
const withAgw = (m: ClusterModel | null, p: ClusterPair = agwPair()): ClusterModel | null => (m ? { ...m, pairs: [...(m.pairs ?? []), p] } : m);

/** Every shape of the Wi-Fi gateway the check runs over (each in every shape of the cluster). */
function agwShapes(): [string, ClusterPair][] {
  const p = agwPair();
  const [a, b] = p.nodes!;
  return [
    ["a Wi-Fi gateway pair", p],
    ["a single-node Wi-Fi gateway", single(p)],
    ["a Wi-Fi gateway pair with Node B down", { ...p, state: "degraded", degraded: true, reason: "the Wi-Fi gateway nodes do not hear each other", nodes: [a, { ...b, answering: false, detail: "no answer" }], health: { link_up: false, heartbeat_up: false } }],
    [
      "a Wi-Fi gateway pair with Node A down and Node B active, STa and S2a down",
      { ...p, state: "degraded", degraded: true, active: "b", floating: [{ address: "192.0.2.50", purpose: "agw", holder: "b" }], nodes: [{ ...a, role: "fault", answering: false, detail: "no answer" }, { ...b, role: "active" }], agw: { ...AGW_STATE, aaa: { connected: false }, s2a: { echo: "down" } } },
    ],
    ["a Wi-Fi gateway not known", { kind: "agw", product: "EasyAGW", state: "unknown", paired: false, degraded: false, reason: "the Wi-Fi gateway nodes' management addresses are not set", floating: [], nodes: [], source: "none" }],
    ["a Wi-Fi gateway that reports nothing of its service", { ...p, agw: null }],
  ];
}

const AGW_HERES: (ClusterHere | null)[] = [...HERES, { kind: "agw", node: "a" }, { kind: "agw", node: "b" }];
const hereWord = (h: ClusterHere | null) => (h ? `${h.kind} ${h.node}` : "none");
/** The EasyManager: none, one node, a pair. */
const MANAGERS: [string, typeof MANAGER | typeof PAIR | null][] = [
  ["no EasyManager", null],
  ["one EasyManager node", MANAGER],
  ["an EasyManager pair", PAIR],
];

test("a Wi-Fi gateway (a pair, a single node, a node down, not known, reporting nothing) is drawn clean in every design, every shape of the cluster, with or without an EasyManager and from every host: no new crossings, both ends of every line labelled, no overlaps", () => {
  let n = 0;
  for (const d of IDS)
    for (const [name, m] of shapes())
      for (const [aname, a] of agwShapes())
        for (const [mname, mg] of MANAGERS)
          for (const here of aname === "a Wi-Fi gateway pair" ? AGW_HERES : [null]) {
            const what = `${d}: ${name}, ${aname}, ${mname} (here: ${hereWord(here)})`;
            const L = layoutCluster(clusterView(withAgw(m, a), NOW, here, mg), d);
            const r = checkLayout(L);
            assert.deepEqual(r.faults, [], what);
            assert.equal(r.crossings, gapsCrossed(L), what);
            assert.ok(r.crossings <= MIN_CROSSINGS, `${what}: ${r.crossings} crossings`);
            assert.equal(L.jumps.length, r.crossings, what);
            // Both of its nodes' cards (no cluster view: no Wi-Fi gateway to draw).
            assert.equal(L.cards.filter((c) => c.kind === "agw").length, m ? 2 : 0, what);
            n++;
          }
  assert.equal(n, 3 * 10 * (5 * 3 + 5 * 3));
});

test("without a Wi-Fi gateway the drawing is exactly as before: none in the model, or one not part of the stack (absent)", () => {
  const absent: ClusterPair = { kind: "agw", product: "EasyAGW", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" };
  for (const d of IDS)
    for (const [name, m] of shapes())
      for (const [mname, mg] of MANAGERS) {
        const base = layoutCluster(clusterView(m, NOW, null, mg), d);
        const L = layoutCluster(clusterView(withAgw(m, absent), NOW, null, mg), d);
        assert.deepEqual(L, base, `${d}: ${name}, ${mname}`);
        assert.equal(L.cards.some((c) => c.kind === "agw"), false);
        assert.equal(L.heads.some((h) => h.p.kind === "agw"), false);
      }
});

test("the Wi-Fi gateway's column: at the left end, left of EasyIMS and clear of it, Node A in the Node A row and Node B in the Node B row, drops up and down from their middles, its two pair lines centred on it, its header centred over it; the router stays centred on the tubes with at most three lanes either side; without an EasyManager the core stands right under the router", () => {
  for (const d of IDS)
    for (const [mname, mg] of MANAGERS)
      for (const [aname, a] of agwShapes()) {
        const what = `${d}: ${aname}, ${mname}`;
        const L = layoutCluster(clusterView(withAgw(everySession(), a), NOW, null, mg), d);
        const card = (k: string, id: "a" | "b") => L.cards.find((c) => c.kind === k && c.id === id)!;
        const [ga, gb, ia] = [card("agw", "a"), card("agw", "b"), card("ims", "a")];
        assert.ok(ga.box.x + ga.box.w + 40 <= ia.box.x, `${what}: left of EasyIMS, clear of it`);
        assert.equal(Math.min(...L.cards.map((c) => c.box.x)), ga.box.x, `${what}: the left end`);
        assert.deepEqual([ga.box.x, ga.box.y, ga.box.h], [gb.box.x, ia.box.y, ia.box.h], `${what}: one column, Node A in the Node A row, the products' card height`);
        assert.equal(gb.box.y, card("ims", "b").box.y, `${what}: Node B in the Node B row`);
        const mid = ga.box.x + CW / 2;
        assert.deepEqual(ga.drop!.pts, [[mid, ga.box.y], [mid, L.transit.top]], what);
        if (gb.drop) assert.deepEqual(gb.drop.pts, [[mid, gb.box.y + gb.box.h], [mid, L.transit.bottom]], what);
        else assert.equal(aname, "a single-node Wi-Fi gateway", `${what}: only a single node has no Node B drop`);
        const head = L.heads.find((h) => h.p.kind === "agw")!;
        assert.ok(Math.abs(head.box.x + head.box.w / 2 - mid) < 0.5, `${what}: header centred`);
        const pl = L.pairLines.find((p) => p.kind === "agw")!;
        if (pl.lines.length > 1) assert.ok(Math.abs(pl.lines.reduce((s, l) => s + l.path.pts[0][0], 0) / pl.lines.length - mid) < 0.5, `${what}: pair lines centred`);
        // The router on the tubes' middle; at most three lanes either side of it in each tube (a tube has room for three tracks).
        const t = L.transit.paths[0];
        assert.equal(L.hub, (t.pts[0][0] + t.pts[1][0]) / 2, what);
        for (const tube of ["transit", "transit:bottom"])
          for (const side of [-1, 1]) {
            const k = L.lanes.filter((l) => l.tube === tube && Math.sign(l.pts[0][0] - L.hub) === side).length;
            assert.ok(k <= 3, `${what}: ${k} lanes on one side of the router in ${tube}`);
          }
        if (!mg) assert.equal(L.hub, card("core", "a").box.x + CW / 2, `${what}: the core right under the router`);
        // Ten pair hosts (with the EasyManager pair, twelve cards).
        assert.equal(L.cards.length, 10 + (mg ? (mg === PAIR ? 2 : 1) : 0), what);
      }
});

test("the Wi-Fi gateway's cards: the rows' values start past the Access Modes key, clear of it, and Auth Only: 10, Tunnel: 2 fits; every other card's rows are where they always were", () => {
  const v = clusterView(withAgw(everySession()), NOW, null, PAIR);
  const g = v.pairs.find((p) => p.kind === "agw")!;
  for (const n of g.nodes) {
    const vx = rowValueX(n.rows);
    assert.ok(vx > ROW_VALUE_X, "past the default");
    for (const r of n.rows) assert.ok(ROW_KEY_X + textW(r.k, 12) + 8 <= vx, `${r.k} clear of its value`);
  }
  const row = g.nodes[0].rows.find((r) => r.k === "Access Modes")!;
  assert.equal(row.v, "Auth Only: 10, Tunnel: 2");
  assert.ok(textW(row.v, 12) <= CW - rowValueX(g.nodes[0].rows) - 10, "it fits its card");
  for (const p of v.pairs) if (p.kind !== "agw") for (const n of p.nodes) assert.equal(rowValueX(n.rows), ROW_VALUE_X, `${p.kind} ${n.id}`);
  for (const n of v.manager!.pair!.nodes) assert.equal(rowValueX(n.rows), ROW_VALUE_X, "the EasyManager's");
});
