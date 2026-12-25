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

test("the groups cover the certificate", () => {
  assert.deepEqual(systemHistoryGroups.map((g) => g.key), ["tls"]);
});
