import assert from "node:assert/strict";
import { test } from "node:test";
import { confirmHere, confirmWords, errorCode, hostOf, isFinished, jobState, jobStateLabel, jobStateTone, kindMatches, newAddressUrl, normalizeJob, normalizeRef, portOf } from "./osjobs.ts";

test("job states have a label and a tone: green good, red bad", () => {
  assert.equal(jobStateLabel("awaiting_confirm"), "Waiting for Confirm");
  assert.equal(jobStateLabel("succeeded"), "Done");
  assert.equal(jobStateTone("succeeded"), "ok");
  assert.equal(jobStateTone("failed"), "err");
  assert.equal(jobStateTone("awaiting_confirm"), "warn");
  assert.equal(jobStateTone("running"), "info");
  assert.ok(isFinished("reverted") && isFinished("canceled") && isFinished("failed") && isFinished("succeeded"));
  assert.ok(!isFinished("running") && !isFinished("awaiting_confirm") && !isFinished("queued"));
});

test("the ePDG's state words map to the common ones", () => {
  assert.equal(jobState("done"), "succeeded");
  assert.equal(jobState("running"), "running");
  assert.equal(jobState("something else"), "queued");
});

test("a job of EasyManager is read as it is", () => {
  const j = normalizeJob({ id: "j1", kind: "os.firewall", state: "awaiting_confirm", progress: 80, seconds_left: 90, log_tail: ["a", "b"], confirm_on: ["192.0.2.10"] }, 0);
  assert.equal(j.state, "awaiting_confirm");
  assert.equal(j.seconds_left, 90);
  assert.deepEqual(j.log_tail, ["a", "b"]);
  assert.deepEqual(j.confirm_on, ["192.0.2.10"]);
});

test("a job of an ePDG node: its log, and the countdown from the deadline", () => {
  const now = Date.parse("2026-01-01T00:00:00Z");
  const j = normalizeJob({ id: "j2", kind: "os.access", state: "awaiting_confirm", log: ["x"], confirm_deadline: "2026-01-01T00:01:30Z" }, now);
  assert.equal(j.seconds_left, 90);
  assert.deepEqual(j.log_tail, ["x"]);
  const d = normalizeJob({ id: "j3", state: "done", seconds_left: 50 }, now);
  assert.equal(d.state, "succeeded");
  assert.equal(d.seconds_left, 0, "only a job that waits has a countdown");
});

test("the answer of a change names the job and what it waits for", () => {
  const em = normalizeRef({ job_id: "a", kind: "net.mgmt", state: "awaiting_confirm", confirm_required: true, confirm_seconds: 120, confirm_on: ["198.51.100.9"] });
  assert.deepEqual(em, { job_id: "a", kind: "net.mgmt", state: "awaiting_confirm", confirm_required: true, confirm_seconds: 120, confirm_on: ["198.51.100.9"] });
  const ep = normalizeRef({ job_id: "b", state: "awaiting_confirm", confirm_deadline: "2026-01-01T00:00:00Z", window_seconds: 120, confirm_on: "198.51.100.9:8443" }, "os.management");
  assert.equal(ep.confirm_required, true);
  assert.equal(ep.confirm_seconds, 120);
  assert.deepEqual(ep.confirm_on, ["198.51.100.9:8443"]);
  assert.equal(ep.kind, "os.management");
  assert.equal(normalizeRef({ changed: false }).job_id, "");
  assert.equal(normalizeRef({ job_id: "c", state: "done" }).confirm_required, false);
});

test("the confirm countdown counts down from what the server said", () => {
  const j = normalizeJob({ id: "j", state: "awaiting_confirm", seconds_left: 125 }, 0);
  assert.equal(confirmWords(j, 1000, 1000), "Reverting in 2:05");
  assert.equal(confirmWords(j, 1000, 11_000), "Reverting in 1:55");
  assert.equal(confirmWords(j, 1000, 200_000), "Reverting now");
});

test("addresses of a confirm: host, port and the link on the new address", () => {
  assert.equal(hostOf("198.51.100.9:8443"), "198.51.100.9");
  assert.equal(hostOf("198.51.100.9/24"), "198.51.100.9");
  assert.equal(hostOf("[2001:db8::1]:8443"), "2001:db8::1");
  assert.equal(hostOf("2001:db8::1"), "2001:db8::1");
  assert.equal(portOf("198.51.100.9:8443"), "8443");
  assert.equal(portOf("198.51.100.9"), "");
  assert.equal(newAddressUrl("198.51.100.9", "8443"), "https://198.51.100.9:8443/system?tab=network");
  assert.equal(newAddressUrl("198.51.100.9:9443", "8443"), "https://198.51.100.9:9443/system?tab=network");
  assert.equal(newAddressUrl("198.51.100.9", "443"), "https://198.51.100.9/system?tab=network");
  assert.equal(newAddressUrl("2001:db8::1", ""), "https://[2001:db8::1]/system?tab=network");
  assert.ok(confirmHere([], "x"));
  assert.ok(confirmHere(["198.51.100.9:8443"], "198.51.100.9"));
  assert.ok(!confirmHere(["198.51.100.9"], "192.0.2.5"));
});

test("a job's kind belongs to a confirm kind; a call's problem code is read", () => {
  assert.ok(kindMatches("os.access", "access"));
  assert.ok(kindMatches("net.mgmt", "management"));
  assert.ok(kindMatches("os.management", "management"));
  assert.ok(!kindMatches("os.swap", "firewall"));
  assert.equal(errorCode({ code: "os.active" }), "os.active");
  assert.equal(errorCode(new Error("x")), "");
});
