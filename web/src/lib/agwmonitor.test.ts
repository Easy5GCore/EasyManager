import test from "node:test";
import assert from "node:assert/strict";
import { durationWords, eapSuccessRate, echoWords, filterSessions, historyQuery, ifaceRates, listOf, modeCounts, dmRows, failureRate, subscriberOf, tunnelsEnabled } from "./agwmonitor.ts";

const s = (o: object) => ({ id: "x", state: "active", ...o });

test("listOf reads both answer shapes", () => {
  assert.deepEqual(listOf({ sessions: { sessions: [1] } }, "sessions"), [1]);
  assert.deepEqual(listOf({ sessions: [2] }, "sessions"), [2]);
  assert.deepEqual(listOf({}, "aps"), []);
  assert.equal(tunnelsEnabled({ tunnels: { enabled: false } }), false);
  assert.equal(tunnelsEnabled({}), undefined);
});

test("session filter and counts", () => {
  const l = [s({ imsi: "001010000000001", access_mode: "tunnel" }), s({ mac: "02:00:5e:00:53:01", access_mode: "vlan" })];
  assert.equal(filterSessions(l, "all", "").length, 2);
  assert.equal(filterSessions(l, "tunnel", "").length, 1);
  assert.equal(filterSessions(l, "all", "5e:00").length, 1);
  assert.deepEqual(modeCounts(l), { tunnel: 1, vlan: 1 });
});

test("rates and words", () => {
  assert.equal(durationWords(65), "1 m 5 s");
  assert.equal(eapSuccessRate({ success: 9, failure: 1 }), "90%");
  assert.equal(eapSuccessRate({}), "-");
  assert.equal(echoWords(-1), "Unknown");
  assert.equal(failureRate({ accept: 3, reject: 1 }), "25%");
  const c = { device: "gtp0", rx_bytes: 300, tx_bytes: 0, rx_packets: 3, tx_packets: 0, rx_errs: 0, tx_errs: 0, rx_drop: 0, tx_drop: 0 };
  assert.equal(ifaceRates({ gtp0: { ...c, rx_bytes: 100 } }, [c], 2)[0]?.rxBytes, 100);
  assert.equal(ifaceRates(undefined, [c], 2)[0]?.rxBytes, 0);
  assert.deepEqual(dmRows({ "disconnect/ack": 2 }), [{ kind: "disconnect", result: "ack", count: 2 }]);
  assert.equal(subscriberOf({ mac: "m" }), "m");
});

test("history query", () => {
  const q = historyQuery({ type: "auth", subscriber: " 001010000000001 ", windowHours: 1, limit: 50 }, Date.UTC(2026, 11, 31, 12));
  assert.match(q, /type=auth/);
  assert.match(q, /subscriber=001010000000001/);
  assert.match(q, /from=2026-12-31T11%3A00%3A00.000Z/);
});
