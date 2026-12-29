import assert from "node:assert/strict";
import { test } from "node:test";
import {
  consoleTo,
  coversParent,
  crumbFor,
  filterManifest,
  holds,
  itemFor,
  itemTarget,
  mappedRole,
  navigateMessage,
  nodeSeg,
  ownedFor,
  pageTitle,
  parseManifest,
  parseProductMessage,
  productPathOf,
  proxySrc,
  roleCan,
  safePath,
  sectionFor,
} from "./console.ts";

const raw = {
  product: "easyims",
  sections: [
    {
      id: "monitoring",
      title: "Monitoring",
      items: [
        { path: "/", label: "Overview", scope: "pair" },
        { path: "/logs", label: "Logs", scope: "node", permission: "logs.read" },
      ],
    },
    {
      id: "config",
      title: "Configuration",
      items: [
        { path: "/ims", label: "IMS", permission: "config.read", children: [{ path: "/ims/pcscf", label: "P-CSCF", permission: "config.write" }] },
        { path: "/system", label: "System", permission: "system.manage", scope: "node" },
        { path: "//evil.example", label: "Bad" },
        { path: "/x", label: "Hidden", allowed: false },
      ],
    },
  ],
};

test("the manifest is read, and bad paths are dropped", () => {
  const m = parseManifest(raw)!;
  assert.equal(m.sections[1].items.length, 3);
  assert.equal(m.sections[1].items[0].children?.[0].path, "/ims/pcscf");
  assert.equal(m.sections[0].items[1].scope, "node");
  assert.equal(parseManifest("x"), null);
  assert.equal(parseManifest({ product: 1 }), null);
});

test("the role hides what it plainly lacks", () => {
  assert.ok(roleCan("admin", "system.manage"));
  assert.ok(roleCan("operator", "config.write"));
  assert.ok(!roleCan("operator", "system.manage"));
  assert.ok(!roleCan("viewer", "config.write"));
  assert.ok(roleCan("viewer", "config.read"));
  assert.ok(roleCan("viewer", undefined));
  const m = parseManifest(raw)!;
  const titles = (role: string) => filterManifest(m, role).flatMap((s) => s.items.map((i) => i.label));
  assert.deepEqual(titles("admin"), ["Overview", "Logs", "IMS", "System"]);
  assert.deepEqual(titles("operator"), ["Overview", "Logs", "IMS"]);
  assert.deepEqual(titles("viewer"), ["Overview", "Logs", "IMS"]);
  const ims = filterManifest(m, "viewer")[1].items[0];
  assert.equal(ims.children?.length, 0, "a viewer does not see P-CSCF (config.write)");
  // A section with nothing left is gone.
  assert.equal(filterManifest({ product: "p", sections: [{ id: "a", title: "A", items: [{ path: "/a", label: "A", permission: "x.manage" }] }] }, "viewer").length, 0);
  assert.deepEqual(filterManifest(null, "admin"), []);
});

test("a path finds its item and section", () => {
  const s = filterManifest(parseManifest(raw)!, "admin");
  assert.equal(itemFor(s, "/ims/pcscf?tab=a")?.label, "P-CSCF");
  assert.equal(itemFor(s, "/ims/unknown")?.label, "IMS");
  assert.equal(itemFor(s, "/logs")?.label, "Logs");
  assert.equal(itemFor(s, "/nothing"), undefined);
  assert.equal(sectionFor(s, "/system")?.id, "config");
  assert.equal(itemFor(s, "/")?.label, "Overview");
});

test("routes map both ways", () => {
  assert.equal(consoleTo("ims", "/wifi"), "/c/ims/wifi");
  assert.equal(consoleTo("ims", "/"), "/c/ims");
  assert.deepEqual(productPathOf("/c/ims/wifi", "?tab=x&node=b"), { product: "ims", path: "/wifi?tab=x", node: "b" });
  assert.deepEqual(productPathOf("/c/core", ""), { product: "core", path: "/", node: "" });
  assert.equal(productPathOf("/cluster", ""), null);
  assert.equal(nodeSeg("core", "b"), "core-b");
  assert.equal(nodeSeg("dns", ""), "dns");
  assert.equal(proxySrc("core", "a", "/system?tab=tls"), "/p/core-a/system?tab=tls");
  assert.equal(proxySrc("ims", "", "/"), "/p/ims/");
});

