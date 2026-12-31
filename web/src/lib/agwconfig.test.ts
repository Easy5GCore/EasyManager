import assert from "node:assert/strict";
import { test } from "node:test";
import {
  TUNNEL_KEYS, applyOrder, changeCount, clientErrors, hasErrors, isDirty, isIPOrCIDR, maskDiff, modelOf, moveItem, newClient, newSsid, pemKind, reviewBody, siteChanges,
  siteErrors, ssidErrors, timerErrors, uploadErrors, validateSiteKey, type AgwLiveModel,
} from "./agwconfig.ts";

const base = (): AgwLiveModel => ({
  level: "info",
  pcscf_option_120: false,
  clients: [{ name: "lab-aps", source: "192.0.2.0/24", secret_set: true, access_mode: "" }],
  ssids: [{ ssid: "*", apn: "wifi", wifi_mode: "internet_via_epdg", vlan_id: 0, access_mode: "", ambr_uplink_kbps: 0, ambr_downlink_kbps: 0 }],
  timers: { s2a: { control_echo: { enabled: true, interval_seconds: 60, timeout_seconds: 5, max_failures: 3 }, user_echo: { enabled: false, interval_seconds: 0, timeout_seconds: 0, max_failures: 0 } } },
});

test("a copy of the model is clean until edited", () => {
  const b = base();
  const d = modelOf(b);
  assert.equal(isDirty(b, d, true), false);
  d.level = "debug";
  assert.equal(isDirty(b, d, true), true);
  assert.equal(changeCount(b, d, true), 1);
});

test("a typed secret is a change, a timers edit counts only on a typed node", () => {
  const b = base();
  const d = modelOf(b);
  d.clients[0].secret = "new-secret";
  assert.equal(isDirty(b, d, false), true);
  const t = modelOf(b);
  t.timers!.s2a.control_echo.interval_seconds = 30;
  assert.equal(isDirty(b, t, false), false);
  assert.equal(isDirty(b, t, true), true);
});

test("the review body leaves the timers out unless typed", () => {
  const d = base();
  assert.equal("timers" in reviewBody(d, false), false);
  assert.ok(reviewBody(d, true).timers);
  assert.equal(reviewBody(d, false).clients[0].secret, "");
});

test("moves rows and stops at the ends", () => {
  assert.deepEqual(moveItem([1, 2, 3], 2, -1), [1, 3, 2]);
  assert.deepEqual(moveItem([1, 2, 3], 0, -1), [1, 2, 3]);
  assert.deepEqual(moveItem([1, 2, 3], 2, 1), [1, 2, 3]);
});

test("checks SSIDs", () => {
  const a = newSsid();
  const e = ssidErrors([{ ...a, ssid: "corp", apn: "" }, { ...a, ssid: "corp", apn: "x", vlan_id: 5000 }, { ...a, ssid: "", apn: "x", ambr_uplink_kbps: -1 }]);
  assert.match(e[0].apn!, /APN/);
  assert.match(e[1].ssid!, /row 1/);
  assert.match(e[1].vlan_id!, /4094/);
  assert.match(e[2].ssid!, /Enter the SSID/);
  assert.ok(e[2].ambr_uplink_kbps);
  assert.equal(hasErrors(ssidErrors(base().ssids)), false);
});

test("checks AP groups: a new group needs a secret", () => {
  const b = base();
  const rows = [...b.clients, { ...newClient(), name: "new", source: "198.51.100.7" }, { ...newClient(), name: "bad", source: "nope", secret: "x" }];
  const e = clientErrors(rows, b.clients);
  assert.equal(e[0].secret, undefined);
  assert.match(e[1].secret!, /needs a secret/);
  assert.match(e[2].source!, /CIDR/);
  assert.match(clientErrors([...b.clients, ...b.clients], b.clients)[1].name!, /row 1/);
});

test("reads IPs and networks", () => {
  assert.equal(isIPOrCIDR("192.0.2.0/24"), true);
  assert.equal(isIPOrCIDR("192.0.2.256"), false);
  assert.equal(isIPOrCIDR("2001:db8::/32"), true);
  assert.equal(isIPOrCIDR("192.0.2.1/33"), false);
  assert.equal(isIPOrCIDR(""), false);
});

test("checks the echo timers", () => {
  assert.deepEqual(timerErrors(base().timers), []);
  const t = base().timers!;
  t.s2a.control_echo.timeout_seconds = 90;
  assert.equal(timerErrors(t).length, 1);
});

test("masks secrets left in a diff", () => {
  assert.equal(maskDiff("+    secret: hunter2"), "+    secret: ********");
  assert.equal(maskDiff("+    secret: ********"), "+    secret: ********");
  assert.equal(maskDiff("+  level: debug"), "+  level: debug");
});

test("validates site keys", () => {
  const f = (k: string) => TUNNEL_KEYS.find((x) => x.key === k)!;
  assert.equal(validateSiteKey(f("TUNNEL_MTU"), "1462"), undefined);
  assert.match(validateSiteKey(f("TUNNEL_MTU"), "100")!, /At least 576/);
  assert.match(validateSiteKey(f("TUNNEL_ENABLED"), "maybe")!, /Yes or No/);
  assert.equal(validateSiteKey(f("TUNNEL_ALLOWED_SOURCES"), "192.0.2.0/24 198.51.100.0/24"), undefined);
  assert.ok(validateSiteKey(f("TUNNEL_ALLOWED_SOURCES"), "192.0.2.0/24 x"));
  assert.ok(validateSiteKey(f("TUNNEL_LOCAL_IP"), "203.0.113"));
  assert.equal(validateSiteKey(f("TUNNEL_LOCAL_IP"), ""), undefined);
  assert.deepEqual(Object.keys(siteErrors(TUNNEL_KEYS, { TUNNEL_MTU: "9999" })), ["TUNNEL_MTU"]);
});

test("keeps only changed site keys", () => {
  assert.deepEqual(siteChanges({ A: "1", B: "2" }, { A: "1", B: "3", C: "x" }), { B: "3", C: "x" });
});

test("the standby takes a change first", () => {
  assert.deepEqual(applyOrder(["a", "b"], "a"), ["b", "a"]);
  assert.deepEqual(applyOrder(["a", "b"], "b"), ["a", "b"]);
  assert.deepEqual(applyOrder(["a"], undefined), ["a"]);
});

test("tells a certificate from a key", () => {
  assert.equal(pemKind("-----BEGIN CERTIFICATE-----\nx"), "certificate");
  assert.equal(pemKind("-----BEGIN EC PRIVATE KEY-----\nx"), "key");
  assert.equal(pemKind("hello"), "none");
  assert.equal(uploadErrors("-----BEGIN CERTIFICATE-----", "-----BEGIN PRIVATE KEY-----").length, 0);
  assert.equal(uploadErrors("", "").length, 2);
});
