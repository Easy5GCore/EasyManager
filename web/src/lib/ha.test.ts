import assert from "node:assert/strict";
import { test } from "node:test";
import {
  checkPairForm,
  emptyPairForm,
  ipv4,
  joinCodeWords,
  kindWords,
  nodeLabel,
  normalizeCode,
  pairBody,
  pairFormFrom,
  progressWords,
  roleTone,
  roleWords,
  standbyWords,
  switchover,
  type HADefaults,
  type HAProgress,
  type HAStatus,
  type PairForm,
} from "./ha.ts";

const defaults: HADefaults = {
  hostname: "manager-a",
  management: "192.0.2.20",
  transit: "198.51.100.2",
  transit_network: "198.51.100.0/24",
  service: "203.0.113.30",
  link: "169.254.59.1",
  peer_link: "169.254.59.2",
  upstream: "198.51.100.1",
  web_port: 8443,
  l3: true,
};

const good: PairForm = {
  ...pairFormFrom(defaults),
  peerAddress: "192.0.2.21",
  code: "abcde-fghij-klmno-pqrst",
  ownLoopback: "203.0.113.31",
  peerTransit: "198.51.100.3",
  peerLoopback: "203.0.113.32",
  ownTransit: "198.51.100.2",
};

test("the form starts from the node's own suggestions", () => {
  const f = pairFormFrom(defaults);
  assert.equal(f.ownManagement, "192.0.2.20");
  assert.equal(f.ownLink, "169.254.59.1");
  assert.equal(f.peerLink, "169.254.59.2");
  assert.equal(f.upstream, "198.51.100.1");
  assert.deepEqual(pairFormFrom(undefined), emptyPairForm);
});

test("a complete form has no errors and becomes the request body", () => {
  assert.deepEqual(checkPairForm(good, defaults), {});
  const b = pairBody({ ...good, peerPort: "9443" });
  assert.equal(b.code, "ABCDEFGHIJKLMNOPQRST");
  assert.equal(b.peer_port, 9443);
  assert.equal(b.own_loopback, "203.0.113.31");
  assert.equal(pairBody({ ...good, ownLink: "" }).own_link, undefined);
});

test("each rule has its message", () => {
  const err = (patch: Partial<PairForm>) => checkPairForm({ ...good, ...patch }, defaults);
  assert.match(err({ peerAddress: "" }).peerAddress ?? "", /Enter the new node/);
  assert.match(err({ peerAddress: "nope" }).peerAddress ?? "", /IPv4/);
  assert.match(err({ peerAddress: "192.0.2.20" }).peerAddress ?? "", /own management/);
  assert.match(err({ code: "ABC" }).code ?? "", /20 letters/);
  assert.match(err({ code: "ABCDE-FGHIJ-KLMNO-PQRS1" }).code ?? "", /2 to 7/);
  assert.match(err({ ownLoopback: "203.0.113.30" }).ownLoopback ?? "", /service/);
  assert.match(err({ peerLoopback: "203.0.113.31" }).peerLoopback ?? "", /different loopbacks/);
  assert.match(err({ peerTransit: "198.51.100.2" }).peerTransit ?? "", /different transit/);
  assert.match(err({ peerTransit: "198.51.101.3" }).peerTransit ?? "", /same transit network/);
  assert.match(err({ peerLink: "169.254.59.1" }).peerLink ?? "", /different pair-link/);
  assert.match(err({ upstream: "198.51.100.3" }).upstream ?? "", /another router/);
  assert.match(err({ peerPort: "x" }).peerPort ?? "", /port/);
});

test("ipv4 and the join code", () => {
  assert.ok(ipv4("192.0.2.1") && !ipv4("192.0.2.256") && !ipv4("192.0.2") && !ipv4("01.0.2.1"));
  assert.equal(normalizeCode(" abcd-efgh 2345 "), "ABCDEFGH2345");
});

test("roles in words and colours", () => {
  assert.equal(roleTone("active"), "ok");
  assert.equal(roleTone("standby"), "info");
  assert.equal(roleTone("fault"), "err");
  assert.equal(roleTone("promoting"), "warn");
  assert.equal(roleTone("single"), "neutral");
  assert.equal(roleWords("standby"), "Standby");
  assert.equal(roleWords("unknown"), "Not Heard");
  assert.equal(nodeLabel({ id: "b", hostname: "manager-b" } as never), "Node B (manager-b)");
  assert.equal(kindWords("pair"), "Adding the Second Node");
});

const progress = (state: string, steps: [string, string][]): HAProgress =>
  ({ id: "x", kind: "pair", title: "t", state, steps: steps.map(([name, st]) => ({ name, state: st })), log: [], started: "", updated: "" }) as unknown as HAProgress;

test("progress is told step by step", () => {
  assert.equal(progressWords(undefined).tone, "neutral");
  const run = progressWords(progress("running", [["Check", "done"], ["Network", "running"], ["Database", "pending"]]));
  assert.equal(run.text, "Step 2 of 3: Network");
  assert.equal(run.done, 1);
  assert.equal(run.tone, "info");
  const fail = progressWords(progress("failed", [["Check", "done"], ["Network", "failed"]]));
  assert.match(fail.text, /Failed at Step 2 of 2: Network/);
  assert.equal(fail.tone, "err");
  assert.equal(progressWords(progress("done", [["a", "done"], ["b", "done"]])).text, "Finished: 2 of 2 Steps");
});

const status = (patch: Partial<HAStatus>): HAStatus =>
  ({
    paired: true,
    role: "active",
    maintenance: false,
    peer_lost: false,
    nodes: [
      { id: "a", self: true, role: "active" },
      { id: "b", self: false, role: "standby" },
    ],
    ...patch,
  }) as unknown as HAStatus;

test("Make Active is offered only from the active node with a heard, healthy standby", () => {
  assert.deepEqual(switchover(status({})), { allowed: true, why: "" });
  assert.match(switchover(status({ paired: false })).why, /not part of a pair/);
  assert.match(switchover(status({ role: "standby" })).why, /open the active node/);
  assert.match(switchover(status({ maintenance: true })).why, /maintenance/);
  assert.match(switchover(status({ peer_lost: true })).why, /not heard/);
  assert.match(
    switchover(status({ nodes: [{ id: "a", self: true, role: "active" }, { id: "b", self: false, role: "fault" }] as never })).why,
    /fault/,
  );
});

test("the join code counts down", () => {
  const now = Date.parse("2026-12-26T12:00:00Z");
  assert.equal(joinCodeWords({ active: false, attempts: 0 } as never, now).text, "No Join Code");
  assert.equal(joinCodeWords({ active: true, expires: "2026-12-26T12:14:05Z", attempts: 0 } as never, now).text, "Join Code Valid for 14 min 05 s");
  assert.equal(joinCodeWords({ active: true, expires: "2026-12-26T11:59:00Z", attempts: 0 } as never, now).tone, "err");
});

test("the standby page says where the active node is", () => {
  assert.match(standbyWords({ role: "standby", peer_management: "192.0.2.20" }), /active node at 192\.0\.2\.20/);
  assert.match(standbyWords({ role: "fault" }), /fault/);
});
