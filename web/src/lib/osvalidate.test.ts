import assert from "node:assert/strict";
import { test } from "node:test";
import {
  addressesAdded,
  hasLoginKey,
  isAddrOrCidr,
  isHostName,
  parseKeys,
  powerBody,
  shutdownConfirmed,
  validateAccess,
  validateFirewall,
  validateHost,
  validateManagement,
  validateSwap,
  validPort,
  validSysctlKey,
  type AccessForm,
  type FirewallForm,
  type MgmtForm,
} from "./osvalidate.ts";

const KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleExampleExampleExampleExample0 operator@example.net";
const access = (over: Partial<AccessForm["ssh"]> = {}, users: AccessForm["users"] = [{ name: "operator", sudo: true, keys: [KEY], locked: false }]): AccessForm => ({
  ssh: { password_auth: false, root_login: "prohibit-password", port: 22, ...over },
  users,
});

test("access: password login off needs a key somewhere", () => {
  assert.deepEqual(validateAccess(access()), []);
  const none = validateAccess(access({}, [{ name: "operator", sudo: true, keys: [], locked: false }]));
  assert.equal(none.length, 1);
  assert.match(none[0], /nobody could log in/);
  assert.deepEqual(validateAccess(access({ password_auth: true }, [])), [], "with password login on, no key is needed");
  // a locked account's key does not count
  assert.ok(!hasLoginKey(access({}, [{ name: "operator", sudo: true, keys: [KEY], locked: true }])));
  assert.equal(validateAccess(access({}, [{ name: "operator", sudo: true, keys: [KEY], locked: true }])).length, 1);
});

test("access: port, root login, names and keys are checked", () => {
  assert.match(validateAccess(access({ port: 0 })).join(), /port/);
  assert.match(validateAccess(access({ port: 70000 })).join(), /port/);
  assert.match(validateAccess(access({ root_login: "maybe" })).join(), /Root login/);
  const u = (name: string, keys: string[] = [KEY]) => ({ name, sudo: false, keys, locked: false });
  assert.match(validateAccess(access({}, [u("Bad Name")])).join(), /not a user name/);
  assert.match(validateAccess(access({}, [u("a"), u("a")])).join(), /twice/);
  assert.match(validateAccess(access({}, [u("a", [KEY, "not a key"])])).join(), /not an SSH public key/);
  assert.deepEqual(parseKeys(`# note\n${KEY}\n\n  ${KEY}  \n`), [KEY, KEY]);
});

const fw = (over: Partial<FirewallForm> = {}): FirewallForm => ({ mode: "appliance", management_from: [], open: [], ...over });

test("firewall: scoped with no management network is refused", () => {
  assert.deepEqual(validateFirewall(fw()), []);
  assert.deepEqual(validateFirewall(fw({ mode: "off" })), []);
  const bad = validateFirewall(fw({ mode: "scoped" }));
  assert.equal(bad.length, 1);
  assert.match(bad[0], /management network/);
  assert.deepEqual(validateFirewall(fw({ mode: "scoped", management_from: ["192.0.2.0/24", "198.51.100.7"] })), []);
});

test("firewall: networks and rules are checked", () => {
  assert.match(validateFirewall(fw({ mode: "scoped", management_from: ["192.0.2.0/33"] })).join(), /not an address or network/);
  const rule = (r: Partial<FirewallForm["open"][number]>) => fw({ open: [{ proto: "tcp", ports: ["443"], ...r }] });
  assert.deepEqual(validateFirewall(rule({})), []);
  assert.deepEqual(validateFirewall(rule({ ports: ["1000-2000"], from: ["203.0.113.0/24"] })), []);
  assert.match(validateFirewall(rule({ ports: [] })).join(), /at least one port/);
  assert.match(validateFirewall(rule({ ports: ["0"] })).join(), /not a port/);
  assert.match(validateFirewall(rule({ ports: ["2000-1000"] })).join(), /not a port/);
  assert.match(validateFirewall(rule({ proto: "icmp", ports: ["1"] })).join(), /no ports/);
  assert.match(validateFirewall(rule({ proto: "sctp" })).join(), /protocol/);
  assert.match(validateFirewall(rule({ from: ["nope"] })).join(), /not an address/);
  assert.ok(validPort("65535") && !validPort("65536") && !validPort("a"));
});

test("management: DHCP needs no address; static needs addresses with a prefix", () => {
  const f: MgmtForm = { dhcp: false, addresses: "192.0.2.10/24", gateway: "192.0.2.1", mtu: "", dns: "192.0.2.53", search: "" };
  assert.deepEqual(validateManagement(f), {});
  assert.deepEqual(validateManagement({ ...f, dhcp: true, addresses: "", gateway: "" }), {});
  assert.ok(validateManagement({ ...f, addresses: "" }).addresses);
  assert.ok(validateManagement({ ...f, addresses: "192.0.2.10" }).addresses);
  assert.ok(validateManagement({ ...f, gateway: "nope" }).gateway);
  assert.ok(validateManagement({ ...f, mtu: "100" }).mtu);
  assert.ok(validateManagement({ ...f, dns: "192.0.2.53/24" }).dns);
  assert.deepEqual(addressesAdded(["192.0.2.10/24"], ["192.0.2.10/24", "198.51.100.10/24"]), ["198.51.100.10"]);
  assert.deepEqual(addressesAdded(["192.0.2.10/24"], ["192.0.2.10/25"]), [], "the same address with a new prefix is not a new address");
});

test("host name, swap, sysctl and the shutdown phrase", () => {
  const ok = { hostname: "manager-1", domain: "example.net", hosts: [{ address: "192.0.2.5", names: "peer peer.example.net" }] };
  assert.deepEqual(validateHost(ok), []);
  assert.match(validateHost({ ...ok, hostname: "-bad" }).join(), /host name/);
  assert.match(validateHost({ ...ok, domain: "bad domain" }).join(), /domain/);
  assert.match(validateHost({ ...ok, hosts: [{ address: "x", names: "a" }] }).join(), /not an address/);
  assert.match(validateHost({ ...ok, hosts: [{ address: "192.0.2.5", names: " " }] }).join(), /at least one name/);
  assert.deepEqual(validateSwap({ enabled: true, size_mb: 1024, swappiness: 10 }), []);
  assert.equal(validateSwap({ enabled: true, size_mb: 10, swappiness: null }).length, 1);
  assert.equal(validateSwap({ enabled: false, size_mb: 0, swappiness: 101 }).length, 1);
  assert.ok(validSysctlKey("net.ipv4.ip_forward") && validSysctlKey("vm/swappiness") && !validSysctlKey("nodots") && !validSysctlKey("Bad Key"));
  assert.ok(shutdownConfirmed(" manager-1 ", "manager-1"));
  assert.ok(!shutdownConfirmed("manager", "manager-1"));
  assert.ok(!shutdownConfirmed("", ""), "no host name, no shutdown");
  assert.deepEqual(powerBody(true, false), { switch_first: true, force: false });
});

test("addresses and names", () => {
  assert.ok(isAddrOrCidr("192.0.2.1") && isAddrOrCidr("192.0.2.0/24") && isAddrOrCidr("2001:db8::1") && isAddrOrCidr("2001:db8::/32"));
  assert.ok(!isAddrOrCidr("192.0.2.256") && !isAddrOrCidr("") && !isAddrOrCidr("a.b"));
  assert.ok(isHostName("ntp.example.net") && isHostName("192.0.2.1") && !isHostName("192.0.2.0/24") && !isHostName("bad_name") && !isHostName(""));
});
