import { test } from "node:test";
import assert from "node:assert/strict";
import { applyOrder, applySequential, applyStack, type ApplyNode } from "./epdgapply.ts";

test("apply order: the standby first, then the active node", () => {
  assert.deepEqual(applyOrder(["a", "b"], "a"), ["b", "a"]);
  assert.deepEqual(applyOrder(["a", "b"], "b"), ["a", "b"]);
  assert.deepEqual(applyOrder(["a"], "a"), ["a"]);
  assert.deepEqual(applyOrder(["a", "b"], undefined), ["a", "b"]);
});

test("only the ePDG's own file in dual-active is applied one node at a time", () => {
  assert.equal(applySequential("epdg", true), true);
  assert.equal(applySequential("aaa", true), false);
  assert.equal(applySequential("epdg", false), false);
});

function rig(fail?: ApplyNode) {
  const log: string[] = [];
  return {
    log,
    deps: {
      post: async (n: ApplyNode) => {
        log.push(`post ${n}`);
        return `j${n}`;
      },
      wait: async (n: ApplyNode) => {
        log.push(`wait ${n}`);
        return n === fail ? { state: "failed" as const, error: "drain refused" } : { state: "done" as const };
      },
    },
  };
}

test("dual-active: the second node starts only after the first one's job ended", async () => {
  const r = rig();
  const jobs = await applyStack(["a", "b"], "a", true, r.deps);
  assert.deepEqual(r.log, ["post b", "wait b", "post a", "wait a"]);
  assert.deepEqual(jobs, [{ node: "b", id: "jb" }, { node: "a", id: "ja" }]);
});

test("dual-active: a failed job stops the apply before the other node", async () => {
  const r = rig("b");
  await assert.rejects(applyStack(["a", "b"], "a", true, r.deps), /Node B: the apply failed \(drain refused\); the other node was not changed/);
  assert.deepEqual(r.log, ["post b", "wait b"]);
});

test("active-standby: both jobs start without waiting", async () => {
  const r = rig();
  await applyStack(["a", "b"], "b", false, r.deps);
  assert.deepEqual(r.log, ["post a", "post b"]);
});
