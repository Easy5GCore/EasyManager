import assert from "node:assert/strict";
import { test } from "node:test";
import {
  adjacency,
  checkForm,
  countdownWords,
  cutOffRisk,
  emptyForm,
  formFrom,
  neighborTone,
  resultWords,
  sameSettings,
  secondsLeft,
  settingsFrom,
  splitList,
  type NetworkForm,
  type NetworkSettings,
} from "./network.ts";

const saved: NetworkSettings = {
  mode: "l3",
  transit: { interface: "ens19", address: "198.51.100.2/24", gateway: "198.51.100.1", mtu: 1400 },
  service_address: "203.0.113.30/32",
  service_networks: ["203.0.113.0/24", "192.0.2.0/25"],
  ospf: { area: "0.0.0.0" },
};
const mgmt = ["192.0.2.128/25"];

test("the form reads and writes the settings", () => {
  const f = formFrom(saved);
  assert.equal(f.networks, "203.0.113.0/24\n192.0.2.0/25");
  assert.equal(f.mtu, "1400");
  assert.deepEqual(settingsFrom(f), saved);
  assert.ok(sameSettings(f, saved));
  assert.ok(!sameSettings({ ...f, gateway: "198.51.100.3" }, saved));
  assert.deepEqual(splitList("a, b\nc  d"), ["a", "b", "c", "d"]);
  assert.equal(settingsFrom({ ...emptyForm, mtu: "" }).transit?.mtu, 0);
  assert.deepEqual(formFrom(undefined), emptyForm);
});

test("a valid L3 form has no errors; management-only never does", () => {
  assert.deepEqual(checkForm(formFrom(saved), mgmt), {});
  assert.deepEqual(checkForm({ ...emptyForm }, mgmt), {});
  const bare: NetworkForm = { ...formFrom(saved), service: "203.0.113.30" };
  assert.deepEqual(checkForm(bare, mgmt), {}, "a bare service address is a /32");
});

test("each rule has its message", () => {
  const f = formFrom(saved);
  const err = (patch: Partial<NetworkForm>, m = mgmt) => checkForm({ ...f, ...patch }, m);
  assert.match(err({ iface: "" }).iface ?? "", /Pick/);
  assert.match(err({ address: "198.51.100.2" }).address ?? "", /prefix/);
  assert.match(err({ address: "198.51.100.2/31" }).address ?? "", /8 to 30/);
  assert.match(err({ gateway: "203.0.113.1" }).gateway ?? "", /inside the transit/);
  assert.match(err({ gateway: "198.51.100.2" }).gateway ?? "", /itself/);
  assert.match(err({ gateway: "x" }).gateway ?? "", /IPv4/);
  assert.match(err({ mtu: "100" }).mtu ?? "", /576/);
  assert.match(err({ area: "backbone" }).area ?? "", /area/);
  assert.match(err({ service: "198.51.100.9" }).service ?? "", /transit/);
  assert.match(err({ service: "192.0.2.130" }).service ?? "", /management/);
  assert.match(err({ service: "203.0.113.0/24" }).service ?? "", /\/32/);
  assert.match(err({ networks: "" }).networks ?? "", /at least one/);
  assert.match(err({ networks: "0.0.0.0/0" }).networks ?? "", /default route/);
  assert.match(err({ networks: "192.0.2.0/24" }).networks ?? "", /management/);
  assert.match(err({ networks: "198.51.100.0/24" }).networks ?? "", /transit/);
  assert.match(err({ networks: "203.0.113.0" }).networks ?? "", /CIDR/);
});

test("neighbours: Full is good", () => {
  assert.equal(neighborTone("Full"), "ok");
  assert.equal(neighborTone("2-Way"), "warn");
  assert.equal(neighborTone("Down"), "err");
  assert.deepEqual(adjacency([]), { text: "No Neighbours", tone: "err" });
  assert.deepEqual(adjacency([{ state: "Full" }, { state: "Init" }]), { text: "1 of 2 Full", tone: "warn" });
  assert.deepEqual(adjacency([{ state: "Full" }]), { text: "1 of 1 Full", tone: "ok" });
});

test("the cut-off warning names the address you are on", () => {
  assert.match(cutOffRisk(saved, saved, "198.51.100.2"), /connected through 198\.51\.100\.2/);
  assert.match(cutOffRisk(saved, saved, "203.0.113.30"), /connected through/);
  assert.equal(cutOffRisk(saved, saved, "192.0.2.10"), "", "nothing changes and you are on management");
  const moved: NetworkSettings = { ...saved, transit: { ...saved.transit!, gateway: "198.51.100.254" } };
  assert.match(cutOffRisk(saved, moved, "192.0.2.10"), /OSPF adjacency drops/);
  assert.match(cutOffRisk(undefined, saved, "192.0.2.10"), /OSPF adjacency drops/);
  assert.equal(cutOffRisk(undefined, { mode: "management-only" } as NetworkSettings, "192.0.2.10"), "");
});

test("the countdown runs on the server's seconds, not the browser's clock", () => {
  assert.equal(secondsLeft(120, 1_000_000, 1_000_000), 120);
  assert.equal(secondsLeft(120, 1_000_000, 1_000_000 + 30_500), 90);
  assert.equal(secondsLeft(120, 1_000_000, 1_000_000 + 500_000), 0);
  assert.equal(countdownWords(65), "Reverting in 1:05");
  assert.equal(countdownWords(9), "Reverting in 0:09");
  assert.equal(countdownWords(0), "Reverting now");
});

test("the last result in words", () => {
  const r = (status: string) => ({ status }) as never;
  assert.deepEqual(resultWords(undefined), { text: "Nothing Applied Yet", tone: "neutral" });
  assert.deepEqual(resultWords(r("pending_confirm")), { text: "Waiting for Confirm", tone: "warn" });
  assert.deepEqual(resultWords(r("confirmed")), { text: "Confirmed", tone: "ok" });
  assert.deepEqual(resultWords(r("reverted")), { text: "Reverted", tone: "warn" });
  assert.deepEqual(resultWords(r("failed")), { text: "Failed", tone: "err" });
});

test("the OSPF key, timers and cost are written only when set, and checked", () => {
  const f = formFrom(saved);
  assert.deepEqual(settingsFrom(f).ospf, { area: "0.0.0.0" });
  const withAuth = { ...f, authKey: "s3cret", hello: "5", dead: "20", cost: "30" };
  assert.deepEqual(settingsFrom(withAuth).ospf, { area: "0.0.0.0", auth_key: "s3cret", hello: 5, dead: 20, cost: 30 });
  // a saved key comes back masked; sending the mask keeps it, and the form is unchanged
  const masked: NetworkSettings = { ...saved, ospf: { area: "0.0.0.0", auth_key: "********", hello: 5 } };
  assert.equal(formFrom(masked).authKey, "********");
  assert.ok(sameSettings(formFrom(masked), masked));
  assert.deepEqual(checkForm(formFrom(masked), mgmt), {});
  const err = (patch: Partial<NetworkForm>) => checkForm({ ...f, ...patch }, mgmt);
  assert.match(err({ authKey: "a b" }).authKey ?? "", /1 to 16/);
  assert.match(err({ authKey: "x".repeat(17) }).authKey ?? "", /1 to 16/);
  assert.match(err({ hello: "0x" }).hello ?? "", /seconds/);
  assert.match(err({ hello: "20", dead: "10" }).dead ?? "", /larger than hello/);
  assert.match(err({ cost: "70000" }).cost ?? "", /65535/);
  assert.deepEqual(err({ hello: "10", dead: "40", cost: "10", authKey: "k-1.2_3" }), {});
});
