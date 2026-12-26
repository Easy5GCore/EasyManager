import assert from "node:assert/strict";
import { test } from "node:test";
import { normAccess, normDestinations, normFirewall, normHost, normMgmt, normStorage, normSwap, normSysctl, normTime, normUpdates } from "./osclient.ts";

test("the host: EasyManager nests it, an ePDG node sends it flat", () => {
  const em = normHost({ hostname: "m1", fqdn: "m1.example.net", timezone: "UTC", host: { hostname: "m1", domain: "example.net", hosts: [{ address: "192.0.2.5", names: ["p"] }] } });
  const ep = normHost({ hostname: "m1", domain: "example.net", fqdn: "m1.example.net", timezone: "UTC", hosts: [{ address: "192.0.2.5", names: ["p"] }] });
  assert.deepEqual(em, ep);
  assert.equal(normHost({ hostname: "m1" }).fqdn, "m1");
  assert.deepEqual(normHost({}).hosts, []);
});

test("the time: settings plus state in either shape", () => {
  const em = normTime({ now: "t", zone: "UTC", synchronized: true, ntp_service: true, offset_ms: 1.5, source: "ref", settings: { ubuntu_pools: true, servers: null, allow: null } });
  assert.equal(em.synchronized, true);
  assert.equal(em.offset_ms, 1.5);
  assert.deepEqual(em.settings.servers, []);
  const ep = normTime({ settings: { zone: "UTC", ubuntu_pools: false, servers: [{ host: "ntp.example.net", nts: true }] }, state: { time: "t", synchronised: true, reference: "ref", offset_seconds: "0.002" } });
  assert.equal(ep.synchronized, true);
  assert.equal(ep.source, "ref");
  assert.equal(ep.offset_ms, 2);
  assert.equal(ep.zone, "UTC");
  assert.equal(ep.settings.servers[0].nts, true);
  assert.equal(normTime({}).synchronized, false);
});

test("updates: a count and a list (EasyManager), or the list only (ePDG)", () => {
  const em = normUpdates({ upgradable: 3, packages: ["a", "b", "c"], held: null, reboot_required: true, policy: { security_auto: true } });
  assert.equal(em.upgradable, 3);
  assert.deepEqual(em.held, []);
  assert.ok(em.security_auto && em.reboot_required);
  const ep = normUpdates({ upgradable: ["a", "b"], security: ["a"], reboot_required: false, outdated_services: ["x.service"], policy: { security_auto: false } });
  assert.equal(ep.upgradable, 2);
  assert.deepEqual(ep.packages, ["a", "b"]);
  assert.deepEqual(ep.security, ["a"]);
  assert.deepEqual(ep.outdated_services, ["x.service"]);
});

test("storage: the disks list, or the ePDG's root and plan", () => {
  const em = normStorage({ disks: [{ path: "/", total_mb: 100, free_mb: 40, device: "/dev/vda2" }], grow: { disk: "/dev/vda", part: 2, device: "/dev/vda2", fstype: "ext4", mount: "/" } });
  assert.equal(em.disks[0].free_mb, 40);
  assert.equal(em.grow?.part, 2);
  const ep = normStorage({ root: { device: "/dev/vda2", fstype: "ext4", size_bytes: 104857600, avail_bytes: 41943040, mount: "/" }, grow_plan: ["growpart /dev/vda 2", "resize2fs /dev/vda2"] });
  assert.deepEqual(ep.disks, [{ path: "/", device: "/dev/vda2", total_mb: 100, free_mb: 40 }]);
  assert.equal(ep.plan.length, 2);
  assert.ok(ep.grow);
  const none = normStorage({ root: { device: "/dev/dm-0", fstype: "ext4", size_bytes: 1, avail_bytes: 1, mount: "/" }, grow_plan: null, grow_note: "on LVM" });
  assert.equal(none.grow, null);
  assert.equal(none.note, "on LVM");
});

test("swap and sysctl", () => {
  const em = normSwap({ settings: { enabled: true, size_mb: 512, swappiness: 10 }, live_mb: 512, used_mb: 3 });
  assert.deepEqual(em.settings, { enabled: true, size_mb: 512, swappiness: 10 });
  assert.equal(em.used_mb, 3);
  const ep = normSwap({ enabled: true, size_mb: 512, current_swappiness: 60 });
  assert.equal(ep.settings.swappiness, null);
  assert.equal(ep.used_mb, null);
  assert.equal(ep.current_swappiness, 60);
  assert.deepEqual(normSysctl({ values: { "vm.swappiness": 10 }, fixed_file: "/etc/sysctl.d/x.conf" }), { values: { "vm.swappiness": "10" }, fixed_file: "/etc/sysctl.d/x.conf" });
  assert.deepEqual(normSysctl(null).values, {});
});

test("access and firewall read the same in both shapes", () => {
  const a = normAccess({ ssh: { password_auth: false, root_login: "no", port: 2222 }, users: [{ name: "op", sudo: true, keys: ["k"] }], managed: true });
  assert.equal(a.ssh.port, 2222);
  assert.deepEqual(a.users[0], { name: "op", sudo: true, keys: ["k"], locked: false });
  assert.equal(normAccess({}).ssh.port, 22);
  const em = normFirewall({ firewall: { mode: "scoped", management_from: ["192.0.2.0/24"], open: [{ proto: "tcp", ports: ["443"] }] }, base: [{ name: "ssh", proto: "tcp", ports: ["22"], management: true }] });
  const ep = normFirewall({ mode: "scoped", management_from: ["192.0.2.0/24"], open: [{ proto: "tcp", ports: ["443"] }], base: [{ name: "ssh", proto: "tcp", ports: ["22"], management: true }] });
  assert.deepEqual(em, ep);
  assert.equal(em.base[0].management, true);
  assert.equal(normFirewall({ mode: "bogus" }).firewall.mode, "off");
});

test("management: resolvers are a list of servers (EasyManager) or an object (ePDG)", () => {
  const nic = { interface: "eth0", addresses: ["192.0.2.10/24"], gateway: "192.0.2.1", mtu: 1500 };
  const em = normMgmt({ management: nic, resolvers: ["192.0.2.53"], listen: "192.0.2.10:8443", adopted: true, pending: { id: "j9", state: "awaiting_confirm" } });
  assert.deepEqual(em.resolvers.servers, ["192.0.2.53"]);
  assert.equal(em.resolvers_full, false);
  assert.equal(em.pending_id, "j9");
  const ep = normMgmt({ management: nic, resolvers: { servers: ["192.0.2.53"], search: ["example.net"] }, listen: "192.0.2.10:8443", pending_confirm: { job_id: "j8", seconds_left: 50 } });
  assert.deepEqual(ep.resolvers, { servers: ["192.0.2.53"], search: ["example.net"], fallback: [] });
  assert.equal(ep.resolvers_full, true);
  assert.equal(ep.pending_id, "j8");
  assert.equal(normMgmt({ management: nic, resolvers: null }).pending_id, "");
});

test("log destinations", () => {
  assert.deepEqual(normDestinations({ destinations: [{ name: "c", host: "logs.example.net", port: 514, proto: "tcp" }] }), [{ name: "c", host: "logs.example.net", port: 514, proto: "tcp" }]);
  assert.deepEqual(normDestinations({ destinations: null }), []);
});
