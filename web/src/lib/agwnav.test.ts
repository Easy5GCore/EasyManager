import assert from "node:assert/strict";
import { test } from "node:test";
import { AGW_ITEMS, AGW_MANIFEST, agwPageFor, agwRoute } from "./agwnav.ts";
import { flatItems, itemFor, parseManifest } from "./console.ts";

test("is in the products' shape and keeps the agreed sections", () => {
  assert.notEqual(parseManifest(JSON.parse(JSON.stringify(AGW_MANIFEST))), null);
  assert.deepEqual(AGW_MANIFEST.sections.map((s) => [s.title, s.items.map((i) => i.label)]), [
    ["Monitoring", ["Overview", "Sessions", "Access Points", "Authentication", "Tunnels", "Data Plane", "History", "Logs"]],
    ["Configuration", ["Gateway Settings", "Access Mode", "SSIDs and Policy", "AP Secrets", "RadSec", "Tunnels", "Passpoint Profiles", "Managed Files", "Site Settings", "Certificates"]],
    ["System", ["Services", "Backups", "High Availability", "Upgrade"]],
    ["Operating System", ["Host Name and Time", "Updates and Power", "Storage", "SSH Access", "Firewall", "Management Network", "Log Destinations"]],
    ["Related", ["STa (ePDG AAA Settings)", "TWAG (Packet Core)"]],
  ]);
});

test("resolves every item to one route and one page", () => {
  const items = flatItems(AGW_MANIFEST.sections);
  assert.equal(items.length, AGW_ITEMS.length);
  const routes = new Set<string>();
  for (const i of items) {
    assert.ok(agwPageFor(i.path), i.path);
    assert.equal(itemFor(AGW_MANIFEST.sections, i.path), i);
    const r = i.to ?? agwRoute(i.path);
    assert.match(r, /^\/c\/[a-z]+/);
    routes.add(r);
  }
  assert.equal(routes.size, items.length);
  assert.equal(agwRoute("/"), "/c/agw");
  assert.equal(agwRoute("/sessions"), "/c/agw/sessions");
  assert.equal(agwRoute("/related/sta"), "/c/epdg/aaa-settings");
  assert.equal(agwRoute("/related/twag"), "/c/agw/related/twag");
  assert.equal(agwPageFor("/sessions/")?.key, "sessions");
  assert.equal(agwPageFor("/nope"), undefined);
});

test("every item explains itself", () => {
  for (const i of AGW_ITEMS) assert.ok(i.description.length > 20, i.key);
});
