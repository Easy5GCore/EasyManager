import assert from "node:assert/strict";
import { test } from "node:test";
import { ACCESS_MODES, accessModeLabel, bytesWords, daysTone, effectiveAccessMode, maskSecret, percent, rate, roleTone, splitList, stateTone, titleWord } from "./agwdata.ts";

test("names the three access modes and explains each", () => {
  assert.deepEqual(ACCESS_MODES.map((m) => m.value), ["auth_only", "tunnel", "vlan"]);
  for (const m of ACCESS_MODES) assert.ok(m.hint.length > 40);
  assert.equal(accessModeLabel("auth_only"), "Authentication Only");
  assert.equal(accessModeLabel(""), "Default");
  assert.equal(accessModeLabel(undefined), "Default");
});

test("picks the access mode the daemon would", () => {
  assert.equal(effectiveAccessMode("vlan", "tunnel", "auth_only"), "vlan");
  assert.equal(effectiveAccessMode("", "tunnel", "auth_only"), "tunnel");
  assert.equal(effectiveAccessMode(undefined, "", "vlan"), "vlan");
  assert.equal(effectiveAccessMode("bogus", "", ""), "auth_only");
});

test("colours states and roles", () => {
  assert.equal(stateTone("ok"), "ok");
  assert.equal(stateTone("healthy"), "ok");
  assert.equal(stateTone("degraded"), "warn");
  assert.equal(stateTone("down"), "err");
  assert.equal(stateTone("closed"), "err");
  assert.equal(stateTone(undefined), "neutral");
  assert.equal(roleTone("active"), "ok");
  assert.equal(roleTone("standby"), "info");
  assert.equal(roleTone("fault"), "warn");
  assert.equal(daysTone(3), "err");
  assert.equal(daysTone(20), "warn");
  assert.equal(daysTone(90), "ok");
  assert.equal(daysTone(null), "neutral");
});

test("words and numbers", () => {
  assert.equal(titleWord("aaa_rejected"), "AAA Rejected");
  assert.equal(titleWord("s2a create"), "S2a Create");
  assert.equal(titleWord("context_not_found"), "Context Not Found");
  assert.equal(rate(10, 20, 5), 2);
  assert.equal(rate(20, 10, 5), 0);
  assert.equal(rate(undefined, 10, 5), 0);
  assert.equal(percent(1, 3), "33.3%");
  assert.equal(percent(1, 0), "—");
  assert.equal(bytesWords(512), "512 B");
  assert.equal(bytesWords(1536), "1.5 KiB");
  assert.deepEqual(splitList("a, b\nc  d,,"), ["a", "b", "c", "d"]);
  assert.equal(maskSecret(true), "••••••••");
  assert.equal(maskSecret(false), "Not Set");
});

test("the serving node and the sessions by mode", async () => {
  const { servingNode, byModeRows } = await import("./agwdata.ts");
  assert.equal(servingNode({ nodes: [{ node: "a", ok: false }, { node: "b", ok: true }], active: "a" }, ["a", "b"]), "a");
  assert.equal(servingNode({ nodes: [{ node: "a", ok: false }, { node: "b", ok: true }] }, ["a", "b"]), "b");
  assert.equal(servingNode({ nodes: [], active: "b" }, ["a"]), "a");
  assert.equal(servingNode(undefined, []), undefined);
  assert.deepEqual(byModeRows({ tunnel: 2 }).map((r) => [r.mode, r.count]), [["auth_only", 0], ["tunnel", 2], ["vlan", 0]]);
});
