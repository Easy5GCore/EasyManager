// Run: npm --prefix web test. The ePDG pages crashed with "Cannot read properties of null (reading 'length')" because
// a Go API sent null for an empty list. Every list of every response is nulled here, one at a time (and removed, and
// every list at once), and the response goes the way a page reads it: the typed normalizer at the fetch layer, then
// the pure view code of its page. Nothing may throw, and every list must come out as an array. The lists are found
// by walking a full fixture, so a list a fixture has is a list tested.
import assert from "node:assert/strict";
import { test } from "node:test";
import { normalizeEpdg, normalizeLive } from "./epdgnorm.ts";
import { normAlerts, normFleetView, normOwnership, normServiceOverview } from "./fleetnorm.ts";
import { bearersOf, diagSections, distinctValues, filterClients, flattenStats, joinClients, overriddenCount, stackGroups, stackMismatch, type StackView } from "./epdgdata.ts";
import { changedValues, epdgChip, groupFields, ownedLetters, touchesNetwork } from "./epdg.ts";
import { hintLine, serviceSummary, type ServiceFeatureLike } from "./servicecard.ts";
import { nodeRows } from "./fleet.ts";
import { ownershipOf } from "./ownership.ts";
import { alertCounts } from "./alerts.ts";

type Path = (string | number)[];

/** listPaths finds every array in a value; elements are addressed by [0] (the first one stands for all). */
function listPaths(v: unknown, at: Path = [], out: Path[] = []): Path[] {
  if (Array.isArray(v)) {
    out.push(at);
    if (v.length > 0) listPaths(v[0], [...at, 0], out);
  } else if (v && typeof v === "object") {
    for (const [k, x] of Object.entries(v)) listPaths(x, [...at, k], out);
  }
  return out;
}
const clone = <T>(x: T): T => JSON.parse(JSON.stringify(x)) as T;
function setAt(root: unknown, p: Path, val: unknown, remove = false): void {
  let o = root as Record<string | number, unknown>;
  for (const k of p.slice(0, -1)) o = o[k] as Record<string | number, unknown>;
  const last = p[p.length - 1];
  if (remove) delete o[last];
  else o[last] = val;
}
function getAt(root: unknown, p: Path): unknown {
  let o = root as Record<string | number, unknown> | undefined;
  for (const k of p) o = (o as Record<string | number, unknown> | undefined)?.[k] as Record<string | number, unknown> | undefined;
  return o;
}
/** Nulled, removed, and: for a list inside a list, only the outer ones can be reached once an outer list is null. */
function variants<T>(fixture: T): { name: string; value: T }[] {
  const paths = listPaths(fixture);
  const out: { name: string; value: T }[] = [{ name: "as given", value: clone(fixture) }];
  for (const p of paths) {
    for (const mode of ["null", "removed"] as const) {
      const v = clone(fixture);
      setAt(v, p, null, mode === "removed");
      out.push({ name: `${p.join(".")} ${mode}`, value: v });
    }
  }
  const all = clone(fixture);
  for (const p of [...paths].sort((a, b) => b.length - a.length)) if (getAt(all, p) !== undefined) setAt(all, p, null);
  out.push({ name: "every list null", value: all });
  return out;
}
/** Every list the fixture has is an array in the result, where its parent is there (an empty list has no element to look into). */
function assertLists(fixture: unknown, got: unknown, label: string): void {
  for (const p of listPaths(fixture)) {
    let reachable = true;
    for (let i = 0; i < p.length && reachable; i++) {
      const parent = getAt(got, p.slice(0, i));
      reachable = typeof p[i] === "number" ? Array.isArray(parent) && parent.length > 0 : parent !== null && typeof parent === "object";
    }
    // enum is the one optional list: absent means a free-text field, so a null one reads as absent, never as an empty menu
    if (reachable && p[p.length - 1] === "enum" && getAt(got, p) === undefined) continue;
    if (reachable) assert.ok(Array.isArray(getAt(got, p)), `${label}: ${p.join(".")} is ${JSON.stringify(getAt(got, p))}, not an array`);
  }
}

