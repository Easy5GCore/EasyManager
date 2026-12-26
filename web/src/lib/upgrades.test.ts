// Run: npm --prefix web test. The Upgrades page's offer and warnings.
import assert from "node:assert/strict";
import { test } from "node:test";
import { confirmText, isQuiet, loadText, releasesOf, upgradeOffer, versionOf, type UpProduct } from "./upgrades.ts";

const prod = (o: Partial<UpProduct> = {}): UpProduct => ({
  product: "ims", name: "EasyIMS", owned: true, single: false, load: { sessions: 3, calls: 1, known: true },
  warning: "The switchover drops the IMS registrations and calls in progress; phones register again", releases: ["ims-1.4.0"],
  nodes: [{ node: "a", role: "active", version: "1.3.0" }, { node: "b", role: "standby", version: "1.3.0" }], ...o,
});

test("an upgrade is offered for an owned pair that runs another version", () => {
  const o = upgradeOffer(prod(), "ims-1.4.0", true, false);
  assert.equal(o.can, true);
  assert.match(o.why, /standby first/);
  assert.match(upgradeOffer(prod({ single: true, nodes: [{ node: "a", version: "1.3.0" }] }), "ims-1.4.0", true, false).why, /in place/);
});

test("it is not offered when it cannot run", () => {
  assert.equal(upgradeOffer(prod(), "ims-1.4.0", false, false).can, false);
  assert.equal(upgradeOffer(prod(), "ims-1.4.0", true, true).can, false);
  assert.match(upgradeOffer(prod({ owned: false }), "ims-1.4.0", true, false).why, /own/);
  assert.match(upgradeOffer(prod(), undefined, true, false).why, /Upload or pick/);
  assert.match(upgradeOffer(prod({ nodes: [{ node: "a", version: "1.3.0" }, { node: "b", error: "no answer" }] }), "ims-1.4.0", true, false).why, /Node B cannot be read/);
  assert.match(upgradeOffer(prod({ nodes: [{ node: "a", version: "1.4.0" }, { node: "b", version: "1.4.0" }] }), "ims-1.4.0", true, false).why, /already/);
});

test("the load and the confirm say what the upgrade interrupts", () => {
  assert.equal(loadText({ sessions: 3, calls: 1, known: true }, "ims"), "3 registrations, 1 call");
  assert.equal(loadText({ sessions: 0, calls: 0, known: false }, "core"), "Not known");
  assert.equal(isQuiet({ sessions: 0, calls: 0, known: true }), true);
  assert.equal(isQuiet({ sessions: 0, calls: 0, known: false }), false);
  assert.match(confirmText(prod()), /3 registrations, 1 call are up now/);
  assert.match(confirmText(prod({ load: { sessions: 0, calls: 0, known: true } })), /Nothing is attached now/);
  assert.match(confirmText(prod({ load: { sessions: 0, calls: 0, known: false } })), /cannot be read/);
});

test("release ids", () => {
  assert.equal(versionOf("epdg-1.5.0+easycore.0123456789ab"), "1.5.0+easycore.0123456789ab");
  assert.deepEqual(releasesOf([{ id: "ims-1", product: "ims", version: "1" }, { id: "core-1", product: "core", version: "1" }], "core").map((r) => r.id), ["core-1"]);
});
