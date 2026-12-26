// Run: npm --prefix web test. The adopted cluster's counts and node list.
import { test } from "node:test";
import assert from "node:assert/strict";
import type { ClusterModel, ClusterPair } from "./cluster.ts";
import { fleetStats, findNode, liveWords, managerCard, nodeRows, type FleetPairLike, type FleetViewLike } from "./fleet.ts";

const KINDS = [
  ["core", "EasyOpen5GS", 10],
  ["ims", "EasyIMS", 20],
  ["epdg", "EasyCore-ePDG", 30],
  ["dns", "EasyDNS", 40],
] as const;

function stored(): FleetPairLike[] {
  return KINDS.map(([kind, product, n]) => ({
    kind,
    product,
    name: "",
    state: "ok",
    paired: true,
    active: "a",
    degraded: false,
    updated_at: "2026-12-25T10:00:00Z",
    nodes: (["a", "b"] as const).map((l, i) => ({
      letter: l,
      hostname: `${kind.toUpperCase()}-00101-${l.toUpperCase()}`,
      management: `192.0.2.${n + i}`,
      transit: `198.51.100.${n + i}`,
      loopback: `203.0.113.${n + i}`,
      link: `169.254.0.${i + 1}`,
      version: "v1.0.0",
      role: i === 0 ? "active" : "standby",
      api_url: `https://192.0.2.${n + i}:8443`,
      cert_pin: "",
    })),
  }));
}

function live(): ClusterModel {
  const pairs: ClusterPair[] = KINDS.map(([kind, product, n]) => ({
    kind,
    product,
    state: "ok",
    paired: true,
    active: "a",
    degraded: false,
    source: "local",
    nodes: (["a", "b"] as const).map((id, i) => ({
      id,
      hostname: `${kind.toUpperCase()}-00101-${id.toUpperCase()}`,
      management: `192.0.2.${n + i}`,
      role: i === 0 ? "active" : "standby",
      answering: true,
      version: "v1.0.0",
    })),
  }));
  return { schema: "easycore.cluster/v1", at: "2026-12-25T10:00:00Z", reporter: "core-a", pairs };
}

function view(over: Partial<FleetViewLike> = {}): FleetViewLike {
  return {
    adopted: true,
    pairs: stored(),
    live: { model: live(), ok: true, polled_at: "2026-12-25T10:00:00Z", failures: 0, interval_seconds: 10 },
    manager: { hostname: "manager", management: "192.0.2.5", version: "v0.1.0" },
    ...over,
  };
}

test("a whole cluster: 4 pairs, 8 nodes, all healthy, one version each", () => {
  const s = fleetStats(view());
  assert.equal(s.pairsTotal, 4);
  assert.equal(s.pairsHealthy, 4);
  assert.equal(s.nodesTotal, 8);
  assert.equal(s.nodesUp, 8);
  assert.deepEqual(s.mixed, []);
  assert.deepEqual(
    s.versions.map((v) => `${v.product}: ${v.versions.join(", ")}`),
    ["EasyOpen5GS: v1.0.0", "EasyIMS: v1.0.0", "EasyCore-ePDG: v1.0.0", "EasyDNS: v1.0.0"],
  );
});

test("nodes are listed pair by pair, A before B, with their roles", () => {
  const rows = nodeRows(view());
  assert.deepEqual(rows.map((r) => r.key), ["core-a", "core-b", "ims-a", "ims-b", "epdg-a", "epdg-b", "dns-a", "dns-b"]);
  assert.equal(rows[0].title, "Packet Core Node A");
  assert.equal(rows[0].roleWord, "Active");
  assert.equal(rows[1].roleWord, "Standby");
  assert.equal(rows[1].apiUrl, "https://192.0.2.11:8443");
  assert.equal(findNode(rows, "dns-b")?.management, "192.0.2.41");
  assert.equal(findNode(rows, "dns-c"), undefined);
});

test("a degraded pair, a node down and mixed versions are counted", () => {
  const v = view();
  const m = v.live.model!;
  m.pairs![1].state = "degraded";
  m.pairs![1].nodes![1].answering = false;
  m.pairs![0].nodes![1].version = "v1.1.0";
  const s = fleetStats(v);
  assert.equal(s.pairsHealthy, 3);
  assert.deepEqual(s.pairsNotOk, ["EasyIMS: Degraded"]);
  assert.equal(s.nodesUp, 7);
  assert.deepEqual(s.nodesNotOk, ["EasyIMS Node B"]);
  assert.deepEqual(s.mixed, ["Packet Core"]);
  assert.equal(nodeRows(v)[3].roleWord, "Down");
});

