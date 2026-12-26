// Run: npm --prefix web test. The alert list's counts, labels and links.
import { test } from "node:test";
import assert from "node:assert/strict";
import { alertCounts, alertLink, alertNode, sinceWords, type AlertLike } from "./alerts.ts";
import { FAST_POLL_MS, NEEDS_CONTROL, SLOW_POLL_MS, pollInterval, switchCaps, switchCall } from "./clusterwiring.ts";
import { readingWords, unconfirmedCoreNode, uptimeWords, type FleetViewLike } from "./fleet.ts";

const a = (over: Partial<AlertLike>): AlertLike => ({
  key: "k", severity: "warning", product: "EasyIMS", pair: "ims", node: "", text: "t", source: "cluster", since: "2026-12-25T10:00:00Z", url: "https://192.0.2.20:8443/ha", ...over,
});

test("alerts are counted per severity", () => {
  const c = alertCounts({ adopted: true, telegram: "", items: [a({ severity: "critical" }), a({}), a({}), a({ severity: "info" })] });
  assert.deepEqual(c, { critical: 1, warning: 2, info: 1, total: 4 });
  assert.equal(alertCounts(undefined).total, 0);
});

test("an alert names its node and links to the product's page", () => {
  assert.equal(alertNode(a({ node: "b" })), "EasyIMS Node B");
  assert.equal(alertNode(a({})), "EasyIMS Pair");
  assert.equal(alertNode(a({ pair: "", product: "EasyManager" })), "EasyManager");
  assert.deepEqual(alertLink(a({})), { href: "https://192.0.2.20:8443/ha", external: true, label: "Open EasyIMS" });
  assert.deepEqual(alertLink(a({ url: "/cluster", product: "EasyManager" })), { href: "/cluster", external: false, label: "Open Cluster" });
  assert.equal(alertLink(a({ url: "javascript:alert(1)" })), null);
  assert.equal(alertLink(a({ url: "" })), null);
});

test("since is a short age", () => {
  const now = Date.parse("2026-12-25T12:00:00Z");
  assert.equal(sinceWords("2026-12-25T11:59:30Z", now), "30 s");
  assert.equal(sinceWords("2026-12-25T11:50:00Z", now), "10 m");
  assert.equal(sinceWords("2026-12-25T07:00:00Z", now), "5 h");
  assert.equal(sinceWords("2026-12-20T12:00:00Z", now), "5 d");
  assert.equal(sinceWords("nope", now), "—");
});

test("Make Active needs cluster.control and reads fast while a switchover is followed", async () => {
  const on = switchCaps(true);
  const off = switchCaps(false);
  for (const k of ["core", "ims", "epdg", "dns"] as const) {
    assert.equal(on[k].denied, null);
    assert.equal(off[k].denied, NEEDS_CONTROL);
  }
  assert.match(NEEDS_CONTROL.why, /cluster\.control/);
  const seen: unknown[] = [];
  const r = await switchCall(async (b) => (seen.push(b), { accepted: true, reason: "started" }))("epdg", "b");
  assert.deepEqual(seen, [{ pair: "epdg", node: "b" }]);
  assert.equal(r.accepted, true);
  assert.equal(pollInterval(1000, 500), FAST_POLL_MS);
  assert.equal(pollInterval(1000, 1500), SLOW_POLL_MS)
  assert.equal(pollInterval(1000, 1500, true), false)
  assert.equal(pollInterval(1000, 500, true), FAST_POLL_MS);
});

test("the core node EasyManager reads from, and the one to confirm", () => {
  const node = (letter: string, over = {}) => ({ letter, hostname: "", url: "https://192.0.2.1:8443", adopted: letter === "a", pinned: true, fingerprint: "AB", reading: false, role: "standby", ...over });
  const v = {
    adopted: true,
    pairs: [],
    live: { ok: true, failures: 0, interval_seconds: 10 },
    manager: { hostname: "", management: "", version: "" },
    core: { reading: "b", waiting: true, nodes: [node("a"), node("b", { reading: true, role: "active", pinned: false })] },
  } as FleetViewLike;
  assert.equal(readingWords(v), "Core Node B (Active)");
  assert.equal(unconfirmedCoreNode(v)?.letter, "b");
  assert.equal(readingWords({ ...v, core: undefined }), "");
  assert.equal(unconfirmedCoreNode({ ...v, core: undefined }), undefined);
});

test("uptime is two units", () => {
  assert.equal(uptimeWords(5), "5 s");
  assert.equal(uptimeWords(310), "5 m 10 s");
  assert.equal(uptimeWords(3 * 3600 + 120), "3 h 2 m");
  assert.equal(uptimeWords(2 * 86400 + 5 * 3600), "2 d 5 h");
  assert.equal(uptimeWords(undefined), "—");
});
