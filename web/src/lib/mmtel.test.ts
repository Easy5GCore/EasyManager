import assert from "node:assert/strict";
import { test } from "node:test";
import { MMTEL_PATH, jobOutcome, rollbackOffer, tagOptions, upgradeOffer, withMMTel, type MMTelRead } from "./mmtel.ts";

const C1 = "a".repeat(40);
const C2 = "b".repeat(40);
const node = (n: string, role: string, o = {}) => ({
  node: n, role, service: "active", installed: { tag: "v0.1.0", commit: C1, schema: 1 }, previous: { tag: "v0.0.9", commit: "c".repeat(40), schema: 1 }, running: { version: "v0.1.0", commit: C1 }, ...o,
});
const view = (o: Partial<MMTelRead> = {}): MMTelRead => ({
  nodes: [node("a", "active"), node("b", "standby")], single: false,
  tags: { tags: [{ tag: "v0.1.1", commit: C2, schema: 1, compatible: true }, { tag: "v0.2.0", commit: C2, schema: 2, compatible: false }] }, ...o,
});

test("adds the page once, to the System section when there is one", () => {
  const own = [{ id: "monitoring", title: "Monitoring", items: [{ path: "/", label: "Overview" }] }, { id: "system", title: "System", items: [{ path: "/s", label: "S" }] }];
  const out = withMMTel(own);
  assert.equal(out.length, 2);
  assert.equal(out[1].items.at(-1)?.path, MMTEL_PATH);
  assert.equal(withMMTel(out), out);
  assert.equal(withMMTel([own[0]]).length, 2);
  assert.equal(own[1].items.length, 1);
});

test("the picker lists incompatible tags disabled with the reason", () => {
  const o = tagOptions(view());
  assert.equal(o[0].disabled, false);
  assert.equal(o[1].disabled, true);
  assert.match(o[1].label, /Needs EasyIMS Upgrade/);
  assert.deepEqual(tagOptions(view({ tags: null })), []);
});

test("offers the upgrade only for a compatible tag the nodes do not run, to a user who may", () => {
  assert.equal(upgradeOffer(view(), "v0.1.1", true).can, true);
  assert.equal(upgradeOffer(view(), "v0.2.0", true).can, false);
  assert.equal(upgradeOffer(view(), "", true).can, false);
  assert.equal(upgradeOffer(view(), "v0.1.1", false).can, false);
  const same = view({ nodes: [node("a", "active", { running: { version: "x", commit: C2 } }), node("b", "standby", { running: { version: "x", commit: C2 } })] });
  assert.match(upgradeOffer(same, "v0.1.1", true).why, /already/);
});

test("refuses while a node is unreadable, busy or the roles are wrong", () => {
  assert.equal(upgradeOffer(view({ nodes: [node("a", "active"), node("b", "standby", { error: "down" })] }), "v0.1.1", true).can, false);
  assert.match(upgradeOffer(view({ running_job: 4 }), "v0.1.1", true).why, /running/);
  assert.match(upgradeOffer(view({ nodes: [node("a", "active", { job: { id: "1", kind: "k", state: "running" } }), node("b", "standby")] }), "v0.1.1", true).why, /Node A/);
  assert.match(upgradeOffer(view({ nodes: [node("a", "active"), node("b", "active")] }), "v0.1.1", true).why, /one active and one standby/);
  assert.equal(upgradeOffer(view({ single: true, nodes: [node("a", "single")] }), "v0.1.1", true).can, true);
});

test("the rollback needs a previous build on every node", () => {
  assert.equal(rollbackOffer(view(), true).can, true);
  assert.match(rollbackOffer(view({ nodes: [node("a", "active"), node("b", "standby", { previous: null })] }), true).why, /Node B/);
  assert.equal(rollbackOffer(view(), false).can, false);
});

test("words the outcome", () => {
  assert.equal(jobOutcome("succeeded", "", true).tone, "ok");
  assert.match(jobOutcome("failed", "go build failed", false).text, /go build failed/);
  assert.equal(jobOutcome("running", "", false).tone, "info");
});