// ---------------------------------------------------------------- fixtures: every list of every response, filled

const field = { key: "k", group: "service", kind: "string", label: "L", help: "h", required: false, per_node: false, network: true, secret: false, enum: ["x"], default: "d" };
const stackField = { key: "k", group: "g", kind: "string", label: "L", help: "h", enum: ["x"], builtin_default: "b", default: "d", value: "v", overridden: true, changed: false };
const bearer = { ebi: 5, local_teid: 1, pgw_teid: 2, qci: 9, uplink_packets: 1, uplink_bytes: 2, downlink_packets: 3, downlink_bytes: 4 };
const client = { imsi: "001010000000001", ue_ip: "10.0.0.2", outer_ip: "192.0.2.9", apn: "ims", state: "active" };
const session = { ...client, ike_sa: { spi_i: "a", spi_r: "b" }, child_sa: { esp_spi_in: "c", esp_spi_out: "d" }, s2b: { pgw: "198.51.100.1", control_teid: 1, data_teid: 2 } };

const EPDG: Record<string, { path: string; fixture: unknown; view: (x: never) => void }> = {
  status: {
    path: "/api/v1/status",
    fixture: { node: { letter: "a", name: "n", management: "m", installed: true }, role: "active", kit: { commit: "c", dirty: false, describe: "d" }, api: "1", units: [{ name: "u", active: "active", sub: "running", enabled: "enabled" }], owner: { manager_name: "m", manager_url: "u", claimed_at: "t" }, pending: null },
    view: (s: ReturnType<typeof normalizeEpdg<import("./epdgnorm.ts").NodeStatus>>) => void [s.node.name, s.kit.commit.slice(0, 12), s.owner.manager_name, s.units.map((u) => u.sub || u.active), s.pending],
  },
  settings: {
    path: "/api/v1/settings",
    fixture: { fields: [field], values: { k: "v" }, hash: "h", hand_edited: ["f"], validation: ["v"], kept_new_files: ["n"], pending_confirm: { seconds_left: 3 }, applied_differs: false },
    view: (v: import("./epdgnorm.ts").SettingsView) => void [groupFields(v.fields), changedValues(v.values, { ...v.values }), touchesNetwork(v.fields, v.values), v.hand_edited.length, v.validation.join(), v.kept_new_files.length, v.fields.map((f) => f.enum?.length ?? 0)],
  },
  services: {
    path: "/api/v1/services",
    fixture: { units: [{ name: "u", active: "a", sub: "s", enabled: "e", since: "t" }], containers: [{ name: "c", image: "i", state: "running", status: "Up" }] },
    view: (v: import("./epdgnorm.ts").ServicesView) => void [v.units.map((u) => u.name), v.containers.map((c) => c.image)],
  },
  ha: {
    path: "/api/v1/ha",
    fixture: { paired: true, node: "a", status: { role: "active", eligible: true }, check: { ok: true, output: "o" }, link: "l", pair_status: "p" },
    view: (v: import("./epdgnorm.ts").HAView) => void [v.check.output.split("\n"), v.status?.role, v.link.trim()],
  },
  certs: {
    path: "/api/v1/certs",
    fixture: { fqdn: "f", certificates: [{ file: "f", subject: "s", issuer: "i", not_after: "t", days_left: 1, expiring: false, is_ca: false, digital_signature: true, sha256: "x", dns_names: ["d"] }] },
    view: (v: import("./epdgnorm.ts").CertsView) => void v.certificates.map((c) => [c.dns_names.join(","), c.subject]),
  },
  version: {
    path: "/api/v1/version",
    fixture: { api: "1", kit: { commit: "c", dirty: false, describe: "d" }, easycore_ha_pinned: "p", easycore_ha_installed: "i" },
    view: (v: import("./epdgnorm.ts").VersionView) => void [v.kit.commit.slice(0, 12), v.easycore_ha_pinned],
  },
  job: {
    path: "/api/v1/jobs/j1",
    fixture: { id: "j1", title: "t", state: "done", log: ["l"], result: {} },
    view: (v: import("./epdgnorm.ts").JobView) => void v.log.join("\n"),
  },
  stack: {
    path: "/api/v1/settings/epdg",
    fixture: { kind: "epdg", fields: [stackField], overrides_text: "", hash: "h", applied_hash: "h", pending_apply: false, effective_text: "", baseline_text: "", validation: ["v"], restart_note: "", overrides_path: "p" },
    view: (v: StackView) => void [stackGroups(v.fields), overriddenCount(v.fields), stackMismatch(v.fields, v.fields), v.validation.join("; "), v.fields.map((f) => f.enum?.length ?? 0)],
  },
  clients: {
    path: "/api/v1/epdg/clients",
    fixture: [client],
    view: (v: (typeof client)[]) => void [v.length, v.map((c) => c.imsi)],
  },
  sessions: {
    path: "/api/v1/epdg/sessions",
    fixture: [session],
    view: (v: (typeof session)[]) => void v.map((s) => s.imsi),
  },
  diag: {
    path: "/api/v1/epdg/clients/001010000000001/diag",
    fixture: { ...client, ike_spi_i: "a", ike_spi_r: "b", esp_spi_in: "c", esp_spi_out: "d", pgw_control_ip: "i", pgw_control_teid: 1, default_bearer: bearer, dedicated_bearers: [bearer], last_activity: "t" },
    view: (v: import("./epdgdata.ts").ClientDiag) => void [diagSections(v), bearersOf(v)],
  },
};

