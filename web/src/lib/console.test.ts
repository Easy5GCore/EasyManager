import assert from "node:assert/strict";
import { test } from "node:test";
import {
  consoleTo,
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
  assert.ok(ownedFor(own, "dns"), "EasyDNS is opened through the core");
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
