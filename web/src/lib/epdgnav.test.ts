import assert from "node:assert/strict";
import { test } from "node:test";
import { EPDG_ITEMS, EPDG_MANIFEST, epdgPageFor, epdgRoute, legacyEpdgPath } from "./epdgnav.ts";
import { flatItems, itemFor, parseManifest } from "./console.ts";

test("is in the products' shape and keeps the agreed sections", () => {
    assert.notEqual(parseManifest(JSON.parse(JSON.stringify(EPDG_MANIFEST))), null);
    assert.deepEqual(EPDG_MANIFEST.sections.map((s) => [s.title, s.items.map((i) => i.label)]), [
      ["Monitoring", ["Overview", "Subscribers", "Sessions", "Data Plane", "Buckets", "Load Balancing", "History", "Logs"]],
      ["Configuration", ["ePDG Settings", "AAA Settings", "Managed Files", "Site Settings", "Certificates"]],
      ["System", ["Services", "Backups", "High Availability", "Upgrade"]],
      ["Operating System", ["Host Name and Time", "Updates and Power", "Storage", "SSH Access", "Firewall", "Management Network", "Log Destinations"]],
      ["Related", ["Pair (Packet Core)", "Wi-Fi Calling (IMS)"]],
    ]);
});
test("resolves every item to a route and a page", () => {
    const items = flatItems(EPDG_MANIFEST.sections);
    assert.equal(items.length, EPDG_ITEMS.length);
    const routes = new Set<string>();
    for (const i of items) {
      assert.ok(epdgPageFor(i.path));
      assert.equal(itemFor(EPDG_MANIFEST.sections, i.path), i);
      const r = i.to ?? epdgRoute(i.path);
      assert.match(r, /^\/c\/[a-z]+/);
      routes.add(r);
    }
    assert.equal(routes.size, items.length);
    assert.equal(epdgRoute("/"), "/c/epdg");
    assert.equal(epdgRoute("/related/pair"), "/c/core/ha");
    assert.equal(epdgRoute("/related/wifi"), "/c/ims/wifi");
    assert.equal(epdgRoute("/subscribers"), "/c/epdg/subscribers");
});
test("redirects every old tab URL", () => {
    const old: Record<string, string> = {
      subscribers: "/c/epdg/subscribers", sessions: "/c/epdg/sessions", dataplane: "/c/epdg/data-plane",
      config: "/c/epdg/epdg-settings", settings: "/c/epdg/site-settings", host: "/c/epdg/site-settings",
      services: "/c/epdg/services", logs: "/c/epdg/logs", backups: "/c/epdg/backups", ha: "/c/epdg/ha",
      certs: "/c/epdg/certificates", upgrade: "/c/epdg/upgrade",
    };
    for (const [tab, to] of Object.entries(old)) assert.equal(legacyEpdgPath(tab), to);
    assert.equal(epdgRoute(epdgPageFor("/related/pair")!.path), "/c/core/ha");
    assert.equal(legacyEpdgPath("pair"), "/c/core/ha");
    assert.equal(legacyEpdgPath("wifi"), "/c/ims/wifi");
    assert.equal(legacyEpdgPath("nonsense"), "");
    assert.equal(legacyEpdgPath(undefined), "");
});