for (const [name, c] of Object.entries(EPDG)) {
  test(`ePDG ${name}: every list null or missing still reads without throwing, and comes out an array`, () => {
    for (const v of variants(c.fixture)) {
      const got = normalizeEpdg<never>(c.path, v.value);
      assert.doesNotThrow(() => c.view(got), `${name} (${v.name})`);
      assertLists(c.fixture, got, `${name} (${v.name})`);
    }
  });
}

test("ePDG answers that are null or not an object at all still read", () => {
  for (const c of Object.values(EPDG)) for (const bad of [null, undefined, "x", 3, []]) assert.doesNotThrow(() => c.view(normalizeEpdg<never>(c.path, bad) as never));
});

test("ePDG writes are not normalized (a PUT answer is the node's own)", () => {
  assert.deepEqual(normalizeEpdg("/api/v1/jobs", { jobs: null }), { jobs: null });
});

// ---------------------------------------------------------------- the live views (REST read and pushed update)

const LIVE = {
  clients: { node: "a", clients: [client] },
  sessions: { node: "a", sessions: [session] },
  health: { node: "a", health: { status: "ok" }, status: { version: "v", build_date: "d", uptime_seconds: 1, active_clients: 2 } },
  stats: { node: "a", sampled_at: "t", stats: { active_clients: 1, active_ike_sas: 1, active_child_sas: 1, active_bearers: 1 }, bpf: { xdp_downlink: { p: 1 }, tc_uplink: { p: 1 }, map_occupancy: { m: 1 } }, gtpu: { g: 1 }, ipsec: { active_ike_sas: 1, active_child_sas: 1, esp_packets_in: 1, esp_packets_out: 1, esp_bytes_in: 1, esp_bytes_out: 1 } },
} as const;

test("live views: null lists and maps read like the subscribers, sessions, health and data plane pages read them", () => {
  for (const [what, fixture] of Object.entries(LIVE)) {
    for (const v of variants(fixture)) {
      const got = normalizeLive(what as keyof typeof LIVE, v.value) as never;
      assert.doesNotThrow(() => {
        const g = got as { clients?: never[]; sessions?: never[] };
        const rows = joinClients(g.clients ?? [], g.sessions ?? []);
        void [filterClients(rows, { q: "", state: "", apn: "" }), distinctValues(rows, "apn"), flattenStats(got)];
      }, `${what} (${v.name})`);
      assertLists(fixture, got, `${what} (${v.name})`);
    }
    for (const bad of [null, undefined, {}]) assert.doesNotThrow(() => flattenStats(normalizeLive("stats", bad)));
  }
  assert.deepEqual(normalizeLive("clients", { node: "a", clients: null }).clients, []);
  assert.deepEqual(normalizeLive("sessions", null).sessions, []);
  assert.deepEqual(Object.keys(normalizeLive("stats", {}).bpf.xdp_downlink), []);
});

