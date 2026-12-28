import assert from "node:assert/strict";
import { test } from "node:test";
import { changes, DEFAULTS, deviationView, normBalance, preview, problems, split } from "./epdgbalance.ts";

test("split matches the kit", () => {
  assert.equal(split(4, 50, 50).join(" "), "a b a b");
  assert.equal(split(4, 75, 25).join(" "), "a b a a");
  assert.equal(split(4, 0, 100).join(" "), "b b b b");
  assert.equal(split(4, 100, 0).join(" "), "a a a a");
  assert.equal(split(4, 1, 99).join(" "), "a b b b");
  assert.equal(split(6, 50, 50).join(" "), "a b a b a b");
});

test("preview counts the buckets and honours full overrides", () => {
  const b = ["192.0.2.30", "192.0.2.31", "192.0.2.32", "192.0.2.33"];
  const p = preview({ ...DEFAULTS, weight_a: 75, weight_b: 25 }, b);
  assert.deepEqual([p.a, p.b, p.pctA, p.pctB, p.overridden], [3, 1, 75, 25, false]);
  const o = preview({ ...DEFAULTS, preferred: { [b[0]]: "b", [b[1]]: "b", [b[2]]: "b", [b[3]]: "a" } }, b);
  assert.deepEqual([o.a, o.b, o.overridden], [1, 3, true]);
  const partial = preview({ ...DEFAULTS, preferred: { [b[0]]: "b" } }, b);
  assert.equal(partial.overridden, false);
});

test("problems mirror the kit's checks", () => {
  const b = ["192.0.2.30", "192.0.2.31"];
  assert.deepEqual(problems(DEFAULTS, b), []);
  assert.match(problems({ ...DEFAULTS, weight_a: 0, weight_b: 0 }, b)[0], /both be 0/);
  assert.match(problems({ ...DEFAULTS, weight_a: 101 }, b)[0], /0 to 100/);
  assert.match(problems({ ...DEFAULTS, hold_down_min: 0 }, b)[0], /Hold-Down/);
  assert.match(problems({ ...DEFAULTS, preferred: { [b[0]]: "a" } }, b)[0], /every bucket/);
});

test("changes list only what differs", () => {
  const b = ["192.0.2.30"];
  assert.deepEqual(changes(DEFAULTS, DEFAULTS, b), []);
  assert.deepEqual(changes(DEFAULTS, { ...DEFAULTS, weight_a: 70, hold_down_min: 120, auto_handback: false }, b), ["Weight Node A: 50 to 70", "Auto Hand-Back: On to Off", "Hold-Down: 10 Minutes to 2 Hours"]);
});

test("normBalance fills gaps and drops bad overrides", () => {
  const v = normBalance({ supported: true, buckets: ["192.0.2.30", 5], settings: { weight_a: 70, preferred: { "192.0.2.30": "x" } } });
  assert.equal(v.buckets.length, 1);
  assert.equal(v.settings.weight_a, 70);
  assert.equal(v.settings.weight_b, 50);
  assert.deepEqual(v.settings.preferred, {});
  assert.equal(normBalance(null).supported, false);
});

test("deviationView tones", () => {
  assert.equal(deviationView(2).tone, "ok");
  assert.equal(deviationView(15).tone, "warn");
  assert.equal(deviationView(40).tone, "err");
});
