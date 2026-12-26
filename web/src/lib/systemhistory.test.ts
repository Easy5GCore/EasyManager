// Run: npm --prefix web test. The System page's history words.
import { test } from "node:test";
import assert from "node:assert/strict";
import { describeSystemChange, systemHistoryGroups } from "./systemhistory.ts";

test("certificate changes are worded", () => {
  assert.deepEqual(describeSystemChange({ action: "tls.issue", details: { dns_names: ["manager.example.net"], ips: ["192.0.2.5"] } }), {
    what: "Issued a certificate from the EasyManager CA",
    detail: "manager.example.net, 192.0.2.5",
  });
  assert.deepEqual(describeSystemChange({ action: "tls.upload", details: { subject: "CN=manager" } }), {
    what: "Installed an uploaded certificate",
    detail: "CN=manager",
  });
  assert.deepEqual(describeSystemChange({ action: "other", target_id: "7" }), { what: "other", detail: "7" });
});

test("the groups cover the network and the certificate", () => {
  assert.deepEqual(systemHistoryGroups.map((g) => g.key), ["network", "tls"]);
});

test("network changes are worded", () => {
  assert.deepEqual(
    describeSystemChange({ action: "network.save", details: { mode: "l3", transit_interface: "ens19", transit_address: "198.51.100.2/24", service_address: "203.0.113.30/32" } }),
    { what: "Saved the network settings", detail: "l3, ens19, 198.51.100.2/24, 203.0.113.30/32" },
  );
  assert.equal(describeSystemChange({ action: "network.apply", target_id: "ab12" }).what, "Applied the network (with an automatic revert)");
  assert.equal(describeSystemChange({ action: "network.confirm" }).what, "Kept the applied network");
  assert.equal(describeSystemChange({ action: "network.revert" }).what, "Reverted the network");
});
