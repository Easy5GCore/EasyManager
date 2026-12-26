import assert from "node:assert/strict";
import { test } from "node:test";
import { managerCaps, managerSwitchCall, NEEDS_CONTROL } from "./clusterwiring.ts";

test("Make Active on a manager node needs cluster.control", () => {
  assert.equal(managerCaps(true).denied, null);
  assert.equal(managerCaps(false).denied, NEEDS_CONTROL);
});

test("Make Active on a manager node calls the pair's switchover once, and not for the active node", async () => {
  let calls = 0;
  const call = managerSwitchCall(
    async () => {
      calls++;
      return { accepted: true, reason: "" };
    },
    (n) => (n === "a" ? "active" : "standby"),
  );
  assert.deepEqual(await call("b"), { accepted: true, reason: "" });
  assert.equal(calls, 1);
  const r = await call("a");
  assert.equal(r.accepted, false);
  assert.equal(calls, 1);
});
