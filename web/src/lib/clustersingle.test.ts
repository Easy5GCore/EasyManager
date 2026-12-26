// Run: npm --prefix web test. The single-node cluster: core, EasyIMS, EasyDNS and
// the ePDG one node each (no pair, no failover, still L3), the manager beside
// them. The shared diagram draws it as five hosts on the transit, an empty
// Node B slot per product, no heartbeat and no Make Active, and its layout is
// as clean as the pair's in every design and from every host.
import { test } from "node:test";
import assert from "node:assert/strict";
import { clusterView, makeActiveState, type ClusterBGPSession, type ClusterModel, type ClusterPair } from "./cluster.ts";
import { checkLayout, DESIGNS, layoutCluster } from "./clusterlayout.ts";

const AT = "2026-01-01T10:00:00Z";
const NOW = Date.parse(AT) + 3000;

const one = (kind: string, name: string, i: number, floating: string[], extra: object = {}): ClusterPair => ({
  kind,
  product: { core: "EasyOpen5GS", ims: "EasyIMS", epdg: "EasyCore-ePDG", dns: "EasyDNS" }[kind] ?? kind,
  name,
  state: "ok",
  paired: false,
  active: "a",
  degraded: false,
  floating: floating.map((address) => ({ address, purpose: kind === "core" ? "core-nf" : kind, holder: "a" })),
  nodes: [{ id: "a", hostname: name, management: `198.51.100.${i}`, transit: `203.0.113.${i}`, loopback: `192.0.2.${100 + i}`, role: "single", answering: true, version: "v1.2.3", ...extra }],
  health: null,
  source: "local",
  at: AT,
  switch: { available: false, reason: "Single Node: Nothing To Switch" },
});

const session = (to: string): ClusterBGPSession => ({ from: { pair: "core", node: "a" }, to: { pair: to, node: "a" }, address: "192.0.2.150", state: "Established", up_since: AT, prefixes_sent: 3, prefixes_received: 1 });

function singleCluster(): ClusterModel {
  return {
    schema: "easycore.cluster/v1",
    at: AT,
    reporter: "",
    pairs: [one("core", "CORE-00101", 10, ["192.0.2.11", "192.0.2.12"]), one("ims", "IMS-00101", 20, ["192.0.2.21"]), one("epdg", "EPDG-00101", 30, ["192.0.2.31", "192.0.2.32"]), one("dns", "DNS-00101", 40, ["192.0.2.41"], { ns_name: "ns1.dns.example.net." })],
    bgp: [session("ims"), session("dns"), session("epdg")],
  };
}

test("every pair of a single-node cluster is one node with an empty B slot, no heartbeat and nothing to switch", () => {
  const v = clusterView(singleCluster(), NOW);
  for (const p of v.pairs) {
    const [a, b] = p.nodes;
    assert.equal(a.role, "single", p.kind);
    assert.equal(a.roleWord, "Single", p.kind);
    assert.equal(b.empty, true, p.kind);
    assert.equal(b.subtitle, "No Standby: Single Node", p.kind);
    assert.equal(p.lines.length, 1, `${p.kind}: only the (dashed) Single Node ha0 line, no heartbeat or replication`);
    assert.equal(p.lines[0].detail, "Single Node", p.kind);
    assert.deepEqual(makeActiveState(p, a, { kind: "none" } as never).enabled, false, p.kind);
    assert.equal(makeActiveState(p, b, { kind: "none" } as never).show, false, `${p.kind}: no Make Active on an empty slot`);
  }
});

test("a single-node cluster draws cleanly in every design and from every host", () => {
  const m = singleCluster();
  for (const d of DESIGNS)
    for (const here of [null, { kind: "core" as const, node: "a" }, { kind: "ims" as const, node: "a" }, { kind: "dns" as const, node: "a" }, { kind: "epdg" as const, node: "a" }]) {
      const L = layoutCluster(clusterView(m, NOW, here), d.id);
      const r = checkLayout(L);
      assert.deepEqual(r.faults, [], `${d.id} from ${here ? `${here.kind} ${here.node}` : "none"}`);
    }
});
