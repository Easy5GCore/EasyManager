import { test } from "node:test";
import assert from "node:assert/strict";
import { isCommit, twagProblem, upgradeOrder, upgradeProblem } from "./agwsystem.ts";

test("commit check", () => {
  assert.ok(isCommit("a".repeat(40)));
  assert.ok(!isCommit("abc"));
  assert.ok(!isCommit("A".repeat(40)));
  assert.equal(upgradeProblem("main", "a".repeat(40)), "");
  assert.notEqual(upgradeProblem("", "x"), "");
});

test("order", () => {
  assert.equal(upgradeOrder(true).length, 3);
  assert.equal(upgradeOrder(false).length, 4);
});

test("twag", () => {
  assert.match(twagProblem({ adopted: false, enabled: false, missing: [], wifi_dnn: false }), /own/);
  assert.equal(twagProblem({ adopted: true, enabled: true, missing: [], wifi_dnn: true }), "");
  assert.match(twagProblem({ adopted: true, enabled: true, missing: ["192.0.2.1"], wifi_dnn: true }), /192\.0\.2\.1/);
});
