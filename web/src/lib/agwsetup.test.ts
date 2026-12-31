import assert from "node:assert/strict";
import { test } from "node:test";
import { AGW_COMMON_KEYS, AGW_MUST_HAVE, AGW_NODE_KEYS, AGW_NODE_ONLY, agwCodeProblem, buildAgwSetup, claimState, emptyForm, validateAgw, type AgwForm } from "./agwsetup.ts";

function good(two = false): AgwForm {
  const f = emptyForm();
  f.common = { TWAG_IP: "203.0.113.50", AAA_IP: "203.0.113.11", PGW_GTPC_IP: "198.51.100.37", MCC: "001", MNC: "01", ACCESS_MODE: "auth_only", RADIUS_SECRET: "a-long-secret", PGW_GTPU_IP: "" };
  f.nodes.a = { NODE_NAME: "EASYAGW-00101", MGMT_IP: "192.0.2.101", TRANSIT_IF: "ens19", TRANSIT_IP: "192.0.2.21", TRANSIT_GW: "192.0.2.1", NODE_LOOPBACK: "203.0.113.52" };
  if (two) {
    f.two = true;
    f.nodes.b = { NODE_NAME: "EASYAGW-00101-B", MGMT_IP: "192.0.2.102", TRANSIT_IF: "ens19", TRANSIT_IP: "192.0.2.22", TRANSIT_GW: "192.0.2.1", NODE_LOOPBACK: "203.0.113.53" };
    f.pair.a = { loopback: "203.0.113.52", link_ip: "10.10.0.1", upstream_rid: "192.0.2.1", wg_port: "51820" };
    f.pair.b = { loopback: "203.0.113.53", link_ip: "10.10.0.2", upstream_rid: "192.0.2.1", wg_port: "51820" };
  }
  return f;
}

test("the must-have and node-only lists mirror the server", () => {
  assert.equal(AGW_MUST_HAVE.length, 10);
  assert.ok(AGW_NODE_ONLY.includes("NODE_LOOPBACK"));
  const common = AGW_COMMON_KEYS.map((k) => k.key);
  for (const k of AGW_NODE_ONLY) assert.ok(!common.includes(k), k);
  for (const k of [...AGW_COMMON_KEYS, ...AGW_NODE_KEYS]) assert.ok(k.hint.length > 15 && k.label.length > 3, k.key);
  for (const k of AGW_MUST_HAVE) assert.ok([...AGW_COMMON_KEYS, ...AGW_NODE_KEYS].some((x) => x.key === k && x.must), k);
});

test("a complete one-node and two-node form is valid", () => {
  assert.deepEqual(validateAgw(good()), []);
  assert.deepEqual(validateAgw(good(true)), []);
});

test("missing must-have keys are named per node", () => {
  const f = good(true);
  delete f.nodes.b.TRANSIT_GW;
  f.common.AAA_IP = "";
  const p = validateAgw(f);
  assert.ok(p.includes("Node B: TRANSIT_GW is required"));
  assert.ok(p.includes("Node A: AAA_IP is required"));
});

test("bad values and equal node keys are refused", () => {
  const f = good(true);
  f.nodes.b.MGMT_IP = f.nodes.a.MGMT_IP;
  f.common.MNC = "1";
  f.common.TWAG_IP = "nope";
  f.commit = "abc";
  const p = validateAgw(f).join("|");
  assert.match(p, /same MGMT_IP/);
  assert.match(p, /MNC is 2 or 3 digits/);
  assert.match(p, /TWAG_IP is an IPv4/);
  assert.match(p, /40 hex/);
});

test("pair fields are checked for two nodes only", () => {
  const f = good(true);
  f.pair.b.loopback = f.pair.a.loopback;
  f.pair.a.upstream_rid = "x";
  const p = validateAgw(f).join("|");
  assert.match(p, /different loopbacks/);
  assert.match(p, /Upstream Router ID is an IPv4/);
  assert.deepEqual(validateAgw(good()), []);
});

test("the core step needs the acknowledgement", () => {
  const f = good();
  f.core = true;
  assert.equal(validateAgw(f).length, 1);
  f.acknowledge = true;
  assert.deepEqual(validateAgw(f), []);
});

test("the body keeps node-only keys out of common and empty values out", () => {
  const f = good(true);
  f.common.NODE_NAME = "oops";
  f.ref = " v0.1.0 ";
  const b = buildAgwSetup(f);
  assert.equal(b.common.NODE_NAME, undefined);
  assert.equal(b.common.PGW_GTPU_IP, undefined);
  assert.equal(b.common.TWAG_IP, "203.0.113.50");
  assert.deepEqual(b.nodes.map((n) => n.node), ["a", "b"]);
  assert.equal(b.ref, "v0.1.0");
  assert.equal(b.commit, undefined);
  assert.equal(b.pair?.a.wg_port, 51820);
  assert.equal(b.core, false);
  assert.equal(buildAgwSetup(good()).pair, undefined);
});

test("owner code prefix and claim states", () => {
  assert.equal(agwCodeProblem(""), "");
  assert.equal(agwCodeProblem("eagw-owner1:abc"), "");
  assert.match(agwCodeProblem("eepdg-owner1:abc"), /eagw-owner1:/);
  assert.equal(claimState(true, undefined).tone, "ok");
  assert.equal(claimState(false, undefined).text, "Not Claimed");
  assert.equal(claimState(false, "boom").tone, "err");
});