test("only the framed product's own messages count", () => {
  const frame = {};
  const ok = { origin: "https://em.example", source: frame, data: { source: "easy-app", type: "route", path: "/wifi?tab=a", title: "Wi-Fi Calling - EasyIMS" } };
  assert.deepEqual(parseProductMessage(ok, "https://em.example", frame), { type: "route", path: "/wifi?tab=a", title: "Wi-Fi Calling - EasyIMS" });
  assert.equal(parseProductMessage({ ...ok, origin: "https://evil.example" }, "https://em.example", frame), null);
  assert.equal(parseProductMessage({ ...ok, source: {} }, "https://em.example", frame), null);
  assert.equal(parseProductMessage({ ...ok, data: { ...ok.data, source: "other" } }, "https://em.example", frame), null);
  assert.equal(parseProductMessage({ ...ok, data: { ...ok.data, type: "eval" } }, "https://em.example", frame), null);
  assert.equal(parseProductMessage({ ...ok, data: { ...ok.data, path: "//evil.example" } }, "https://em.example", frame), null);
  assert.equal(parseProductMessage({ ...ok, data: { source: "easy-app", type: "ready" } }, "https://em.example", frame)?.type, "ready");
  assert.equal(parseProductMessage({ ...ok, data: { source: "easy-app", type: "auth" } }, "https://em.example", frame)?.type, "auth");
  assert.equal(parseProductMessage({ ...ok, data: null }, "https://em.example", frame), null);
  assert.equal(parseProductMessage(ok, "https://em.example", null), null);
  assert.deepEqual(navigateMessage("/ha"), { source: "easymanager", type: "navigate", path: "/ha" });
  assert.equal(navigateMessage("https://x/").path, "/");
  assert.ok(safePath("/a/b?c=1") && !safePath("a") && !safePath("/a b") && !safePath("/a\\b"));
});

test("titles, ownership and roles", () => {
  assert.equal(pageTitle("IMS", "Wi-Fi Calling - EasyIMS"), "Wi-Fi Calling - IMS - EasyManager");
  assert.equal(pageTitle("IMS", ""), "IMS - EasyManager");
  const own = [{ product: "core", state: "owned" }, { product: "ims", state: "not_owned" }];
  assert.ok(ownedFor(own, "core"));
  assert.ok(ownedFor(own, "dns"), "EasyDNS is opened through the core until EasyManager owns it");
  assert.ok(ownedFor([{ product: "dns", state: "owned" }], "dns"), "EasyDNS is opened with its own owner token");
  assert.ok(!ownedFor([{ product: "dns", state: "through_core" }], "dns"));
  assert.ok(!ownedFor(own, "ims"));
  assert.ok(!ownedFor(undefined, "core"));
  assert.equal(mappedRole(["viewer", "operator"]), "operator");
  assert.equal(mappedRole(["operator", "admin"]), "admin");
  assert.equal(mappedRole(["automation-readonly"]), "viewer");
});

test("a group with no page of its own (path \"\") keeps its children, opens its first page and is never the current item", () => {
  const m = parseManifest({
    product: "easydns",
    sections: [
      { id: "monitoring", title: "Monitoring", items: [{ path: "/", label: "Overview", scope: "node" }] },
      {
        id: "components",
        title: "Components",
        items: [
          { path: "", label: "DNS", scope: "node", children: [{ path: "/config/dns", label: "dns.yaml", scope: "node" }] },
          { path: "", label: "Empty", scope: "node", children: [] },
        ],
      },
    ],
  })!;
  const comps = m.sections[1].items;
  assert.equal(comps.length, 1, "a group with no children is dropped");
  assert.equal(comps[0].label, "DNS");
  assert.equal(itemTarget(comps[0]), "/config/dns");
  assert.equal(itemFor(m.sections, "/")?.label, "Overview", "the group is not matched for /");
  assert.equal(itemFor(m.sections, "/config/dns")?.label, "dns.yaml");
  assert.ok(holds(comps[0], itemFor(m.sections, "/config/dns")));
});

import { nodeOptions, nodeRoleOf, standbyText, subsystemEntries } from "./console.ts";

