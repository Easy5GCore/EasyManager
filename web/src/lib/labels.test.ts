// Run: npm --prefix web test. Human words for raw identifiers.
import { test } from "node:test";
import assert from "node:assert/strict";
import { actorLabel, routeOrigin } from "./labels.ts";

test("actors keep their names", () => {
  assert.equal(actorLabel("admin"), "admin");
  assert.equal(actorLabel("system"), "system");
  assert.equal(actorLabel(""), "");
  assert.equal(actorLabel(undefined), "");
});

test("route origins are words", () => {
  assert.equal(routeOrigin("ospf").label, "OSPF");
  assert.equal(routeOrigin("bgp").label, "BGP");
  assert.equal(routeOrigin("kernel").label, "Connected");
  assert.equal(routeOrigin("connected").label, "Connected");
  assert.equal(routeOrigin("static").label, "Static");
  assert.equal(routeOrigin("ra").label, "Router advertisement");
  assert.match(routeOrigin("kernel").tip, /"kernel"/);
  assert.equal(routeOrigin("kernel", "frr").label, "Kernel");
  assert.equal(routeOrigin("connected", "frr").label, "Connected");
  assert.equal(routeOrigin("ospf", "frr").label, "OSPF");
  assert.equal(routeOrigin("mrt").label, "Mrt");
  assert.equal(routeOrigin("").label, "—");
});