test("an absent pair is not counted; without a live view the stored pairs count", () => {
  const v = view();
  v.live.model!.pairs![3] = { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, source: "none", nodes: [] };
  v.pairs = v.pairs!.map((p) => (p.kind === "dns" ? { ...p, state: "absent", nodes: [] } : p));
  assert.equal(fleetStats(v).pairsTotal, 3);
  const cold = view({ live: { ok: false, failures: 0, interval_seconds: 10 } });
  const s = fleetStats(cold);
  assert.equal(s.pairsTotal, 4);
  assert.equal(s.pairsHealthy, 4);
  // Without the core's view nothing says a node answers.
  assert.equal(s.nodesUp, 0);
  assert.equal(nodeRows(cold)[0].health.word, "Not Known");
});

test("nothing adopted: nothing counted", () => {
  assert.deepEqual(nodeRows(null), []);
  assert.equal(fleetStats({ ...view(), adopted: false }).pairsTotal, 0);
  assert.equal(liveWords(undefined, 0).text, "No Cluster Adopted");
});

test("the live view's words", () => {
  const at = Date.parse("2026-12-25T10:00:00Z");
  assert.deepEqual(liveWords(view(), at + 4000), { text: "Live: Polled 4 s Ago", tone: "ok" });
  assert.equal(liveWords(view(), at + 60_000).tone, "warn");
  const down = view({ live: { ok: false, failures: 3, interval_seconds: 10, error: "timeout" } });
  assert.deepEqual(liveWords(down, at), { text: "Core Not Answering: 3 Polls", tone: "err" });
  assert.equal(liveWords(view({ live: { ok: false, failures: 0, interval_seconds: 10 } }), at).text, "Waiting for the First Poll");
});

test("the manager's card carries management, transit and the service /32 for the diagram", () => {
  const l3 = managerCard({ hostname: "manager", management: "192.0.2.5", transit: "198.51.100.2", address: "203.0.113.30", version: "v0.1.0", db_ok: true, last_poll_ok: true });
  assert.deepEqual(l3, { name: "manager", version: "v0.1.0", management: "192.0.2.5", transit: "198.51.100.2", address: "203.0.113.30", health: "ok", nodes: undefined });
  const mo = managerCard({ hostname: "manager", management: "192.0.2.5", version: "v0.1.0", db_ok: true, last_poll_ok: false });
  assert.equal(mo.transit, undefined);
  assert.equal(mo.address, undefined);
  assert.equal(mo.health, "failing");
});

test("managerCard: the single EasyManager has no nodes; in cluster mode the pair's nodes ride along", () => {
  const base = { hostname: "MGR", management: "198.51.100.40", version: "v1", db_ok: true, last_poll_ok: true };
  assert.equal(managerCard(base).nodes, undefined);
  assert.equal(managerCard({ ...base, nodes: [] }).nodes, undefined);
  const nodes = (["a", "b"] as const).map((id, i) => ({ id, name: `MGR-${id}`, role: i ? ("standby" as const) : ("active" as const), health: "ok" as const, management: `198.51.100.${40 + i}` }));
  const c = managerCard({ ...base, transit: "203.0.113.40", address: "192.0.2.40", nodes });
  assert.deepEqual(c.nodes, nodes);
  assert.equal(c.address, "192.0.2.40");
  assert.equal(c.health, "ok");
});

test("managerCard passes the pair's nodes (role, health) to the diagram, and none for a single node", () => {
  const base = { hostname: "mgr-a", management: "192.0.2.5", version: "1", db_ok: true, last_poll_ok: true };
  assert.equal(managerCard(base).nodes, undefined);
  const nodes = [
    { id: "a" as const, name: "mgr-a", role: "active" as const, health: "ok" as const },
    { id: "b" as const, name: "mgr-b", role: "standby" as const, health: "ok" as const },
  ];
  assert.deepEqual(managerCard({ ...base, nodes }).nodes?.map((n) => n.role), ["active", "standby"]);
  assert.equal(managerCard({ ...base, nodes: [nodes[0]] }).nodes, undefined);
});
