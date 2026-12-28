import assert from "node:assert/strict";
import { test } from "node:test";
import {
  activeCount,
  addLive,
  addOlder,
  atBottom,
  chipTone,
  emptyFilter,
  filterToQuery,
  filterToTopic,
  isHistory,
  liveFrame,
  pageQuery,
  gibToMiB,
  mibToGiB,
  pausedLabel,
  queryToFilter,
  rowText,
  settingsProblem,
  severityName,
  severityTone,
  shipBody,
  shipProblem,
  emptyShip,
  methodLabel,
  sourceOk,
  sourceStateLabel,
  sourceTone,
  visibleRange,
  type LogEntry,
} from "./logs.ts";

const e = (id: string, time: string, extra: Partial<LogEntry> = {}): LogEntry => ({ id, time, product: "ims", node: "a", priority: 6, message: "m" + id, ...extra });

test("filter and query string round trip", () => {
  const f = { ...emptyFilter, products: ["core", "ims"], node: "a", prio: "4", q: "REGISTER", re: true, callid: "abc@x", since: "1h" };
  const qs = filterToQuery(f);
  assert.equal(qs, "product=core%2Cims&node=a&prio=4&q=REGISTER&callid=abc%40x&re=1&since=1h");
  assert.deepEqual(queryToFilter(qs), f);
  assert.deepEqual(queryToFilter("?" + qs), f);
  assert.equal(filterToQuery(emptyFilter), "");
});

test("regex flag needs text", () => {
  assert.equal(filterToQuery({ ...emptyFilter, re: true }), "");
  assert.equal(queryToFilter("re=1").re, false);
});

test("the live topic leaves the range out", () => {
  const f = { ...emptyFilter, products: ["dns"], since: "6h" };
  assert.equal(filterToTopic(f), "logs.central:?product=dns");
  assert.equal(filterToTopic(emptyFilter), "logs.central:?");
  assert.equal(isHistory(f), true);
  assert.equal(isHistory(emptyFilter), false);
  assert.equal(activeCount({ ...f, q: "x", re: true }), 3);
});

test("history pages carry the cursor", () => {
  assert.equal(pageQuery({ ...emptyFilter, ip: "203.0.113.5" }, { limit: 50, before: "c9" }), "ip=203.0.113.5&limit=50&before=c9");
  assert.equal(pageQuery(emptyFilter), "limit=200");
});

test("severity names and tones", () => {
  assert.equal(severityName(3), "Error");
  assert.equal(severityName(99), "Info");
  assert.equal(severityTone(2), "err");
  assert.equal(severityTone(4), "warn");
  assert.equal(severityTone(6), "neutral");
  assert.equal(chipTone("active"), "ok");
  assert.equal(chipTone("standby"), "info");
  assert.equal(chipTone(undefined), "neutral");
});

test("live lines are deduplicated, capped and kept in order", () => {
  let w = addLive([], [e("1", "2026-01-01T00:00:01Z"), e("2", "2026-01-01T00:00:02Z")], 3);
  assert.equal(w.lines.length, 2);
  w = addLive(w.lines, [e("2", "2026-01-01T00:00:02Z"), e("3", "2026-01-01T00:00:03Z"), e("4", "2026-01-01T00:00:04Z")], 3);
  assert.deepEqual(w.lines.map((x) => x.id), ["2", "3", "4"]);
  assert.equal(w.trimmed, 1);
  w = addLive(w.lines, [e("0", "2026-01-01T00:00:00Z")], 10);
  assert.deepEqual(w.lines.map((x) => x.id), ["0", "2", "3", "4"]);
});

test("older pages go above, the window keeps the oldest", () => {
  const cur = [e("5", "2026-01-01T00:00:05Z"), e("6", "2026-01-01T00:00:06Z")];
  const out = addOlder(cur, [e("3", "2026-01-01T00:00:03Z"), e("4", "2026-01-01T00:00:04Z")], 3);
  assert.deepEqual(out.map((x) => x.id), ["3", "4", "5"]);
});

test("a live frame is read in each shape, with the skipped count", () => {
  assert.equal(liveFrame({ entries: [e("1", "t")], skipped: 7 }).skipped, 7);
  assert.equal(liveFrame([e("1", "t")]).lines.length, 1);
  assert.equal(liveFrame(e("1", "t")).lines.length, 1);
  assert.equal(liveFrame(null).lines.length, 0);
  assert.equal(liveFrame({ entries: [{ nonsense: 1 }] }).lines.length, 0);
});

test("follow helpers", () => {
  assert.equal(pausedLabel(1234), "Paused, 1,234 New");
  assert.equal(atBottom(900, 100, 1000), true);
  assert.equal(atBottom(500, 100, 1000), false);
  assert.deepEqual(visibleRange(0, 200, 20, 1000, 5), { from: 0, to: 15 });
  assert.deepEqual(visibleRange(10000, 200, 20, 512, 5), { from: 495, to: 512 });
});

test("row text names the source", () => {
  assert.equal(rowText(e("1", "T", { unit: "kamailio", priority: 3 })), "T ims-a kamailio ERR m1");
  assert.equal(rowText(e("1", "T", { product: "easymanager", node: "", unit: "" })), "T easymanager INFO m1");
});

test("a source is receiving by its state", () => {
  assert.equal(sourceOk({ product: "ims", state: "receiving" }), true);
  assert.equal(sourceOk({ product: "ims", state: "silent", connected: true }), false);
  assert.equal(sourceStateLabel({ product: "ims", state: "error" }), "Error");
  assert.equal(sourceTone({ product: "ims", state: "silent" }), "err");
  assert.equal(sourceTone({ product: "ims", state: "pending" }), "neutral");
  assert.equal(methodLabel("syslog"), "Sent by Syslog (TCP 5514)");
});

test("shipping form: PEM only when typed, problems are named", () => {
  const f = { ...emptyShip, name: "siem", host: "203.0.113.10", transport: "tls" as const };
  assert.equal(shipProblem(f), "");
  const b = shipBody(f);
  assert.equal("ca_pem" in b, false);
  assert.equal(shipBody({ ...f, ca_pem: " PEM " }).ca_pem, "PEM");
  assert.equal("ca_pem" in shipBody({ ...f, transport: "tcp", ca_pem: "x" }), false);
  assert.match(shipProblem({ ...f, client_cert_pem: "c" }), /needs its key/);
  assert.match(shipProblem({ ...f, port: "0" }), /port/);
  assert.match(shipProblem({ ...f, name: "" }), /name/);
});

test("settings refuse a size the disk cannot hold", () => {
  assert.equal(settingsProblem("2", "30", { max_allowed_mb: 20480 }), "");
  assert.match(settingsProblem("30", "30", { max_allowed_mb: 20480 }), /at most 20 GiB/);
  assert.match(settingsProblem("0", "30", {}), /more than 0/);
  assert.match(settingsProblem("2", "0", {}), /1 to 3650/);
  assert.equal(mibToGiB(2048), "2");
  assert.equal(gibToMiB("1.5"), 1536);
});
