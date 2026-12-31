// Run: npm --prefix web test. The Cluster's Dashboards page: grouping, search,
// node selection, variable mapping and the proxy addresses.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_RANGE,
  GENERAL,
  RANGES,
  dashboardMetaUrl,
  dashboardUrl,
  defaultNode,
  filterHits,
  groupByFolder,
  mainDashboard,
  nodeVars,
  parseSearch,
  pickNode,
  problemDetail,
  productTargets,
  rangeFrom,
  safeUid,
  searchUrl,
  stateView,
  templatingVars,
  validateDashSearch,
} from "./dashboards.ts";
import { DASH_RANGE_VALUES } from "./routesearch.ts";
import type { FleetPairLike, FleetViewLike } from "./fleet.ts";

const search = [
  { uid: "eo5gs-overview", title: "Core overview", type: "dash-db", folderTitle: "EasyOpen5GS", tags: ["core", "overview"] },
  { uid: "eo5gs-host", title: "Host", type: "dash-db", folderTitle: "EasyOpen5GS", tags: ["host"] },
  { uid: "loose", title: "Loose One", type: "dash-db", tags: [] },
  { uid: "an-folder", title: "A Folder", type: "dash-folder" },
  { uid: "bad uid!", title: "Bad", type: "dash-db" },
  { uid: "eo5gs-host", title: "Dup", type: "dash-db" },
];

test("parseSearch keeps dashboards with a safe uid, once, and puts the folderless in General", () => {
  const hits = parseSearch(search);
  assert.deepEqual(hits.map((h) => h.uid), ["eo5gs-overview", "eo5gs-host", "loose"]);
  assert.equal(hits[2].folder, GENERAL);
  assert.deepEqual(parseSearch(null), []);
  assert.deepEqual(parseSearch({ x: 1 }), []);
  assert.ok(safeUid("a_b-1") && !safeUid("a/b") && !safeUid("") && !safeUid(3));
});

test("groupByFolder: folders by name, General last, dashboards by title", () => {
  const g = groupByFolder([
    ...parseSearch(search),
    { uid: "z", title: "Z", folder: "Alpha", tags: [] },
  ]);
  assert.deepEqual(g.map((x) => x.folder), ["Alpha", "EasyOpen5GS", GENERAL]);
  assert.deepEqual(g[1].hits.map((h) => h.title), ["Core overview", "Host"]);
});

test("filterHits matches every word in title, folder or tags", () => {
  const hits = parseSearch(search);
  assert.equal(filterHits(hits, "").length, 3);
  assert.deepEqual(filterHits(hits, "OVERVIEW core").map((h) => h.uid), ["eo5gs-overview"]);
  assert.deepEqual(filterHits(hits, "easyopen5gs").length, 2);
  assert.deepEqual(filterHits(hits, "nothing"), []);
});

test("mainDashboard prefers the overview, then the host dashboard, then the first", () => {
  const hits = parseSearch(search);
  assert.equal(mainDashboard(hits)?.uid, "eo5gs-overview");
  assert.equal(mainDashboard(hits.filter((h) => h.uid !== "eo5gs-overview"))?.uid, "eo5gs-host");
  assert.equal(mainDashboard([{ uid: "b", title: "B", folder: GENERAL, tags: [] }, { uid: "a", title: "A", folder: GENERAL, tags: [] }])?.uid, "a");
  assert.equal(mainDashboard([]), undefined);
});

function pair(kind: string, product: string, roles: ("active" | "standby" | "single")[]): FleetPairLike {
  return {
    kind,
    product,
    name: "",
    state: "ok",
    paired: roles.length > 1,
    active: "a",
    degraded: false,
    updated_at: "",
    nodes: roles.map((role, i) => ({
      letter: i === 0 ? "a" : "b",
      hostname: `${kind.toUpperCase()}-00101-${i === 0 ? "A" : "B"}`,
      management: `192.0.2.${i + 1}`,
      transit: "",
      loopback: "",
      link: "",
      version: "v1",
      role,
      api_url: "",
      cert_pin: "",
    })),
  };
}

function fleet(pairs: FleetPairLike[], owned = ["core", "ims", "dns"]): FleetViewLike {
  return {
    adopted: true,
    pairs,
    live: { ok: true, failures: 0, interval_seconds: 3 },
    manager: { hostname: "m", management: "192.0.2.9", version: "v1" },
    ownership: owned.map((product) => ({ product, state: "owned", label: "", record_ok: true })),
  };
}

