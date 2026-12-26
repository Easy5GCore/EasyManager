import { test } from "node:test";
import assert from "node:assert/strict";
import { bootstrapBody, bootstrapProblem, emptyBootstrapForm, rekeySteps } from "./epdgbootstrap.ts";

const ok = () => {
  const f = emptyBootstrapForm();
  f.a = { loopback: "203.0.113.12", link_ip: "203.0.113.1", upstream_rid: "192.0.2.1", wg_port: "" };
  f.b = { loopback: "203.0.113.13", link_ip: "203.0.113.2", upstream_rid: "192.0.2.1", wg_port: "51821" };
  return f;
};

test("a complete form passes", () => assert.equal(bootstrapProblem(ok()), ""));
test("an empty form says what is missing", () => assert.match(bootstrapProblem(emptyBootstrapForm()), /Node A: Loopback/));
test("two nodes cannot share an address", () => {
  const f = ok();
  f.b.loopback = f.a.loopback;
  assert.match(bootstrapProblem(f), /different loopbacks/);
  const g = ok();
  g.a.link_ip = g.a.loopback;
  assert.match(bootstrapProblem(g), /different addresses/);
});
test("the port is a port", () => {
  const f = ok();
  f.a.wg_port = "70000";
  assert.match(bootstrapProblem(f), /WireGuard Port/);
});
test("the body leaves an empty port out and always confirms", () => {
  const b = bootstrapBody(ok());
  assert.equal(b.confirm, true);
  assert.equal("wg_port" in b.a, false);
  assert.equal(b.b.wg_port, 51821);
});
test("a rekey takes the standby first", () => {
  const rk = rekeySteps.filter((s) => s.call === "rekey").map((s) => s.node);
  assert.deepEqual(rk, ["standby", "active"]);
  assert.equal(rekeySteps[0].call, "recipient");
});
