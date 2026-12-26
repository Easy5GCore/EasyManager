import assert from "node:assert/strict";
import { test } from "node:test";
import {
  bearersOf, clientCountText, counterRate, diagSections, distinctValues, filterClients, flattenStats, fmtBytes, fmtRate, joinClients, latestRate, pushSample, rateSeries,
  sparkPoints, stackEdits, stackGroups, stackMismatch, stateTone, type ClientDiag, type CounterSample, type SessionDetail, type StackField, type StatsLive,
} from "./epdgdata.ts";

const cl = (imsi: string, o: Partial<{ ue_ip: string; outer_ip: string; apn: string; state: string }> = {}) => ({ imsi, ue_ip: "10.45.0.2", outer_ip: "198.51.100.9:4500", apn: "ims", state: "active", ...o });
const sess = (imsi: string): SessionDetail => ({ ...cl(imsi), ike_sa: { spi_i: "aa", spi_r: "bb" }, child_sa: { esp_spi_in: "c1", esp_spi_out: "c2" }, s2b: { pgw: "198.51.100.37", control_teid: 1, data_teid: 2 } });

test("clients are joined with their sessions and sorted by IMSI", () => {
  const rows = joinClients([cl("001010000000002"), cl("001010000000001")], [sess("001010000000001")]);
  assert.deepEqual(rows.map((r) => r.imsi), ["001010000000001", "001010000000002"]);
  assert.equal(rows[0].pgw, "198.51.100.37");
  assert.equal(rows[0].childSAs, 1);
  assert.equal(rows[1].pgw, "");
  assert.equal(rows[1].childSAs, 0);
  assert.deepEqual(joinClients(null, null), []);
});

test("the table filters: search, state and APN", () => {
  const rows = joinClients(
    [cl("001010000000001"), cl("001010000000002", { state: "creating", apn: "internet" }), cl("001010000000003", { ue_ip: "10.45.1.9", outer_ip: "203.0.113.7:500" })],
    [sess("001010000000003")],
  );
  const f = (q = "", state = "", apn = "") => filterClients(rows, { q, state, apn }).map((r) => r.imsi.slice(-1));
  assert.deepEqual(f(), ["1", "2", "3"]);
  assert.deepEqual(f("0000002"), ["2"]);
  assert.deepEqual(f("10.45.1."), ["3"]);
  assert.deepEqual(f("203.0.113.7"), ["3"]);
  assert.deepEqual(f("198.51.100.37"), ["3"]); // the PGW is searchable
  assert.deepEqual(f("", "creating"), ["2"]);
  assert.deepEqual(f("", "", "internet"), ["2"]);
  assert.deepEqual(f("0000002", "active"), []);
  assert.deepEqual(f("  INTERNET  ".trim()), ["2"]);
  assert.deepEqual(distinctValues(rows, "state"), ["active", "creating"]);
  assert.deepEqual(distinctValues(rows, "apn"), ["ims", "internet"]);
  assert.equal(clientCountText(1, 3), "1 Of 3 Connected");
  assert.equal(clientCountText(3, 3), "3 Connected");
});

test("state chips: green when active, amber on the way, red when failed", () => {
  assert.equal(stateTone("active"), "ok");
  assert.equal(stateTone("Established"), "ok");
  assert.equal(stateTone("authenticating"), "warn");
  assert.equal(stateTone("deleting"), "warn");
  assert.equal(stateTone("failed"), "err");
  assert.equal(stateTone("whatever"), "neutral");
});

test("counter rates: per second between samples, a reset is zero, unknown is null", () => {
  assert.equal(counterRate(100, 300, 2000), 100);
  assert.equal(counterRate(300, 100, 2000), 0);
  assert.equal(counterRate(undefined, 5, 2000), null);
  assert.equal(counterRate(1, 2, 0), null);
  const hist: CounterSample[] = [
    { t: 0, v: { "ipsec.esp_bytes_in": 0 } },
    { t: 2000, v: { "ipsec.esp_bytes_in": 2000 } },
    { t: 4000, v: { "ipsec.esp_bytes_in": 2000 } },
    { t: 6000, v: { "ipsec.esp_bytes_in": 8000 } },
  ];
  assert.deepEqual(rateSeries(hist, "ipsec.esp_bytes_in"), [1000, 0, 3000]);
  assert.equal(latestRate(hist, "ipsec.esp_bytes_in"), 3000);
  assert.equal(latestRate(hist.slice(0, 1), "ipsec.esp_bytes_in"), null);
});

test("the sample history keeps the newest and ignores an old or repeated sample", () => {
  let h: CounterSample[] = [];
  for (let i = 0; i < 5; i++) h = pushSample(h, { t: i * 1000, v: { x: i } }, 3);
  assert.deepEqual(h.map((s) => s.t), [2000, 3000, 4000]);
  assert.equal(pushSample(h, { t: 4000, v: { x: 9 } }, 3), h);
  assert.equal(pushSample(h, { t: 1000, v: { x: 9 } }, 3), h);
});

