import assert from "node:assert/strict";
import { test } from "node:test";
import { diagTargets, partTone, prefixOf } from "./diagtargets.ts";
import type { NodeRow } from "./fleet.ts";

const row = (kind: string, letter: string, role: string) =>
  ({
    key: `${kind}-${letter}`,
    kind,
    letter,
    role,
    title: `${kind} ${letter}`,
  }) as unknown as NodeRow;

test("reaches an active product node through the forwarder", () => {
  assert.equal(
    prefixOf(row("core", "a", "active")),
    "/api/v1/products/core-a/api/v1",
  );
});
test("reaches a standby through the standby scope", () => {
  assert.equal(
    prefixOf(row("ims", "b", "standby")),
    "/api/v1/standby/ims/b/api/v1",
  );
});
test("reaches an ePDG node through its node client, active or not", () => {
  assert.equal(prefixOf(row("epdg", "b", "standby")), "/api/v1/epdg/b/api/v1");
});
test("lists EasyManager first", () => {
  const t = diagTargets([row("dns", "a", "active")]);
  assert.deepEqual(
    t.map((x) => x.key),
    ["manager", "dns-a"],
  );
  assert.equal(t[0].prefix, "/api/v1");
});
test("tones the parts", () => {
  assert.deepEqual(
    [partTone("ok"), partTone("failed"), partTone("skipped")],
    ["ok", "err", "neutral"],
  );
});
