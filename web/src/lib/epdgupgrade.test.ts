// Run: npm --prefix web test. The pair upgrade's offer and warning, and the wiring of its page.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { normPairUpgrade } from "./epdgnorm.ts";
import { dualUpgradeWarning, singleWarning, switchoverWarning, upgradeOffer, upgradeOutcome } from "./epdgupgrade.ts";

const OLD = "1".repeat(40);
const NEW = "2".repeat(40);
const view = (o: Record<string, unknown> = {}) =>
  normPairUpgrade({ nodes: [{ node: "a", role: "active", commit: OLD }, { node: "b", role: "standby", commit: OLD }], latest: NEW, repo: "github.com/Easy5GCore/EasyCore-ePDG", clients: 12, clients_known: true, up_to_date: false, ...o });

test("the upgrade is offered when a pair that is behind has an active and a standby node", () => {
  const o = upgradeOffer(view(), true);
  assert.equal(o.can, true);
  assert.deepEqual(o.behind, ["a", "b"]);
});

test("the upgrade is not offered when it cannot run", () => {
  assert.equal(upgradeOffer(view(), false).can, false, "needs cluster.control");
  assert.equal(upgradeOffer(undefined, true).can, false);
  assert.match(upgradeOffer(view({ latest: "", latest_error: "github.com could not be reached" }), true).why, /could not be reached/);
  assert.match(upgradeOffer(view({ nodes: [{ node: "a", role: "active", commit: NEW }, { node: "b", role: "standby", commit: NEW }] }), true).why, /latest/);
  assert.match(upgradeOffer(view({ nodes: [{ node: "a", role: "active", commit: OLD }] }), true).why, /both ePDG nodes/);
  assert.match(upgradeOffer(view({ nodes: [{ node: "a", role: "active", commit: OLD }, { node: "b", role: "active", commit: OLD }] }), true).why, /one active and one standby/);
  assert.match(upgradeOffer(view({ nodes: [{ node: "a", role: "active", commit: OLD, dirty: true }, { node: "b", role: "standby", commit: OLD }] }), true).why, /local changes/);
  assert.match(upgradeOffer(view({ nodes: [{ node: "a", error: "down" }, { node: "b", role: "standby", commit: OLD }] }), true).why, /Node A cannot be read/);
  assert.match(upgradeOffer(view({ running_job: 7 }), true).why, /running/);
});

test("the version view reads null lists", () => {
  assert.deepEqual(normPairUpgrade({ nodes: null }).nodes, []);
  assert.equal(upgradeOffer(normPairUpgrade(null), true).can, false);
});

test("the confirm warns that the Wi-Fi Calling tunnels drop, with the live count", () => {
  assert.match(switchoverWarning(12, true), /12 clients are connected now and drop their Wi-Fi Calling tunnels/);
  assert.match(switchoverWarning(1, true), /1 client is connected now and drops/);
  assert.match(switchoverWarning(0, false), /clients connected now drop/);
});

test("the job's outcome is worded", () => {
  assert.equal(upgradeOutcome("succeeded").tone, "ok");
  assert.match(upgradeOutcome("failed", "node A: boom").text, /boom/);
  assert.equal(upgradeOutcome("running").tone, "info");
});

test("the Upgrade page starts the pair upgrade with the latest commit pinned, after a confirm, and follows the job", () => {
  const src = readFileSync(new URL("../components/console/EpdgUpgrade.tsx", import.meta.url), "utf8");
  assert.match(src, /api\.POST\("\/epdg\/upgrade", \{ body: chosen \? \{ release: chosen\.id, confirm: true \} : \{ ref: v!\.latest, expected_commit: v!\.latest, confirm: true \} \}\)/);
  assert.match(src, /confirmDisabled=\{!understood\}/);
  assert.match(src, /useJob\(id\)/);
  const page = readFileSync(new URL("../components/console/EpdgOwned.tsx", import.meta.url), "utf8");
  assert.match(page, /\{nodes\.length >= 1 && <PairUpgrade \/>\}/);
});

test("a single node is upgraded in place: offered with one node, with the outage warning", () => {
  const one = (o: Record<string, unknown> = {}) => view({ single: true, nodes: [{ node: "a", role: "single", commit: OLD }], ...o });
  const o = upgradeOffer(one(), true);
  assert.equal(o.can, true);
  assert.match(o.why, /in place/);
  assert.match(upgradeOffer(one({ nodes: [{ node: "a", role: "single", commit: NEW }] }), true).why, /node runs the latest/);
  assert.match(upgradeOffer(one({ nodes: [] }), true).why, /own the ePDG node/);
  assert.equal(upgradeOffer(view({ single: false, nodes: [{ node: "a", role: "single", commit: OLD }] }), true).can, false, "a pair with one claimed node is not a single node");
  assert.match(singleWarning(12, true), /Single Node: Wi-Fi Calling is down during the upgrade\. 12 clients are connected now/);
  assert.match(upgradeOutcome("succeeded", undefined, true).text, /The node is upgraded/);
  const src = readFileSync(new URL("../components/console/EpdgUpgrade.tsx", import.meta.url), "utf8");
  assert.match(src, /singleWarning\(v\?\.clients \?\? 0/);
});

test("a dual-active pair's confirm says buckets move in turn, not a whole switchover", () => {
  const t = dualUpgradeWarning(3, true);
  assert.match(t, /each node in turn/);
  assert.match(t, /3 clients are connected now/);
  assert.doesNotMatch(t, /drop their Wi-Fi Calling tunnels when the standby takes over/);
});