test("productTargets: both nodes of a pair, the standby not available; node segments name the letter", () => {
  const t = productTargets(fleet([pair("core", "EasyOpen5GS", ["active", "standby"]), pair("ims", "EasyIMS", ["standby", "active"]), pair("epdg", "EasyCore-ePDG", ["active", "standby"])]));
  assert.deepEqual(t.map((p) => p.key), ["core", "ims", "dns"]);
  const core = t[0];
  assert.deepEqual(core.nodes.map((n) => [n.seg, n.available]), [["core-a", true], ["core-b", false]]);
  assert.match(core.nodes[1].why, /standby/);
  assert.equal(defaultNode(core)?.letter, "a");
  const ims = t[1];
  assert.equal(defaultNode(ims)?.letter, "b");
  assert.equal(pickNode(ims, "a")?.letter, "a");
  assert.equal(pickNode(ims, "x")?.letter, "b");
  assert.equal(t[2].nodes.length, 0);
  assert.equal(pickNode(undefined, "a"), undefined);
});

test("productTargets: a single node cluster has one node per product, and a product EasyManager does not own is marked", () => {
  const t = productTargets(fleet([pair("core", "EasyOpen5GS", ["single"]), pair("ims", "EasyIMS", ["single"])], ["core"]));
  assert.equal(t[0].nodes.length, 1);
  assert.ok(t[0].nodes[0].available && t[0].owned);
  assert.equal(defaultNode(t[0])?.seg, "core-a");
  assert.equal(t[1].owned, false);
  assert.equal(productTargets(undefined).every((p) => !p.owned && p.nodes.length === 0), true);
});

test("stateView: green live, red unreachable or no active node", () => {
  assert.deepEqual(stateView({ state: "ok", count: 3 }), { word: "Live", tone: "ok" });
  assert.equal(stateView({ state: "error", why: "x" }).tone, "err");
  assert.equal(stateView({ state: "no-active", why: "x" }).tone, "err");
  assert.equal(stateView({ state: "not-owned" }).tone, "neutral");
});

test("templatingVars and nodeVars: only a variable that chooses a node or host takes the node", () => {
  const names = templatingVars({ dashboard: { templating: { list: [{ name: "instance" }, { name: "node" }, { name: "Host" }, { name: "bad name" }, null] } } });
  assert.deepEqual(names, ["instance", "node", "Host"]);
  assert.deepEqual(nodeVars(names, { letter: "b", hostname: "CORE-00101-B" }), { "var-node": "CORE-00101-B", "var-Host": "CORE-00101-B" });
  assert.deepEqual(nodeVars(["node"], { letter: "a", hostname: "" }), { "var-node": "Node A" });
  assert.deepEqual(nodeVars(["instance"], { letter: "a", hostname: "x" }), {});
  assert.deepEqual(nodeVars(["node"], undefined), {});
  assert.deepEqual(templatingVars(null), []);
});

test("dashboardUrl: through the proxy, with range, theme, variables and kiosk only when embedded", () => {
  const u = dashboardUrl("core-a", "eo5gs-overview", { range: "24h", theme: "dark", kiosk: true, vars: { "var-node": "A B", "evil": "x" } });
  assert.ok(u.startsWith("/p/core-a/grafana/d/eo5gs-overview?"));
  assert.match(u, /from=now-24h/);
  assert.match(u, /to=now/);
  assert.match(u, /theme=dark/);
  assert.match(u, /var-node=A\+B/);
  assert.doesNotMatch(u, /evil/);
  assert.ok(u.endsWith("&kiosk"));
  assert.doesNotMatch(dashboardUrl("ims-b", "x", { theme: "light", kiosk: false }), /kiosk/);
  assert.match(dashboardUrl("ims-b", "x", { theme: "light", kiosk: false }), /from=now-6h/);
  assert.equal(searchUrl("dns-a"), "/p/dns-a/grafana/api/search?type=dash-db&limit=5000");
  assert.equal(dashboardMetaUrl("dns-a", "a b"), "/p/dns-a/grafana/api/dashboards/uid/a%20b");
});

test("ranges: the default exists, an unknown one falls back, and the router's list agrees", () => {
  assert.equal(rangeFrom("7d"), "now-7d");
  assert.equal(rangeFrom("bogus"), rangeFrom(DEFAULT_RANGE));
  assert.deepEqual(RANGES.map((r) => r.value), DASH_RANGE_VALUES);
});

test("validateDashSearch keeps only what the page understands", () => {
  assert.deepEqual(validateDashSearch({ p: "ims", n: "b", d: "easyims-overview", range: "1h", view: "overview", junk: 1 }), { p: "ims", n: "b", d: "easyims-overview", range: "1h", view: "overview" });
  assert.deepEqual(validateDashSearch({ p: "epdg", n: "c", d: "../x", range: "9y", view: "x" }), {});
});

test("problemDetail reads the proxy's problem document", () => {
  assert.equal(problemDetail(409, { detail: "Node B is the standby." }), "Node B is the standby.");
  assert.equal(problemDetail(502, null), "HTTP 502");
});