test("the ePDG owner chip and node letters read a null node list", () => {
  assert.doesNotThrow(() => [epdgChip({ state: "owned", nodes: null }), ownedLetters({ nodes: null }), ownedLetters(undefined)]);
});

// ---------------------------------------------------------------- EasyManager's own views of product data

const node = { key: "core-a", letter: "a", name: "n", role: "active", hostname: "h", version: "v", management: "m", transit: "t", loopback: "l", health: { state: "ok" }, last_seen: "t" };
const FLEET = {
  adopted: true,
  core: { nodes: [{ letter: "a", url: "u", reachable: true }] },
  manager: { name: "m", nodes: [{ letter: "a", name: "n", url: "u" }] },
  ownership: [{ product: "epdg", state: "owned", label: "Owned", nodes: [{ letter: "a", owned: true }] }],
  pairs: [{ kind: "epdg", product: "epdg", state: "ok", paired: true, degraded: false, source: "core", floating: [{ address: "a", purpose: "p" }], nodes: [node] }],
  live: { ok: true, model: { pairs: [{ kind: "epdg", product: "epdg", state: "ok", paired: true, degraded: false, source: "s", floating: [{ address: "a", purpose: "p", holder: "a" }], nodes: [node] }], bgp: [{ from: "a", to: "b" }] } },
};

test("EasyManager's cluster view: every list null or missing still reads (pairs, nodes, floating, ownership, core nodes, BGP)", () => {
  for (const v of variants(FLEET)) {
    const got = normFleetView(v.value) as never as typeof FLEET;
    assert.doesNotThrow(() => {
      void [nodeRows(got as never), ownershipOf(got as never, "epdg"), got.pairs.map((p) => [p.nodes.length, p.floating.length]), got.core.nodes.length, got.manager.nodes.length, (got.live.model?.pairs ?? []).map((p) => p.nodes.length + p.floating.length), (got.live.model?.bgp ?? []).length];
    }, v.name);
    // a list the fixture has is an array when its parent object is there
    for (const p of listPaths(FLEET)) {
      const parent = getAt(got, p.slice(0, -1));
      if (p.some((k) => typeof k === "number")) continue;
      if (parent && typeof parent === "object" && !Array.isArray(parent)) assert.ok(Array.isArray(getAt(got, p)), `${v.name}: ${p.join(".")} is not an array`);
    }
  }
  for (const bad of [null, undefined, 3]) assert.doesNotThrow(() => normFleetView(bad));
  assert.doesNotThrow(() => normOwnership(null as never));
});

const SERVICE = {
  adopted: true,
  features: [{ key: "4g", label: "4G", state: "ok", value: 1, unit: "", hints: [{ label: "eNBs", value: "2", tone: "ok" }], note: "", radios: ["enb1"] }],
  sources: [{ product: "core", ok: true }],
};

test("the Overview service card reads a null feature, hint, radio or source list", () => {
  for (const v of variants(SERVICE)) {
    const got = normServiceOverview(v.value);
    assert.doesNotThrow(() => {
      const fs = got.features as ServiceFeatureLike[];
      void [serviceSummary(fs), fs.map((f) => [(f.hints ?? []).map(hintLine), (f.radios ?? []).join()]), got.sources.filter((s) => !s.ok)];
    }, v.name);
    assertLists(SERVICE, got, v.name);
  }
});

test("the cluster alerts view reads a null items list", () => {
  assert.doesNotThrow(() => alertCounts(normAlerts({ items: null }) as never));
  assert.deepEqual((normAlerts({ items: null }) as { items: unknown[] }).items, []);
});