test("the sidebar lists one entry per subsystem, with its ownership", () => {
  const e = subsystemEntries([{ product: "core", state: "owned" }, { product: "ims", state: "not_owned" }]);
  assert.deepEqual(e.map((x) => [x.title, x.to, x.chip.text]), [
    ["Packet Core", "/c/core", "Owned"],
    ["IMS", "/c/ims", "Not Owned"],
    ["DNS", "/c/dns", "Through Core"],
    ["ePDG", "/c/epdg", "Through Core"],
  ]);
  assert.equal(e[0].chip.tone, "ok");
  assert.equal(e[1].chip.tone, "neutral");
  assert.equal(subsystemEntries(undefined)[2].chip.text, "Not Owned");
  // Taken over from the core: EasyManager owns EasyDNS itself.
  assert.equal(subsystemEntries([{ product: "core", state: "owned" }, { product: "dns", state: "owned" }])[2].chip.text, "Owned");
});

test("the ePDG entry says Owned, Partly Owned or Through Core", () => {
  const chip = (state?: string) => subsystemEntries(state ? [{ product: "epdg", state }] : []).find((x) => x.key === "epdg")!.chip;
  assert.deepEqual(chip("owned"), { text: "Owned", tone: "ok" });
  assert.deepEqual(chip("partly_owned"), { text: "Partly Owned", tone: "warn" });
  assert.deepEqual(chip("through_core"), { text: "Through Core", tone: "info" });
  assert.deepEqual(chip(), { text: "Through Core", tone: "info" });
});

test("a standby is named in the node switch and explained by a card", () => {
  const pairs = [{ kind: "core", nodes: [{ letter: "a", role: "standby" }, { letter: "b", role: "active" }] }, { kind: "ims", nodes: [{ letter: "a", role: "active" }, { letter: "b", role: "standby" }] }];
  assert.deepEqual(nodeOptions(pairs, "core").map((o) => o.label), ["Node A (Standby)", "Node B"]);
  assert.deepEqual(nodeOptions(pairs, "ims").map((o) => o.label), ["Node A", "Node B (Standby)"]);
  assert.deepEqual(nodeOptions(null, "core").map((o) => o.label), ["Node A", "Node B"]);
  assert.equal(nodeRoleOf(pairs, "core", "b"), "active");
  assert.equal(nodeRoleOf(pairs, "dns", "a"), "");
  assert.equal(standbyText("a"), "Node A is the standby. A standby serves no product pages of its own: EasyManager shows its status, services, time, host name and certificate here and can reboot it. The active node's pages show the pair (High Availability, Health), and Make Active switches the pair over.");
});

const sectioned = parseManifest({
  product: "easyims",
  sections: [
    {
      id: "config",
      title: "Config",
      items: [
        {
          path: "/system",
          label: "System",
          children: [
            { path: "/system", label: "General" },
            { path: "/system?tab=tls", label: "TLS" },
            { path: "/system?tab=ntp", label: "NTP" },
          ],
        },
        { path: "/system/deep", label: "Deep" },
      ],
    },
  ],
})!.sections;

test("a page's sections: bare path is the first child, a query picks the others", () => {
  const sys = sectioned[0].items[0];
  assert.equal(itemFor(sectioned, "/system")?.label, "General", "the first child, not the parent");
  assert.equal(itemFor(sectioned, "/system?tab=tls")?.label, "TLS");
  assert.equal(itemFor(sectioned, "/system?tab=ntp&x=1")?.label, "NTP");
  assert.equal(itemFor(sectioned, "/system?tab=nope")?.label, "General", "an unknown tab falls back to the page's first section");
  assert.equal(itemFor(sectioned, "/system/deep")?.label, "Deep", "the longest bare path wins");
  assert.ok(coversParent(sys));
  assert.deepEqual(crumbFor(sectioned, itemFor(sectioned, "/system?tab=tls")).map((i) => i.label), ["System", "TLS"]);
  assert.deepEqual(crumbFor(sectioned, itemFor(sectioned, "/system/deep")).map((i) => i.label), ["Deep"]);
});

test("an older product without queries still resolves", () => {
  const old = parseManifest({ product: "p", sections: [{ id: "a", title: "A", items: [{ path: "/system", label: "System" }] }] })!.sections;
  assert.equal(itemFor(old, "/system?tab=tls")?.label, "System");
  assert.equal(itemFor(sectioned, "/system")?.label, "General");
});