test("sparkline points scale into the box", () => {
  assert.equal(sparkPoints([1], 100, 20), "");
  const p = sparkPoints([0, 10], 100, 20).split(" ");
  assert.equal(p[0], "0.0,18.0");
  assert.equal(p[1], "100.0,2.0");
  assert.ok(sparkPoints([0, 0, 0], 100, 20).split(" ").every((x) => x.endsWith(",18.0")));
});

test("every counter of a stats sample is flattened under its group", () => {
  const s = {
    node: "a", sampled_at: "2026-12-26T10:00:00Z", stats: { active_clients: 2, active_ike_sas: 2, active_child_sas: 2, active_bearers: 2 },
    bpf: { xdp_downlink: { passed: 5 }, tc_uplink: { encapped: 7 }, map_occupancy: { teid: 2 } }, gtpu: { uplink_rx_packets: 9 },
    ipsec: { active_ike_sas: 2, active_child_sas: 2, esp_packets_in: 1, esp_packets_out: 2, esp_bytes_in: 3, esp_bytes_out: 4 },
  } as StatsLive;
  const f = flattenStats(s);
  assert.equal(f["xdp_downlink.passed"], 5);
  assert.equal(f["tc_uplink.encapped"], 7);
  assert.equal(f["map.teid"], 2);
  assert.equal(f["gtpu.uplink_rx_packets"], 9);
  assert.equal(f["ipsec.esp_bytes_out"], 4);
  assert.equal(f["stats.active_bearers"], 2);
});

test("units read well", () => {
  assert.equal(fmtBytes(0), "0 B");
  assert.equal(fmtBytes(1536), "1.50 KB");
  assert.equal(fmtBytes(5 * 1024 * 1024), "5.00 MB");
  assert.equal(fmtBytes(undefined), "—");
  assert.equal(fmtRate(2048, "bytes"), "2.00 KB/s");
  assert.equal(fmtRate(3.14159, "count"), "3.1 /s");
  assert.equal(fmtRate(null, "count"), "—");
});

const diag: ClientDiag = {
  imsi: "001010000000001", ue_ip: "10.45.0.2", outer_ip: "198.51.100.9", apn: "ims", state: "active", ike_spi_i: "aabb", ike_spi_r: "ccdd", esp_spi_in: "0102", esp_spi_out: "0304",
  pgw_control_ip: "198.51.100.37", pgw_control_teid: 255,
  default_bearer: { ebi: 5, local_teid: 1, pgw_teid: 2, qci: 5, uplink_packets: 10, uplink_bytes: 2048, downlink_packets: 20, downlink_bytes: 4096 },
  dedicated_bearers: [{ ebi: 6, local_teid: 3, pgw_teid: 4, qci: 1, uplink_packets: 1, uplink_bytes: 1024, downlink_packets: 1, downlink_bytes: 1024 }],
  last_activity: "2026-12-26T10:00:00Z",
};

test("the diagnostics render as readable sections, not JSON", () => {
  const s = diagSections(diag);
  assert.deepEqual(s.map((x) => x.title), ["Subscriber", "IKE SA", "Child SA (ESP)", "PGW (S2b)", "Traffic"]);
  const get = (t: string, k: string) => s.find((x) => x.title === t)!.rows.find((r) => r[0] === k)![1];
  assert.equal(get("IKE SA", "SPI Initiator"), "aabb");
  assert.equal(get("PGW (S2b)", "Control TEID"), "0x000000ff");
  assert.equal(get("Traffic", "Bearers"), "2");
  assert.equal(get("Traffic", "Bytes Up"), "3.00 KB");
  assert.equal(get("Traffic", "Bytes Down"), "5.00 KB");
  assert.equal(bearersOf({ ...diag, default_bearer: null, dedicated_bearers: null }).length, 0);
  const empty = diagSections({ ...diag, pgw_control_ip: undefined, pgw_control_teid: undefined, last_activity: "0001-01-01T00:00:00Z", default_bearer: null, dedicated_bearers: null });
  assert.equal(empty.find((x) => x.title === "PGW (S2b)")!.rows[0][1], "—");
  assert.equal(empty.find((x) => x.title === "Traffic")!.rows[3][1], "—");
});

const sf = (key: string, value: string, o: Partial<StackField> = {}): StackField => ({ key, group: key.split(".")[0], kind: "text", label: key, help: "", builtin_default: "", default: value, value, overridden: false, changed: false, ...o });

test("stack settings: groups in order, edits against the effective value, mismatch between nodes", () => {
  const a = [sf("ikev2.dpd_delay", "30"), sf("gtp.mtu", "1400"), sf("ikev2.dpd_timeout", "120")];
  assert.deepEqual(stackGroups(a).map((g) => [g.group, g.fields.length]), [["ikev2", 2], ["gtp", 1]]);
  assert.deepEqual(stackEdits(a, { "gtp.mtu": "1300", "ikev2.dpd_delay": "30" }), { "gtp.mtu": "1300" });
  const b = [sf("ikev2.dpd_delay", "30"), sf("gtp.mtu", "1300"), sf("ikev2.dpd_timeout", "120")];
  assert.deepEqual(stackMismatch(a, b), ["gtp.mtu"]);
  assert.deepEqual(stackMismatch(a, a), []);
  assert.deepEqual(stackMismatch(a, undefined), []);
});
