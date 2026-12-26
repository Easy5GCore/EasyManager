import assert from "node:assert/strict";
import { test } from "node:test";
import { restartBody, serviceTone, uptimeText } from "./standby.ts";

test("uptime reads in the largest two units", () => {
  assert.equal(uptimeText(7 * 60), "7 min");
  assert.equal(uptimeText(5 * 3600 + 12 * 60), "5 h 12 min");
  assert.equal(uptimeText(3 * 86400 + 4 * 3600), "3 d 4 h");
  assert.equal(uptimeText(undefined), "unknown");
  assert.equal(uptimeText(-1), "unknown");
});

test("service tone", () => {
  assert.equal(serviceTone({ active_state: "active", sub_state: "running" }), "ok");
  assert.equal(serviceTone({ active_state: "failed", sub_state: "failed" }), "err");
  assert.equal(serviceTone({ active_state: "inactive", sub_state: "dead" }), "neutral");
});

test("a standby only restarts", () => {
  assert.deepEqual(restartBody("after a TLS change"), { action: "restart", reason: "after a TLS change" });
  assert.equal(restartBody("x".repeat(600)).reason.length, 512);
});
