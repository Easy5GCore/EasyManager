import assert from "node:assert/strict";
import { test } from "node:test";
import { changedValues, epdgChip, groupFields, kitCommitShort, looksLikeCommit, ownedLetters, secondsLeft, touchesNetwork, type SettingsField } from "./epdg.ts";

const f = (key: string, group: string, network = false): SettingsField => ({ key, group, kind: "text", label: key, help: "", required: false, per_node: false, network, secret: false });

test("the ePDG chip: owned green, partly owned amber, through core blue", () => {
  assert.deepEqual(epdgChip({ state: "owned" }), { text: "Owned", tone: "ok" });
  assert.deepEqual(epdgChip({ state: "partly_owned" }), { text: "Partly Owned", tone: "warn" });
  assert.deepEqual(epdgChip({ state: "through_core" }), { text: "Through Core", tone: "info" });
  assert.deepEqual(epdgChip(undefined), { text: "Through Core", tone: "info" });
  assert.deepEqual(epdgChip({ state: "absent" }), { text: "Through Core", tone: "info" });
});

test("owned nodes are listed a before b", () => {
  assert.deepEqual(ownedLetters({ nodes: [{ letter: "a", owned: false }, { letter: "b", owned: true }] }), ["b"]);
  assert.deepEqual(ownedLetters({ nodes: [{ letter: "b", owned: true }, { letter: "a", owned: true }] }), ["b", "a"]);
  assert.deepEqual(ownedLetters(undefined), []);
});

test("settings are grouped in the file's order and only changes are sent", () => {
  const fields = [f("EPDG_IP", "service"), f("MCC", "plmn"), f("AAA_IP", "service"), f("TRANSIT_IP", "network", true)];
  assert.deepEqual(groupFields(fields).map((g) => [g.group, g.fields.map((x) => x.key)]), [["service", ["EPDG_IP", "AAA_IP"]], ["plmn", ["MCC"]], ["network", ["TRANSIT_IP"]]]);
  const ch = changedValues({ EPDG_IP: "203.0.113.10", MCC: "001" }, { EPDG_IP: "203.0.113.10", MCC: "002", AAA_IP: "203.0.113.11" });
  assert.deepEqual(ch, { MCC: "002", AAA_IP: "203.0.113.11" });
  assert.equal(touchesNetwork(fields, ch), false);
  assert.equal(touchesNetwork(fields, { TRANSIT_IP: "192.0.2.5" }), true);
});

test("small helpers", () => {
  assert.equal(secondsLeft({ seconds_left: 90 }), 90);
  assert.equal(secondsLeft(null), 0);
  assert.equal(looksLikeCommit("a".repeat(40)), true);
  assert.equal(looksLikeCommit("main"), false);
  assert.equal(kitCommitShort("0123456789abcdef0123"), "0123456789ab");
  assert.equal(kitCommitShort(undefined), "—");
});
