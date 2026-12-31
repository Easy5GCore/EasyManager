import assert from "node:assert/strict";
import { test } from "node:test";
import { codeProblem, openWords, ownerChip, ownershipOf } from "./ownership.ts";
import type { FleetViewLike } from "./fleet.ts";

const v = {
  adopted: true,
  pairs: [],
  live: { ok: true, failures: 0, interval_seconds: 10 },
  manager: { hostname: "m", management: "192.0.2.50", version: "1" },
  ownership: [
    { product: "core", state: "owned", label: "Owned", record_ok: true },
    { product: "ims", state: "owned", label: "Owned", record_ok: false, record_error: "refused" },
    { product: "epdg", state: "through_core", label: "Through Core", record_ok: false },
    { product: "dns", state: "through_core", label: "Owned Through the Core", record_ok: false },
  ],
} as FleetViewLike;

test("the chips say who owns what", () => {
  assert.deepEqual(ownerChip(ownershipOf(v, "core")), { text: "Ownership: Owned", tone: "ok", why: ownerChip(ownershipOf(v, "core")).why });
  assert.equal(ownerChip(ownershipOf(v, "ims")).tone, "warn");
  assert.equal(ownerChip(ownershipOf(v, "ims")).why, "refused");
  assert.equal(ownerChip(ownershipOf(v, "epdg")).text, "Ownership: Through Core");
  assert.equal(ownerChip(ownershipOf(v, "dns")).text, "Ownership: Owned Through the Core");
  // Taken over from the core: EasyManager owns EasyDNS itself, green Owned.
  const claimed = { product: "dns", state: "owned", label: "Owned", record_ok: true };
  assert.deepEqual(ownerChip(claimed), { text: "Ownership: Owned", tone: "ok", why: ownerChip(claimed).why });
  assert.match(ownerChip(ownershipOf(v, "dns")).why, /take it over/i);
  assert.equal(ownerChip({ product: "ims", state: "not_owned", label: "Not Owned", record_ok: false }).text, "Ownership: Not Owned");
  assert.equal(ownerChip({ product: "ims", state: "absent", label: "Not Set Up", record_ok: false }).text, "Ownership: Not Set Up");
  assert.equal(ownerChip(undefined).tone, "neutral");
});

test("the ePDG chip says partly owned when one node is claimed", () => {
  const c = ownerChip({ product: "epdg", state: "partly_owned", label: "Partly Owned", record_ok: false });
  assert.equal(c.text, "Ownership: Partly Owned");
  assert.equal(c.tone, "warn");
  assert.equal(ownerChip({ product: "epdg", state: "owned", label: "Owned", record_ok: true }).tone, "ok");
});

test("a pasted code is checked against its product", () => {
  assert.equal(codeProblem("core", ""), "");
  assert.equal(codeProblem("core", " eo5gs-owner1:abc\n def "), "");
  assert.match(codeProblem("core", "eims-owner1:abc"), /starts with eo5gs-owner1:/);
  assert.equal(codeProblem("agw", "eagw-owner1:abc"), "");
  assert.match(codeProblem("agw", "eepdg-owner1:abc"), /starts with eagw-owner1:/);
  assert.match(codeProblem("ims", "eo5gs-owner1:abc"), /starts with eims-owner1:/);
  assert.match(codeProblem("epdg", "eims-owner1:abc"), /starts with eepdg-owner1:/);
  assert.equal(codeProblem("epdg", "eepdg-owner1:abc"), "");
});

test("open says whether it signs you in", () => {
  assert.match(openWords(ownershipOf(v, "core")), /one-time/);
  assert.match(openWords(undefined), /does not own/);
});
